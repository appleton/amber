package handler

import (
	"context"

	"github.com/tliron/glsp"

	"github.com/appleton/amber/pkg/amber-helper/internal/lsptypes"
)

func (h *AmberHandler) OnWorkspaceDidRenameFiles(ctx context.Context, params lsptypes.RenameFilesParams, call glsp.CallFunc) {
}
