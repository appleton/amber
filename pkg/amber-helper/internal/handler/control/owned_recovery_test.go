package control

import (
	"bufio"
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/tliron/glsp"

	"github.com/appleton/amber/pkg/amber-helper/internal/handler/acpnav"
	"github.com/appleton/amber/pkg/amber-helper/internal/handler/ownedwriter"
	"github.com/appleton/amber/pkg/amber-helper/internal/handler/remoteaccess"
	"github.com/appleton/amber/pkg/amber-helper/methods"
	"github.com/appleton/amber/pkg/common/identity"
)

// The elected helper writes to the fixture agent over a real stdio pipe.
// The parent owns the fixture and its append-only request counter.
type crashAgent struct {
	*fakeAgent
	root, boundary string
}

func (a *crashAgent) Prompt(ctx context.Context, p *methods.ACPPromptParams, _ *glsp.Context) (*methods.ACPPromptOutput, error) {
	if a.boundary == "after" {
		frame := map[string]any{"jsonrpc": "2.0", "method": "session/prompt", "id": 1, "params": p.PromptRequest}
		if err := json.NewEncoder(os.Stdout).Encode(frame); err != nil {
			return nil, err
		}
	}
	if err := os.WriteFile(filepath.Join(a.root, "barrier"), nil, 0600); err != nil {
		return nil, err
	}
	<-ctx.Done()
	return nil, ctx.Err()
}

func TestOwnedWriterCrash(t *testing.T) {
	if path := identity.Getenv("AMBER_2D_TEST_AGENT"); path != "" {
		recordPromptWrites(t, path)
		return
	}
	if root := identity.Getenv("AMBER_2D_TEST_CHILD"); root != "" {
		runCrashOwner(t, root, identity.Getenv("AMBER_2D_TEST_BOUNDARY"))
		return
	}
	for _, boundary := range []string{"before", "after"} {
		t.Run(boundary, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
			defer cancel()
			root := t.TempDir()
			exe, err := os.Executable()
			require.NoError(t, err)
			child := exec.CommandContext(ctx, exe, "-test.run=^TestOwnedWriterCrash$")
			child.Env = append(os.Environ(), "AMBER_2D_TEST_CHILD="+root, "AMBER_2D_TEST_BOUNDARY="+boundary)
			var diagnostics bytes.Buffer
			// The owner process and a separate ACP fixture communicate over
			// this pipe. Only the fixture writes the counter file.
			counter := filepath.Join(root, "requests.jsonl")
			reader, writer, err := os.Pipe()
			require.NoError(t, err)
			defer reader.Close()
			defer writer.Close()
			agent := exec.CommandContext(ctx, exe, "-test.run=^TestOwnedWriterCrash$")
			agent.Env = append(os.Environ(), "AMBER_2D_TEST_AGENT="+counter)
			agent.Stdin = reader
			require.NoError(t, agent.Start())
			var agentWait sync.Once
			var agentErr error
			waitAgent := func() { agentWait.Do(func() { agentErr = agent.Wait() }) }
			defer func() { agent.Process.Kill(); waitAgent() }()
			child.Stdout = writer
			child.Stderr = &diagnostics
			require.NoError(t, child.Start())
			require.NoError(t, reader.Close())
			require.NoError(t, writer.Close())
			var wait sync.Once
			reap := func() { wait.Do(func() { child.Process.Kill(); child.Wait() }) }
			defer func() {
				reap()
				if t.Failed() {
					t.Logf("child stderr %s", diagnostics.String())
				}
			}()
			awaitCrashBarrier(t, root, "ready")
			path := filepath.Join(root, "private", "nav.db")
			var store *acpnav.Store
			var service *Service
			var starts int
			start := func(canonical string) (ownedwriter.Dispatch, func(), error) {
				starts++
				var err error
				service, store, err = newRecoveryService(ctx, canonical, root, "never")
				if err != nil {
					return nil, nil, err
				}
				return func(ctx context.Context, r ownedwriter.Request) (json.RawMessage, error) {
					var p methods.ConversationSend
					if err := json.Unmarshal(r.Params, &p); err != nil {
						return nil, err
					}
					ack, err := service.OwnedSend(ctx, &p)
					if err != nil {
						return nil, err
					}
					return json.Marshal(ack)
				}, func() { service.nav.Close() }, nil
			}
			follower, err := ownedwriter.Open(path, start)
			require.NoError(t, err)
			defer follower.Close()
			p := methods.ConversationSend{ConversationCommand: replacementCommand(), Text: "hello", Dispatch: "start"}
			params, err := json.Marshal(p)
			require.NoError(t, err)
			req := ownedwriter.Request{Method: "send", Source: ownedwriter.Source{Instance: "second", Endpoint: "primary", Principal: "desktop"}, Params: params}
			lost := make(chan error, 1)
			go func() { _, err := follower.Call(ctx, req); lost <- err }()
			awaitCrashBarrier(t, root, "barrier")
			reap()
			require.ErrorIs(t, <-lost, ownedwriter.ErrDeliveryUnknown)
			require.Zero(t, starts)
			ack, err := follower.Call(ctx, req)
			require.NoError(t, err)
			require.Equal(t, 1, starts)
			var result methods.ConversationAck
			require.NoError(t, json.Unmarshal(ack, &result))
			require.Equal(t, methods.ConversationAck{Seq: 2, CommandID: p.CommandID}, result)
			id, err := store.OwnedStoreID(ctx)
			require.NoError(t, err)
			require.NoError(t, RecoverOwnedWriter(ctx, path, id))
			_, events, err := service.nav.OwnedHeadPage(ctx, "demo", 0, 128)
			require.NoError(t, err)
			require.Len(t, events, 3)
			require.Equal(t, "turnEnded", events[2].Kind)
			require.Contains(t, string(events[2].Data), "interrupted")
			waitAgent()
			require.NoError(t, agentErr)
			frames, err := os.ReadFile(counter)
			require.NoError(t, err)
			if boundary == "before" {
				require.Empty(t, frames)
			} else {
				var msg struct {
					Method string
					Params struct{ SessionID string }
				}
				require.NoError(t, json.Unmarshal(frames, &msg))
				require.Equal(t, "session/prompt", msg.Method)
				require.Equal(t, "session", msg.Params.SessionID)
			}
			require.NotContains(t, diagnostics.String(), "WARNING: DATA RACE")
		})
	}
}

// The fixture persists the inbound ACP frame before producing its terminal
// reply. SIGKILL of the helper closes the only write end, then the fixture exits.
func recordPromptWrites(t *testing.T, path string) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	require.NoError(t, err)
	defer f.Close()
	scanner := bufio.NewScanner(os.Stdin)
	for scanner.Scan() {
		var request struct {
			Method string
			ID     int
		}
		require.NoError(t, json.Unmarshal(scanner.Bytes(), &request))
		require.Equal(t, "session/prompt", request.Method)
		_, err := fmt.Fprintln(f, scanner.Text())
		require.NoError(t, err)
		require.NoError(t, f.Sync())
		err = json.NewEncoder(os.Stdout).Encode(map[string]any{"jsonrpc": "2.0", "id": request.ID, "result": map[string]string{"stopReason": "end_turn"}})
		require.NoError(t, err)
	}
	require.NoError(t, scanner.Err())
}

func awaitCrashBarrier(t *testing.T, root, name string) {
	t.Helper()
	require.Eventually(t, func() bool { _, err := os.Stat(filepath.Join(root, name)); return err == nil }, 6*time.Second, 5*time.Millisecond, name)
}

func newRecoveryService(ctx context.Context, path, root, boundary string) (*Service, *acpnav.Store, error) {
	store, err := acpnav.OpenOwned(ctx, path)
	if err != nil {
		return nil, nil, err
	}
	id, err := store.OwnedStoreID(ctx)
	if err == nil {
		err = RecoverOwnedWriter(ctx, path, id)
	}
	if err != nil {
		store.Close()
		return nil, nil, err
	}
	nav := acpnav.NewServer()
	nav.SetStore(store)
	log := remoteaccess.NewSessionLog()
	fake := &fakeAgent{options: testOptions, log: log, started: make(chan struct{}), finish: make(chan struct{})}
	s := New(nav, &crashAgent{fakeAgent: fake, root: root, boundary: boundary}, log, fakeCallers{})
	err = s.SetupOwnedHost(ctx, &glsp.Context{Context: ctx, Notify: func(context.Context, string, any) error { return nil }}, func(error) {})
	if err != nil {
		store.Close()
		return nil, nil, err
	}
	return s, store, nil
}

func runCrashOwner(t *testing.T, root, boundary string) {
	w, err := ownedwriter.Open(filepath.Join(root, "private", "nav.db"), func(path string) (ownedwriter.Dispatch, func(), error) {
		s, _, err := newRecoveryService(t.Context(), path, root, boundary)
		if err != nil {
			return nil, nil, err
		}
		if err = s.SeedOwned(t.Context(), "demo", "test", root); err != nil {
			s.nav.Close()
			return nil, nil, err
		}
		return func(ctx context.Context, r ownedwriter.Request) (json.RawMessage, error) {
			var send methods.ConversationSend
			if err := json.Unmarshal(r.Params, &send); err != nil {
				return nil, err
			}
			if _, err := s.OwnedSend(ctx, &send); err != nil {
				return nil, err
			}
			<-ctx.Done() // drop the acknowledgement with the process
			return nil, ctx.Err()
		}, func() { s.nav.Close() }, nil
	})
	require.NoError(t, err)
	defer w.Close()
	require.NoError(t, os.WriteFile(filepath.Join(root, "ready"), nil, 0600))
	<-t.Context().Done()
}

func TestOwnedRecoveryIndex(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "private", "nav.db")
	store, err := acpnav.OpenOwned(ctx, path)
	require.NoError(t, err)
	nav := acpnav.NewServer()
	nav.SetStore(store)
	defer nav.Close()
	_, err = nav.UpsertConversation(ctx, &methods.ACPNavUpsertConversationParams{Conversation: methods.ACPNavConversation{ID: "demo", AgentServer: "test", WorkspacePath: t.TempDir(), Cwd: t.TempDir()}}, nil)
	require.NoError(t, err)
	require.NoError(t, nav.EnrollOwned(ctx, "demo", nil))
	require.NoError(t, nav.OwnedWrite(ctx, "demo", func(tx *acpnav.OwnedTx) error {
		if _, err := tx.Append("turnStarted", methods.ConversationTurnStarted{TurnID: "old"}); err != nil {
			return err
		}
		if _, err := tx.Append("approvalRequested", methods.ConversationApprovalRequested{}); err != nil {
			return err
		}
		for i := range 2 {
			if _, err := tx.Append("queueChanged", methods.ConversationQueueChanged{Action: "added", CommandID: fmt.Sprint(i)}); err != nil {
				return err
			}
		}
		return tx.PutReceipt("action", "hash", "pending", nil)
	}))
	id, err := store.OwnedStoreID(ctx)
	require.NoError(t, err)
	db, err := sql.Open("sqlite3", path)
	require.NoError(t, err)
	defer db.Close()
	_, err = db.Exec(`CREATE TRIGGER fail_end BEFORE INSERT ON conversation_events WHEN NEW.kind='turnEnded' BEGIN SELECT RAISE(ABORT,'injected fault'); END`)
	require.NoError(t, err)
	require.ErrorContains(t, RecoverOwnedWriter(ctx, path, id), "injected fault")
	head, _, err := nav.OwnedHeadPage(ctx, "demo", 0, 128)
	require.NoError(t, err)
	require.EqualValues(t, 4, head)
	for _, target := range []string{"demo", "gone"} {
		require.NoError(t, nav.WriteControlState(ctx, "ownedDelete/"+target, OwnedDeleteReceipt{Outcome: "pending", CommandID: "action"}))
	}
	_, err = db.Exec("DROP TRIGGER fail_end")
	require.NoError(t, err)
	for range 2 {
		require.NoError(t, RecoverOwnedWriter(ctx, path, id))
	}
	var survived, gone *OwnedDeleteReceipt
	require.NoError(t, nav.ReadControlState(ctx, "ownedDelete/demo", &survived))
	require.Nil(t, survived)
	require.NoError(t, nav.ReadControlState(ctx, "ownedDelete/gone", &gone))
	require.NotNil(t, gone)
	require.Equal(t, "pending", gone.Outcome)
	_, events, err := nav.OwnedHeadPage(ctx, "demo", 4, 128)
	require.NoError(t, err)
	require.Len(t, events, 4)
	require.Contains(t, string(events[0].Data), "abandoned")
	require.Contains(t, string(events[1].Data), "interrupted")
	for i := range 2 {
		require.Contains(t, string(events[2+i].Data), fmt.Sprintf(`"commandId":"%d"`, i))
		require.Contains(t, string(events[2+i].Data), "dropped")
	}
	require.NoError(t, nav.OwnedWrite(ctx, "demo", func(tx *acpnav.OwnedTx) error {
		_, state, r, err := tx.Receipt("action")
		if err != nil {
			return err
		}
		if state != "error" || !bytes.Contains(r, []byte("DELIVERY_UNKNOWN")) {
			return errors.New("missing uncertainty receipt")
		}
		return nil
	}))
	_, err = db.Exec("DROP TRIGGER owned_recovery_request")
	require.NoError(t, err)
	require.ErrorContains(t, RecoverOwnedWriter(ctx, path, id), "verify owned_recovery_request")
}

// Abort the real SQLite transaction at admission and at the raw stdout tap.
func TestOwnedFault(t *testing.T) {
	for _, kind := range []string{"userMessage", "acp"} {
		t.Run(kind, func(t *testing.T) {
			ctx := t.Context()
			path := filepath.Join(t.TempDir(), "private", "nav.db")
			store, err := acpnav.OpenOwned(ctx, path)
			require.NoError(t, err)
			nav := acpnav.NewServer()
			nav.SetStore(store)
			defer nav.Close()
			id, err := store.OwnedStoreID(ctx)
			require.NoError(t, err)
			require.NoError(t, RecoverOwnedWriter(ctx, path, id))
			log := remoteaccess.NewSessionLog()
			a := &ownedTestAgent{fakeAgent: &fakeAgent{options: testOptions, log: log}, prompts: make(chan string, 4), release: make(chan struct{}, 1)}
			s := New(nav, a, log, fakeCallers{})
			stopped := make(chan error, 1)
			require.NoError(t, s.SetupOwnedHost(ctx, &glsp.Context{Context: ctx, Notify: func(context.Context, string, any) error { return nil }}, func(err error) { stopped <- err }))
			require.NoError(t, s.SeedOwned(ctx, "demo", "test", t.TempDir()))
			db, err := sql.Open("sqlite3", path)
			require.NoError(t, err)
			defer db.Close()
			_, err = db.Exec(fmt.Sprintf("CREATE TRIGGER fail_write BEFORE INSERT ON conversation_events WHEN NEW.kind='%s' BEGIN SELECT RAISE(ABORT,'injected fault'); END", kind))
			require.NoError(t, err)
			cmd := methods.ConversationSend{ConversationCommand: replacementCommand(), Text: "first", Dispatch: "start"}
			_, err = s.OwnedSend(ctx, &cmd)
			if kind == "userMessage" {
				require.Error(t, err)
			} else {
				require.NoError(t, err)
				require.Equal(t, "first", receiveReplacement(t, a.prompts))
				cmd.ConversationCommand = replacementCommand()
				cmd.Dispatch = "queue"
				cmd.Text = "second"
				_, err = s.OwnedSend(ctx, &cmd)
				require.NoError(t, err)
				require.Error(t, a.capture("test", "session", json.RawMessage(finalFrame)))
			}
			require.Error(t, receiveReplacement(t, stopped))
			_, err = db.Exec("DROP TRIGGER fail_write")
			require.NoError(t, err)
			cmd.ConversationCommand = replacementCommand()
			_, err = s.OwnedSend(ctx, &cmd)
			require.Error(t, err)
			head, _, err := nav.OwnedHeadPage(ctx, "demo", 0, 128)
			require.NoError(t, err)
			if kind == "userMessage" {
				require.Zero(t, head)
			} else {
				require.EqualValues(t, 3, head)
				require.Error(t, a.capture("test", "session", json.RawMessage(finalFrame)))
			}
			require.Empty(t, a.prompts)
			require.NoError(t, RecoverOwnedWriter(ctx, path, id))
			if kind == "acp" {
				_, events, err := nav.OwnedHeadPage(ctx, "demo", head, 128)
				require.NoError(t, err)
				require.Len(t, events, 2)
				require.Contains(t, string(events[0].Data), "interrupted")
				require.Contains(t, string(events[1].Data), "dropped")
			}
		})
	}
}
