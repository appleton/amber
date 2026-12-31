package control

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	acpsdk "github.com/coder/acp-go-sdk"
	"github.com/stretchr/testify/require"
	"github.com/tliron/glsp"

	"github.com/appleton/amber/pkg/amber-helper/methods"
	"github.com/appleton/amber/pkg/common/identity"
)

// Parent kills only its own child, whose writer holds an isolated nav DB.
// Its stdout is the fixture ACP pipe; the parent retains the exact frames
// across owner death. No desktop instance or network listener is involved.
func TestOwnedTurnCrash(t *testing.T) {
	if root := identity.Getenv("AMBER_4A_CRASH_ROOT"); root != "" {
		runActionCrashChild(t, root, identity.Getenv("AMBER_4A_BOUNDARY"))
		return
	}
	for _, boundary := range []string{"admission", "written", "ack", "completion"} {
		t.Run(boundary, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
			defer cancel()
			root := t.TempDir()
			exe, err := os.Executable()
			require.NoError(t, err)
			child := exec.CommandContext(ctx, exe, "-test.run=^TestOwnedTurnCrash$")
			child.Env = append(os.Environ(), "AMBER_4A_CRASH_ROOT="+root, "AMBER_4A_BOUNDARY="+boundary)
			var diag bytes.Buffer
			read, write, err := os.Pipe()
			require.NoError(t, err)
			defer write.Close()
			defer read.Close()
			reply, sink, err := os.Pipe()
			require.NoError(t, err)
			defer reply.Close()
			defer sink.Close()
			counter := filepath.Join(root, "requests.jsonl")
			agent := exec.CommandContext(ctx, exe, "-test.run=^TestOwnedWriterCrash$")
			agent.Env = append(os.Environ(), "AMBER_2D_TEST_AGENT="+counter)
			agent.Stdin = read
			agent.Stdout = sink
			require.NoError(t, agent.Start())
			agentReaped := false
			defer func() {
				if !agentReaped {
					_ = agent.Process.Kill()
					_ = agent.Wait()
				}
			}()
			child.Stdout = write
			child.Stdin = reply
			child.Stderr = &diag
			require.NoError(t, child.Start())
			require.NoError(t, write.Close())
			waited := false
			defer func() {
				if !waited {
					_ = child.Process.Kill()
					_ = child.Wait()
				}
				if t.Failed() {
					t.Log(diag.String())
				}
			}()
			awaitCrashBarrier(t, root, "barrier")
			require.NoError(t, child.Process.Kill())
			require.Error(t, child.Wait())
			waited = true
			require.NoError(t, agent.Wait())
			agentReaped = true
			frames, err := os.ReadFile(counter)
			require.NoError(t, err)
			data := bytes.TrimSpace(frames)
			if boundary == "admission" {
				require.Empty(t, data)
			} else {
				var frame struct {
					Method string
					Params acpsdk.PromptRequest
				}
				require.NoError(t, json.Unmarshal(data, &frame))
				require.Equal(t, "session/prompt", frame.Method)
				require.Len(t, frame.Params.Prompt, 1)
				require.NotNil(t, frame.Params.Prompt[0].Image)
			}
			path := filepath.Join(root, "private", "nav.db")
			s, store, err := newRecoveryService(ctx, path, root, "never")
			require.NoError(t, err)
			defer s.nav.Close()
			d := NewOwnedSessions(s, acpsdk.InitializeRequest{})
			// Ack may never have reached the client. Reissuing it after recovery
			// must return the original cursor without reaching this new agent.
			ack, err := d.SendBlocks(ctx, crashAction(), "")
			require.NoError(t, err)
			require.Positive(t, ack.Seq)
			delivered, readErr := os.ReadFile(filepath.Join(root, "ack"))
			if boundary == "ack" || boundary == "completion" {
				require.NoError(t, readErr)
				var original methods.ConversationAck
				require.NoError(t, json.Unmarshal(delivered, &original))
				require.Equal(t, original, ack)
			} else {
				require.True(t, os.IsNotExist(readErr))
			}

			head, rows, err := s.nav.OwnedHeadPage(ctx, actionID, ack.Seq, 128)
			require.NoError(t, err)
			require.Len(t, rows, 1)
			require.Equal(t, "turnEnded", rows[0].Kind)
			status := "interrupted"
			if boundary == "completion" {
				status = "completed"
			}
			require.Contains(t, string(rows[0].Data), status)
			id, err := store.OwnedStoreID(ctx)
			require.NoError(t, err)
			require.NoError(t, RecoverOwnedWriter(ctx, path, id))
			next, _, err := s.nav.OwnedHeadPage(ctx, actionID, head, 1)
			require.NoError(t, err)
			require.Equal(t, head, next)
		})
	}
}

func crashAction() *methods.ConversationSendBlocks {
	p := actionSend("start", "")
	p.CommandID = "3642acea-5639-4b82-bbc0-8dc7b53ce9d4"
	p.Content = []methods.ConversationContentBlock{{RawMessage: json.RawMessage(`{"type":"image","mimeType":"image/png","data":"YQ=="}`)}}
	return p
}

type crashTurnAgent struct {
	*openTestAgent
	boundary string
	reached  chan struct{}
}

func (a *crashTurnAgent) Prompt(ctx context.Context, p *methods.ACPPromptParams, _ *glsp.Context) (*methods.ACPPromptOutput, error) {
	var reply struct{ Result methods.ACPPromptOutput }
	if a.boundary != "admission" {
		if err := json.NewEncoder(os.Stdout).Encode(map[string]any{"jsonrpc": "2.0", "method": "session/prompt", "params": p.PromptRequest, "id": 1}); err != nil {
			return nil, err
		}
		if err := json.NewDecoder(os.Stdin).Decode(&reply); err != nil {
			return nil, err
		}
	}
	close(a.reached)
	if a.boundary == "completion" {
		return &reply.Result, nil
	}
	<-ctx.Done()
	return nil, ctx.Err()
}

func runActionCrashChild(t *testing.T, root, boundary string) {
	ctx := t.Context()
	s, _, err := newRecoveryService(ctx, filepath.Join(root, "private", "nav.db"), root, "never")
	require.NoError(t, err)
	a := &crashTurnAgent{openTestAgent: &openTestAgent{fakeAgent: s.agent.(*crashAgent).fakeAgent}, boundary: boundary, reached: make(chan struct{})}
	s.agent = a
	d := NewOwnedSessions(s, acpsdk.InitializeRequest{})
	agent := "test"
	_, err = d.Open(ctx, methods.ConversationOpen{ConversationID: actionID, Intent: "draft", AgentServer: &agent, Cwd: &root}, "")
	require.NoError(t, err)
	ack, err := d.SendBlocks(ctx, crashAction(), "")
	require.NoError(t, err)
	<-a.reached
	if boundary == "ack" || boundary == "completion" {
		raw, err := json.Marshal(ack)
		require.NoError(t, err)
		require.NoError(t, os.WriteFile(filepath.Join(root, "ack"), raw, 0600))
	}
	if boundary == "completion" {
		s.WaitOwnedTurns()
	}
	require.NoError(t, os.WriteFile(filepath.Join(root, "barrier"), nil, 0600))
	<-ctx.Done()
}
