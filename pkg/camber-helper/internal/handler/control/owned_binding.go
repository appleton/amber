package control

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	acpsdk "github.com/coder/acp-go-sdk"

	"github.com/appleton/camber/pkg/camber-helper/internal/handler/acpproxy"
	"github.com/appleton/camber/pkg/camber-helper/methods"
)

// Construct the initial sessionConfig nav projection in the same shape as
// persistSessionConfig so CreateOwnedSeed can commit it with the binding.
func setOwnedSeedConfig(v *View) error {
	if len(v.ConfigOptions) == 0 && len(v.Modes) == 0 {
		return nil
	}
	selections := make(map[string]any)
	for _, option := range parseOptions(v.ConfigOptions) {
		switch value := option.Current.(type) {
		case string, bool:
			selections[option.ID] = value
		}
	}
	syncLegacyMode(v)
	var mode struct {
		Current any `json:"currentModeId"`
	}
	_ = json.Unmarshal(v.Modes, &mode)
	raw, err := json.Marshal(map[string]any{
		"sessionConfig": map[string]any{"selections": selections, "modeId": mode.Current},
	})
	v.Metadata = raw
	return err
}

// A seed has no nav row until the response identity has been checked. Omit
// the legacy conversation-ID meta which lets NewSession bind before returning.
func (s *Service) openOwnedSeed(ctx context.Context, v *View) error {
	out, err := s.agent.NewSession(ctx, &methods.ACPNewSessionParams{
		ACPAgentServerParams: methods.ACPAgentServerParams{AgentServer: v.AgentServer},
		NewSessionRequest:    acpsdk.NewSessionRequest{Cwd: v.Cwd, McpServers: []acpsdk.McpServer{}},
	}, s.owned.g)
	if err != nil {
		return err
	}
	v.SessionID = string(out.SessionId)
	if v.SessionID == "" {
		return errors.New("new agent session has no session ID")
	}
	v.ConfigOptions, v.Modes = captureConfig(out)
	return nil
}

// Called with captureMu held. A verified restore may reinstall the same
// owner, including after helper restart, but never replace a different owner.
func (d *ownedDriver) bindLocked(v View) error {
	key := sessionKey{v.AgentServer, v.SessionID}
	if owner := d.routes[key]; owner != "" && owner != v.ID {
		return fmt.Errorf("agent session already belongs to %q", owner)
	}
	if d.routes == nil {
		d.routes = make(map[sessionKey]string)
	}
	d.routes[key] = v.ID
	return nil
}

type ownedGenerationSource interface {
	OwnedGeneration(string) (*acpproxy.OwnedCaptureGeneration, error)
}

func (s *Service) ownedGeneration(agent string) (*acpproxy.OwnedCaptureGeneration, error) {
	if source, ok := s.agent.(ownedGenerationSource); ok {
		return source.OwnedGeneration(agent)
	}
	// In-process agents without a subprocess lifecycle.
	return &acpproxy.OwnedCaptureGeneration{}, nil
}

// restoreOwnedBinding re-establishes the live route only after the cold
// session has been restored. Call before opening permissions or dispatching.
func (s *Service) restoreOwnedBinding(ctx context.Context, v *View) error {
	d := &s.owned
	d.captureMu.Lock()
	_, seeding := d.staging[v.AgentServer]
	d.captureMu.Unlock()
	if seeding {
		return errors.New("agent has a seed in progress")
	}
	if err := s.initialize(ctx, v.AgentServer, s.owned.g); err != nil {
		return err
	}
	gen, err := s.ownedGeneration(v.AgentServer)
	if err != nil {
		return err
	}
	// A new process may already have cached a configuration for a reused
	// session ID. Only a route confirmed on this process permits a warm send.
	if _, tracked := s.agent.(ownedGenerationSource); tracked && !gen.Owns(v.SessionID, v.ID) {
		err = s.restoreSession(ctx, v, "", d.g)
	} else {
		err = s.restoreIfCold(ctx, v, "", d.g)
	}
	if err != nil {
		return err
	}
	return gen.Bind(v.SessionID, v.ID, func() error {
		d := &s.owned
		d.captureMu.Lock()
		defer d.captureMu.Unlock()
		if d.staging[v.AgentServer] != nil {
			return errors.New("agent has a seed in progress")
		}
		return d.bindLocked(*v)
	})
}
