package acpnav

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"

	"github.com/appleton/camber/pkg/camber-helper/methods"
)

// WriteOwnedBinding reserves one transaction for the nav binding and its owned projection.
func (s *Server) WriteOwnedBinding(ctx context.Context, id string, fn func(*OwnedTx, *sql.Tx) error) error {
	return s.withOwnedTx(ctx, id, func(t *OwnedTx) error { return fn(t, t.tx) })
}

// OwnedImportBinding looks up the imported leg for the current nav binding,
// including archives. The revision is conversation-wide and survives a change
// of the nav binding while the feature was disabled. A nil binding means the
// current nav identity has no matching owned leg.
func (s *Server) OwnedImportBinding(ctx context.Context, id string) (*methods.ConversationBindingIdentity, int64, error) {
	if s.store == nil {
		return nil, 0, sql.ErrConnDone
	}
	var b methods.ConversationBindingIdentity
	var revision int64
	err := s.store.db.QueryRowContext(ctx, `SELECT COALESCE(l.leg_id,''),COALESCE(l.agent_server,''),COALESCE(l.session_id,''),
		(SELECT COALESCE(MAX(import_revision),0) FROM owned_legs WHERE conversation_id=c.id)
		FROM conversations c LEFT JOIN owned_legs l ON c.id=l.conversation_id AND c.session_id=l.session_id
		AND l.agent_server=CASE WHEN trim(c.agent_server) IN ('','default') THEN ? ELSE trim(c.agent_server) END
		WHERE c.id=?`, defaultAgentServerName, id).Scan(&b.LegID, &b.AgentServer, &b.SessionID, &revision)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, 0, nil
	}
	if err != nil {
		return nil, 0, err
	}
	if b.LegID == "" {
		return nil, revision, nil
	}
	return &b, revision, nil
}

func (a *OwnedImport) checkSource(t *OwnedTx) error {
	var agent, session string
	var archived bool
	err := t.tx.QueryRowContext(t.ctx, "SELECT agent_server,COALESCE(session_id,''),archived FROM conversations WHERE id=?", a.id).Scan(&agent, &session, &archived)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrOwnedNotFound
	}
	if err != nil {
		return err
	}
	if archived && !a.inspect {
		return ErrOwnedNotFound
	}
	b := a.binding
	if normalizeAgentServerName(agent) != b.AgentServer || session != b.SessionID {
		return ErrOwnedImportStale
	}

	var other bool
	alias, emptyAlias := b.AgentServer, b.AgentServer
	if b.AgentServer == defaultAgentServerName {
		alias, emptyAlias = "default", ""
	}
	err = t.tx.QueryRowContext(t.ctx, `SELECT EXISTS(SELECT 1 FROM conversations WHERE id<>?1 AND session_id=?2 AND agent_server IN (?3,?4,?5))
		OR EXISTS(SELECT 1 FROM conversation_legs WHERE conversation_id<>?1 AND committed=1 AND
			((session_id=?2 AND agent_server IN (?3,?4,?5)) OR (target_session_id=?2 AND target_agent_server IN (?3,?4,?5))))
		OR EXISTS(SELECT 1 FROM owned_legs WHERE session_id=?2 AND agent_server IN (?3,?4,?5) AND (conversation_id<>?1 OR leg_id<>?6))
		OR EXISTS(SELECT 1 FROM owned_deletions WHERE conversation_id=?1)`, a.id, b.SessionID, b.AgentServer, alias, emptyAlias, b.LegID).Scan(&other)
	if err != nil {
		return err
	}
	if other {
		return ErrOwnedBindingConflict
	}
	var revision int64
	err = t.tx.QueryRowContext(t.ctx, "SELECT COALESCE(MAX(import_revision),0) FROM owned_legs WHERE conversation_id=?", a.id).Scan(&revision)
	if err != nil {
		return err
	}
	if revision != a.revision-1 {
		return ErrOwnedImportStale
	}
	var legAgent, legSession string
	err = t.tx.QueryRowContext(t.ctx, "SELECT agent_server,session_id FROM owned_legs WHERE conversation_id=? AND leg_id=?", a.id, b.LegID).Scan(&legAgent, &legSession)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if legAgent != b.AgentServer || legSession != b.SessionID {
		return ErrOwnedBindingConflict
	}
	return nil
}

// ReadOwnedBinding runs the control cursor adapter against one read-only WAL snapshot.
func (s *Server) ReadOwnedBinding(ctx context.Context, id string, fn func(*OwnedTx, *sql.Tx) error) error {
	tx, err := s.store.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return err
	}
	defer tx.Rollback()
	return fn(&OwnedTx{ctx: ctx, tx: tx, id: id}, tx)
}

// CheckUnimportedBinding validates an existing native target for a live
// config mutation, including hidden conversations and historical legs.
func (s *Server) CheckUnimportedBinding(ctx context.Context, id, agent, session string) error {
	a := OwnedImport{id: id, revision: 1, binding: methods.ConversationBindingIdentity{AgentServer: normalizeAgentServerName(agent), SessionID: session}}
	return s.ReadOwnedBinding(ctx, id, func(tx *OwnedTx, db *sql.Tx) error {
		var wasOwned bool
		err := db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM owned_legs WHERE conversation_id=?) OR EXISTS(SELECT 1 FROM metadata WHERE key=?)`, id, "control/ownedSeal/"+id).Scan(&wasOwned)
		if err != nil {
			return err
		}
		if wasOwned {
			return ErrOwnedImportStale
		}
		return a.checkSource(tx)
	})
}

// StageDiscoveredHistory creates a hidden identity for the existing import protocol.
// The same transaction checks live, archived and historical leg ownership.
func (s *Server) StageDiscoveredHistory(ctx context.Context, c methods.ACPNavConversation) error {
	return s.withOwnedTx(ctx, c.ID, func(t *OwnedTx) error {
		raw, err := json.Marshal([]string{c.Cwd})
		if err != nil {
			return err
		}
		_, err = t.tx.ExecContext(ctx, `INSERT INTO conversations(id,workspace_path,agent_server,session_id,cwd,title,working_directories_json,metadata_json,active,archived,created_at,touched_at,updated_at)
           VALUES(?,?,?,?,?,?,?,?,0,1,?,?,?)`, c.ID, c.WorkspacePath, c.AgentServer, c.SessionID, c.Cwd, c.Title, string(raw), string(c.Metadata), c.UpdatedAt, c.UpdatedAt, c.UpdatedAt)
		if err != nil {
			return err
		}
		a := OwnedImport{revision: 1, id: c.ID, binding: methods.ConversationBindingIdentity{AgentServer: c.AgentServer, SessionID: c.SessionID}, inspect: true}
		return a.checkSource(t)
	})
}

// Discard only the unpublished source row if the provider load failed.
func (s *Server) DiscardDiscoveredHistory(ctx context.Context, id string) error {
	return s.withOwnedTx(ctx, id, func(t *OwnedTx) error {
		_, err := t.tx.ExecContext(ctx, `DELETE FROM conversations WHERE id=? AND archived=1 AND active=0 AND NOT EXISTS(SELECT 1 FROM owned_legs WHERE conversation_id=?)`, id, id)
		return err
	})
}
