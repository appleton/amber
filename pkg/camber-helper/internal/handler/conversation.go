package handler

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/tliron/glsp"

	"github.com/appleton/camber/pkg/camber-helper/internal/gopls/gotoolsinternal/jsonrpc2"
	"github.com/appleton/camber/pkg/camber-helper/internal/handler/acpnav"
	"github.com/appleton/camber/pkg/camber-helper/internal/handler/acpproxy"
	"github.com/appleton/camber/pkg/camber-helper/internal/handler/ownedwriter"
	"github.com/appleton/camber/pkg/camber-helper/internal/handler/remoteaccess"
	"github.com/appleton/camber/pkg/camber-helper/methods"
)

// OwnedSessionDriver is implemented by the helper-side control service.
type OwnedSessionDriver interface {
	OwnedSend(context.Context, *methods.ConversationSend) (methods.ConversationAck, error)
	OwnedCancel(context.Context, *methods.ConversationCancel) (methods.ConversationAck, error)
	OwnedRespond(context.Context, *methods.ConversationRespond) (methods.ConversationAck, error)
	RecoverOwned(context.Context) error
	SeedOwned(ctx context.Context, id, agent, cwd string) error
}

// OwnedStreams tracks subscriptions by connection origin. Stage starts its
// worker only after the matching subscribe reply has been written. Stop waits
// for that subscription's last write before returning.
type OwnedStreams interface {
	Stage(origin, requestID, subscriptionID string, worker func(context.Context, func(method string, params any) error) error) error
	Stop(origin, subscriptionID string)
}

// ServeOptions selects the standalone listener instead of desktop remote
// access. Streams belongs to this listener; each socket has a distinct origin.
type ServeOptions struct {
	StateDir  string
	Port      int
	WebOrigin string
	Token     string
	SeedID    string
	Agent     string
	Workspace string
	Streams   OwnedStreams
}

func setupConversation(h *CamberHandler) {
	h.registerSchema(methods.RegisterConversationV2Schemas)
	registerExtensionMethod(h, JSONRPCOperation{
		Method:      methods.ConversationListMethod,
		Description: "Lists server-owned conversations.",
	}, conversationRPC(h, methods.ConversationListMethod, h.conversationList))
	registerExtensionMethod(h, JSONRPCOperation{
		Method:      methods.ConversationSubscribeMethod,
		Description: "Subscribes after an exclusive sequence and returns the first page.",
	}, conversationRPC(h, methods.ConversationSubscribeMethod, h.conversationSubscribe))
	registerExtensionMethod(h, JSONRPCOperation{
		Method:      methods.ConversationUnsubscribeMethod,
		Description: "Stops an owned subscription on this connection.",
	}, conversationRPC(h, methods.ConversationUnsubscribeMethod, h.conversationUnsubscribe))
	registerExtensionMethodNoDeadline(h, JSONRPCOperation{
		Method:      methods.ConversationSendMethod,
		Description: "Submits an idempotent user message.",
	}, conversationRPC(h, methods.ConversationSendMethod, driverCommand(h, OwnedSessionDriver.OwnedSend)))
	registerExtensionMethodNoDeadline(h, JSONRPCOperation{
		Method:      methods.ConversationCancelMethod,
		Description: "Requests cancellation of a specific turn.",
	}, conversationRPC(h, methods.ConversationCancelMethod, driverCommand(h, OwnedSessionDriver.OwnedCancel)))
	registerExtensionMethodNoDeadline(h, JSONRPCOperation{
		Method:      methods.ConversationRespondMethod,
		Description: "Answers a pending approval by request sequence.",
	}, conversationRPC(h, methods.ConversationRespondMethod, driverCommand(h, OwnedSessionDriver.OwnedRespond)))
	publishClientSideTypes(h, methods.ConversationDidAppendMethod, methods.ConversationDelivery{}, "Delivers the next durable conversation event to its subscriber.")
}

// Owned commands share a strict schema across all clients, including production
// standalone connections where the legacy helper normally skips Huma validation.
func conversationRPC[In, Out any](h *CamberHandler, method string, run func(context.Context, *In, *glsp.Context) (Out, error)) func(context.Context, *In, *glsp.Context) (Out, error) {
	return func(ctx context.Context, p *In, req *glsp.Context) (Out, error) {
		var zero Out
		if h.serveOptions == nil || h.ownedDriver == nil || h.serveOptions.Streams == nil {
			return zero, &jsonrpc2.WireError{Code: -32601, Message: "server-owned conversations are unavailable"}
		}
		var input any
		if err := json.Unmarshal(req.Params, &input); err != nil {
			return zero, &jsonrpc2.WireError{Code: -32602, Message: "expected JSON params"}
		}
		spec := h.OpenAPI().OpenAPI()
		schema := spec.Paths["/"+method].Post.RequestBody.Content["application/json"].Schema
		var validation huma.ValidateResult
		huma.Validate(spec.Components.Schemas, schema, &huma.PathBuffer{}, huma.ModeWriteToServer, input, &validation)
		if len(validation.Errors) > 0 {
			return zero, &jsonrpc2.WireError{Code: -32602, Message: validation.Errors[0].Error()}
		}
		return run(ctx, p, req)
	}
}

func driverCommand[In any](h *CamberHandler, command func(OwnedSessionDriver, context.Context, *In) (methods.ConversationAck, error)) func(context.Context, *In, *glsp.Context) (methods.ConversationAck, error) {
	return func(ctx context.Context, p *In, _ *glsp.Context) (methods.ConversationAck, error) {
		return command(h.ownedDriver, ctx, p)
	}
}

func (h *CamberHandler) conversationList(ctx context.Context, _ *methods.ConversationEmpty, _ *glsp.Context) (methods.ConversationListResult, error) {
	summaries, err := h.acpNavHandler.OwnedList(ctx)
	return methods.ConversationListResult{Conversations: summaries}, err
}

func (h *CamberHandler) conversationSubscribe(ctx context.Context, p *methods.ConversationSubscribe, req *glsp.Context) (methods.ConversationSubscription, error) {
	head, events, err := h.acpNavHandler.OwnedHeadPage(ctx, p.ConversationID, p.AfterSeq, methods.ConversationPageSize)
	if err != nil {
		return methods.ConversationSubscription{}, conversationReadError(err)
	}
	cursor := p.AfterSeq
	if len(events) > 0 {
		cursor = events[len(events)-1].Seq
	}
	worker := func(streamCtx context.Context, notify func(string, any) error) error {
		for {
			head, page, err := h.acpNavHandler.OwnedHeadPage(streamCtx, p.ConversationID, cursor, methods.ConversationPageSize)
			if err != nil {
				return err
			}
			for _, event := range page {
				if err := notify(methods.ConversationDidAppendMethod, methods.ConversationDelivery{SubscriptionID: p.SubscriptionID, Event: event}); err != nil {
					return err
				}
				cursor = event.Seq
			}
			if cursor == head {
				select {
				case <-streamCtx.Done():
					return streamCtx.Err()
				case <-time.After(50 * time.Millisecond):
				}
			}
		}
	}
	err = h.serveOptions.Streams.Stage(methods.ClientOriginFromContext(ctx), req.RequestID.String(), p.SubscriptionID, worker)
	return methods.ConversationSubscription{SubscriptionID: p.SubscriptionID, HeadSeq: head, Events: events}, err
}

func (h *CamberHandler) conversationUnsubscribe(ctx context.Context, p *methods.ConversationUnsubscribe, _ *glsp.Context) (methods.ConversationEmpty, error) {
	h.serveOptions.Streams.Stop(methods.ClientOriginFromContext(ctx), p.SubscriptionID)
	return methods.ConversationEmpty{}, nil
}

func conversationReadError(err error) error {
	var reason string
	switch {
	case errors.Is(err, acpnav.ErrOwnedNotFound):
		reason = methods.ConversationReasonNotFound
	case errors.Is(err, acpnav.ErrOwnedCursorAhead):
		reason = methods.ConversationReasonCursorAhead
	default:
		return err
	}
	wire := &jsonrpc2.WireError{Code: methods.ConversationErrorCode, Message: err.Error()}
	wire.SetError(methods.ConversationErrorData{Reason: reason})
	return wire
}

type desktopStreams interface {
	StageV2(string, string, string, remoteaccess.OwnedStreamWorker) error
	Activate(string, string) error
	Stop(string, string)
}

func conversationError(reason string) error {
	e := &jsonrpc2.WireError{Code: methods.ConversationErrorCode, Message: reason}
	e.SetError(methods.ConversationErrorData{Reason: reason})
	return e
}

func decodeDesktop[T any](raw json.RawMessage) (T, error) {
	p, err := methods.DecodeConversationV2[T](raw)
	if err != nil {
		return p, &jsonrpc2.WireError{Code: -32602, Message: err.Error()}
	}
	return p, nil
}

func (h *CamberHandler) handleDesktopConversation(ctx context.Context, m *desktopConversations, req *glsp.Context, origin string) (bool, any, error) {
	if !strings.HasPrefix(req.Method, "camber/conversation/") {
		if legacyConversationWriter(req) {
			return true, nil, conversationError(methods.ConversationReasonUnsupported)
		}
		return false, nil, nil
	}
	var streams desktopStreams
	var principal string
	switch {
	case strings.HasPrefix(origin, "window/"):
		streams = m.primary
		principal = "desktop"
	case strings.HasPrefix(origin, "remote:"):
		streams = m.paired
		principal = "paired"
	default:
		return true, nil, conversationError(methods.ConversationReasonForbidden)
	}
	switch req.Method {
	case methods.ConversationSubscribeV2Method:
		p, err := decodeDesktop[methods.ConversationSubscribeV2](req.Params)
		if err != nil {
			return true, nil, err
		}
		if p.StoreID != m.capability.StoreID {
			return true, nil, conversationError(methods.ConversationReasonStaleRevision)
		}
		if _, err := h.acpNavHandler.ControlConversation(ctx, p.ConversationID); err != nil {
			return true, nil, conversationError(methods.ConversationReasonNotFound)
		}
		result, err := h.subscribeDesktop(ctx, p, streams, origin, req.RequestID.String())
		return true, result, err
	case methods.ConversationActivateSubscriptionMethod:
		p, err := decodeDesktop[methods.ConversationActivateSubscription](req.Params)
		if err == nil {
			err = streams.Activate(origin, p.SubscriptionID)
		}
		return true, methods.ConversationEmpty{}, err
	case methods.ConversationUnsubscribeMethod:
		p, err := decodeDesktop[methods.ConversationUnsubscribe](req.Params)
		if err == nil {
			streams.Stop(origin, p.SubscriptionID)
		}
		return true, methods.ConversationEmpty{}, err
	case methods.ConversationSendBlocksMethod, methods.ConversationRespondMethod, methods.ConversationCancelTurnMethod:
		id, err := desktopCommandTarget(req.Method, req.Params)
		if err != nil {
			return true, nil, err
		}
		source, err := h.commandSource(ctx, id, origin, principal, m.instance)
		if err != nil {
			return true, nil, err
		}
		result, err := m.writer.Call(ctx, ownedwriter.Request{Source: source, Method: req.Method, Params: req.Params})
		return true, result, err
	default:
		return true, nil, conversationError(methods.ConversationReasonUnsupported)
	}
}

func desktopCommandTarget(method string, raw json.RawMessage) (string, error) {
	switch method {
	case methods.ConversationSendBlocksMethod:
		p, err := decodeDesktop[methods.ConversationSendBlocks](raw)
		return p.ConversationID, err
	case methods.ConversationCancelTurnMethod:
		p, err := decodeDesktop[methods.ConversationCancelTurn](raw)
		return p.ConversationID, err
	case methods.ConversationRespondMethod:
		p, err := decodeDesktop[methods.ConversationRespond](raw)
		return p.ConversationID, err
	default:
		return "", conversationError(methods.ConversationReasonUnsupported)
	}
}

func legacyConversationWriter(req *glsp.Context) bool {
	switch req.Method {
	case methods.ControlDispatchMethod:
		var p methods.ControlDispatchParams
		if json.Unmarshal(req.Params, &p) != nil {
			return true
		}
		switch p.Command {
		case "actions.list", "actions.describe", "skill.show", "context", "status", "agents.list", "projects.list", "worktrees.list", "worktrees.inspect", "chat.list", "chat.inspect", "chat.children", "chat.poll", "chat.output", "chat.snapshot", "skills.list":
			return false
		}
		return true
	case "workspace/didChangeConfiguration",
		methods.ACPNavSetConversationViewStateMethod,
		methods.AppSetAgentDefaultConfigOptionMethod,
		methods.AppSetDefaultAgentServerMethod,
		methods.AppInstallAgentServerMethod,
		methods.ACPNavInstallAgentServerMethod,
		methods.RemoteResumeMethod,
		methods.AppArchiveConversationMethod,
		methods.AppRenameConversationMethod,
		methods.AppDeleteConversationMethod,
		methods.AppRemoveAgentServerMethod,
		methods.ACPNavRemoveProjectMethod,
		methods.ACPNavRemoveWorktreeMethod,
		methods.ACPNavCreateChatMethod,
		methods.ACPNavRenameConversationMethod,
		methods.ACPNavUpsertConversationMethod,
		methods.ACPNavPrepareConversationHandoffMethod,
		methods.ACPNavAbortConversationHandoffMethod,
		methods.ACPNavRestoreConversationMethod,
		methods.ACPNavArchiveConversationMethod,
		methods.ACPNavDeleteConversationMethod,
		methods.ACPNavSetAgentServersMethod,
		methods.JSONRPCRequestMethod,
		methods.JSONRPCNotifyMethod:
		return true
	case methods.ACPReadQuotaMethod, methods.ACPListSessionsMethod, methods.ACPMCPSettingsMethod:
		return false
	}
	return strings.HasPrefix(req.Method, "camber/acp/")
}

// Check host visibility before reading receipts. The elected writer repeats
// this check against the authoritative binding before calling the driver.
func (h *CamberHandler) commandSource(ctx context.Context, id, endpoint, principal, instance string) (ownedwriter.Source, error) {
	c, err := h.acpNavHandler.ControlConversation(ctx, id)
	if err != nil {
		return ownedwriter.Source{}, conversationError(methods.ConversationReasonNotFound)
	}
	configs := h.activeACPAgentServers(ctx)
	raw, err := json.Marshal(configs[c.AgentServer])
	if err != nil {
		return ownedwriter.Source{}, err
	}
	return ownedwriter.Source{Instance: instance, Principal: principal, Endpoint: endpoint, Workspace: c.WorkspacePath, AgentConfig: fmt.Sprintf("%s:%x", c.AgentServer, sha256.Sum256(raw))}, nil
}

func (h *CamberHandler) dispatchDesktopCommand(ctx context.Context, r ownedwriter.Request) (json.RawMessage, error) {
	s := r.Source
	if !(s.Principal == "desktop" && strings.HasPrefix(s.Endpoint, "window/") || s.Principal == "paired" && strings.HasPrefix(s.Endpoint, "remote:")) {
		return nil, conversationError(methods.ConversationReasonForbidden)
	}
	var target methods.ConversationCommand
	if err := json.Unmarshal(r.Params, &target); err != nil {
		return nil, err
	}
	expected, err := h.commandSource(ctx, target.ConversationID, s.Endpoint, s.Principal, s.Instance)
	if err != nil {
		return nil, err
	}
	if expected != s {
		return nil, conversationError(methods.ConversationReasonForbidden)
	}
	ctx = acpproxy.WithControlInstance(ctx, s.Instance)
	switch r.Method {
	case methods.ConversationSendBlocksMethod:
		p, err := decodeDesktop[methods.ConversationSendBlocks](r.Params)
		if err != nil {
			return nil, err
		}
		// Phase 2 supports the existing driver's plain-text prompt only. Reject
		// any richer shape instead of losing its content or changing its digest.
		if len(p.Content) != 1 || p.Cwd != nil || p.ItemID != nil || p.UploadHandle != nil || p.NewSessionMeta != nil || p.SandboxDefinitionID != nil {
			return nil, conversationError(methods.ConversationReasonUnsupported)
		}
		var block map[string]any
		if json.Unmarshal(p.Content[0].RawMessage, &block) != nil || len(block) != 2 || block["type"] != "text" || block["text"] != p.Text {
			return nil, conversationError(methods.ConversationReasonUnsupported)
		}
		return marshalAck(h.controlHandler.OwnedSend(ctx, &methods.ConversationSend{ConversationCommand: p.ConversationCommand, Dispatch: p.Dispatch, Text: p.Text, TurnID: p.TurnID}))
	case methods.ConversationCancelTurnMethod:
		p, err := decodeDesktop[methods.ConversationCancelTurn](r.Params)
		if err != nil {
			return nil, err
		}
		if p.QueuePolicy != "drain" {
			return nil, conversationError(methods.ConversationReasonUnsupported)
		}
		return marshalAck(h.controlHandler.OwnedCancel(ctx, &methods.ConversationCancel{ConversationCommand: p.ConversationCommand, TurnID: p.TurnID}))
	case methods.ConversationRespondMethod:
		p, err := decodeDesktop[methods.ConversationRespond](r.Params)
		if err != nil {
			return nil, err
		}
		return marshalAck(h.controlHandler.OwnedRespond(ctx, &p))
	default:
		return nil, conversationError(methods.ConversationReasonUnsupported)
	}
}

func marshalAck(ack methods.ConversationAck, err error) (json.RawMessage, error) {
	if err != nil {
		return nil, err
	}
	return json.Marshal(ack)
}

func (h *CamberHandler) subscribeDesktop(ctx context.Context, p methods.ConversationSubscribeV2, streams desktopStreams, origin, request string) (methods.ConversationSubscriptionV2, error) {
	page := methods.ConversationSubscriptionV2{SubscriptionID: p.SubscriptionID, StoreID: p.StoreID, Events: []methods.ConversationEventV2{}}
	head, rows, err := h.acpNavHandler.OwnedHeadPage(ctx, p.ConversationID, p.AfterSeq, methods.ConversationPageSize)
	if err != nil {
		return page, conversationReadError(err)
	}
	page.HeadSeq = head
	cursor := p.AfterSeq
	// Account for the envelope once and encode each row once. The first
	// oversized record needs payload support, which is negotiated separately.
	envelope, err := json.Marshal(page)
	if err != nil {
		return page, err
	}
	size := len(envelope)
	for _, row := range rows {
		event := methods.ConversationEventV2{ConversationEvent: row}
		raw, err := json.Marshal(event)
		if err != nil {
			return page, err
		}
		if len(page.Events) > 0 {
			size++
		}
		size += len(raw)
		if size > methods.ConversationInlinePageBytes {
			if len(page.Events) == 0 {
				return page, conversationError(methods.ConversationReasonPayloadTooLarge)
			}
			break
		}
		page.Events = append(page.Events, event)
		cursor = row.Seq
	}
	worker := func(ctx context.Context, notify func(string, any) error) error {
		ticker := time.NewTicker(250 * time.Millisecond)
		defer ticker.Stop()
		for {
			wake := h.acpNavHandler.OwnedAppendWake()
			head, rows, err := h.acpNavHandler.OwnedHeadPage(ctx, p.ConversationID, cursor, methods.ConversationPageSize)
			if err != nil {
				return err
			}
			for _, row := range rows {
				if err := notify(methods.ConversationDidAppendMethod, methods.ConversationDeliveryV2{SubscriptionID: p.SubscriptionID, Event: methods.ConversationEventV2{ConversationEvent: row}}); err != nil {
					return err
				}
				cursor = row.Seq
			}
			if cursor >= head {
				select {
				case <-ctx.Done():
					return ctx.Err()
				case <-wake:
				case <-ticker.C:
				}
			}
		}
	}
	return page, streams.StageV2(origin, request, p.SubscriptionID, worker)
}
