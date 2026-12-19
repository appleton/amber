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

	v := View{ACPNavConversation: methods.ACPNavConversation{ID: id, AgentServer: agent, Cwd: cwd, WorkspacePath: cwd, WorkingDirectories: []string{cwd}, Title: id}, Record: Record{Status: "idle"}}
	return s.createOwnedSessionLocked(ctx, v, func(v *View) error { return s.openOwnedSeed(ctx, v) }, func(v View, frames []json.RawMessage) error { return s.commitOwnedSeedLocked(ctx, v, frames) })
}

// createOwnedSessionLocked shares the generation fence and private pre-reply
// staging between standalone seed, first draft send and handoff.
func (s *Service) createOwnedSessionLocked(ctx context.Context, v View, create func(*View) error, commit func(View, []json.RawMessage) error) (err error) {
	agent := v.AgentServer
	d := &s.owned
	d.captureMu.Lock()
	if d.staging == nil {
		d.staging = make(map[string]map[string][]json.RawMessage)
	}
	if _, pending := d.staging[agent]; pending {
		d.captureMu.Unlock()
		return errors.New("agent already has a seed in progress")
	}
	// OwnedSend publishes its live entry before restoreOwnedBinding checks
	// this reservation. Inspect current nav identities while holding the
	// admission lock, including a conversation created since the list above.
	if _, correlated := s.agent.(ownedSeedCapture); !correlated {
		d.live.Range(func(id, _ any) bool {
			if id == v.ID && emptyReplacement(ctx, v.ID) != nil {
				return true
			}
			var c methods.ACPNavConversation
			c, err = s.nav.ControlConversation(ctx, id.(string))
			if err == nil && acpproxy.NormalizeAgentServerName(c.AgentServer) == agent {
				err = errors.New("agent has a running owned turn")
			}
			return err == nil
		})
		if err != nil {
			d.captureMu.Unlock()
			return err
		}
	}
	d.staging[agent] = make(map[string][]json.RawMessage)
	d.captureMu.Unlock()
	defer func() {
		d.captureMu.Lock()
		delete(d.staging, agent)
		d.captureMu.Unlock()
	}()
	if err = s.initialize(ctx, agent, d.g); err != nil {
		return err
	}
	gen, err := s.ownedGeneration(agent)
	if err != nil {
		return err
	}
	owners, err := gen.BeginSeed(v.ID)
	if err != nil {
		return err
	}
	defer gen.EndSeed()
	defer func() {
		if err != nil {
			var rejected *ownedNewRejection
			if errors.As(err, &rejected) {
				gen.EndSeed()
				d.captureMu.Lock()
				ambiguous := len(d.staging[agent]) > 0
				if !ambiguous {
					d.staging[agent] = nil
				}
				d.captureMu.Unlock()
				if !ambiguous {
					return
				}
			}
			gen.Retire()
			if proxy, ok := s.agent.(interface {
				StopOwnedGeneration(string, *acpproxy.OwnedCaptureGeneration) error
			}); ok {
				err = errors.Join(err, proxy.StopOwnedGeneration(agent, gen))
			}
			if v.SessionID != "" {
				d.captureMu.Lock()
				err = errors.Join(err, s.flushOtherSeedFramesLocked(v, owners))
				d.captureMu.Unlock()
			}
		}
	}()

	if err = create(&v); err != nil {
		return err
	}
	return gen.Bind(v.SessionID, v.ID, func() error {
		d.captureMu.Lock()
		defer d.captureMu.Unlock()
		if err := s.flushOtherSeedFramesLocked(v, owners); err != nil {
			return err
		}
		return commit(v, d.staging[agent][v.SessionID])
	})
}

// Notifications for other confirmed owners were held because any one of
// their IDs might have been returned. Once the reply identifies the candidate
// they can be released in per-session order, even on a candidate conflict.
func (s *Service) flushOtherSeedFramesLocked(v View, owners map[string]string) error {
	stage := s.owned.staging[v.AgentServer]
	for session, frames := range stage {
		owner := owners[session]
		if session == v.SessionID || owner == "" {
			continue
		}
		err := s.nav.OwnedWrite(s.owned.ctx, owner, func(tx *acpnav.OwnedTx) error {
			for _, frame := range frames {
				if _, err := tx.Append("acp", frame); err != nil {
					return err
				}
			}
			return nil
		})
		if err != nil {
			return err
		}
		delete(stage, session)
	}
	return nil
}

func (s *Service) commitOwnedSeedLocked(ctx context.Context, v View, frames []json.RawMessage) error {
	d := &s.owned
	id := v.ID
	if owner := d.routes[sessionKey{v.AgentServer, v.SessionID}]; owner != "" && owner != id {
		return errors.New("agent returned a session ID already in use")
	}
	if err := setOwnedSeedConfig(&v); err != nil {
		return err
	}
	err := s.nav.CreateOwnedSeed(ctx, v.ACPNavConversation, "first", func(tx *acpnav.OwnedTx) error {
		for _, frame := range frames {
			if _, err := tx.Append("acp", frame); err != nil {
				return err
			}
		}
		return tx.SetControlRecord("conversation/"+id, storedRecord{Record: v.Record})
	})
	if err != nil {
		return err
	}
	d.staging[v.AgentServer] = nil
	return d.bindLocked(v)
}

type ownedSeedCapture interface {
	SetOwnedSeedCapture(func(string, string, json.RawMessage) error)
}

func (s *Service) stageOwnedFrame(agent, session string, frame json.RawMessage) error {
	d := &s.owned
	d.captureMu.Lock()
	defer d.captureMu.Unlock()
	if stage := d.staging[agent]; stage != nil {
		stage[session] = append(stage[session], bytes.Clone(frame))
	}
	return nil
}

func (s *Service) captureOwned(agent, session string, frame json.RawMessage) error {
	d := &s.owned
	d.captureMu.Lock()
	defer d.captureMu.Unlock()
	_, correlated := s.agent.(ownedSeedCapture)
	if stage := d.staging[agent]; !correlated && stage != nil {
		stage[session] = append(stage[session], bytes.Clone(frame))
		return nil
	}
	if id := d.routes[sessionKey{agent, session}]; id != "" {
		err := s.nav.OwnedWrite(d.ctx, id, func(tx *acpnav.OwnedTx) error {
			_, err := tx.Append("acp", frame)
			return err
		})
		// Background notifications can outlive a completed turn and arrive
		// after archival (including worktree removal). OwnedWrite rejects
		// these atomically; discard them before wire-error conversion hides
		// ErrOwnedNotFound from the driver's storage-fault handling.
		if errors.Is(err, acpnav.ErrOwnedNotFound) {
			return nil
		}
		if err != nil {
			return ownedStorageError(err)
		}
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
	records := make(map[string]storedRecord)
	for _, c := range state.Conversations {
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
