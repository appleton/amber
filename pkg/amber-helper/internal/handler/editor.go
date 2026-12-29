package handler

import (
	"context"

	"github.com/tliron/glsp"

	"github.com/appleton/amber/pkg/amber-helper/internal/handler/neovim"
	"github.com/appleton/amber/pkg/amber-helper/methods"
)

func setupEditor(h *AmberHandler) {
	editor := neovim.NewManager()
	h.cleanupFns = append(h.cleanupFns, func() error {
		editor.CloseAll()
		return nil
	})
	registerExtensionMethod(h, JSONRPCOperation{Method: "amber/editor/neovimStatus", Description: "Check whether the workspace host has Neovim"}, func(_ context.Context, _ *struct{}, _ *glsp.Context) (methods.NeovimStatusOutput, error) {
		path, err := neovim.Executable()
		return methods.NeovimStatusOutput{Available: err == nil, Path: path}, nil
	})
	registerExtensionMethod(h, JSONRPCOperation{Method: "amber/editor/open", Description: "Open a helper-owned Neovim buffer"}, func(ctx context.Context, p *methods.NeovimOpenParams, _ *glsp.Context) (methods.NeovimOpenOutput, error) {
		return editor.Open(ctx, *p)
	})
	registerExtensionMethod(h, JSONRPCOperation{Method: "amber/editor/watch", Description: "Wait for the next Neovim buffer or view change"}, func(ctx context.Context, p *methods.NeovimWatchParams, _ *glsp.Context) (methods.NeovimWatchOutput, error) {
		state, err := editor.Watch(ctx, *p)
		return methods.NeovimWatchOutput{State: state}, err
	})
	registerExtensionMethod(h, JSONRPCOperation{Method: "amber/editor/action", Description: "Send input or save a Neovim file"}, func(ctx context.Context, p *methods.NeovimActionParams, _ *glsp.Context) (struct{}, error) {
		return struct{}{}, editor.Action(ctx, *p)
	})
	registerExtensionMethod(h, JSONRPCOperation{Method: "amber/editor/close", Description: "Close a helper-owned Neovim buffer"}, func(_ context.Context, p *methods.NeovimCloseParams, _ *glsp.Context) (struct{}, error) {
		editor.Close(p.ID)
		return struct{}{}, nil
	})
}
