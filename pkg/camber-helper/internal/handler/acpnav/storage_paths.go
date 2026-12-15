package acpnav

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/appleton/camber/pkg/common/userconfig"
)

// Storage directory aliases preserve saved absolute paths on disk, but project
// keys must agree with cleanPath's canonicalization. Rewrite only structural
// navigation fields in one transaction; immutable events and user content keep
// their original paths. The alias map doubles as the one-time migration marker.
func (s *Store) migrateStoragePaths(ctx context.Context) error {
	aliases := userconfig.StoragePathAliases()
	if len(aliases) == 0 {
		return nil
	}
	encoded, err := json.Marshal(aliases)
	if err != nil {
		return err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	const markerKey = "amber_storage_path_aliases"
	var previous string
	err = tx.QueryRowContext(ctx, `SELECT value FROM metadata WHERE key=?`, markerKey).Scan(&previous)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if previous == string(encoded) {
		return nil
	}
	if _, err := tx.ExecContext(ctx, `PRAGMA defer_foreign_keys=ON`); err != nil {
		return err
	}
	rewrite := func(path string) string {
		for old, current := range aliases {
			if path == old {
				return current
			}
			if strings.HasPrefix(path, old+string(filepath.Separator)) {
				return cleanPath(current + strings.TrimPrefix(path, old))
			}
		}
		return path
	}
	type projectPath struct {
		path, icon string
		parent     sql.NullString
	}
	rows, err := tx.QueryContext(ctx, `SELECT path,parent_path,icon_path FROM projects`)
	if err != nil {
		return err
	}
	var projects []projectPath
	for rows.Next() {
		var p projectPath
		if err := rows.Scan(&p.path, &p.parent, &p.icon); err != nil {
			rows.Close()
			return err
		}
		projects = append(projects, p)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return err
	}
	for _, p := range projects {
		path, icon, parent := rewrite(p.path), rewrite(p.icon), p.parent
		if parent.Valid {
			parent.String = rewrite(parent.String)
		}
		if path == p.path && icon == p.icon && parent == p.parent {
			continue
		}
		if _, err := tx.ExecContext(ctx, `UPDATE projects SET path=?,parent_path=?,icon_path=? WHERE path=?`, path, parent, icon, p.path); err != nil {
			return fmt.Errorf("migrating project storage paths without overwriting existing projects: %w", err)
		}
	}
	type conversationPath struct{ id, workspace, cwd, directories string }
	rows, err = tx.QueryContext(ctx, `SELECT id,workspace_path,cwd,working_directories_json FROM conversations`)
	if err != nil {
		return err
	}
	var conversations []conversationPath
	for rows.Next() {
		var c conversationPath
		if err := rows.Scan(&c.id, &c.workspace, &c.cwd, &c.directories); err != nil {
			rows.Close()
			return err
		}
		conversations = append(conversations, c)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return err
	}
	for _, c := range conversations {
		workspace, cwd, directories := rewrite(c.workspace), rewrite(c.cwd), c.directories
		mayChange := false
		for old := range aliases {
			escaped, _ := json.Marshal(old)
			mayChange = mayChange || strings.Contains(directories, old) || strings.Contains(directories, string(escaped[1:len(escaped)-1]))
		}
		if mayChange {
			var paths []string
			if err := json.Unmarshal([]byte(directories), &paths); err != nil {
				return fmt.Errorf("reading stored working directories: %w", err)
			}
			changed := false
			for i, path := range paths {
				paths[i] = rewrite(path)
				changed = changed || paths[i] != path
			}
			if changed {
				data, err := json.Marshal(paths)
				if err != nil {
					return err
				}
				directories = string(data)
			}
		}
		if workspace == c.workspace && cwd == c.cwd && directories == c.directories {
			continue
		}
		if _, err := tx.ExecContext(ctx, `UPDATE conversations SET workspace_path=?,cwd=?,working_directories_json=? WHERE id=?`, workspace, cwd, directories, c.id); err != nil {
			return err
		}
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO metadata(key,value) VALUES(?,?) ON CONFLICT(key) DO UPDATE SET value=excluded.value`, markerKey, string(encoded)); err != nil {
		return err
	}
	return tx.Commit()
}
