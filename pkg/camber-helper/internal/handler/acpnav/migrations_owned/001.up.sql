CREATE TABLE IF NOT EXISTS owned_conversations (
  conversation_id TEXT PRIMARY KEY NOT NULL REFERENCES conversations(id) ON DELETE CASCADE
);
CREATE TABLE IF NOT EXISTS conversation_events (
  conversation_id TEXT NOT NULL REFERENCES owned_conversations(conversation_id) ON DELETE CASCADE,
  seq INTEGER NOT NULL CHECK(seq BETWEEN 1 AND 9007199254740991),
  at TEXT NOT NULL, kind TEXT NOT NULL, data_json BLOB NOT NULL,
  PRIMARY KEY(conversation_id,seq)
) WITHOUT ROWID;
CREATE TABLE IF NOT EXISTS conversation_receipts (
  conversation_id TEXT NOT NULL REFERENCES owned_conversations(conversation_id) ON DELETE CASCADE,
  command_id TEXT NOT NULL, digest TEXT NOT NULL,
  state TEXT NOT NULL CHECK(state IN ('pending','ok','error')),
  result_json BLOB, -- exact Ack or {code,message,data}; NULL while pending
  PRIMARY KEY(conversation_id,command_id)
) WITHOUT ROWID;
