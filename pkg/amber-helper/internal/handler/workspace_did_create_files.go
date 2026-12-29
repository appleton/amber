package handler

import (
	"context"

	"github.com/tliron/glsp"

	"github.com/appleton/amber/pkg/amber-helper/internal/lsptypes"
)

func (h *AmberHandler) OnWorkspaceDidCreateFiles(ctx context.Context, params lsptypes.CreateFilesParams, call glsp.CallFunc) {
}
