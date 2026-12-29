package handler

import (
	"context"
	"github.com/tliron/glsp"

	"github.com/appleton/amber/pkg/common/identity"
)

// Each transport negotiates the spelling once; deliver one notification per
// event, so aliases cannot duplicate prompts, subscriptions, or approvals.
func (h *AmberHandler) compatContext(original *glsp.Context) *glsp.Context {
	req := *original
	req.Method = identity.Method(req.Method)
	req.Params = identity.JSON(req.Params)
	if notify := req.Notify; notify != nil {
		req.Notify = func(ctx context.Context, method string, params any) error {
			if h.legacyPrimary.Load() {
				method = identity.LegacyMethod(method)
			}
			return notify(ctx, method, identity.ForPeer(params, h.legacyPrimary.Load()))
		}
	}
	if call := req.Call; call != nil {
		req.Call = func(ctx context.Context, method string, params, result any) error {
			if h.legacyPrimary.Load() {
				method = identity.LegacyMethod(method)
			}
			return call(ctx, method, identity.ForPeer(params, h.legacyPrimary.Load()), result)
		}
	}
	return &req
}
