package handler

import (
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/appleton/camber/pkg/camber-helper/internal/handler/acpnav"
	"github.com/appleton/camber/pkg/camber-helper/methods"
	"github.com/stretchr/testify/require"
)

func BenchmarkOwnedReplay(b *testing.B) {
	const events = 4096
	nav, path := benchmarkHistory(b, events)
	for b.Loop() {
		var cursor int64
		for cursor < events {
			head, page, err := nav.OwnedV2Page(b.Context(), "chat", cursor, methods.ConversationPageSize)
			require.NoError(b, err)
			require.EqualValues(b, events, head)
			require.NotEmpty(b, page)
			cursor += int64(len(page))
			require.Equal(b, cursor, page[len(page)-1].Seq)
		}
	}
	reportOwnedSizes(b, path)
}

func BenchmarkOwnedIdleReaders(b *testing.B) {
	for _, count := range []int{1, 32} {
		b.Run(fmt.Sprint(count), func(b *testing.B) {
			nav, path := benchmarkHistory(b, 1)
			// One iteration is one fallback-poll round for every idle reader.
			// No writes occur between polls, as on an idle secondary sidecar.
			for b.Loop() {
				var readers sync.WaitGroup
				for range count {
					readers.Go(func() {
						head, page, err := nav.OwnedV2Page(b.Context(), "chat", 1, methods.ConversationPageSize)
						if err != nil || head != 1 || len(page) != 0 {
							b.Errorf("idle page: head=%d rows=%d err=%v", head, len(page), err)
						}
					})
				}
				readers.Wait()
			}
			reportOwnedSizes(b, path)
		})
	}
}

// A slow reader holds a WAL snapshot while the helper commits new rows.
// Check that it observes its original cursor and that releasing it allows
// the complete WAL to be checkpointed and truncated each round.
func BenchmarkOwnedPinnedWAL(b *testing.B) {
	nav, path := benchmarkHistory(b, 1)
	observer, err := sql.Open("sqlite3", path)
	require.NoError(b, err)
	defer observer.Close()
	const appends = 32
	var totalBytes int64
	var rounds int
	for b.Loop() {
		snapshot, err := observer.BeginTx(b.Context(), &sql.TxOptions{ReadOnly: true})
		require.NoError(b, err)
		var before, after int64
		const head = "SELECT max(seq) FROM conversation_events WHERE conversation_id='chat'"
		require.NoError(b, snapshot.QueryRow(head).Scan(&before))
		for range appends {
			require.NoError(b, nav.OwnedWrite(b.Context(), "chat", func(tx *acpnav.OwnedTx) error {
				_, err := tx.Append("userMessage", map[string]string{"text": "pressure fixture"})
				return err
			}))
		}
		require.NoError(b, snapshot.QueryRow(head).Scan(&after))
		require.Equal(b, before, after)
		wal, err := os.Stat(path + "-wal")
		require.NoError(b, err)
		totalBytes += wal.Size()
		rounds++
		require.NoError(b, snapshot.Rollback())
		var busy, frames, copied int
		require.NoError(b, observer.QueryRow("PRAGMA wal_checkpoint(TRUNCATE)").Scan(&busy, &frames, &copied))
		require.Zero(b, busy)
		require.NoError(b, observer.QueryRow(head).Scan(&after))
		require.Equal(b, before+appends, after)
	}
	b.ReportMetric(float64(totalBytes)/float64(rounds), "pinned-wal-bytes/op")
	reportOwnedSizes(b, path)
}

func benchmarkHistory(b *testing.B, count int) (*acpnav.Server, string) {
	path := filepath.Join(b.TempDir(), "profile", "nav.db")
	store, err := acpnav.OpenOwned(b.Context(), path)
	require.NoError(b, err)
	b.Cleanup(func() { require.NoError(b, store.Close()) })
	nav := acpnav.NewServer()
	nav.SetStore(store)
	row := methods.ACPNavConversation{ID: "chat", AgentServer: "fixture", SessionID: "session", WorkspacePath: "/fixture"}
	require.NoError(b, nav.CreateOwnedSeed(b.Context(), row, "leg", nil))
	frame := map[string]any{"jsonrpc": "2.0", "method": "session/update", "params": map[string]any{"sessionId": "session", "update": map[string]any{"sessionUpdate": "agent_message_chunk", "content": map[string]string{"type": "text", "text": strings.Repeat("x", 512)}}}}
	// Stream-sized commits keep the actual WAL/checkpoint cost visible.
	for start := 0; start < count; start += 32 {
		require.NoError(b, nav.OwnedWrite(b.Context(), "chat", func(tx *acpnav.OwnedTx) error {
			for range min(32, count-start) {
				if _, err := tx.Append("acp", frame); err != nil {
					return err
				}
			}
			return nil
		}))
	}
	return nav, path
}

func reportOwnedSizes(b *testing.B, path string) {
	for _, suffix := range []string{"", "-wal"} {
		file, err := os.Stat(path + suffix)
		require.NoError(b, err)
		b.ReportMetric(float64(file.Size()), "db"+suffix+"-bytes")
	}
}
