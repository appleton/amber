ALTER TABLE projects ADD COLUMN workspace_id TEXT;
ALTER TABLE projects ADD COLUMN project_id TEXT;
UPDATE projects SET workspace_id = lower(hex(randomblob(4)) || '-' || hex(randomblob(2)) || '-4' || substr(hex(randomblob(2)), 2) || '-' || substr('89ab', 1 + (random() & 3), 1) || substr(hex(randomblob(2)), 2) || '-' || hex(randomblob(6))), project_id = lower(hex(randomblob(4)) || '-' || hex(randomblob(2)) || '-4' || substr(hex(randomblob(2)), 2) || '-' || substr('89ab', 1 + (random() & 3), 1) || substr(hex(randomblob(2)), 2) || '-' || hex(randomblob(6)));
CREATE UNIQUE INDEX projects_workspace_id ON projects(workspace_id);
CREATE UNIQUE INDEX projects_root_id ON projects(project_id) WHERE is_worktree = 0;
-- Also assign identities to rows inserted by older writers.
CREATE TRIGGER projects_assign_ids AFTER INSERT ON projects WHEN NEW.workspace_id IS NULL
BEGIN
  UPDATE projects SET workspace_id = lower(hex(randomblob(4)) || '-' || hex(randomblob(2)) || '-4' || substr(hex(randomblob(2)), 2) || '-' || substr('89ab', 1 + (random() & 3), 1) || substr(hex(randomblob(2)), 2) || '-' || hex(randomblob(6))), project_id = COALESCE(NEW.project_id, lower(hex(randomblob(4)) || '-' || hex(randomblob(2)) || '-4' || substr(hex(randomblob(2)), 2) || '-' || substr('89ab', 1 + (random() & 3), 1) || substr(hex(randomblob(2)), 2) || '-' || hex(randomblob(6)))) WHERE path = NEW.path;
END;
CREATE VIEW nav_workspace_ids AS
SELECT p.path, p.workspace_id, COALESCE(parent.project_id, p.project_id) AS project_id
FROM projects p LEFT JOIN projects parent ON p.is_worktree AND parent.path = p.parent_path;
CREATE TABLE workspace_imports(request_id TEXT PRIMARY KEY, params TEXT NOT NULL, result TEXT NOT NULL);
