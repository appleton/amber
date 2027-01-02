package acpnav

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"

	"strconv"
	"strings"

	"github.com/appleton/camber/pkg/camber-helper/methods"
)

// EnableOwnedProjections installs the additive Phase 4 projection schema.
// Call on the elected v2 writer after owned schema migration and before recovery.
func (s *Server) EnableOwnedProjections(ctx context.Context) error {
	if s.store == nil {
		return sql.ErrConnDone
	}
	if s.ownedUploadCipher != nil {
		return checkOwnedVersion(ctx, s.store.db)
	}
	var key [32]byte
	if _, err := rand.Read(key[:]); err != nil {
		return err
	}
	block, err := aes.NewCipher(key[:])
	if err != nil {
		return err
	}
	aead, err := cipher.NewGCMWithRandomNonce(block)
	if err != nil {
		return err
	}
	tx, err := s.store.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := checkOwnedVersion(ctx, tx); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, ownedProjectionSchema+ownedUploadSchema+ownedToolSummarySchema); err != nil {
		return err
	}
	var installed, hasEvents bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM sqlite_master WHERE name='owned_turn_backfill'),
 EXISTS(SELECT 1 FROM conversation_events)`).Scan(&installed, &hasEvents); err != nil {
		return err
	}
	if !installed {
		if err := installTurnPaging(ctx, tx); err != nil {
			return err
		}
	}
	// Upload buffers are encrypted with an ephemeral writer key. Discard
	// buffers from an earlier writer before exposing the upload endpoints.
	if _, err := tx.ExecContext(ctx, "DELETE FROM owned_uploads"); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	if hasEvents {
		go backfillTurnPaging(ctx, s.store.db)
	}
	s.ownedUploadCipher = aead
	s.ownedProjections.Store(true)
	return nil
}

// OwnedProjectionHooks connects transactional updates to the elected driver.
type OwnedProjectionHooks struct {
	CompletionViewed  func(string) bool
	SessionCommands   func(*OwnedTx, string, string, json.RawMessage) (bool, error)
	CommandsCommitted func(string)
}

func (s *Server) SetOwnedProjectionHooks(hooks OwnedProjectionHooks) { s.projectionHooks.Store(&hooks) }
func (s *Server) EnableOwnedProjectionReads()                        { s.ownedProjections.Store(true) }

const ownedProjectionSchema = `
CREATE TRIGGER IF NOT EXISTS owned_prevent_deleted_id BEFORE INSERT ON conversations
WHEN EXISTS(SELECT 1 FROM metadata WHERE key='control/ownedDelete/'||NEW.id) AND NOT EXISTS(SELECT 1 FROM conversations WHERE id=NEW.id)
BEGIN SELECT RAISE(ABORT,'owned conversation id was deleted'); END;
CREATE TABLE IF NOT EXISTS owned_overview_revision (
 singleton INTEGER PRIMARY KEY CHECK(singleton=1), revision INTEGER NOT NULL
);
INSERT OR IGNORE INTO owned_overview_revision VALUES(1,0);
CREATE TABLE IF NOT EXISTS owned_agent_changes (
 agent TEXT PRIMARY KEY, revision INTEGER NOT NULL, overview_revision INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS owned_cli_turn_bounds ON conversation_events(conversation_id,json_extract(data_json,'$.turnId'),kind,seq) WHERE kind IN ('turnStarted','turnEnded');
CREATE INDEX IF NOT EXISTS owned_first_prompt ON conversation_events(conversation_id,seq) WHERE kind='userMessage';
CREATE INDEX IF NOT EXISTS owned_cli_leg_bounds ON conversation_events(conversation_id,seq) WHERE kind='sessionBound';
CREATE TABLE IF NOT EXISTS owned_summary (
 conversation_id TEXT PRIMARY KEY REFERENCES conversations(id) ON DELETE CASCADE,
 status TEXT NOT NULL DEFAULT 'idle',
 settled_seq INTEGER NOT NULL DEFAULT 0,
 read_seq INTEGER NOT NULL DEFAULT 0,
 read_only INTEGER NOT NULL DEFAULT 0,
 inline_title TEXT NOT NULL DEFAULT '',
 inline_done INTEGER NOT NULL DEFAULT 0,
 inline_message_id TEXT NOT NULL DEFAULT ''
);
CREATE TRIGGER IF NOT EXISTS owned_overview_nav_insert AFTER INSERT ON conversations BEGIN
 UPDATE owned_overview_revision SET revision=revision+1;
END;
CREATE TRIGGER IF NOT EXISTS owned_overview_nav_update AFTER UPDATE ON conversations BEGIN
 UPDATE owned_overview_revision SET revision=revision+1;
END;
CREATE TRIGGER IF NOT EXISTS owned_summary_archive AFTER UPDATE OF archived ON conversations
WHEN NEW.archived=1 AND OLD.archived=0
BEGIN
 UPDATE owned_summary SET read_seq=settled_seq WHERE conversation_id=NEW.id;
END;
CREATE TRIGGER IF NOT EXISTS owned_overview_nav_delete AFTER DELETE ON conversations BEGIN
 UPDATE owned_overview_revision SET revision=revision+1;
 DELETE FROM metadata WHERE key IN (
  'control/ownedOpen/'||OLD.id,'control/ownedDraft/'||OLD.id,
  'control/ownedCommands/'||OLD.id,'control/ownedHandoff/'||OLD.id,'control/ownedRetry/'||OLD.id,
  'control/ownedQueueRevision/'||OLD.id,'control/ownedTurnControl/'||OLD.id,'control/ownedDraftRestore/'||OLD.id,
  'control/ownedConnectorRefresh/'||OLD.id
 ) OR instr(key,'control/ownedSteer/'||OLD.id||'/')=1 OR instr(key,'control/ownedCLIConfig/'||OLD.id||'/')=1;
END;
CREATE TRIGGER IF NOT EXISTS owned_overview_rebased AFTER INSERT ON conversation_events
WHEN NEW.kind='historyRebased' BEGIN
 UPDATE owned_overview_revision SET revision=revision+1;
END;
DROP TRIGGER IF EXISTS owned_overview_event;
CREATE TRIGGER owned_overview_event AFTER INSERT ON conversation_events
WHEN NEW.kind IN ('turnStarted','turnEnded','cancelRequested','sessionBound','sessionState',
 'approvalRequested','approvalResolved','queueChanged','summaryChanged','importCompleted','handoffChanged','configState')
 OR coalesce((SELECT status FROM owned_summary WHERE conversation_id=NEW.conversation_id),'idle') NOT IN ('running','cancelling')
BEGIN
 UPDATE owned_overview_revision SET revision=revision+1;
END;
CREATE TRIGGER IF NOT EXISTS owned_summary_status AFTER INSERT ON conversation_events
WHEN NEW.kind IN ('turnStarted','turnEnded','cancelRequested','sessionBound','sessionState','approvalRequested')
BEGIN
 INSERT OR IGNORE INTO owned_summary(conversation_id) VALUES(NEW.conversation_id);
 UPDATE owned_summary SET
  status=CASE NEW.kind
   WHEN 'turnStarted' THEN 'running' WHEN 'cancelRequested' THEN 'cancelling'
   WHEN 'turnEnded' THEN CASE WHEN json_extract(NEW.data_json,'$.status')='interrupted'
                             THEN 'interrupted' ELSE 'idle' END
   ELSE status END,
  settled_seq=CASE WHEN NEW.kind='turnEnded' THEN NEW.seq ELSE settled_seq END,
  read_seq=CASE WHEN NEW.kind='approvalRequested' THEN settled_seq ELSE read_seq END,
  read_only=CASE WHEN NEW.kind='sessionState' THEN coalesce(json_extract(NEW.data_json,'$.readOnly'),read_only)
                 WHEN NEW.kind='sessionBound' THEN 0 ELSE read_only END,
  inline_done=CASE WHEN NEW.kind='sessionBound' THEN 0 ELSE inline_done END,
  inline_title=CASE WHEN NEW.kind='sessionBound' THEN '' ELSE inline_title END,
  inline_message_id=CASE WHEN NEW.kind='sessionBound' THEN '' ELSE inline_message_id END
 WHERE conversation_id=NEW.conversation_id;
END;
`

// OwnedOverviewRevision is the durable revision used for post-commit invalidations.
func (s *Server) OwnedOverviewRevision(ctx context.Context) (int64, error) {
	var revision int64
	err := s.store.db.QueryRowContext(ctx, `SELECT revision FROM owned_overview_revision WHERE singleton=1`).Scan(&revision)
	return revision, err
}

// OwnedOverview pages a single snapshot, including inactive and sessionless
// nav rows. allowed comes from the host's navigation authorization.
func (s *Server) OwnedOverview(ctx context.Context, cursor *string, allowed func(id, agent string) bool) (methods.ConversationOverviewResult, error) {
	out := methods.ConversationOverviewResult{
		Summaries:   []methods.ConversationOverviewSummary{},
		Pending:     []methods.ConversationPendingApproval{},
		AgentStates: []methods.ConversationAgentStateResult{},
	}
	tx, err := s.store.snapshots.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return out, err
	}
	defer tx.Rollback()
	if err := tx.QueryRowContext(ctx, `SELECT revision FROM owned_overview_revision WHERE singleton=1`).Scan(&out.Revision); err != nil {
		return out, err
	}
	after := ""
	if cursor != nil {
		version, key, ok := strings.Cut(*cursor, ":")
		if !ok || key == "" || version != strconv.FormatInt(out.Revision, 10) {
			return out, ErrOwnedImportStale
		}
		after = key
	}
	rows, err := tx.QueryContext(ctx, `
SELECT c.id, (SELECT coalesce(max(seq),0) FROM conversation_events WHERE conversation_id=c.id),
 coalesce((SELECT at FROM conversation_events WHERE conversation_id=c.id ORDER BY seq DESC LIMIT 1),''), c.agent_server, c.title, c.nickname, coalesce(c.session_id,''), c.cwd,
 c.working_directories_json,c.archived,coalesce(l.leg_id,''),
 CASE WHEN s.status IN ('running','cancelling') THEN s.status
      WHEN t.turn_id IS NOT NULL OR EXISTS(SELECT 1 FROM owned_queue WHERE conversation_id=c.id) THEN 'running'
      ELSE coalesce(s.status,'idle') END,
 coalesce(s.read_only,0),CASE WHEN s.settled_seq>s.read_seq THEN s.settled_seq ELSE 0 END,
 EXISTS (SELECT 1 FROM conversation_events end WHERE end.conversation_id=c.id AND end.seq=s.settled_seq
 AND json_extract(end.data_json,'$.status')='completed' AND coalesce(json_extract(end.data_json,'$.queuePending'),0)=0)
FROM conversations c
LEFT JOIN owned_legs l ON l.conversation_id=c.id AND l.session_id=c.session_id
 AND l.agent_server=CASE WHEN trim(c.agent_server) IN ('','default') THEN ? ELSE trim(c.agent_server) END
LEFT JOIN owned_summary s ON s.conversation_id=c.id
LEFT JOIN owned_turns t ON t.conversation_id=c.id
WHERE c.id>? ORDER BY c.id`, defaultAgentServerName, after)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var summary methods.ConversationOverviewSummary
		var nickname, dirs string
		var archived, readOnly bool
		var b methods.ConversationBinding
		if err := rows.Scan(&summary.ConversationID, &summary.HeadSeq, &summary.HeadAt, &summary.AgentServer, &summary.Title, &nickname,
			&b.SessionID, &b.Cwd, &dirs, &archived, &b.LegID, &summary.LiveStatus, &readOnly, &summary.UnreadThrough, &summary.NotifyCompletion); err != nil {
			return out, err
		}
		if allowed != nil && !allowed(summary.ConversationID, summary.AgentServer) {
			continue
		}
		if len(out.Summaries) == methods.ConversationPageSize {
			next := strconv.FormatInt(out.Revision, 10) + ":" + out.Summaries[len(out.Summaries)-1].ConversationID
			out.NextCursor = &next
			break
		}
		if nickname != "" {
			summary.Title = nickname
		}
		summary.Draft = b.SessionID == ""
		summary.ReadOnly = archived || readOnly
		if archived {
			summary.LiveStatus, summary.UnreadThrough = "idle", 0
		}
		if b.LegID != "" {
			b.AgentServer = normalizeAgentServerName(summary.AgentServer)
			if err := decodeJSONField(dirs, &b.WorkingDirectories); err != nil {
				return out, err
			}
			b.WorkingDirectories = normalizeWorkingDirectories(b.WorkingDirectories, b.Cwd)
			summary.Binding = &b
		}
		out.Summaries = append(out.Summaries, summary)
	}
	if err := rows.Err(); err != nil {
		return out, err
	}
	if err := rows.Close(); err != nil {
		return out, err
	}
	for _, summary := range out.Summaries {
		pending, err := ownedPending(ctx, tx, summary.ConversationID)
		if err != nil {
			return out, err
		}
		out.Pending = append(out.Pending, pending...)
	}
	return out, nil
}

func ownedPending(ctx context.Context, tx *sql.Tx, id string) ([]methods.ConversationPendingApproval, error) {
	rows, err := tx.QueryContext(ctx, `SELECT e.seq,e.data_json FROM owned_approvals a
 JOIN conversation_events e ON e.conversation_id=a.conversation_id AND e.seq=a.request_seq
 JOIN conversations c ON c.id=e.conversation_id AND c.archived=0
 WHERE e.conversation_id=? ORDER BY e.seq`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var pending []methods.ConversationPendingApproval
	for rows.Next() {
		item := methods.ConversationPendingApproval{ConversationID: id}
		var raw []byte
		if err := rows.Scan(&item.RequestSeq, &raw); err != nil {
			return nil, err
		}
		if err := json.Unmarshal(raw, &item.ConversationApprovalRequestedV2); err != nil {
			return nil, err
		}
		if item.Generation == "" {
			item.Generation = strconv.FormatInt(item.RequestSeq, 10)
		}
		pending = append(pending, item)
	}
	return pending, rows.Err()
}

// Navigation and targeted CLI reads project the same working, approval and unread flags.
const ownedLiveStatusColumns = `SELECT c.id,
 (coalesce(o.status IN ('running','cancelling'),0)
 OR EXISTS(SELECT 1 FROM owned_turns WHERE conversation_id=c.id)
 OR EXISTS(SELECT 1 FROM owned_queue WHERE conversation_id=c.id)) AND c.archived=0,
 EXISTS(SELECT 1 FROM owned_approvals WHERE conversation_id=c.id) AND c.archived=0,
 coalesce(o.settled_seq>o.read_seq,0) AND c.archived=0`

const ownedLiveStatusFrom = `
FROM owned_conversations m JOIN conversations c ON c.id=m.conversation_id
LEFT JOIN owned_summary o ON o.conversation_id=c.id`

func (s *Server) ownedNavStatuses(ctx context.Context, state methods.ACPNavState) error {
	// updated_at tracks turn starts. Read the last turn end by its settled
	// sequence so later edits and read receipts don't change completion order.
	// Older project titles were cut at 80 UTF-16 units. Look up only those
	// candidates, without loading a session or rewriting stored titles.
	const query = ownedLiveStatusColumns + `, coalesce(ended.at,''),
 CASE WHEN c.workspace_path<>? AND c.nickname='' AND length(c.title)<=80 AND substr(c.title,-3)='...'
 THEN (SELECT substr(json_extract(data_json,'$.text'),1,2048) FROM conversation_events
       WHERE conversation_id=c.id AND kind='userMessage' ORDER BY seq LIMIT 1) END` + ownedLiveStatusFrom + `
LEFT JOIN conversation_events ended ON ended.conversation_id=c.id AND ended.seq=o.settled_seq
WHERE c.archived=0`
	rows, err := s.store.db.QueryContext(ctx, query, chatWorkspacePath)
	if err != nil {
		return err
	}
	defer rows.Close()
	index := make(map[string]int, len(state.Conversations))
	for i, c := range state.Conversations {
		index[c.ID] = i
	}
	for rows.Next() {
		var id, endedAt string
		var prompt sql.NullString
		var status methods.ACPNavConversationLiveStatus
		if err := rows.Scan(&id, &status.Working, &status.WaitingForUser, &status.Unread, &endedAt, &prompt); err != nil {
			return err
		}
		if i, ok := index[id]; ok {
			c := &state.Conversations[i]
			if prompt.Valid && c.Nickname == "" && limitOwnedText(prompt.String, 80) == c.Title {
				c.Title = ownedPromptTitle(prompt.String, c.WorkspacePath)
			}
			c.LastTurnEndedAt = endedAt
			c.LiveStatus = nil
			if !liveStatusIsEmpty(status) {
				c.LiveStatus = &status
			}
		}
	}
	return rows.Err()
}

// AcknowledgeOwnedCompletion advances through the last eligible completed
// turn. Use it inside settlement when an endpoint is already viewing.
func (t *OwnedTx) AcknowledgeOwnedCompletion(through int64) (int64, error) {
	var unread int64
	err := t.tx.QueryRowContext(t.ctx, `UPDATE owned_summary
 SET read_seq=max(read_seq, min(settled_seq,?)) WHERE conversation_id=?
 RETURNING CASE WHEN settled_seq>read_seq THEN settled_seq ELSE 0 END`, through, t.id).Scan(&unread)
	if errors.Is(err, sql.ErrNoRows) {
		err = nil
	}
	return unread, err
}

// OwnedConversationLiveStatus reads the durable status for a targeted
// headless control view. enabled is false for a legacy/unowned conversation.
func (s *Server) OwnedConversationLiveStatus(ctx context.Context, id string) (status *methods.ACPNavConversationLiveStatus, enabled bool, err error) {
	if !s.ownedProjections.Load() {
		return nil, false, nil
	}
	var projection methods.ACPNavConversationLiveStatus
	err = s.store.db.QueryRowContext(ctx, ownedLiveStatusColumns+ownedLiveStatusFrom+` WHERE c.id=?`, id).
		Scan(&id, &projection.Working, &projection.WaitingForUser, &projection.Unread)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	if liveStatusIsEmpty(projection) {
		return nil, true, nil
	}
	return &projection, true, nil
}

// RecordOwnedAgentChange makes a committed readiness or command change visible
// to every helper using the profile. Concurrent callers can finish in reverse order.
func (s *Server) RecordOwnedAgentChange(ctx context.Context, change methods.ConversationAgentDidChange) error {
	if !s.ownedProjections.Load() {
		return nil
	}
	tx, err := s.store.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var revision int64
	if err := tx.QueryRowContext(ctx, "UPDATE owned_overview_revision SET revision=revision+1 WHERE singleton=1 RETURNING revision").Scan(&revision); err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO owned_agent_changes VALUES(?,?,?) ON CONFLICT(agent) DO UPDATE SET revision=excluded.revision,overview_revision=excluded.overview_revision WHERE excluded.revision>owned_agent_changes.revision`, change.AgentServer, change.Revision, revision)
	if err != nil {
		return err
	}
	return tx.Commit()
}

// OwnedAgentChanges returns at most one entry per changed agent. A later
// overwrite belongs to the next overview and cannot be skipped by this cursor.
func (s *Server) OwnedAgentChanges(ctx context.Context, after, through int64) ([]methods.ConversationAgentDidChange, error) {
	if !s.ownedProjections.Load() {
		return nil, nil
	}
	rows, err := s.store.db.QueryContext(ctx, `SELECT agent,revision FROM owned_agent_changes WHERE overview_revision>? AND overview_revision<=? ORDER BY agent`, after, through)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []methods.ConversationAgentDidChange
	for rows.Next() {
		var item methods.ConversationAgentDidChange
		if err := rows.Scan(&item.AgentServer, &item.Revision); err != nil {
			return nil, err
		}
		out = append(out, item)
	}
	return out, rows.Err()
}
