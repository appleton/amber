package handler

import (
	"bytes"
	"database/sql"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/appleton/amber/pkg/amber-helper/internal/handler/acpnav"
	"github.com/appleton/amber/pkg/amber-helper/internal/handler/control"
	"github.com/appleton/amber/pkg/amber-helper/methods"
	"github.com/appleton/amber/pkg/common/identity"
	"github.com/stretchr/testify/require"
)

// Fail inside the replacement transaction after the original consent was
// resolved. The old live cursor must still see that request pending. Booting
// twice must produce just one abandoned resolution and interrupted turn.
func TestOwnedFaultConsent(t *testing.T) {
	if path := identity.Getenv("AMBER_6D_CRASH_DB"); path != "" {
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
				child.Env = append(os.Environ(), "AMBER_6D_CRASH_DB="+path)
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
