package acpnav

import (
	"encoding/json"
	"path/filepath"
	"testing"

	"github.com/appleton/amber/pkg/amber-helper/methods"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestTurnPagingIdentityUpgrade(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "state", "nav.db")
	s := projectionFile(t, path)
	t.Cleanup(func() { require.NoError(t, s.Close()) })
	installLegacyIdentityPaging(t, s)
	oldIndexes := map[string]string{}
	for _, name := range []string{"owned_turn_messages", "owned_turn_boundary_state_v2", "owned_turn_suffix_links"} {
		var sql string
		require.NoError(t, s.store.db.QueryRow("SELECT sql FROM sqlite_schema WHERE name=?", name).Scan(&sql))
		oldIndexes[name] = sql
	}
	seedOwnedRow(t, s, "old")
	require.NoError(t, s.EnrollOwned(ctx, "old", nil))
	require.NoError(t, s.OwnedWrite(ctx, "old", func(tx *OwnedTx) error {
		for _, row := range []string{
			`{"method":"session/update","params":{"update":{"sessionUpdate":"user_message_chunk","_meta":{"camber/step_id":"one"}}}}`,
			`{"method":"session/update","params":{"update":{"sessionUpdate":"agent_message_chunk","_meta":{"camber/step_id":"answer"}}}}`,
			`{"method":"session/update","params":{"update":{"sessionUpdate":"user_message_chunk","_meta":{"camber/step_id":"two"}}}}`,
		} {
			_, e := tx.Append("acp", json.RawMessage(row))
			if e != nil {
				return e
			}
		}
		_, e := tx.Append("importCompleted", map[string]any{"replayCount": 3})
		return e
	}))
	var original string
	require.NoError(t, s.store.db.QueryRow("SELECT json_group_array(cast(data_json AS TEXT)) FROM (SELECT data_json FROM conversation_events WHERE conversation_id='old' ORDER BY seq)").Scan(&original))
	require.NoError(t, s.Close())
	s = projectionFile(t, path)
	page, err := s.ReadOwnedTurns(ctx, methods.ConversationReadTurns{ConversationID: "old", StoreID: "fixture", Turns: 1})
	require.NoError(t, err)
	assert.EqualValues(t, 3, page.FirstSeq)
	var retained string
	require.NoError(t, s.store.db.QueryRow("SELECT json_group_array(cast(data_json AS TEXT)) FROM (SELECT data_json FROM conversation_events WHERE conversation_id='old' ORDER BY seq)").Scan(&retained))
	assert.Equal(t, original, retained, "upgrade preserves stored transcript bytes")
	for name, sql := range oldIndexes {
		var retainedSQL string
		require.NoError(t, s.store.db.QueryRow("SELECT sql FROM sqlite_schema WHERE name=?", name).Scan(&retainedSQL))
		assert.Equal(t, sql, retainedSQL, "keep the previous index usable by older readers: %s", name)
	}
	for _, brand := range []string{"amber", "camber"} {
		seedOwnedRow(t, s, brand)
		require.NoError(t, s.EnrollOwned(ctx, brand, nil))
		require.NoError(t, s.OwnedWrite(ctx, brand, func(tx *OwnedTx) error {
			chunk := func(kind, id string) int64 {
				seq, e := tx.Append("acp", map[string]any{"method": "session/update", "params": map[string]any{"update": map[string]any{"sessionUpdate": kind, "_meta": map[string]string{brand + "/step_id": id}}}})
				require.NoError(t, e)
				return seq
			}
			first := chunk("user_message_chunk", "first")
			chunk("agent_message_chunk", "spanning")
			chunk("user_message_chunk", "interleaved")
			chunk("agent_message_chunk", "spanning")
			last := chunk("user_message_chunk", "last")
			end, e := tx.Append("importCompleted", map[string]any{"replayCount": 5})
			require.NoError(t, e)
			starts, e := tx.importedPromptStarts(end, 20)
			require.NoError(t, e)
			assert.Equal(t, []int64{last, first}, starts, "refreshed import trigger recognizes %s metadata", brand)
			return nil
		}))
	}
}

func TestTurnPagingPeerOfLegacyWriter(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "state", "nav.db")
	writer := projectionFile(t, path)
	t.Cleanup(func() { require.NoError(t, writer.Close()) })
	installLegacyIdentityPaging(t, writer)
	seedOwnedRow(t, writer, "old")
	require.NoError(t, writer.EnrollOwned(ctx, "old", nil))
	require.NoError(t, writer.OwnedWrite(ctx, "old", func(tx *OwnedTx) error {
		for _, id := range []string{"first", "last"} {
			_, err := tx.Append("acp", map[string]any{"method": "session/update", "params": map[string]any{"update": map[string]any{
				"sessionUpdate": "user_message_chunk", "_meta": map[string]string{"camber/step_id": id},
			}}})
			if err != nil {
				return err
			}
		}
		_, err := tx.Append("importCompleted", map[string]any{"replayCount": 2})
		return err
	}))
	store, err := OpenOwnedPeer(ctx, path)
	require.NoError(t, err)
	peer := NewServer()
	peer.SetStore(store)
	peer.EnableOwnedProjectionReads()
	t.Cleanup(func() { require.NoError(t, peer.Close()) })
	p := methods.ConversationReadTurns{ConversationID: "old", StoreID: "fixture", Turns: 1}
	page, err := peer.ReadOwnedTurns(ctx, p)
	require.NoError(t, err)
	assert.EqualValues(t, 2, page.FirstSeq)
	require.NotEmpty(t, page.PreviousCursor)
	p.Cursor = page.PreviousCursor
	previous, err := peer.ReadOwnedTurns(ctx, p)
	require.NoError(t, err)
	assert.EqualValues(t, 1, previous.FirstSeq)
	var installed bool
	require.NoError(t, store.db.QueryRow("SELECT EXISTS(SELECT 1 FROM sqlite_schema WHERE name=?)", turnPagingVersionIndex).Scan(&installed))
	assert.False(t, installed, "a follower must not migrate the active writer's paging schema")
}

func installLegacyIdentityPaging(t *testing.T, s *Server) {
	t.Helper()
	_, err := s.store.db.Exec(`DROP TRIGGER owned_turn_import_cuts; DROP TRIGGER owned_turn_externalize_links;
 DROP INDEX IF EXISTS owned_turn_messages_v2; DROP INDEX IF EXISTS owned_turn_boundary_state_v3; DROP INDEX IF EXISTS owned_turn_suffix_links_v2;
 DROP INDEX IF EXISTS owned_turn_messages; DROP INDEX IF EXISTS owned_turn_boundary_state_v2; DROP INDEX IF EXISTS owned_turn_suffix_links;` + legacyIdentityPagingSchema)
	require.NoError(t, err)
}

// Frozen index and trigger definitions from bb556e05, before identity aliases.
const legacyIdentityPagingSchema = `CREATE INDEX owned_turn_messages ON conversation_events(conversation_id,CASE WHEN json_extract(data_json,'$.params.update.sessionUpdate') IN
 ('agent_message_chunk','agent_thought_chunk','user_message_chunk') THEN
 json_extract(data_json,'$.params.update.sessionUpdate') || ':' || CASE
 WHEN json_type(data_json,'$.params.update.messageId')='text' THEN json_extract(data_json,'$.params.update.messageId')
 WHEN json_type(data_json,'$.params.update._meta."camber/step_id"')='text' THEN json_extract(data_json,'$.params.update._meta."camber/step_id"') END END,seq) WHERE kind='acp' AND CASE WHEN json_extract(data_json,'$.params.update.sessionUpdate') IN
 ('agent_message_chunk','agent_thought_chunk','user_message_chunk') THEN
 json_extract(data_json,'$.params.update.sessionUpdate') || ':' || CASE
 WHEN json_type(data_json,'$.params.update.messageId')='text' THEN json_extract(data_json,'$.params.update.messageId')
 WHEN json_type(data_json,'$.params.update._meta."camber/step_id"')='text' THEN json_extract(data_json,'$.params.update._meta."camber/step_id"') END END IS NOT NULL;
CREATE INDEX owned_turn_boundary_state_v2 ON conversation_events(conversation_id,seq) WHERE (kind IN ('sessionBound','sessionState','configState','importCompleted','legacyLeg','historyRebased','handoffChanged','queueChanged','approvalRequested','approvalResolved')
 OR (kind='summaryChanged' AND (json_type(data_json,'$.title') IS NOT NULL OR json_type(data_json,'$.metadata') IS NOT NULL))
 OR (kind='acp' AND (json_type(data_json,'$.payloadRef') IS NOT NULL OR
 (json_extract(data_json,'$.method')='_claude/sdkMessage' AND json_extract(data_json,'$.params.message.type')='active_goal') OR
 (json_extract(data_json,'$.method') IN ('session/update','camber/acp/standard_compaction') AND json_extract(data_json,'$.params.update.sessionUpdate') IN
 ('plan','config_option_update','current_mode_update','available_commands_update','session_info_update','usage_update','compaction_update','compaction_summary_chunk'))))) AND kind!='queueChanged' AND NOT coalesce((kind='acp' AND json_extract(data_json,'$.method')='session/update' AND json_extract(data_json,'$.params.update.sessionUpdate')='plan'),0);
CREATE INDEX owned_turn_suffix_links ON conversation_events(conversation_id,seq) WHERE kind='acp' AND (CASE WHEN json_extract(data_json,'$.params.update.sessionUpdate') IN
 ('agent_message_chunk','agent_thought_chunk','user_message_chunk') THEN
 json_extract(data_json,'$.params.update.sessionUpdate') || ':' || CASE
 WHEN json_type(data_json,'$.params.update.messageId')='text' THEN json_extract(data_json,'$.params.update.messageId')
 WHEN json_type(data_json,'$.params.update._meta."camber/step_id"')='text' THEN json_extract(data_json,'$.params.update._meta."camber/step_id"') END END IS NOT NULL OR json_extract(data_json,'$.params.update._meta.claudeCode.parentToolUseId') IS NOT NULL);
CREATE TRIGGER IF NOT EXISTS owned_turn_import_cuts AFTER INSERT ON conversation_events
 WHEN NEW.kind='importCompleted' AND NOT EXISTS(SELECT 1 FROM conversation_events WHERE conversation_id=NEW.conversation_id AND kind='importCompleted' AND seq<NEW.seq) BEGIN
 INSERT INTO owned_import_prompt_starts WITH marker(id,stop) AS (VALUES(NEW.conversation_id,NEW.seq))
 , messages(key,seq) AS (
 SELECT CASE WHEN json_extract(data_json,'$.params.update.sessionUpdate') IN
 ('agent_message_chunk','agent_thought_chunk','user_message_chunk') THEN
 json_extract(data_json,'$.params.update.sessionUpdate') || ':' || CASE
 WHEN json_type(data_json,'$.params.update.messageId')='text' THEN json_extract(data_json,'$.params.update.messageId')
 WHEN json_type(data_json,'$.params.update._meta."camber/step_id"')='text' THEN json_extract(data_json,'$.params.update._meta."camber/step_id"') END END,seq FROM conversation_events INDEXED BY owned_turn_messages, marker
 WHERE conversation_id=marker.id AND kind='acp' AND CASE WHEN json_extract(data_json,'$.params.update.sessionUpdate') IN
 ('agent_message_chunk','agent_thought_chunk','user_message_chunk') THEN
 json_extract(data_json,'$.params.update.sessionUpdate') || ':' || CASE
 WHEN json_type(data_json,'$.params.update.messageId')='text' THEN json_extract(data_json,'$.params.update.messageId')
 WHEN json_type(data_json,'$.params.update._meta."camber/step_id"')='text' THEN json_extract(data_json,'$.params.update._meta."camber/step_id"') END END IS NOT NULL AND seq<marker.stop
 UNION ALL SELECT message_key,seq FROM owned_turn_external_links,marker WHERE conversation_id=marker.id AND seq<marker.stop AND message_key IS NOT NULL
 ), spans AS (SELECT key,min(seq) start,max(seq) end FROM messages GROUP BY key),
 cuts AS (SELECT key,start,max(end) OVER (ORDER BY start ROWS BETWEEN UNBOUNDED PRECEDING AND 1 PRECEDING) priorEnd FROM spans)
 SELECT marker.id,start FROM cuts,marker WHERE key GLOB 'user_message_chunk:*' AND coalesce(priorEnd,0)<start;
END;
CREATE TRIGGER IF NOT EXISTS owned_turn_externalize_links BEFORE UPDATE OF data_json ON conversation_events
 WHEN OLD.kind='acp' AND json_type(NEW.data_json,'$.payloadRef') IS NOT NULL BEGIN
 INSERT OR REPLACE INTO owned_turn_external_links SELECT OLD.conversation_id,OLD.seq,CASE WHEN json_extract(data_json,'$.params.update.sessionUpdate') IN
 ('agent_message_chunk','agent_thought_chunk','user_message_chunk') THEN
 json_extract(data_json,'$.params.update.sessionUpdate') || ':' || CASE
 WHEN json_type(data_json,'$.params.update.messageId')='text' THEN json_extract(data_json,'$.params.update.messageId')
 WHEN json_type(data_json,'$.params.update._meta."camber/step_id"')='text' THEN json_extract(data_json,'$.params.update._meta."camber/step_id"') END END,json_extract(data_json,'$.params.update._meta.claudeCode.parentToolUseId'),coalesce(json_extract(data_json,'$.params.update.toolCallId'),json_extract(data_json,'$.params.update.compactionId')),(kind IN ('sessionBound','sessionState','configState','importCompleted','legacyLeg','historyRebased','handoffChanged','queueChanged','approvalRequested','approvalResolved')
 OR (kind='summaryChanged' AND (json_type(data_json,'$.title') IS NOT NULL OR json_type(data_json,'$.metadata') IS NOT NULL))
 OR (kind='acp' AND (json_type(data_json,'$.payloadRef') IS NOT NULL OR
 (json_extract(data_json,'$.method')='_claude/sdkMessage' AND json_extract(data_json,'$.params.message.type')='active_goal') OR
 (json_extract(data_json,'$.method') IN ('session/update','camber/acp/standard_compaction') AND json_extract(data_json,'$.params.update.sessionUpdate') IN
 ('plan','config_option_update','current_mode_update','available_commands_update','session_info_update','usage_update','compaction_update','compaction_summary_chunk'))))) FROM (SELECT OLD.data_json data_json,'acp' kind);
END;
`
