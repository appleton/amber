package control

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/appleton/camber/pkg/camber-helper/internal/handler/acpnav"
	"github.com/appleton/camber/pkg/camber-helper/methods"
)

// CLI config accepts a batch. The model can change the schema for subsequent
// setters. Retain applyConfig's ordering and recovery of accepted selections.
func (d *OwnedSessions) cliConfigure(ctx context.Context, a Args, caller string, set bool) (any, error) {
	s := d.s
	g := s.owned.g
	v, err := s.view(ctx, a.ConversationID, g)
	if err != nil {
		return nil, err
	}
	command := cliCommand(v.ID, "chat.config.set", a.RequestID)
	var r ownedReceipt
	var release func()
	if set {
		if err := archivedError(v); err != nil {
			return nil, err
		}
		if len(a.Config) == 0 && a.Model == "" && a.Effort == "" && a.Mode == "" {
			return nil, errors.New("config, model, effort or mode is required")
		}
		if options, modes, live := s.liveConfiguration(v); live {
			v.ConfigOptions, v.Modes = options, modes
		}
		if _, err := d.cliConfigAuthority(ctx, v, a, caller); err != nil {
			return nil, err
		}
		if err := s.nav.EnrollOwned(ctx, v.ID, nil); err != nil {
			return nil, err
		}
		r, release, err = s.beginOwned(ctx, command, "chat.config.set", a)
		if release == nil {
			if err != nil {
				return nil, err
			}
			var out map[string]any
			err = s.nav.ReadControlState(ctx, "ownedCLIConfig/"+v.ID+"/"+command.CommandID, &out)
			return out, err
		}
	} else {
		release, err = s.lockConversation(ctx, v.ID)
		if err != nil {
			return nil, err
		}
	}
	defer release()
	if err = checkOwnedSource(ctx); err != nil {
		return nil, err
	}
	v, err = s.view(ctx, v.ID, g)
	if err != nil {
		return nil, err
	}
	options, modes, live := s.liveConfiguration(v)
	if live {
		v.ConfigOptions, v.Modes = options, modes
		if !set {
			return cliConfigResult(v), nil
		}
	}
	savedResult := func() (any, error) {
		savedConfigurationView(&v)
		out := cliConfigResult(v)
		out["restored"] = false
		return out, nil
	}
	if !live {
		if err = s.checkPromptEscalation(ctx, v, caller, "restoring", g); err != nil {
			if !set {
				return savedResult()
			}
			return nil, err
		}
	}
	if !set && (v.Archived || v.SessionID == "") {
		return savedResult()
	}
	if v.Status == "running" || s.log.Cursor(v.AgentServer, v.SessionID).TurnActive {
		return nil, errors.New("configuration discovery and changes require an idle conversation")
	}
	var opened methods.ConversationOpenResult
	pinned, releaseAgent, err := d.reserveLiveCLIConfig(ctx, v, live && set)
	if err != nil {
		return nil, err
	}
	deferredImport := releaseAgent != nil
	if deferredImport {
		defer releaseAgent()
		ctx = pinned
	}
	if !deferredImport {
		opened, err = d.openLocked(ctx, methods.ConversationOpen{ConversationID: v.ID, Intent: "view"}, caller)
		if err != nil {
			if !set && isPermissionEscalation(err) {
				return savedResult()
			}
			return nil, err
		}
		if opened.Binding == nil {
			return nil, errors.New("conversation has no agent session")
		}
		if set && opened.ReadOnly {
			return nil, ownedError("READ_ONLY", "Conversation is read-only")
		}
	}
	v, err = s.view(ctx, v.ID, g)
	if err != nil {
		return nil, err
	}
	if !set {
		return cliConfigResult(v), nil
	}
	if options, modes, ok := s.liveConfiguration(v); ok {
		v.ConfigOptions, v.Modes = options, modes
	}
	if _, running := s.owned.live.Load(v.ID); running {
		return nil, errors.New("configuration discovery and changes require an idle conversation")
	}
	proven, err := d.cliConfigAuthority(ctx, v, a, caller)
	if err != nil {
		return nil, err
	}
	guard := func(value string) error {
		if proven && stillOwnsCaller(ctx) {
			return nil
		}
		return escalationError("selecting "+bypassModeText(value), "the conversation, or its parent or origin")
	}
	reserved, err := s.reserveIdle(ctx, v.AgentServer, v.SessionID)
	if err != nil {
		return nil, err
	}
	defer reserved()
	err = s.nav.OwnedWrite(ctx, v.ID, func(tx *acpnav.OwnedTx) error { return tx.PutReceipt(command.CommandID, r.digest, "pending", nil) })
	if err != nil {
		return nil, err
	}
	applyErr := s.applyConfig(ctx, &v, a, guard, s.owned.g)
	var commands []methods.ConversationAvailableCommand
	finish := context.WithoutCancel(ctx)
	if err = s.nav.ReadControlState(finish, "ownedCommands/"+v.ID, &commands); err != nil {
		return nil, err
	}
	out := cliConfigResult(v)
	err = s.nav.OwnedWrite(finish, v.ID, func(tx *acpnav.OwnedTx) error {
		if deferredImport {
			if err := tx.SetControlRecord("conversation/"+v.ID, storedRecord{Record: v.Record, ParentID: v.ParentID, RootID: v.RootID, OriginID: v.OriginID}); err != nil {
				return err
			}
		} else if err := saveOpenProjection(tx, v, opened, true, commands); err != nil {
			return err
		}
		if applyErr != nil {
			r.rejection = ownedError("AGENT_REJECTED", s.redactError(applyErr).Error())
		} else if err := tx.SetControlRecord("ownedCLIConfig/"+v.ID+"/"+command.CommandID, out); err != nil {
			return err
		}
		head, _, err := tx.HeadPage(0, 1)
		if err != nil {
			return err
		}
		return r.save(tx, head)
	})
	if err != nil {
		return nil, err
	}
	return out, applyErr
}

func cliConfigResult(v View) map[string]any {
	return map[string]any{"conversationId": v.ID, "configOptions": json.RawMessage(v.ConfigOptions), "modes": json.RawMessage(v.Modes)}
}

// restoreCLIConfig applies the same strict saved selections as native control
// on a cold continuation. Call after owned replay has drained and before
// publishing the restored configuration. A partially applied batch forces a
// fresh load on the next attempt.
func (d *OwnedSessions) restoreCLIConfig(ctx context.Context, v *View, caller string) (err error) {
	s := d.s
	defer func() {
		if err != nil {
			if cache, ok := s.agent.(interface{ InvalidateSessionConfiguration(string, string) }); ok {
				cache.InvalidateSessionConfiguration(v.AgentServer, v.SessionID)
			}
		}
	}()
	saved, _, err := savedConfiguration(v.Metadata)
	if err != nil {
		return err
	}
	if saved.Mode != "" && configSetsCategory(v.ConfigOptions, saved.Config, "mode") {
		saved.Mode = ""
	}
	if err = s.checkRestoreEscalation(ctx, *v, saved, caller, s.owned.g); err != nil {
		return err
	}
	loaded := *v
	guard := func(string) error {
		if s.provenPromptCaller(ctx, caller, loaded, s.owned.g) {
			return nil
		}
		return promptEscalationError(loaded, "restoring")
	}
	return s.applyConfigWithPersistence(ctx, v, saved, guard, s.owned.g, false)
}

func (d *OwnedSessions) cliConfigAuthority(ctx context.Context, v View, a Args, caller string) (bool, error) {
	if !stillOwnsCaller(ctx) {
		caller = ""
	}
	refs := []View{v}
	if id := authorityID(v); id != "" {
		if ref, err := d.s.view(ctx, id, d.s.owned.g); err == nil {
			refs = append(refs, ref)
		}
	}
	if err := d.s.checkConfigEscalation(a, caller, false, v, refs); err != nil {
		return false, err
	}
	if len(v.ConfigOptions) > 0 || len(v.Modes) > 0 {
		if err := d.s.checkConfigEscalation(a, caller, true, v, refs); err != nil {
			return false, err
		}
	}
	return d.s.provenDangerousCaller(caller, refs...), nil
}

func (d *OwnedSessions) publishCLIConfig(ctx context.Context, v View) error {
	var opened methods.ConversationOpenResult
	if err := d.s.nav.ReadControlState(ctx, "ownedOpen/"+v.ID, &opened); err != nil {
		return err
	}
	if opened.Binding == nil || opened.Binding.SessionID != v.SessionID {
		return ownedError("STALE_REVISION", "Agent session changed")
	}
	var commands []methods.ConversationAvailableCommand
	if err := d.s.nav.ReadControlState(ctx, "ownedCommands/"+v.ID, &commands); err != nil {
		return err
	}
	return d.s.nav.OwnedWrite(ctx, v.ID, func(tx *acpnav.OwnedTx) error { return saveOpenProjection(tx, v, opened, true, commands) })
}

// Keep a config-only operation on a live pre-adoption session under both
// the conversation lock and the agent's new/load reservation.
func (d *OwnedSessions) reserveLiveCLIConfig(ctx context.Context, v View, live bool) (context.Context, func(), error) {
	provider, ok := d.s.agent.(interface {
		PinLiveCLIConfig(context.Context, string, string, string) (context.Context, bool)
	})
	if !live || !ok {
		return ctx, nil, nil
	}
	binding, rev, err := d.s.nav.OwnedImportBinding(ctx, v.ID)
	if err != nil || binding != nil || rev != 0 {
		return ctx, nil, err
	}
	release, err := d.reserveAgent(ctx, v.AgentServer)
	if err != nil {
		return ctx, nil, err
	}
	pinned, verified := provider.PinLiveCLIConfig(ctx, v.AgentServer, v.SessionID, v.ID)
	if !verified {
		release()
		return ctx, nil, nil
	}
	if err = d.s.nav.CheckUnimportedBinding(ctx, v.ID, v.AgentServer, v.SessionID); err != nil {
		release()
		return ctx, nil, err
	}
	return pinned, release, nil
}
