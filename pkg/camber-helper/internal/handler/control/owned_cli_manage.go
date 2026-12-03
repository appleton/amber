package control

import (
	"context"
	"encoding/json"
	"slices"
	"sort"
	"strings"

	"github.com/appleton/camber/pkg/camber-helper/methods"
)

// Serialize the desktop's existing management actions with owned admission.
// Terminal callbacks need these same locks, so release before awaiting cancel.
func (d *OwnedSessions) cliManage(ctx context.Context, command string, raw json.RawMessage, caller string, action RegisteredAction) (any, error) {
	var a conversationActionArgs
	if err := decodeActionArgs(raw, &a); err != nil {
		return nil, err
	}
	s := d.s
	for {
		v, err := s.view(ctx, a.ConversationID)
		if err != nil {
			return nil, err
		}
		ids := []string{v.ID}
		if command == "chat.archive" {
			ids, err = d.archiveTargets(ctx, v)
			if err != nil {
				return nil, err
			}
		}
		releaseAll, err := s.lockCLITargets(ctx, ids)
		if err != nil {
			return nil, err
		}
		if command == "chat.archive" {
			current, err := d.archiveTargets(ctx, v)
			if err != nil {
				releaseAll()
				return nil, err
			}
			if !slices.Equal(current, ids) {
				releaseAll()
				continue
			}
		}
		// All irreversible operations and guarded cancellation use fresh facts.
		v, err = s.view(ctx, a.ConversationID)
		if err == nil {
			err = checkOwnedSource(ctx)
		}
		if err == nil && methods.ClientOriginFromContext(ctx) == "control" {
			switch command {
			case "chat.delete", "chat.archive", "chat.rename":
				if caller == "" || (caller != v.ID && caller != authorityID(v)) || !stillOwnsCaller(ctx) {
					err = ownedError("FORBIDDEN", "PERMISSION_ESCALATION: this action needs the caller token of the conversation, its parent or its origin")
				}
			}
		}
		if err == nil {
			err = s.checkPromptEscalation(ctx, v, caller, strings.TrimPrefix(command, "chat."))
		}
		if err != nil {
			releaseAll()
			return nil, err
		}
		var deletion *OwnedDeleteReceipt
		if err := s.nav.ReadControlState(ctx, "ownedDelete/"+a.ConversationID, &deletion); err != nil {
			releaseAll()
			return nil, err
		}
		if deletion != nil && deletion.Outcome == "pending" {
			releaseAll()
			return nil, ownedError("DELIVERY_UNKNOWN", "A delete is still unconfirmed")
		}
		if command == "chat.delete" {
			if err := s.checkDelete(ctx, v, a, caller, s.owned.g); err != nil {
				releaseAll()
				return nil, err
			}
		}
		activeID, turn := "", ""
		if command == "chat.archive" || command == "chat.delete" {
			for _, id := range ids {
				if current, ok := s.owned.live.Load(id); ok {
					activeID, turn = id, current.(*ownedTurn).id
					break
				}
			}
		}
		if activeID == "" {
			defer releaseAll()
			out, err := action.Run(ctx, s, raw, caller, s.owned.g)
			if err == nil && (command == "chat.archive" || command == "chat.delete") {
				d.mu.Lock()
				for _, id := range ids {
					delete(d.warm, id)
				}
				d.mu.Unlock()
				s.owned.captureMu.Lock()
				for key, owner := range s.owned.routes {
					if i := sort.SearchStrings(ids, owner); i < len(ids) && ids[i] == owner {
						delete(s.owned.routes, key)
					}
				}
				s.owned.captureMu.Unlock()
			}
			return out, err
		}
		releaseAll()
		_, err = d.CancelTurn(ctx, &methods.ConversationCancelTurn{ConversationCommand: cliCommand(activeID, command, ""), TurnID: turn, QueuePolicy: "drop"})
		if err != nil {
			return nil, err
		}
		wake, stop := s.nav.WatchOwnedAppends(activeID)
		for {
			bounds, err := d.cliBounds(ctx, activeID, turn)
			if err != nil {
				stop()
				return nil, err
			}
			if bounds.end != 0 {
				stop()
				break
			}
			select {
			case <-ctx.Done():
				stop()
				return nil, ctx.Err()
			case <-wake:
			}
		}
	}
}

func (s *Service) lockCLITargets(ctx context.Context, ids []string) (func(), error) {
	var releases []func()
	releaseAll := func() {
		for i := len(releases) - 1; i >= 0; i-- {
			releases[i]()
		}
	}
	for _, id := range ids {
		release, err := s.lockOwnedCommand(ctx, id, "chat.manage")
		if err != nil {
			releaseAll()
			return nil, err
		}
		releases = append(releases, release)
	}
	return releaseAll, nil
}

func (d *OwnedSessions) archiveTargets(ctx context.Context, root View) ([]string, error) {
	state, err := d.s.nav.List(ctx, &methods.ACPNavListParams{}, d.s.owned.g)
	if err != nil {
		return nil, err
	}
	children := make(map[string][]methods.ACPNavConversation)
	for _, c := range state.Conversations {
		// List already joins the effective control parent for every row.
		children[c.ParentID] = append(children[c.ParentID], c)
	}
	seen := map[string]bool{root.ID: true}
	queue := []string{root.ID}
	ids := []string{root.ID}
	for len(queue) > 0 {
		id := queue[0]
		queue = queue[1:]
		for _, child := range children[id] {
			if seen[child.ID] {
				continue
			}
			seen[child.ID] = true
			queue = append(queue, child.ID)
			if !child.Archived && ((root.WorkspacePath == chatWorkspacePath && child.WorkspacePath == chatWorkspacePath) || (root.WorkspacePath != chatWorkspacePath && child.WorkspacePath != chatWorkspacePath && child.Cwd == root.Cwd)) {
				ids = append(ids, child.ID)
			}
		}
	}
	sort.Strings(ids)
	return ids, nil
}
