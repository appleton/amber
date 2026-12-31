DROP TABLE workspace_imports;
DROP VIEW nav_workspace_ids;
DROP TRIGGER projects_assign_ids;
DROP INDEX projects_root_id;
DROP INDEX projects_workspace_id;
ALTER TABLE projects DROP COLUMN project_id;
ALTER TABLE projects DROP COLUMN workspace_id;
