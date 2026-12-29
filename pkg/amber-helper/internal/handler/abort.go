package handler

import (
	"context"

	"github.com/tliron/glsp"

	"github.com/appleton/amber/pkg/amber-helper/methods"
)

// Abort acknowledges the compatibility RPC. In-flight RPCs use $/cancelRequest.
func (h *AmberHandler) Abort(context.Context, *methods.AbortParams, *glsp.Context) (*methods.AbortOutput, error) {
	return &methods.AbortOutput{}, nil
}
