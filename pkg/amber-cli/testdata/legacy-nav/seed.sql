INSERT INTO conversations (
  id, workspace_path, agent_server, session_id, cwd, title, updated_at,
  active, archived, created_at, touched_at, metadata_json,
  working_directories_json
) VALUES
  ('legacy-sessionless', '/fixture/project', 'fixture-agent', NULL,
   '/fixture/project', 'Untitled draft', '2026-08-01T09:00:00Z',
   1, 0, '2026-08-01T09:00:00Z', '2026-08-01T09:00:00Z',
   '{"source":"fixture","ordinal":1}', '["/fixture/project"]'),
  ('legacy-native', '/fixture/project', 'fixture-agent', 'native-17',
   '/fixture/project', 'Native history', '2026-08-01T09:10:00Z',
   1, 0, '2026-08-01T09:10:00Z', '2026-08-01T09:12:00Z',
   '{"source":"fixture","ordinal":2}', '["/fixture/project"]'),
  ('legacy-archived', '/fixture/project', 'fixture-agent', 'archive-9',
   '/fixture/project', 'Archived history', '2026-08-01T09:20:00Z',
   0, 1, '2026-08-01T09:20:00Z', '2026-08-01T09:25:00Z',
   '{"source":"fixture","ordinal":3}', '["/fixture/project"]'),
  ('legacy-multileg', '/fixture/project', 'fixture-agent', 'target-3',
   '/fixture/project', 'Multi-leg history', '2026-08-01T10:00:00Z',
   1, 0, '2026-08-01T09:30:00Z', '2026-08-01T10:00:00Z',
   '{"source":"fixture","ordinal":4}', '["/fixture/project"]');

INSERT INTO conversation_legs (
  handoff_id, conversation_id, ordinal, agent_server, session_id,
  target_agent_server, target_session_id, schema_version, events_json,
  turns_json, plan_json, created_at, committed
) VALUES
  ('legacy-handoff-1', 'legacy-multileg', 0, 'fixture-agent', 'source-1',
   'fixture-agent', 'middle-2', 1,
   '[{"eventKind":"user_message","messageId":null,"content":[{"type":"text","text":"first leg prompt"}]},{"eventKind":"agent_message","messageId":null,"content":[{"type":"text","text":"first leg answer"}]}]',
   '[{"startedAt":"2026-08-01T09:30:00Z","endedAt":"2026-08-01T09:31:00Z","startIndex":0,"endIndex":1}]',
   '{"entries":[]}', '2026-08-01T09:32:00Z', 1),
  ('legacy-handoff-2', 'legacy-multileg', 1, 'fixture-agent', 'middle-2',
   'fixture-agent', 'target-3', 1,
   '[{"eventKind":"user_message","messageId":null,"content":[{"type":"text","text":"middle leg prompt"}]},{"eventKind":"agent_message","messageId":null,"content":[{"type":"text","text":"middle leg answer"}]}]',
   '[{"startedAt":"2026-08-01T09:40:00Z","endedAt":"2026-08-01T09:41:00Z","startIndex":0,"endIndex":1}]',
   '{"entries":[]}', '2026-08-01T09:42:00Z', 1);
