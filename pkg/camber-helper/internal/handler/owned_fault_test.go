package handler

import (
	"bytes"
	"context"
	"database/sql"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/appleton/camber/pkg/camber-helper/internal/handler/acpnav"
	"github.com/appleton/camber/pkg/camber-helper/internal/handler/control"
	"github.com/appleton/camber/pkg/camber-helper/methods"
	acpsdk "github.com/coder/acp-go-sdk"
	"github.com/stretchr/testify/require"
)

// Fail inside the replacement transaction after the original consent was
// resolved. The old live cursor must still see that request pending. Booting
// twice must produce just one abandoned resolution and interrupted turn.
func TestOwnedFaultConsent(t *testing.T) {
	if path := os.Getenv("CAMBER_6D_CRASH_DB"); path != "" {
		store, err := acpnav.OpenOwned(t.Context(), path)
		require.NoError(t, err)
		nav := acpnav.NewServer()
		nav.SetStore(store)
		require.NoError(t, nav.OwnedWrite(t.Context(), "chat", func(tx *acpnav.OwnedTx) error {
			_, err := tx.Append("approvalResolved", methods.ConversationApprovalResolved{RequestSeq: 2, Reason: "replaced"})
			if err != nil {
				return err
			}
			if err := os.WriteFile(path+".reached", nil, 0600); err != nil {
				return err
			}
			<-t.Context().Done()
			return t.Context().Err()
		}))
		return
	}
	for _, fault := range []string{"process-kill", "disk-full"} {
		t.Run(fault, func(t *testing.T) {
			ctx := t.Context()
			path := filepath.Join(t.TempDir(), "profile", "nav.db")
			store, err := acpnav.OpenOwned(ctx, path)
			require.NoError(t, err)
			defer store.Close()
			id, err := store.OwnedStoreID(ctx)
			require.NoError(t, err)
			require.NoError(t, control.RecoverOwnedWriter(ctx, path, id))
			nav := acpnav.NewServer()
			nav.SetStore(store)
			row := methods.ACPNavConversation{ID: "chat", WorkspacePath: "/fixture", SessionID: "s", AgentServer: "fixture"}
			card := map[string]any{"approval": map[string]string{"kind": "permission", "id": "tool", "agentServer": "fixture", "sessionId": "s"}}
			require.NoError(t, nav.CreateOwnedSeed(ctx, row, "leg", func(tx *acpnav.OwnedTx) error {
				if _, err := tx.Append("turnStarted", methods.ConversationTurnStarted{TurnID: "turn"}); err != nil {
					return err
				}
				_, err := tx.Append("approvalRequested", card)
				return err
			}))
			cursor, prefix, err := nav.OwnedV2Page(ctx, "chat", 0, 128)
			require.NoError(t, err)
			require.EqualValues(t, 2, cursor)
			if fault == "process-kill" {
				exe, err := os.Executable()
				require.NoError(t, err)
				child := exec.CommandContext(ctx, exe, "-test.run=^TestOwnedFaultConsent$")
				child.Env = append(os.Environ(), "CAMBER_6D_CRASH_DB="+path)
				var diag bytes.Buffer
				child.Stderr = &diag
				child.Stdout = &diag
				require.NoError(t, child.Start())
				defer func() {
					if child.ProcessState == nil {
						_ = child.Process.Kill()
						_ = child.Wait()
					}
					if t.Failed() {
						t.Log(diag.String())
					}
				}()
				require.Eventually(t, func() bool { _, err := os.Stat(path + ".reached"); return err == nil }, 10*time.Second, 10*time.Millisecond)
				require.NoError(t, child.Process.Kill())
				require.Error(t, child.Wait())
			} else {
				db, err := sql.Open("sqlite3", path)
				require.NoError(t, err)
				defer db.Close()
				_, err = db.Exec(`CREATE TABLE full_sequence (id INTEGER PRIMARY KEY AUTOINCREMENT);
					INSERT INTO full_sequence VALUES(9223372036854775807);
					CREATE TRIGGER full_request BEFORE INSERT ON conversation_events WHEN NEW.kind='approvalRequested'
					BEGIN INSERT INTO full_sequence VALUES(NULL); END`)
				require.NoError(t, err)
				err = nav.OwnedWrite(ctx, "chat", func(tx *acpnav.OwnedTx) error {
					if _, err := tx.Append("approvalResolved", methods.ConversationApprovalResolved{RequestSeq: 2, Reason: "replaced"}); err != nil {
						return err
					}
					_, err := tx.Append("approvalRequested", card)
					return err
				})
				require.ErrorContains(t, err, "database or disk is full")
			}
			head, rows, err := nav.OwnedV2Page(ctx, "chat", 0, 128)
			require.NoError(t, err)
			require.Equal(t, cursor, head)
			require.Equal(t, prefix, rows)
			for range 2 {
				require.NoError(t, control.RecoverOwnedWriter(ctx, path, id))
				head, tail, err := nav.OwnedV2Page(ctx, "chat", cursor, 128)
				require.NoError(t, err)
				require.Equal(t, cursor+2, head)
				require.Len(t, tail, 2)
				require.Equal(t, "approvalResolved", tail[0].Kind)
				require.JSONEq(t, `{"requestSeq":2,"reason":"abandoned","generation":"2"}`, string(tail[0].Data))
				require.Equal(t, "turnEnded", tail[1].Kind)
				require.Contains(t, string(tail[1].Data), "interrupted")
			}
		})
	}
}

// A pre-v2 host attempting to enable the driver must fail negotiation before
// it acquires the database. The same client can explicitly launch legacy.
func TestOwnedFaultMixedProtocol(t *testing.T) {
	root := t.TempDir()
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	for key, name := range map[string]string{"CAMBER_ACP_NAV_DB_PATH": "nav.db", "CAMBER_ASSISTANT_CONFIG_PATH": "assistant.json", "CAMBER_REMOTE_ACCESS_STATE": "remote.json", "CAMBER_LOCAL_INFERENCE_MODELS_DIR": "models", "CAMBER_SHELL_ENV_CACHE_PATH": "shell.json"} {
		t.Setenv(key, filepath.Join(root, name))
	}
	t.Setenv("CAMBER_HELPER_BIN", fixtureBinary(t, ctx, root, "CAMBER_HELPER_BIN", "helper", "../../../../cmd/camber-helper"))
	bad := transportObject{"assistantHost": "desktop", "serverOwnedConversations": true, "conversationProtocolVersion": 1}
	_, _, err := startFramedHelper(t, ctx, bad)
	require.ErrorContains(t, err, "UNSUPPORTED_VERSION")
	require.NoFileExists(t, filepath.Join(root, "nav.db.owned.lock"))
	off, init, err := startFramedHelper(t, ctx, transportObject{"assistantHost": "desktop", "serverOwnedConversations": false})
	require.NoError(t, err)
	require.NotContains(t, init["capabilities"], "experimental")
	require.NoError(t, off.conn.Call(ctx, methods.ACPNavListMethod, transportObject{}, nil))
	require.NoError(t, off.conn.Call(ctx, "shutdown", nil, nil))
	db, err := sql.Open("sqlite3", filepath.Join(root, "nav.db"))
	require.NoError(t, err)
	defer db.Close()
	var tables int
	require.NoError(t, db.QueryRow("SELECT count(*) FROM sqlite_schema WHERE name='owned_schema'").Scan(&tables))
	require.Zero(t, tables)
}

// No subset of the cohort can look sealed if a seal write fails.
func TestOwnedFaultSealBatch(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "profile", "nav.db")
	store, err := acpnav.OpenOwned(ctx, path)
	require.NoError(t, err)
	defer store.Close()
	nav := acpnav.NewServer()
	nav.SetStore(store)
	for _, id := range []string{"active", "archived"} {
		row := methods.ACPNavConversation{ID: id, SessionID: id, AgentServer: "fixture", WorkspacePath: "/fixture"}
		require.NoError(t, nav.CreateOwnedSeed(ctx, row, id, nil))
	}
	db, err := sql.Open("sqlite3", path)
	require.NoError(t, err)
	defer db.Close()
	_, err = db.Exec(`UPDATE conversations SET archived=1 WHERE id='archived';
		CREATE TRIGGER fail_seal BEFORE INSERT ON metadata WHEN NEW.key GLOB 'control/ownedSeal/*' AND EXISTS(SELECT 1 FROM metadata WHERE key GLOB 'control/ownedSeal/*')
		BEGIN SELECT RAISE(ABORT,'second seal failed'); END`)
	require.NoError(t, err)
	driver := control.NewOwnedSessions(control.New(nav, nil, nil, nil), acpsdk.InitializeRequest{})
	require.ErrorContains(t, driver.Seal(ctx), "second seal failed")
	count := func() int {
		var n int
		require.NoError(t, db.QueryRow("SELECT count(*) FROM metadata WHERE key GLOB 'control/ownedSeal/*'").Scan(&n))
		return n
	}
	require.Zero(t, count())
	_, err = db.Exec(`DROP TRIGGER fail_seal; INSERT INTO metadata VALUES('control/ownedHandoff/active','{"phase":"staged"}')`)
	require.NoError(t, err)
	require.ErrorContains(t, driver.Seal(ctx), "settled")
	require.Zero(t, count())
	require.NoError(t, nav.DeleteControlState(ctx, "ownedHandoff/active"))
	require.NoError(t, driver.Seal(ctx))
	require.Equal(t, 2, count())
}
