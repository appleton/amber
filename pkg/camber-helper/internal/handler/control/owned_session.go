package control

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"github.com/appleton/camber/pkg/camber-helper/internal/handler/acpnav"
	"github.com/appleton/camber/pkg/camber-helper/internal/handler/acpproxy"
	"github.com/appleton/camber/pkg/camber-helper/methods"
)

// SeedOwned provisions a new, empty conversation. Repeating the same seed
// checks its binding without reopening the agent.
func (s *Service) SeedOwned(ctx context.Context, id, agent, cwd string) (err error) {
	if id == "" || strings.TrimSpace(id) != id || strings.TrimSpace(agent) != agent || agent == "" || !filepath.IsAbs(cwd) {
		return errors.New("seed requires id, agent and an absolute workspace")
	}
	agent = acpproxy.NormalizeAgentServerName(agent)
	cwd = filepath.Clean(cwd)
	if path, e := filepath.EvalSymlinks(cwd); e == nil {
		cwd = path
	}
	release, err := s.lockConversation(ctx, id)
	if err != nil {
		return err
	}
	defer release()
	state, err := s.nav.List(ctx, &methods.ACPNavListParams{}, s.owned.g)
	if err != nil {
		return err
	}
	for _, existing := range state.Conversations {
		if existing.ID != id {
			continue
		}
		if existing.AgentServer != agent || existing.Cwd != cwd || existing.SessionID == "" {
			return fmt.Errorf("seed %q already exists with a different binding", id)
		}
		_, _, err = s.nav.OwnedHeadPage(ctx, id, 0, 1)
		return err
	}

	d := &s.owned
	d.captureMu.Lock()
	if d.staging == nil {
		d.staging = make(map[string]map[string][]json.RawMessage)
	}
	if d.staging[agent] != nil {
		d.captureMu.Unlock()
		return errors.New("agent already has a seed in progress")
	}
	d.staging[agent] = make(map[string][]json.RawMessage)
	d.captureMu.Unlock()
	defer func() { d.captureMu.Lock(); delete(d.staging, agent); d.captureMu.Unlock() }()
	v := View{ACPNavConversation: methods.ACPNavConversation{ID: id, AgentServer: agent, Cwd: cwd, WorkspacePath: cwd, WorkingDirectories: []string{cwd}, Title: id}, Record: Record{Status: "idle"}}
	if _, err = s.nav.UpsertConversation(ctx, &methods.ACPNavUpsertConversationParams{Conversation: v.ACPNavConversation}, d.g); err != nil {
		return err
	}
	defer func() {
		if err != nil {
			cleanup := context.WithoutCancel(ctx)
			_ = s.abandonSpawn(cleanup, &v, err, false, d.g)
			_, deleteErr := s.nav.DeleteConversation(cleanup, &methods.ACPNavDeleteConversationParams{ConversationID: id}, d.g)
			err = errors.Join(err, deleteErr)
		}
	}()
	if err = s.openSession(ctx, &v, d.g); err != nil {
		return err
	}
	if v.SessionID == "" {
		return errors.New("new agent session has no session ID")
	}
	for _, existing := range state.Conversations {
		if existing.AgentServer == agent && existing.SessionID == v.SessionID {
			v.SessionID = ""
			return errors.New("agent returned a session ID already in use")
		}
	}
	if _, err = s.nav.UpsertConversation(ctx, &methods.ACPNavUpsertConversationParams{Conversation: v.ACPNavConversation}, d.g); err != nil {
		return err
	}
	if err = s.persistSessionConfig(ctx, &v, d.g); err != nil {
		return err
	}
	d.captureMu.Lock()
	defer d.captureMu.Unlock()
	err = s.nav.EnrollOwned(ctx, id, func(tx *acpnav.OwnedTx) error {
		for _, frame := range d.staging[agent][v.SessionID] {
			if _, err := tx.Append("acp", frame); err != nil {
				return err
			}
		}
		return tx.SetControlRecord("conversation/"+id, storedRecord{Record: v.Record})
	})
	if err == nil {
		d.bindLocked(v)
	}
	return err
}

func (d *ownedDriver) bindLocked(v View) {
	if d.routes == nil {
		d.routes = make(map[sessionKey]string)
	}
	d.routes[sessionKey{v.AgentServer, v.SessionID}] = v.ID
}

func (s *Service) captureOwned(agent, session string, frame json.RawMessage) error {
	d := &s.owned
	d.captureMu.Lock()
	defer d.captureMu.Unlock()
	if id := d.routes[sessionKey{agent, session}]; id != "" {
		err := s.nav.OwnedWrite(d.ctx, id, func(tx *acpnav.OwnedTx) error {
			_, err := tx.Append("acp", frame)
			return err
		})
		if err != nil {
			return ownedStorageError(err)
		}
	} else if stage := d.staging[agent]; stage != nil {
		stage[session] = append(stage[session], bytes.Clone(frame))
	}
	return nil
}

// RecoverOwned runs once on exclusive startup, before accepting any commands.
func (s *Service) RecoverOwned(ctx context.Context) error {
	// Read the control records outside the recovery transaction. Retain the
	// configuration and lineage while clearing an interrupted running state.
	state, err := s.nav.List(ctx, &methods.ACPNavListParams{}, s.owned.g)
	if err != nil {
		return err
	}
	members, err := s.nav.OwnedList(ctx)
	if err != nil {
		return err
	}
	visible := make(map[string]bool, len(members))
	for _, member := range members {
		visible[member.ConversationID] = true
	}
	records := make(map[string]storedRecord)
	for _, c := range state.Conversations {
		if visible[c.ID] {
			s.owned.captureMu.Lock()
			s.owned.bindLocked(View{ACPNavConversation: c})
			s.owned.captureMu.Unlock()
		}
		var rec storedRecord
		if err := s.nav.ReadControlState(ctx, "conversation/"+c.ID, &rec); err != nil {
			return err
		}
		if rec.Status == "running" {
			records[c.ID] = rec
		}
	}
	return s.nav.WalkOwnedForRecovery(ctx, func(id string, tx *acpnav.OwnedTx) error {
		var active string
		var queued []methods.ConversationQueueChanged
		var pending []int64
		var after int64
		for {
			head, page, err := tx.HeadPage(after, methods.ConversationPageSize)
			if err != nil {
				return err
			}
			for _, event := range page {
				after = event.Seq
				switch event.Kind {
				case "turnStarted":
					var start methods.ConversationTurnStarted
					if err := json.Unmarshal(event.Data, &start); err != nil {
						return err
					}
					active = start.TurnID
				case "turnEnded":
					active = ""
				case "approvalRequested":
					pending = append(pending, event.Seq)
				case "approvalResolved":
					var p methods.ConversationApprovalResolved
					if err := json.Unmarshal(event.Data, &p); err != nil {
						return err
					}
					pending = slices.DeleteFunc(pending, func(seq int64) bool { return seq == p.RequestSeq })
				case "queueChanged":
					var q methods.ConversationQueueChanged
					if err := json.Unmarshal(event.Data, &q); err != nil {
						return err
					}
					if q.Action == "added" {
						queued = append(queued, q)
					} else {
						queued = slices.DeleteFunc(queued, func(item methods.ConversationQueueChanged) bool { return item.CommandID == q.CommandID })
					}
				}
			}
			if after == head {
				break
			}
		}
		for _, seq := range pending {
			if _, err := tx.Append("approvalResolved", methods.ConversationApprovalResolved{RequestSeq: seq, Reason: "abandoned"}); err != nil {
				return err
			}
		}
		if active != "" {
			if _, err := tx.Append("turnEnded", methods.ConversationTurnEnded{TurnID: active, Status: "interrupted"}); err != nil {
				return err
			}
		}
		for _, q := range queued {
			q.Action = "dropped"
			if _, err := tx.Append("queueChanged", q); err != nil {
				return err
			}
		}
		if rec, ok := records[id]; ok {
			rec.Status = "interrupted"
			if err := tx.SetControlRecord("turn/"+rec.TurnID, rec.Record); err != nil {
				return err
			}
			if err := tx.SetControlRecord("conversation/"+id, rec); err != nil {
				return err
			}
		}
		return tx.FailPending()
	})
}
