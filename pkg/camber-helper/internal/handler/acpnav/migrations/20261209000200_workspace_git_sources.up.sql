CREATE TABLE workspace_git_sources (
  request_id TEXT PRIMARY KEY,
  workspace_id TEXT NOT NULL,
  commit_id TEXT NOT NULL
);
