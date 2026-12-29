package ambercli

import (
	"context"

	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/google/uuid"
	"github.com/gorilla/websocket"
	"github.com/spf13/cobra"

	"github.com/appleton/amber/pkg/common/identity"
)

const attachDefaultURL = "http://127.0.0.1:17874"

type attachEvent struct {
	ConversationID string          `json:"conversationId"`
	Seq            int64           `json:"seq"`
	At             string          `json:"at"`
	Kind           string          `json:"kind"`
	Data           json.RawMessage `json:"data"`
}
type attachSubscription struct {
	SubscriptionID string        `json:"subscriptionId"`
	HeadSeq        int64         `json:"headSeq"`
	Events         []attachEvent `json:"events"`
}
type attachEnvelope struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
		Data    struct {
			Reason string `json:"reason"`
		} `json:"data"`
	} `json:"error,omitempty"`
}
type attachDelivery struct {
	SubscriptionID string      `json:"subscriptionId"`
	Event          attachEvent `json:"event"`
}
type attachClient struct {
	legacy     atomic.Bool
	base       string
	token      string
	next       atomic.Int64
	httpClient *http.Client
	dialer     *websocket.Dialer
}
type attachTicketError struct {
	status int
	text   string
}

func (e *attachTicketError) Error() string { return e.text }

type attachRPCError struct {
	code            int
	message, reason string
}

func (e *attachRPCError) Error() string {
	return fmt.Sprintf("JSON-RPC error %d: %s (reason: %s)", e.code, e.message, e.reason)
}

func newAttachCommand() *cobra.Command {
	root := &cobra.Command{Use: "attach", Short: "Connect directly to a conversation server"}
	list := &cobra.Command{Use: "list", Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, args []string) error {
		c := newAttachClient()
		var out json.RawMessage
		if err := c.call(cmd.Context(), "amber/conversation/list", map[string]any{}, &out); err != nil {
			return err
		}
		return writeJSON(cmd.OutOrStdout(), out, false)
	}}
	root.AddCommand(list)
	var after int64
	watch := &cobra.Command{Use: "watch ID", Args: cobra.ExactArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
		return newAttachClient().watch(cmd.Context(), cmd, args[0], after)
	}}
	watch.Flags().Int64Var(&after, "after", 0, "Resume after this event sequence")
	root.AddCommand(watch)
	var dispatch, text, turnID, commandID string
	send := &cobra.Command{Use: "send ID", Args: cobra.ExactArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
		c := newAttachClient()
		id := commandID
		if id == "" {
			id = uuid.NewString()
		}
		p := map[string]any{"conversationId": args[0], "commandId": id, "dispatch": dispatch, "text": text}
		if turnID != "" {
			p["turnId"] = turnID
		}
		var out json.RawMessage
		if err := c.command(cmd.Context(), "amber/conversation/send", p, id, &out); err != nil {
			return err
		}
		return writeJSON(cmd.OutOrStdout(), out, false)
	}}
	send.Flags().StringVar(&dispatch, "dispatch", "", "start, queue, or steer")
	send.Flags().StringVar(&text, "text", "", "Prompt text")
	send.Flags().StringVar(&turnID, "turn-id", "", "Expected turn ID for steer")
	send.Flags().StringVar(&commandID, "command-id", "", "Command UUID")
	root.AddCommand(send)
	var cancelTurn, cancelID string
	cancel := &cobra.Command{Use: "cancel ID", Args: cobra.ExactArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
		id := cancelID
		if id == "" {
			id = uuid.NewString()
		}
		var out json.RawMessage
		err := newAttachClient().command(cmd.Context(), "amber/conversation/cancel", map[string]any{"conversationId": args[0], "commandId": id, "turnId": cancelTurn}, id, &out)
		if err != nil {
			return err
		}
		return writeJSON(cmd.OutOrStdout(), out, false)
	}}
	cancel.Flags().StringVar(&cancelTurn, "turn-id", "", "Turn ID to cancel")
	cancel.Flags().StringVar(&cancelID, "command-id", "", "Command UUID")
	root.AddCommand(cancel)
	var reqSeq int64
	var answerJSON, respondID string
	respond := &cobra.Command{Use: "respond ID", Args: cobra.ExactArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
		var answer any
		if err := json.Unmarshal([]byte(answerJSON), &answer); err != nil {
			return fmt.Errorf("invalid --answer-json: %w", err)
		}
		id := respondID
		if id == "" {
			id = uuid.NewString()
		}
		var out json.RawMessage
		err := newAttachClient().command(cmd.Context(), "amber/conversation/respond", map[string]any{"conversationId": args[0], "commandId": id, "requestSeq": reqSeq, "answer": answer}, id, &out)
		if err != nil {
			return err
		}
		return writeJSON(cmd.OutOrStdout(), out, false)
	}}
	respond.Flags().Int64Var(&reqSeq, "request-seq", 0, "Approval request sequence")
	respond.Flags().StringVar(&answerJSON, "answer-json", "", "Answer JSON")
	respond.Flags().StringVar(&respondID, "command-id", "", "Command UUID")
	root.AddCommand(respond)
	return root
}
func newAttachClient() *attachClient {
	base := identity.Getenv("AMBER_SERVE_URL")
	if base == "" {
		base = attachDefaultURL
	}
	return &attachClient{httpClient: http.DefaultClient, dialer: websocket.DefaultDialer, base: strings.TrimRight(base, "/"), token: identity.Getenv("AMBER_SERVE_TOKEN")}
}
func (c *attachClient) ticket(ctx context.Context) (string, error) {
	req, e := http.NewRequestWithContext(ctx, http.MethodPost, c.base+"/api/ws-ticket", strings.NewReader("{}"))
	if e != nil {
		return "", e
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	req.Header.Set("Content-Type", "application/json")
	resp, e := c.httpClient.Do(req)
	if e != nil {
		return "", e
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", &attachTicketError{status: resp.StatusCode, text: fmt.Sprintf("ticket request failed: %s", resp.Status)}
	}
	var x struct {
		Ticket       string `json:"ticket"`
		RPCNamespace string `json:"rpcNamespace"`
	}
	e = json.NewDecoder(resp.Body).Decode(&x)
	if e == nil {
		c.legacy.Store(x.RPCNamespace != "amber")
	}
	return x.Ticket, e
}
func (c *attachClient) connect(ctx context.Context) (*websocket.Conn, error) {
	ticket, e := c.ticket(ctx)
	if e != nil {
		return nil, e
	}
	u, e := url.Parse(c.base + "/api/ws")
	if e != nil {
		return nil, e
	}
	if u.Scheme == "http" {
		u.Scheme = "ws"
	} else if u.Scheme == "https" {
		u.Scheme = "wss"
	}
	q := u.Query()
	q.Set("ticket", ticket)
	u.RawQuery = q.Encode()
	conn, _, e := c.dialer.DialContext(ctx, u.String(), nil)
	return conn, e
}
func (c *attachClient) call(ctx context.Context, method string, params any, out *json.RawMessage) error {
	method = identity.Method(method)
	err := c.callOnce(ctx, method, params, out)
	if err == nil && out != nil {
		*out = identity.JSON(*out)
	}
	return err
}

func (c *attachClient) callOnce(ctx context.Context, method string, params any, out *json.RawMessage) error {
	conn, e := c.connect(ctx)
	if e != nil {
		return e
	}
	defer conn.Close()
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()
	id := c.next.Add(1)
	if c.legacy.Load() {
		method = identity.LegacyMethod(method)
		params = identity.ForPeer(params, true)
	}
	if e = conn.WriteJSON(map[string]any{"jsonrpc": "2.0", "id": id, "method": method, "params": params}); e != nil {
		return e
	}
	for {
		var m attachEnvelope
		if e = conn.ReadJSON(&m); e != nil {
			return e
		}
		if string(m.ID) == strconv.FormatInt(id, 10) {
			if m.Error != nil {
				return &attachRPCError{code: m.Error.Code, message: m.Error.Message, reason: m.Error.Data.Reason}
			}
			if out != nil {
				*out = m.Result
			}
			return nil
		}
	}
}
func (c *attachClient) command(ctx context.Context, method string, params any, commandID string, out *json.RawMessage) error {
	var err error
	for attempt := 0; attempt < 3; attempt++ {
		err = c.call(ctx, method, params, out)
		var rpcErr *attachRPCError
		if err == nil || errors.As(err, &rpcErr) {
			return err
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
	}
	return fmt.Errorf("command %s transport failed after 3 attempts: %w; re-run with --command-id %s", commandID, err, commandID)
}
func (c *attachClient) watch(ctx context.Context, cmd *cobra.Command, conversation string, after int64) error {
	cursor := after
	backoff := 250 * time.Millisecond
	for {
		conn, e := c.connect(ctx)
		if e != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			var te *attachTicketError
			if errors.As(e, &te) && (te.status == http.StatusUnauthorized || te.status == http.StatusForbidden) {
				return e
			}
			if !waitAttachRetry(ctx, backoff) {
				return ctx.Err()
			}
			backoff = nextAttachBackoff(backoff)
			continue
		}
		// A blocked socket read does not observe ctx; closing the socket on cancel lets SIGINT/SIGTERM end watch.
		stopClose := context.AfterFunc(ctx, func() { conn.Close() })
		connEnded := func() { stopClose(); _ = conn.Close() }
		sub := uuid.NewString()
		var subID int64 = 1
		method := "amber/conversation/subscribe"
		if c.legacy.Load() {
			method = identity.LegacyMethod(method)
		}
		if e = conn.WriteJSON(map[string]any{"jsonrpc": "2.0", "id": subID, "method": method, "params": map[string]any{"conversationId": conversation, "subscriptionId": sub, "afterSeq": cursor}}); e != nil {
			connEnded()
			if !waitAttachRetry(ctx, backoff) {
				return ctx.Err()
			}
			backoff = nextAttachBackoff(backoff)
			continue
		}
		var env attachEnvelope
		e = conn.ReadJSON(&env)
		if e != nil || env.Error != nil {
			connEnded()
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if env.Error != nil {

				return &attachRPCError{code: env.Error.Code, message: env.Error.Message, reason: env.Error.Data.Reason}
			}
			if !waitAttachRetry(ctx, backoff) {
				return ctx.Err()
			}
			backoff = nextAttachBackoff(backoff)
			continue
		}
		var page attachSubscription
		if e = json.Unmarshal(env.Result, &page); e != nil {
			connEnded()
			return e
		}
		backoff = 250 * time.Millisecond
		for _, ev := range page.Events {
			if ev.Seq <= cursor {
				continue
			}
			if ev.Seq != cursor+1 {
				connEnded()
				goto reconnect
			}
			if e = writeJSON(cmd.OutOrStdout(), mustJSON(ev), false); e != nil {
				connEnded()
				return e
			}
			cursor = ev.Seq
		}
		for {
			var msg attachEnvelope
			e = conn.ReadJSON(&msg)
			if e != nil {
				break
			}
			if identity.Method(msg.Method) != "amber/conversation/didAppend" {
				continue
			}
			var d attachDelivery
			if json.Unmarshal(msg.Params, &d) != nil || d.SubscriptionID != sub {
				continue
			}
			if d.Event.Seq <= cursor {
				continue
			}
			if d.Event.Seq != cursor+1 {
				break
			}
			if e = writeJSON(cmd.OutOrStdout(), mustJSON(d.Event), false); e != nil {
				connEnded()
				return e
			}
			cursor = d.Event.Seq
		}
		connEnded()
		if ctx.Err() != nil {
			return ctx.Err()
		}
	reconnect:
		if !waitAttachRetry(ctx, backoff) {
			return ctx.Err()
		}
		backoff = nextAttachBackoff(backoff)
	}
}
func nextAttachBackoff(d time.Duration) time.Duration {
	return min(2*d, 5*time.Second)
}
func waitAttachRetry(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}
func mustJSON(v any) json.RawMessage { b, _ := json.Marshal(v); return b }

var _ io.Writer
