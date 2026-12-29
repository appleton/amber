CREATE TABLE owned_inline_payloads (
 conversation_id TEXT NOT NULL, seq INTEGER NOT NULL, digest BLOB NOT NULL, size INTEGER NOT NULL,
 PRIMARY KEY(conversation_id,seq),
 FOREIGN KEY(conversation_id,seq) REFERENCES conversation_events ON DELETE CASCADE
) WITHOUT ROWID;
CREATE TRIGGER owned_inline_payload_updated AFTER UPDATE OF data_json ON conversation_events
BEGIN
 DELETE FROM owned_inline_payloads WHERE conversation_id=OLD.conversation_id AND seq=OLD.seq;
END;
-- One occurrence per tool and category. Only the newest tool with a
-- given display key competes for the three or four visible sidebar slots.
CREATE TABLE owned_tool_items (
 conversation_id TEXT NOT NULL, leg_id TEXT NOT NULL, tool_id TEXT NOT NULL,
 category TEXT NOT NULL, display_key TEXT NOT NULL, first_seq INTEGER NOT NULL,
 latest INTEGER NOT NULL DEFAULT 0,
 PRIMARY KEY(conversation_id,leg_id,tool_id,category),
 FOREIGN KEY(conversation_id,leg_id,tool_id) REFERENCES owned_summary_tools ON DELETE CASCADE
) WITHOUT ROWID;
CREATE INDEX owned_tool_item_history ON owned_tool_items(conversation_id,category,display_key,first_seq DESC);
CREATE UNIQUE INDEX owned_tool_item_winner ON owned_tool_items(conversation_id,category,display_key) WHERE latest=1;
CREATE INDEX owned_tool_item_latest ON owned_tool_items(conversation_id,category,first_seq DESC) WHERE latest=1;

CREATE TRIGGER owned_tool_item_insert AFTER INSERT ON owned_tool_items
BEGIN
 -- Look up the single prior winner. A range scan over all prior calls
 -- sharing a label (for example "Read") would be quadratic over the turn.
 UPDATE owned_tool_items SET latest=0
 WHERE (conversation_id,leg_id,tool_id,category) = (
   SELECT conversation_id,leg_id,tool_id,category FROM owned_tool_items INDEXED BY owned_tool_item_winner
   WHERE conversation_id=NEW.conversation_id AND category=NEW.category AND display_key=NEW.display_key
   AND first_seq<NEW.first_seq AND latest=1
 );
 UPDATE owned_tool_items SET latest=1
 WHERE conversation_id=NEW.conversation_id AND leg_id=NEW.leg_id AND tool_id=NEW.tool_id AND category=NEW.category
 AND NOT EXISTS (SELECT 1 FROM owned_tool_items WHERE conversation_id=NEW.conversation_id
 AND category=NEW.category AND display_key=NEW.display_key AND first_seq>NEW.first_seq);
END;

CREATE TRIGGER owned_tool_item_delete AFTER DELETE ON owned_tool_items WHEN OLD.latest=1
BEGIN
 UPDATE owned_tool_items SET latest=1 WHERE conversation_id=OLD.conversation_id AND category=OLD.category
 AND display_key=OLD.display_key AND first_seq=(SELECT max(first_seq) FROM owned_tool_items
 WHERE conversation_id=OLD.conversation_id AND category=OLD.category AND display_key=OLD.display_key);
END;
