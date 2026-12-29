CREATE TABLE owned_legs (
  conversation_id TEXT NOT NULL REFERENCES owned_conversations ON DELETE CASCADE,
  leg_id TEXT NOT NULL, agent_server TEXT NOT NULL, session_id TEXT NOT NULL,
  import_revision INTEGER NOT NULL CHECK(import_revision >= 0),
  PRIMARY KEY(conversation_id, leg_id), UNIQUE(agent_server, session_id)
) WITHOUT ROWID;

-- A legacy conversation can stage its replay before enrollment.
CREATE TABLE owned_imports (
  attempt_id TEXT PRIMARY KEY NOT NULL,
  conversation_id TEXT NOT NULL REFERENCES conversations(id) ON DELETE CASCADE,
  leg_id TEXT NOT NULL, revision INTEGER NOT NULL CHECK(revision > 0),
  UNIQUE(conversation_id, leg_id)
);
CREATE TABLE owned_import_frames (
  attempt_id TEXT NOT NULL REFERENCES owned_imports ON DELETE CASCADE,
  ordinal INTEGER NOT NULL CHECK(ordinal >= 0), frame BLOB NOT NULL,
  PRIMARY KEY(attempt_id, ordinal)
) WITHOUT ROWID;

-- These tables contain only outstanding work. Settlement removes the entry
-- in the same transaction as the terminal event.
CREATE TABLE owned_turns (
  conversation_id TEXT PRIMARY KEY NOT NULL REFERENCES owned_conversations ON DELETE CASCADE,
  turn_id TEXT NOT NULL, start_seq INTEGER NOT NULL,
  FOREIGN KEY(conversation_id, start_seq) REFERENCES conversation_events ON DELETE CASCADE
);
CREATE TABLE owned_queue (
  conversation_id TEXT NOT NULL REFERENCES owned_conversations ON DELETE CASCADE,
  item_id TEXT NOT NULL, position INTEGER NOT NULL, data_json BLOB NOT NULL,
  PRIMARY KEY(conversation_id, item_id), UNIQUE(conversation_id, position)
) WITHOUT ROWID;
CREATE TABLE owned_approvals (
  conversation_id TEXT NOT NULL, answer_key TEXT NOT NULL, request_seq INTEGER NOT NULL,
  PRIMARY KEY(conversation_id, answer_key),
  FOREIGN KEY(conversation_id, request_seq) REFERENCES conversation_events ON DELETE CASCADE
) WITHOUT ROWID;
CREATE INDEX conversation_receipts_pending ON conversation_receipts(conversation_id,command_id)
  WHERE state='pending';

-- A delete receipt outlives the nav row.
CREATE TABLE owned_deletions (
  conversation_id TEXT PRIMARY KEY NOT NULL, command_id TEXT NOT NULL,
  digest TEXT NOT NULL, result_json BLOB NOT NULL
);

CREATE TABLE owned_blobs (
  digest BLOB PRIMARY KEY NOT NULL CHECK(length(digest)=32),
  size INTEGER NOT NULL CHECK(size >= 0)
);
CREATE TABLE owned_blob_chunks (
  digest BLOB NOT NULL REFERENCES owned_blobs ON DELETE CASCADE,
  ordinal INTEGER NOT NULL CHECK(ordinal >= 0),
  data BLOB NOT NULL CHECK(length(data) BETWEEN 1 AND 262144),
  PRIMARY KEY(digest, ordinal)
) WITHOUT ROWID;
CREATE TABLE owned_event_blobs (
  conversation_id TEXT NOT NULL, seq INTEGER NOT NULL,
  digest BLOB NOT NULL REFERENCES owned_blobs,
  PRIMARY KEY(conversation_id, seq, digest),
  FOREIGN KEY(conversation_id, seq) REFERENCES conversation_events ON DELETE CASCADE
) WITHOUT ROWID;
CREATE INDEX owned_event_blobs_digest ON owned_event_blobs(digest);
CREATE TRIGGER owned_event_blobs_gc AFTER DELETE ON owned_event_blobs
WHEN NOT EXISTS (SELECT 1 FROM owned_event_blobs WHERE digest=OLD.digest)
BEGIN
  DELETE FROM owned_blobs WHERE digest=OLD.digest;
END;
