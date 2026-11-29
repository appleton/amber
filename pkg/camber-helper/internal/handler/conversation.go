package handler

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/tliron/glsp"

	"github.com/appleton/camber/pkg/camber-helper/internal/gopls/gotoolsinternal/jsonrpc2"
	"github.com/appleton/camber/pkg/camber-helper/internal/handler/acpnav"
	"github.com/appleton/camber/pkg/camber-helper/methods"
)

// OwnedSessionDriver is implemented by the helper-side control service.
type OwnedSessionDriver interface {
	OwnedSend(context.Context, *methods.ConversationSend) (methods.ConversationAck, error)
	OwnedCancel(context.Context, *methods.ConversationCancel) (methods.ConversationAck, error)
	OwnedRespond(context.Context, *methods.ConversationRespond) (methods.ConversationAck, error)
	RecoverOwned(context.Context) error
	SeedOwned(ctx context.Context, id, agent, cwd string) error
}

// OwnedStreams tracks subscriptions by connection origin. Stage starts its
// worker only after the matching subscribe reply has been written. Stop waits
// for that subscription's last write before returning.
type OwnedStreams interface {
	Stage(origin, requestID, subscriptionID string, worker func(context.Context, func(method string, params any) error) error) error
	Stop(origin, subscriptionID string)
}

// ServeOptions selects the standalone listener instead of desktop remote
// access. Streams belongs to this listener; each socket has a distinct origin.
type ServeOptions struct {
	StateDir  string
	Port      int
	WebOrigin string
	Token     string
	SeedID    string
	Agent     string
	Workspace string
	Streams   OwnedStreams
}

func setupConversation(h *CamberHandler) {
	registerExtensionMethod(h, JSONRPCOperation{
		Method:      methods.ConversationListMethod,
		Description: "Lists server-owned conversations.",
	}, conversationRPC(h, methods.ConversationListMethod, h.conversationList))
	registerExtensionMethod(h, JSONRPCOperation{
		Method:      methods.ConversationSubscribeMethod,
		Description: "Subscribes after an exclusive sequence and returns the first page.",
	}, conversationRPC(h, methods.ConversationSubscribeMethod, h.conversationSubscribe))
	registerExtensionMethod(h, JSONRPCOperation{
		Method:      methods.ConversationUnsubscribeMethod,
		Description: "Stops an owned subscription on this connection.",
	}, conversationRPC(h, methods.ConversationUnsubscribeMethod, h.conversationUnsubscribe))
	registerExtensionMethodNoDeadline(h, JSONRPCOperation{
		Method:      methods.ConversationSendMethod,
		Description: "Submits an idempotent user message.",
	}, conversationRPC(h, methods.ConversationSendMethod, driverCommand(h, OwnedSessionDriver.OwnedSend)))
	registerExtensionMethodNoDeadline(h, JSONRPCOperation{
		Method:      methods.ConversationCancelMethod,
		Description: "Requests cancellation of a specific turn.",
	}, conversationRPC(h, methods.ConversationCancelMethod, driverCommand(h, OwnedSessionDriver.OwnedCancel)))
	registerExtensionMethodNoDeadline(h, JSONRPCOperation{
		Method:      methods.ConversationRespondMethod,
		Description: "Answers a pending approval by request sequence.",
	}, conversationRPC(h, methods.ConversationRespondMethod, driverCommand(h, OwnedSessionDriver.OwnedRespond)))
	publishClientSideTypes(h, methods.ConversationDidAppendMethod, methods.ConversationDelivery{}, "Delivers the next durable conversation event to its subscriber.")
}

// Owned commands share a strict schema across all clients, including production
// standalone connections where the legacy helper normally skips Huma validation.
func conversationRPC[In, Out any](h *CamberHandler, method string, run func(context.Context, *In, *glsp.Context) (Out, error)) func(context.Context, *In, *glsp.Context) (Out, error) {
	return func(ctx context.Context, p *In, req *glsp.Context) (Out, error) {
		var zero Out
		if h.serveOptions == nil || h.ownedDriver == nil || h.serveOptions.Streams == nil {
			return zero, &jsonrpc2.WireError{Code: -32601, Message: "server-owned conversations are unavailable"}
		}
		var input any
		if err := json.Unmarshal(req.Params, &input); err != nil {
			return zero, &jsonrpc2.WireError{Code: -32602, Message: "expected JSON params"}
		}
		spec := h.OpenAPI().OpenAPI()
		schema := spec.Paths["/"+method].Post.RequestBody.Content["application/json"].Schema
		var validation huma.ValidateResult
		huma.Validate(spec.Components.Schemas, schema, &huma.PathBuffer{}, huma.ModeWriteToServer, input, &validation)
		if len(validation.Errors) > 0 {
			return zero, &jsonrpc2.WireError{Code: -32602, Message: validation.Errors[0].Error()}
		}
		return run(ctx, p, req)
	}
}

func driverCommand[In any](h *CamberHandler, command func(OwnedSessionDriver, context.Context, *In) (methods.ConversationAck, error)) func(context.Context, *In, *glsp.Context) (methods.ConversationAck, error) {
	return func(ctx context.Context, p *In, _ *glsp.Context) (methods.ConversationAck, error) {
		return command(h.ownedDriver, ctx, p)
	}
}

func (h *CamberHandler) conversationList(ctx context.Context, _ *methods.ConversationEmpty, _ *glsp.Context) (methods.ConversationListResult, error) {
	summaries, err := h.acpNavHandler.OwnedList(ctx)
	return methods.ConversationListResult{Conversations: summaries}, err
}

func (h *CamberHandler) conversationSubscribe(ctx context.Context, p *methods.ConversationSubscribe, req *glsp.Context) (methods.ConversationSubscription, error) {
	head, events, err := h.acpNavHandler.OwnedHeadPage(ctx, p.ConversationID, p.AfterSeq, methods.ConversationPageSize)
	if err != nil {
		return methods.ConversationSubscription{}, conversationReadError(err)
	}
	cursor := p.AfterSeq
	if len(events) > 0 {
		cursor = events[len(events)-1].Seq
	}
	worker := func(streamCtx context.Context, notify func(string, any) error) error {
		for {
			head, page, err := h.acpNavHandler.OwnedHeadPage(streamCtx, p.ConversationID, cursor, methods.ConversationPageSize)
			if err != nil {
				return err
			}
			for _, event := range page {
				if err := notify(methods.ConversationDidAppendMethod, methods.ConversationDelivery{SubscriptionID: p.SubscriptionID, Event: event}); err != nil {
					return err
				}
				cursor = event.Seq
			}
			if cursor == head {
				select {
				case <-streamCtx.Done():
					return streamCtx.Err()
				case <-time.After(50 * time.Millisecond):
				}
			}
		}
	}
	err = h.serveOptions.Streams.Stage(methods.ClientOriginFromContext(ctx), req.RequestID.String(), p.SubscriptionID, worker)
	return methods.ConversationSubscription{SubscriptionID: p.SubscriptionID, HeadSeq: head, Events: events}, err
}

func (h *CamberHandler) conversationUnsubscribe(ctx context.Context, p *methods.ConversationUnsubscribe, _ *glsp.Context) (methods.ConversationEmpty, error) {
	h.serveOptions.Streams.Stop(methods.ClientOriginFromContext(ctx), p.SubscriptionID)
	return methods.ConversationEmpty{}, nil
}

func conversationReadError(err error) error {
	var reason string
	switch {
	case errors.Is(err, acpnav.ErrOwnedNotFound):
		reason = methods.ConversationReasonNotFound
	case errors.Is(err, acpnav.ErrOwnedCursorAhead):
		reason = methods.ConversationReasonCursorAhead
	default:
		return err
	}
	wire := &jsonrpc2.WireError{Code: methods.ConversationErrorCode, Message: err.Error()}
	wire.SetError(map[string]string{"reason": reason})
	return wire
}
