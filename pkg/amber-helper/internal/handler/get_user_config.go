package handler

import (
	"context"

	"github.com/tliron/glsp"

	"github.com/appleton/amber/pkg/amber-helper/methods"
)

// GetUserConfig retrieves the current user configuration
func (h *AmberHandler) GetUserConfig(
	ctx context.Context, params *methods.GetUserConfigParams, gCtx *glsp.Context,
) (*methods.GetUserConfigOutput, error) {
	return &methods.GetUserConfigOutput{
		SettingsFilePaths: []string{},
	}, nil
}
