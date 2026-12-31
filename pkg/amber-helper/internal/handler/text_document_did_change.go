package handler

import (
	"context"

	"github.com/tliron/glsp"

	"github.com/appleton/amber/pkg/amber-helper/internal/events"
)

func (h *AmberHandler) OnTextDocumentDidChange(ctx context.Context, event events.TextDocumentDidChange, call glsp.CallFunc) {
}
