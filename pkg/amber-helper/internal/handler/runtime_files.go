package handler

import (
	"context"

	"github.com/tliron/glsp"

	"github.com/appleton/amber/pkg/amber-helper/methods"
)

func (h *AmberHandler) runtimeFiles(ctx context.Context, req *methods.RuntimeFilesParams, gCtx *glsp.Context) (*methods.RuntimeFilesOutput, error) {
	return &methods.RuntimeFilesOutput{
		Files: []methods.RuntimeFiles{},
	}, nil
}
