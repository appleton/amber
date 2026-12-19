CREATE TABLE workspace_import_setup (
  request_id TEXT PRIMARY KEY REFERENCES workspace_imports(request_id) ON DELETE CASCADE,
  state TEXT NOT NULL CHECK (state IN ('complete', 'started', 'failed'))
);
