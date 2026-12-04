package handler

import (
	"fmt"

	"github.com/mitchellh/mapstructure"
	pkgerrors "github.com/pkg/errors"

	"github.com/appleton/camber/pkg/camber-helper/internal/handler/acpproxy"
)

type ClientCapabilitiesConfig struct {
	// MCPOAuthDeepLink reports that the client registered the camber:// URL
	// scheme with the OS and forwards camber://oauth/callback redirects to
	// the helper via camber/mcpOAuthCallback (the desktop app).
	MCPOAuthDeepLink bool `json:"mcpOAuthDeepLink"`

	// Allow clients to add capabilities without requiring synchronized helper
	// releases.
	_ struct{} `json:"-" additionalProperties:"true"`
}

// Config is the configuration that can be specified in initialize calls.
type Config struct {
	AssistantHost        string                                `json:"assistantHost"`
	AssistantEnvironment string                                `json:"assistantEnvironment"`
	ClientCapabilities   ClientCapabilitiesConfig              `json:"clientCapabilities,omitempty"`
	SessionID            string                                `json:"sessionId"`
	ACPAgentServers      map[string]acpproxy.AgentServerConfig `json:"agentServers,omitempty"`
}

func fromInitializationOptions(initOptions any) (*Config, error) {
	conf := Config{}

	// TODO eventually this should be an error
	if initOptions != nil {
		params, ok := initOptions.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("Initialize.initializationOptions was not a map: %T", initOptions)
		}
		err := decodeConfig(params, &conf)
		if err != nil {
			return nil, err
		}
	}

	return &conf, nil
}

func decodeConfig(input any, targetPtr any) error {
	config := &mapstructure.DecoderConfig{
		Result:               targetPtr,
		TagName:              "json",
		IgnoreUntaggedFields: true,
	}

	dec, err := mapstructure.NewDecoder(config)

	if err != nil {
		return pkgerrors.Wrap(err, "failed to create decoder config")
	}
	return pkgerrors.WithStack(dec.Decode(input))
}
