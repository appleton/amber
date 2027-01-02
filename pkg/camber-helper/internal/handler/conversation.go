package handler

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/google/uuid"
	"github.com/tliron/glsp"

	"github.com/appleton/camber/pkg/camber-helper/internal/gopls/gotoolsinternal/jsonrpc2"
	"github.com/appleton/camber/pkg/camber-helper/internal/handler/acpnav"
	"github.com/appleton/camber/pkg/camber-helper/internal/handler/acpproxy"
	"github.com/appleton/camber/pkg/camber-helper/internal/handler/control"
	"github.com/appleton/camber/pkg/camber-helper/internal/handler/ownedwriter"
	"github.com/appleton/camber/pkg/camber-helper/internal/handler/remoteaccess"
	"github.com/appleton/camber/pkg/camber-helper/methods"
)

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
	TerminalShell string
	TerminalXDG   map[string]string
	Daemon        bool
	Tailscale     bool
	ListenIP      string
	AgentConfig   string
	StateDir      string
	Port          int
	WebOrigin     string
	Token         string
	SeedID        string
	Agent         string
	Workspace     string
	Streams       OwnedStreams
}

func setupConversation(h *CamberHandler) {
	h.registerSchema(methods.RegisterConversationV2Schemas)
	h.registerSchema(methods.RegisterWorkspaceSchemas)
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
	}, conversationRPC(h, methods.ConversationSendMethod, driverCommand(h.controlHandler.OwnedSend)))
	registerExtensionMethodNoDeadline(h, JSONRPCOperation{
		Method:      methods.ConversationCancelMethod,
		Description: "Requests cancellation of a specific turn.",
	}, conversationRPC(h, methods.ConversationCancelMethod, driverCommand(h.controlHandler.OwnedCancel)))
	registerExtensionMethodNoDeadline(h, JSONRPCOperation{
		Method:      methods.ConversationRespondMethod,
		Description: "Answers a pending approval by request sequence.",
	}, conversationRPC(h, methods.ConversationRespondMethod, driverCommand(h.controlHandler.OwnedRespond)))
	publishClientSideTypes(h, methods.ConversationDidAppendMethod, methods.ConversationDelivery{}, "Delivers the next durable conversation event to its subscriber.")
}

// Owned commands share a strict schema across all clients, including production
// standalone connections where the legacy helper normally skips Huma validation.
func conversationRPC[In, Out any](h *CamberHandler, method string, run func(context.Context, *In, *glsp.Context) (Out, error)) func(context.Context, *In, *glsp.Context) (Out, error) {
	return func(ctx context.Context, p *In, req *glsp.Context) (Out, error) {
		var zero Out
		if h.serveOptions == nil || h.serveOptions.Streams == nil {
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

func driverCommand[In any](command func(context.Context, *In) (methods.ConversationAck, error)) func(context.Context, *In, *glsp.Context) (methods.ConversationAck, error) {
	return func(ctx context.Context, p *In, _ *glsp.Context) (methods.ConversationAck, error) {
		return command(ctx, p)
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
		wake, stop := h.acpNavHandler.WatchOwnedAppends(p.ConversationID)
		defer stop()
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
				case <-wake:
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
	case errors.Is(acpnav.OwnedStorageError(err), acpnav.ErrOwnedStorageFull):
		reason = methods.ConversationReasonStorageFull
	case errors.Is(err, acpnav.ErrOwnedNotFound):
		reason = methods.ConversationReasonNotFound
	case errors.Is(err, acpnav.ErrOwnedImportBusy):
		reason = methods.ConversationReasonBusy
	case errors.Is(err, acpnav.ErrOwnedImportStale):
		reason = methods.ConversationReasonStaleRevision
	case errors.Is(err, acpnav.ErrOwnedBindingConflict):
		reason = methods.ConversationReasonIDConflict
	case errors.Is(err, acpnav.ErrOwnedCursorAhead):
		reason = methods.ConversationReasonCursorAhead
	default:
		return err
	}
	wire := &jsonrpc2.WireError{Code: methods.ConversationErrorCode, Message: err.Error()}
	wire.SetError(methods.ConversationErrorData{Reason: reason})
	return wire
}

type desktopStreams interface {
	EndpointContext(string) context.Context
	SubscriptionContext(string, string) context.Context
	StageV2(string, string, string, remoteaccess.OwnedStreamWorker, ...methods.ConversationEventV2) error
	Activate(string, string) error
	Stop(string, string)
}

func conversationError(reason string) error {
	e := &jsonrpc2.WireError{Code: methods.ConversationErrorCode, Message: reason}
	e.SetError(methods.ConversationErrorData{Reason: reason})
	return e
}

func decodeDesktop[T any](raw json.RawMessage) (T, error) {
	p, err := methods.DecodeConversationV2[T](raw)
	if err != nil {
		return p, &jsonrpc2.WireError{Code: -32602, Message: err.Error()}
	}
	return p, nil
}

func (h *CamberHandler) handleDesktopConversation(ctx context.Context, m *desktopConversations, req *glsp.Context, origin string) (bool, any, error) {
	// Only the native primary control dispatcher can assert CLI origin.
	if req.Method == methods.ControlDispatchMethod {
		if origin != methods.PrimaryClientOrigin {
			return true, nil, conversationError(methods.ConversationReasonForbidden)
		}
		var p methods.ControlDispatchParams
		if err := json.Unmarshal(req.Params, &p); err != nil {
			return true, nil, primaryInvalid()
		}
		var a control.Args
		if len(p.Args) > 0 && json.Unmarshal(p.Args, &a) != nil {
			return true, nil, primaryInvalid()
		}
		source, err := h.commandSource(ctx, methods.ControlDispatchMethod, req.Params, a.ConversationID, origin, "control", m.instance)
		if err != nil {
			return true, nil, err
		}
		forward := ownedwriter.Request{Method: methods.ControlDispatchMethod, Source: source, Params: req.Params}
		result, err := m.writer.Call(ctx, forward)
		if err == nil && expectedHostMethod(p.Command) != "" {
			result, err = m.completeCLIHostCall(ctx, req, forward, p.Command, result)
		}
		return true, result, err
	}
	if req.Method == methods.ACPNavRemoveProjectMethod {
		if origin != methods.PrimaryClientOrigin && !strings.HasPrefix(origin, "remote:") {
			return true, nil, conversationError(methods.ConversationReasonForbidden)
		}
		p, err := decodeDesktop[methods.ACPNavRemoveProjectParams](req.Params)
		if err != nil {
			return true, nil, err
		}
		if origin == methods.PrimaryClientOrigin {
			if pending, ok := m.projectRemovals.LoadAndDelete(p.Path); ok {
				result, err := m.writer.Call(ctx, *pending.(*ownedwriter.Request))
				return true, result, err
			}
		}
		src := h.globalSource(ctx, origin, "navigation", m.instance, "")
		result, err := m.writer.Call(ctx, ownedwriter.Request{Source: src, Method: req.Method, Params: req.Params})
		return true, result, err
	}
	if req.Method == methods.ACPReadQuotaMethod || ownedAgentSettingMethod(req.Method) {
		if origin != methods.PrimaryClientOrigin && !strings.HasPrefix(origin, "remote:") {
			return true, nil, conversationError(methods.ConversationReasonForbidden)
		}
		src, err := h.commandSource(ctx, req.Method, req.Params, "", origin, "settings", m.instance)
		if err != nil {
			return true, nil, err
		}
		raw, err := m.writer.Call(ctx, ownedwriter.Request{Source: src, Method: req.Method, Params: req.Params})
		return true, raw, err
	}
	if !strings.HasPrefix(req.Method, "camber/conversation/") {
		return false, nil, nil
	}
	var streams desktopStreams
	var principal string
	switch {
	case strings.HasPrefix(origin, "window/"):
		streams = m.primary
		principal = "desktop"
	case strings.HasPrefix(origin, "remote:"):
		streams = m.paired
		principal = "paired"
	default:
		return true, nil, conversationError(methods.ConversationReasonForbidden)
	}
	switch req.Method {
	case methods.ConversationOverviewMethod:
		p, err := decodeDesktop[methods.ConversationOverview](req.Params)
		if err != nil {
			return true, nil, err
		}
		// The first page has no requested revision. A card can settle while
		// enriching its DB snapshot with live agent state. Read a fresh page
		// in that case, retaining the revision fence on every returned page.
		// A continuation is pinned to its original revision and cannot restart.
		for attempt := 0; ; attempt++ {
			overview, err := h.acpNavHandler.OwnedOverview(ctx, p.Cursor, nil)
			if err != nil {
				return true, nil, conversationReadError(err)
			}
			for i := range overview.Pending {
				card := &overview.Pending[i]
				if card.Approval.Elicitation == nil || card.Approval.Elicitation.Mode != methods.ElicitationModeURL {
					continue
				}
				source, err := h.commandSource(ctx, ownedElicitationURLMethod, nil, card.ConversationID, origin, principal, m.instance)
				if err != nil {
					return true, nil, err
				}
				params, _ := json.Marshal(ownedElicitationURL{card.ConversationID, card.RequestSeq})
				raw, err := m.writer.Call(ctx, ownedwriter.Request{Source: source, Method: ownedElicitationURLMethod, Params: params})
				if err != nil {
					return true, nil, err
				}
				if err = json.Unmarshal(raw, &card.Approval.Elicitation.URL); err != nil {
					return true, nil, err
				}
			}
			for _, agent := range slices.Sorted(maps.Keys(h.activeACPAgentServers(ctx))) {
				params, _ := json.Marshal(methods.ConversationAgentState{AgentServer: agent})
				source, err := h.commandSource(ctx, methods.ConversationAgentStateMethod, params, "", origin, principal, m.instance)
				if err != nil {
					return true, nil, err
				}
				raw, err := m.writer.Call(ctx, ownedwriter.Request{Source: source, Method: methods.ConversationAgentStateMethod, Params: params})
				if err != nil {
					return true, nil, err
				}
				var a methods.ConversationAgentStateResult
				if err = json.Unmarshal(raw, &a); err != nil {
					return true, nil, err
				}
				overview.AgentStates = append(overview.AgentStates, a)
			}
			revision, err := h.acpNavHandler.OwnedOverviewRevision(ctx)
			if err != nil || revision == overview.Revision {
				return true, overview, err
			}
			if p.Cursor != nil || attempt == 3 {
				return true, nil, conversationError(methods.ConversationReasonStaleRevision)
			}
		}
	case methods.ConversationReadPreviewsMethod:
		p, err := decodeDesktop[methods.ConversationReadPreviews](req.Params)
		if err != nil {
			return true, nil, err
		}
		previews, err := h.acpNavHandler.ReadConversationPreviews(ctx, p.ConversationIDs)
		return true, previews, conversationReadError(err)
	case methods.ConversationReadSubagentMethod:
		p, err := decodeDesktop[methods.ConversationReadSubagent](req.Params)
		if err != nil {
			return true, nil, err
		}
		parent, err := h.acpNavHandler.ControlConversation(ctx, p.ConversationID)
		if err != nil || parent.SessionID == "" {
			return true, nil, conversationError(methods.ConversationReasonNotFound)
		}
		readCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
		defer cancel()
		cfg := h.activeACPAgentServers(readCtx)[parent.AgentServer]
		updates, next, err := acpproxy.ReadCodexSubagent(readCtx, cfg, parent.SessionID, p.ThreadID, p.Cursor)
		if err != nil {
			return true, nil, conversationReadError(err)
		}
		page, err := subagentHistoryPage(updates, next, p.KnownRevision)
		return true, page, err
	case methods.ConversationReadTurnsMethod:
		p, err := decodeDesktop[methods.ConversationReadTurns](req.Params)
		if err != nil {
			return true, nil, err
		}
		if p.StoreID != m.capability.StoreID {
			return true, nil, conversationError(methods.ConversationReasonStaleRevision)
		}
		if _, err := h.acpNavHandler.ControlConversation(ctx, p.ConversationID); err != nil {
			return true, nil, conversationError(methods.ConversationReasonNotFound)
		}
		page, err := h.acpNavHandler.ReadOwnedTurns(ctx, p)
		if err == nil {
			if _, err := h.acpNavHandler.ControlConversation(ctx, p.ConversationID); err != nil {
				return true, nil, conversationError(methods.ConversationReasonNotFound)
			}
		}
		return true, page, conversationReadError(err)
	case methods.ConversationSubscribeV2Method:
		p, err := decodeDesktop[methods.ConversationSubscribeV2](req.Params)
		if err != nil {
			return true, nil, err
		}
		if p.StoreID != m.capability.StoreID {
			return true, nil, conversationError(methods.ConversationReasonStaleRevision)
		}
		if _, err := h.acpNavHandler.ControlConversation(ctx, p.ConversationID); err != nil {
			return true, nil, conversationError(methods.ConversationReasonNotFound)
		}
		result, err := h.subscribeDesktop(ctx, p, streams, origin, req.RequestID.String())
		return true, result, err
	case methods.ConversationSetPresenceMethod:
		p, err := decodeDesktop[methods.ConversationSetPresence](req.Params)
		if err != nil {
			return true, nil, err
		}
		claim, ok := m.claims.Load(streams.SubscriptionContext(origin, p.SubscriptionID))
		if !ok {
			return true, methods.ConversationEmpty{}, nil
		}
		c := claim.(*desktopClaim)
		c.mu.Lock()
		defer c.mu.Unlock()
		if c.ctx.Err() != nil {
			return true, methods.ConversationEmpty{}, nil
		}
		c.visible, c.focused = p.Visible, p.Focused
		return true, methods.ConversationEmpty{}, c.publish(ctx, p.Visible)
	case methods.ConversationActivateSubscriptionMethod:
		p, err := decodeDesktop[methods.ConversationActivateSubscription](req.Params)
		if err == nil {
			err = streams.Activate(origin, p.SubscriptionID)
		}
		return true, methods.ConversationEmpty{}, err
	case methods.ConversationUnsubscribeMethod:
		p, err := decodeDesktop[methods.ConversationUnsubscribe](req.Params)
		if err == nil {
			streams.Stop(origin, p.SubscriptionID)
		}
		return true, methods.ConversationEmpty{}, err
	default:
		writerParams := req.Params
		id, err := prepareWriterParams(req.Method, &writerParams)
		if err != nil {
			return true, nil, err
		}
		source, err := h.commandSource(ctx, req.Method, req.Params, id, origin, principal, m.instance)
		if err != nil {
			return true, nil, err
		}
		lifetime := streams.EndpointContext(origin)
		if lifetime == nil || lifetime.Err() != nil {
			return true, nil, conversationError(methods.ConversationReasonNotFound)
		}
		e := h.ownedEndpoint(m, lifetime, source)
		source.Endpoint = e.identity
		if req.Method == methods.ConversationAgentAuthenticateMethod {
			source.Endpoint += "/auth/" + uuid.NewString()
			result, err := h.authenticateFromEndpoint(ctx, lifetime, m, origin, ownedwriter.Request{Source: source, Method: req.Method, Params: req.Params})
			if h.daemon && errors.Is(err, context.DeadlineExceeded) {
				return true, nil, errors.New("agent sign-in timed out. Complete the provider login on the server as the daemon user, then check login again")
			}
			return true, result, err
		}
		result, err := m.writer.Call(ctx, ownedwriter.Request{Source: source, Method: req.Method, Params: writerParams})
		if err == nil && req.Method == methods.ConversationDebugSetCaptureMethod {
			e.watch.Do(func() { go h.watchDebug(m, lifetime, origin, source) })
		}
		return true, result, err
	}
}

// prepareWriterParams validates the command and returns the conversation to authorize.
func prepareWriterParams(method string, params *json.RawMessage) (string, error) {
	raw := *params
	switch method {
	case methods.ConversationDebugSetCaptureMethod, methods.ConversationDebugReadMethod, methods.ConversationDebugClearMethod, methods.ConversationAgentStateMethod, methods.ConversationAgentRefreshConfigMethod, methods.ConversationAgentHistoryMethod, methods.ConversationAgentAuthenticateMethod, methods.ConversationAgentLogoutMethod, methods.ConversationAgentRestartMethod:
		return "", nil
	case methods.ConversationUpdateQueueMethod:
		p, err := decodeDesktop[methods.ConversationUpdateQueue](raw)
		return p.ConversationID, err
	case methods.ConversationRetryMethod:
		p, err := decodeDesktop[methods.ConversationRetry](raw)
		return p.ConversationID, err
	case methods.ConversationConfigureMethod:
		p, err := decodeDesktop[methods.ConversationConfigure](raw)
		return p.ConversationID, err
	case methods.ConversationGoalActionMethod:
		p, err := decodeDesktop[methods.ConversationGoalAction](raw)
		return p.ConversationID, err
	case methods.ConversationMarkReadMethod:
		p, err := decodeDesktop[methods.ConversationMarkRead](raw)
		return p.ConversationID, err
	case methods.ConversationMCPChangeMethod:
		p, err := decodeDesktop[methods.ConversationMCPChange](raw)
		return p.ConversationID, err
	case methods.ConversationMCPSettingsMethod:
		p, err := decodeDesktop[methods.ConversationMCPSettings](raw)
		return p.ConversationID, err
	case methods.ConversationBeginUploadMethod:
		p, err := decodeDesktop[methods.ConversationBeginUpload](raw)
		return p.ConversationID, err
	case methods.ConversationWriteUploadMethod:
		p, err := decodeDesktop[methods.ConversationWriteUpload](raw)
		return p.ConversationID, err
	case methods.ConversationFinishUploadMethod:
		p, err := decodeDesktop[methods.ConversationFinishUpload](raw)
		return p.ConversationID, err
	case methods.ConversationReadPayloadMethod:
		p, err := decodeDesktop[methods.ConversationReadPayload](raw)
		if err == nil && p.SubscriptionID != "" {
			// The endpoint tracks delivery progress. Its elected writer may
			// still validate storage reads against the older strict schema.
			p.SubscriptionID = ""
			*params, err = json.Marshal(p)
		}
		return p.ConversationID, err
	case methods.ConversationManageMethod:
		p, err := decodeDesktop[methods.ConversationManage](raw)
		return p.ConversationID, err
	case methods.ConversationRenameMethod:
		p, err := decodeDesktop[methods.ConversationRename](raw)
		return p.ConversationID, err
	case methods.ConversationOpenMethod:
		p, err := decodeDesktop[methods.ConversationOpen](raw)
		return p.ConversationID, err
	case methods.ConversationStageHandoffMethod:
		p, err := decodeDesktop[methods.ConversationStageHandoff](raw)
		return p.ConversationID, err
	case methods.ConversationSendBlocksMethod:
		p, err := decodeDesktop[methods.ConversationSendBlocks](raw)
		return p.ConversationID, err
	case methods.ConversationCancelTurnMethod:
		p, err := decodeDesktop[methods.ConversationCancelTurn](raw)
		return p.ConversationID, err
	case methods.ConversationRespondMethod:
		p, err := decodeDesktop[methods.ConversationRespond](raw)
		return p.ConversationID, err
	default:
		return "", conversationError(methods.ConversationReasonUnsupported)
	}
}

// Check host visibility before reading receipts. The elected writer repeats
// this check against the authoritative binding before calling the driver.
func (h *CamberHandler) commandSource(ctx context.Context, method string, params json.RawMessage, id, endpoint, principal, instance string) (ownedwriter.Source, error) {
	if method == methods.ControlDispatchMethod {
		var request methods.ControlDispatchParams
		if json.Unmarshal(params, &request) != nil {
			return ownedwriter.Source{}, primaryInvalid()
		}
		if !targetedOwnedCLI(request.Command) {
			return h.globalSource(ctx, endpoint, principal, instance, ""), nil
		}
	}
	if (id == "" && (method == methods.ConversationMCPChangeMethod || method == methods.ConversationMCPSettingsMethod)) || strings.HasPrefix(method, "camber/conversation/agent/") || strings.HasPrefix(method, "camber/conversation/debug/") || method == methods.ACPReadQuotaMethod || ownedAgentSettingMethod(method) {
		var p methods.ACPAgentServerParams
		if json.Unmarshal(params, &p) != nil {
			return ownedwriter.Source{}, primaryInvalid()
		}
		agent := acpproxy.NormalizeAgentServerName(p.AgentServer)
		return h.globalSource(ctx, endpoint, principal, instance, agent), nil
	}
	c, err := h.acpNavHandler.ControlConversation(ctx, id)
	if err != nil && method == methods.ConversationOpenMethod {
		p, err := decodeDesktop[methods.ConversationOpen](params)
		if err == nil && (p.Intent == "draft" || p.Intent == "inspect" && p.DiscoveredSessionID != nil) && p.AgentServer != nil {
			c = methods.ACPNavConversation{ID: id, AgentServer: *p.AgentServer, WorkspacePath: "CHAT"}
			if p.Workspace != nil && *p.Workspace != "" {
				c.WorkspacePath = *p.Workspace
			}
		} else {
			return ownedwriter.Source{}, conversationError(methods.ConversationReasonNotFound)
		}
	} else if err != nil && method == methods.ConversationManageMethod {
		var tomb *control.OwnedDeleteReceipt
		if err := h.acpNavHandler.ReadControlState(ctx, "ownedDelete/"+id, &tomb); err != nil {
			return ownedwriter.Source{}, err
		}
		if tomb == nil {
			return ownedwriter.Source{}, conversationError(methods.ConversationReasonNotFound)
		}
		c = methods.ACPNavConversation{ID: id, WorkspacePath: tomb.Workspace, AgentServer: tomb.AgentServer}
	} else if err != nil {
		return ownedwriter.Source{}, conversationError(methods.ConversationReasonNotFound)
	}
	configs := h.activeACPAgentServers(ctx)
	agents := []string{c.AgentServer}
	switch method {
	case methods.ConversationStageHandoffMethod:
		p, err := decodeDesktop[methods.ConversationStageHandoff](params)
		if err != nil {
			return ownedwriter.Source{}, err
		}
		agents = append(agents, p.TargetAgentServer)
	case methods.ConversationOpenMethod:
		p, err := decodeDesktop[methods.ConversationOpen](params)
		if err != nil {
			return ownedwriter.Source{}, err
		}
		if p.AgentServer != nil {
			agents = append(agents, *p.AgentServer)
		}
	case methods.ControlDispatchMethod, methods.ConversationSendBlocksMethod, methods.ConversationRetryMethod, methods.ConversationUpdateQueueMethod, methods.ConversationGoalActionMethod:
		var staged *methods.ConversationHandoffChanged
		if err := h.acpNavHandler.ReadControlState(ctx, "ownedHandoff/"+id, &staged); err != nil {
			return ownedwriter.Source{}, err
		}
		if staged != nil {
			agents = append(agents, staged.TargetAgentServer)
		}
	}
	identities := make(map[string]acpproxy.AgentServerConfig, len(agents))
	for _, agent := range agents {
		agent = acpproxy.NormalizeAgentServerName(agent)
		identities[agent] = configs[agent]
	}
	raw, err := json.Marshal(identities)
	if err != nil {
		return ownedwriter.Source{}, err
	}
	return ownedwriter.Source{Instance: instance, Principal: principal, Endpoint: endpoint, Workspace: c.WorkspacePath, AgentConfig: fmt.Sprintf("%s:%x", c.AgentServer, sha256.Sum256(raw))}, nil
}

func (h *CamberHandler) dispatchDesktopCommand(ctx context.Context, sessions *control.OwnedSettings, host *glsp.Context, r ownedwriter.Request) (json.RawMessage, error) {
	s := r.Source
	mode := h.desktopOwned.Load()
	if ownedAgentSettingMethod(r.Method) {
		if s.Principal != "settings" || (s.Endpoint != methods.PrimaryClientOrigin && !strings.HasPrefix(s.Endpoint, "remote:")) {
			return nil, conversationError(methods.ConversationReasonForbidden)
		}
		return h.applyOwnedAgentSetting(ctx, mode, sessions, host, r)
	}
	interactiveRemoval := r.Method == methods.ACPNavRemoveWorktreeMethod || r.Method == methods.ACPNavRemoveProjectMethod
	exclusive := r.Method == methods.ACPNavRemoveProjectMethod
	var cliParams methods.ControlDispatchParams
	if r.Method == methods.ControlDispatchMethod || r.Method == finishProjectRemoval {
		if json.Unmarshal(r.Params, &cliParams) != nil {
			return nil, primaryInvalid()
		}
		switch cliParams.Command {
		case "agents.edit", "agents.remove", "projects.remove":
			exclusive = true
		}
	}
	// Worktree teardown shares this gate with ordinary commands. Its workspace
	// reservation and target conversation locks live in withIdleWorktree.
	if exclusive {
		if !mode.admissions.TryLock() {
			return nil, conversationError(methods.ConversationReasonBusy)
		}
		defer mode.admissions.Unlock()
		if (cliParams.Command == "agents.edit" || cliParams.Command == "agents.remove") && sessions.HasLiveTurns() {
			return nil, conversationError(methods.ConversationReasonBusy)
		}
	} else if r.Method == methods.ACPNavRemoveWorktreeMethod || cliParams.Command == "worktrees.remove" {
		// Only a destructive project or agent edit can own this write lock.
		if !mode.admissions.TryRLock() {
			return nil, conversationError(methods.ConversationReasonBusy)
		}
		defer mode.admissions.RUnlock()
	} else {
		mode.admissions.RLock()
		defer mode.admissions.RUnlock()
	}
	if interactiveRemoval {
		if s.Principal != "navigation" || (s.Endpoint != methods.PrimaryClientOrigin && !strings.HasPrefix(s.Endpoint, "remote:")) || h.globalSource(ctx, s.Endpoint, s.Principal, s.Instance, "") != s {
			return nil, conversationError(methods.ConversationReasonForbidden)
		}
		if r.Method == methods.ACPNavRemoveProjectMethod {
			p, err := decodeDesktop[methods.ACPNavRemoveProjectParams](r.Params)
			if err != nil {
				return nil, err
			}
			return marshalOwnedResult(h.acpNavHandler.RemoveProject(ctx, &p, host))
		}
		p, err := decodeDesktop[methods.ACPNavRemoveWorktreeParams](r.Params)
		if err != nil {
			return nil, err
		}
		return marshalOwnedResult(sessions.RemoveNavWorktree(ctx, p.Path, host))
	}
	if r.Method == methods.ACPReadQuotaMethod && s.Principal == "settings" {
		ctx, err := h.authorizeOwnedSource(ctx, r, r.Method, r.Params, "")
		if err != nil {
			return nil, err
		}
		p, err := decodeDesktop[methods.ACPAgentServerParams](r.Params)
		if err != nil {
			return nil, err
		}
		return marshalOwnedResult(sessions.ReadQuota(ctx, p.AgentServer))
	}
	if r.Method == methods.ControlDispatchMethod || r.Method == finishProjectRemoval {
		if s.Principal != "control" || s.Endpoint != methods.PrimaryClientOrigin {
			return nil, conversationError(methods.ConversationReasonForbidden)
		}
		p := cliParams
		var a control.Args
		if len(p.Args) > 0 && json.Unmarshal(p.Args, &a) != nil {
			return nil, primaryInvalid()
		}
		if !targetedOwnedCLI(p.Command) && !sharedProfileCLI(p.Command) && mode.instance != s.Instance {
			return nil, conversationError(methods.ConversationReasonForbidden)
		}
		if r.Method == finishProjectRemoval && p.Command != "projects.remove" {
			return nil, conversationError(methods.ConversationReasonForbidden)
		}
		ctx, err := h.authorizeOwnedSource(ctx, r, methods.ControlDispatchMethod, r.Params, a.ConversationID)
		if err != nil {
			return nil, err
		}
		ctx = acpproxy.WithControlInstance(ctx, s.Instance)
		if expectedHostMethod(p.Command) != "" {
			return h.prepareCLIHostCall(ctx, sessions, &p, host, r.Method == finishProjectRemoval)
		}
		return sessions.DispatchCLI(ctx, &p)
	}
	desktop := s.Principal == "desktop" && strings.HasPrefix(s.Endpoint, "window/")
	paired := s.Principal == "paired" && strings.HasPrefix(s.Endpoint, "remote:")
	if !desktop && !paired {
		return nil, conversationError(methods.ConversationReasonForbidden)
	}
	owner := s.Instance + "\x00" + s.Endpoint
	switch r.Method {
	case "internal/dropEndpoint":
		mode.debug.DropEndpoint(owner)
		return json.RawMessage("{}"), h.acpNavHandler.ReleaseOwnedUploads(ctx, owner)
	case "internal/authProgress":
		if box, ok := mode.authProgress.Load(owner); ok {
			return json.Marshal(box.(*ownedAuthMailbox).drain())
		}
		return json.RawMessage("[]"), nil
	case "internal/debugRevisions":
		return json.Marshal(mode.debug.Revisions(owner))
	}
	var target methods.ConversationCommand
	if err := json.Unmarshal(r.Params, &target); err != nil {
		return nil, err
	}
	ctx, err := h.authorizeOwnedSource(ctx, r, r.Method, r.Params, target.ConversationID)
	if err != nil {
		return nil, err
	}

	if r.Method == ownedElicitationURLMethod {
		var p ownedElicitationURL
		if err := json.Unmarshal(r.Params, &p); err != nil {
			return nil, err
		}
		return marshalOwnedResult(h.controlHandler.LiveElicitationURL(ctx, p.ConversationID, p.RequestSeq))
	}
	ctx = control.WithOwnedUploadOwner(ctx, owner)
	ctx = acpproxy.WithControlInstance(ctx, s.Instance)
	switch r.Method {
	case methods.ConversationAgentStateMethod:
		return runDesktopCommand(ctx, r.Params, sessions.AgentState)
	case methods.ConversationAgentRefreshConfigMethod:
		return runDesktopCommand(ctx, r.Params, sessions.RefreshConfig)
	case methods.ConversationAgentHistoryMethod:
		return runDesktopCommand(ctx, r.Params, sessions.AgentHistory)
	case methods.ConversationAgentAuthenticateMethod:
		p, err := decodeDesktop[methods.ConversationAgentAuthenticate](r.Params)
		if err != nil {
			return nil, err
		}
		box := &ownedAuthMailbox{}
		mode.authProgress.Store(owner, box)
		defer mode.authProgress.Delete(owner)
		result, err := sessions.Authenticate(acpproxy.WithOwnedAuthProgress(ctx, box.publish), p)
		if err != nil {
			return nil, err
		}
		return json.Marshal(ownedAuthReply{Result: result, Progress: box.drain()})
	case methods.ConversationAgentLogoutMethod:
		return runDesktopCommand(ctx, r.Params, sessions.Logout)
	case methods.ConversationAgentRestartMethod:
		return runDesktopCommand(ctx, r.Params, sessions.Restart)
	case methods.ConversationDebugSetCaptureMethod:
		p, err := decodeDesktop[methods.ConversationDebugSetCapture](r.Params)
		if err != nil {
			return nil, err
		}
		row, err := h.debugConversation(ctx, mode.debug, owner, p.ConversationDebugTarget)
		if err != nil {
			return nil, err
		}
		generation := ""
		if g, err := h.acpProxyHandler.OwnedGeneration(acpproxy.NormalizeAgentServerName(row.AgentServer)); err == nil {
			generation = g.DebugIdentity(row.SessionID, row.ID)
		}
		return marshalOwnedResult(mode.debug.SetCapture(owner, p, generation, row.SessionID))
	case methods.ConversationDebugReadMethod:
		p, err := decodeDesktop[methods.ConversationDebugRead](r.Params)
		if err != nil {
			return nil, err
		}
		if _, err = h.debugConversation(ctx, mode.debug, owner, p.ConversationDebugTarget); err != nil {
			return nil, err
		}
		return marshalOwnedResult(mode.debug.Read(owner, p))
	case methods.ConversationDebugClearMethod:
		p, err := decodeDesktop[methods.ConversationDebugClear](r.Params)
		if err != nil {
			return nil, err
		}
		if _, err = h.debugConversation(ctx, mode.debug, owner, p); err != nil {
			return nil, err
		}
		return marshalOwnedResult(mode.debug.Clear(owner, p))
	case methods.ConversationManageMethod:
		return runDesktopCommand(ctx, r.Params, sessions.Manage)
	case methods.ConversationRenameMethod:
		return runDesktopCommand(ctx, r.Params, sessions.Rename)
	case ownedPresenceMethod:
		var p writerPresence
		if err := json.Unmarshal(r.Params, &p); err != nil {
			return nil, err
		}
		err = sessions.RenewVisibility(ctx, p.ConversationID, p.Claim, p.Visible, p.Focused)
		if err != nil {
			return nil, err
		}
		return json.Marshal(methods.ConversationEmpty{})
	case methods.ConversationOpenMethod:
		p, err := decodeDesktop[methods.ConversationOpen](r.Params)
		if err != nil {
			return nil, err
		}
		var out methods.ConversationOpenResult
		if p.DiscoveredSessionID != nil {
			out, err = sessions.InspectDiscovered(ctx, p)
		} else {
			out, err = sessions.Open(ctx, p, target.ConversationID)
		}
		if err != nil {
			return nil, conversationReadError(err)
		}
		return json.Marshal(out)
	case methods.ConversationStageHandoffMethod:
		return runDesktopCommand(ctx, r.Params, sessions.StageHandoff)

	case methods.ConversationSendBlocksMethod:
		p, err := decodeDesktop[methods.ConversationSendBlocks](r.Params)
		if err != nil {
			return nil, err
		}
		return marshalOwnedResult(sessions.SendBlocks(ctx, &p, target.ConversationID))
	case methods.ConversationCancelTurnMethod:
		return runDesktopAction(ctx, r.Params, sessions.CancelTurn)
	case methods.ConversationUpdateQueueMethod:
		p, err := decodeDesktop[methods.ConversationUpdateQueue](r.Params)
		if err != nil {
			return nil, err
		}
		return marshalOwnedResult(sessions.UpdateQueue(ctx, &p, target.ConversationID))
	case methods.ConversationRetryMethod:
		p, err := decodeDesktop[methods.ConversationRetry](r.Params)
		if err != nil {
			return nil, err
		}
		return marshalOwnedResult(sessions.Retry(ctx, &p, target.ConversationID))
	case methods.ConversationConfigureMethod:
		return runDesktopCommand(ctx, r.Params, sessions.Configure)
	case methods.ConversationGoalActionMethod:
		return runDesktopCommand(ctx, r.Params, sessions.GoalAction)
	case methods.ConversationMarkReadMethod:
		return runDesktopAction(ctx, r.Params, sessions.MarkRead)
	case methods.ConversationMCPChangeMethod:
		return runDesktopCommand(ctx, r.Params, sessions.MCPChange)
	case methods.ConversationMCPSettingsMethod:
		return runDesktopCommand(ctx, r.Params, sessions.MCPSettings)
	case methods.ConversationBeginUploadMethod:
		p, err := decodeDesktop[methods.ConversationBeginUpload](r.Params)
		if err != nil {
			return nil, err
		}
		return json.RawMessage("{}"), h.acpNavHandler.BeginOwnedUpload(ctx, owner, p)
	case methods.ConversationWriteUploadMethod:
		p, err := decodeDesktop[methods.ConversationWriteUpload](r.Params)
		if err != nil {
			return nil, err
		}
		return json.RawMessage("{}"), h.acpNavHandler.WriteOwnedUpload(ctx, owner, p)
	case methods.ConversationFinishUploadMethod:
		p, err := decodeDesktop[methods.ConversationFinishUpload](r.Params)
		if err != nil {
			return nil, err
		}
		return marshalOwnedResult(h.acpNavHandler.FinishOwnedUpload(ctx, owner, p))
	case methods.ConversationReadPayloadMethod:
		p, err := decodeDesktop[methods.ConversationReadPayload](r.Params)
		if err != nil {
			return nil, err
		}
		return marshalOwnedResult(h.acpNavHandler.ReadOwnedPayload(ctx, owner, p))
	case methods.ConversationRespondMethod:
		return runDesktopAction(ctx, r.Params, h.controlHandler.OwnedRespond)
	default:
		return nil, conversationError(methods.ConversationReasonUnsupported)
	}
}

func (h *CamberHandler) authorizeOwnedSource(ctx context.Context, r ownedwriter.Request, method string, params json.RawMessage, id string) (context.Context, error) {
	s := r.Source
	check := func() error {
		expected, err := h.commandSource(ctx, method, params, id, s.Endpoint, s.Principal, s.Instance)
		if err != nil {
			return err
		}
		if expected != s {
			return conversationError(methods.ConversationReasonForbidden)
		}
		return nil
	}
	if err := check(); err != nil {
		return ctx, err
	}
	return control.WithOwnedSourceCheck(ctx, check), nil
}

func (h *CamberHandler) subscribeDesktop(ctx context.Context, p methods.ConversationSubscribeV2, streams desktopStreams, origin, request string) (methods.ConversationSubscriptionV2, error) {
	page := methods.ConversationSubscriptionV2{PagedHistory: p.PagedHistory, SubscriptionID: p.SubscriptionID, StoreID: p.StoreID, Events: []methods.ConversationEventV2{}}
	readPage := h.acpNavHandler.OwnedV2Page
	if p.BatchDelivery {
		readPage = h.acpNavHandler.OwnedV2BatchPage
	}
	var head int64
	var rows []methods.ConversationEvent
	var err error
	if p.TailTurns != 0 {
		if p.AfterSeq != 0 {
			return page, conversationReadError(acpnav.ErrOwnedCursorAhead)
		}
		slice, err := h.acpNavHandler.ReadInitialTurns(ctx, methods.ConversationReadTurns{ConversationID: p.ConversationID, StoreID: p.StoreID, Turns: p.TailTurns, PagedHistory: p.PagedHistory, DeferSettledTools: p.DeferSettledTools}, p.BoundedTail, p.PackedTail)
		if err != nil {
			return page, conversationReadError(err)
		}
		head = slice.ThroughSeq
		page.PackedEvents = slice.PackedEvents
		page.TailPreview = slice.Preview
		page.FirstSeq = slice.FirstSeq
		page.PreviousCursor = slice.PreviousCursor
		page.Boundary = slice.Boundary
		p.AfterSeq = slice.FirstSeq - 1
		if len(slice.PackedEvents) > 0 {
			p.AfterSeq = head
		}
		for _, e := range slice.Events {
			rows = append(rows, e.ConversationEvent)
		}
	} else {
		head, rows, err = readPage(ctx, p.ConversationID, p.AfterSeq, methods.ConversationPageSize)
		if err != nil {
			return page, conversationReadError(err)
		}
	}
	if _, err := h.acpNavHandler.ControlConversation(ctx, p.ConversationID); err != nil {
		return page, conversationError(methods.ConversationReasonNotFound)
	}
	page.HeadSeq = head
	cursor := p.AfterSeq
	// Account for the envelope once and encode each row once. The first
	// oversized record needs payload support, which is negotiated separately.
	envelope, err := json.Marshal(page)
	if err != nil {
		return page, err
	}
	size := len(envelope)
	for _, row := range rows {
		event := methods.ConversationEventV2{ConversationEvent: row}
		raw, err := json.Marshal(event)
		if err != nil {
			return page, err
		}
		if len(page.Events) > 0 {
			size++
		}
		size += len(raw)
		// Leave room for the display excerpt within the foreground budget.
		if p.BoundedTail && len(page.Events) > 0 && size > methods.ConversationFirstTailBytes {
			break
		}
		if size > methods.ConversationInlinePageBytes {
			if len(page.Events) == 0 {
				return page, conversationError(methods.ConversationReasonPayloadTooLarge)
			}
			break
		}
		page.Events = append(page.Events, event)
		cursor = row.Seq
	}
	worker := func(ctx context.Context, notify func(string, any) error) error {
		wake, stop := h.acpNavHandler.WatchOwnedAppends(p.ConversationID)
		defer stop()
		for {
			head, rows, err := readPage(ctx, p.ConversationID, cursor, methods.ConversationPageSize)
			if err != nil {
				return err
			}
			if len(rows) > 0 {
				if _, err := h.acpNavHandler.ControlConversation(ctx, p.ConversationID); err != nil {
					return conversationError(methods.ConversationReasonNotFound)
				}
			}
			if p.BatchDelivery && len(rows) > 0 {
				events := make([]methods.ConversationEventV2, len(rows))
				for i, row := range rows {
					events[i].ConversationEvent = row
				}
				if err := notify(methods.ConversationDidAppendMethod, methods.ConversationBatchV2{SubscriptionID: p.SubscriptionID, Events: events}); err != nil {
					return err
				}
				cursor = rows[len(rows)-1].Seq
			} else {
				for _, row := range rows {
					if err := notify(methods.ConversationDidAppendMethod, methods.ConversationDeliveryV2{SubscriptionID: p.SubscriptionID, Event: methods.ConversationEventV2{ConversationEvent: row}}); err != nil {
						return err
					}
					cursor = row.Seq
				}
			}
			if cursor >= head {
				select {
				case <-ctx.Done():
					return ctx.Err()
				case <-wake:
				}
			}
		}
	}
	if err := streams.StageV2(origin, request, p.SubscriptionID, worker, page.Events...); err != nil {
		return page, err
	}
	m := h.desktopOwned.Load()
	lifetime := streams.SubscriptionContext(origin, p.SubscriptionID)
	if lifetime == nil {
		return page, conversationError(methods.ConversationReasonNotFound)
	}
	principal := "paired"
	if strings.HasPrefix(origin, "window/") {
		principal = "desktop"
	}
	token := uuid.NewString()
	c := &desktopClaim{ctx: lifetime}
	c.publish = func(ctx context.Context, visible bool) error {
		source, err := h.commandSource(ctx, "", nil, p.ConversationID, origin, principal, m.instance)
		if err != nil {
			return err
		}
		raw, err := json.Marshal(writerPresence{p.ConversationID, token, visible, c.focused})
		if err != nil {
			return err
		}
		_, err = m.writer.Call(ctx, ownedwriter.Request{Method: ownedPresenceMethod, Source: source, Params: raw})
		return err
	}
	m.claims.Store(lifetime, c)
	go func() {
		defer m.claims.Delete(lifetime)
		ticker := time.NewTicker(time.Minute)
		defer ticker.Stop()
		for {
			select {
			case <-lifetime.Done():
				c.mu.Lock()
				if c.visible {
					release, cancel := context.WithTimeout(context.Background(), 5*time.Second)
					_ = c.publish(release, false)
					cancel()
				}
				c.mu.Unlock()
				return
			case <-ticker.C:
				c.mu.Lock()
				if c.visible {
					_ = c.publish(lifetime, true)
				}
				c.mu.Unlock()
			}
		}
	}()
	return page, nil
}

const ownedPresenceMethod = "internal/subscriptionPresence"

const ownedElicitationURLMethod = "internal/elicitationURL"

type ownedElicitationURL struct {
	ConversationID string `json:"conversationId"`
	RequestSeq     int64  `json:"requestSeq"`
}
type writerPresence struct {
	ConversationID string
	Claim          string
	Visible        bool
	Focused        bool
}

type desktopClaim struct {
	mu      sync.Mutex
	ctx     context.Context
	visible bool
	focused bool
	publish func(context.Context, bool) error
}

func runDesktopCommand[P, R any](ctx context.Context, raw json.RawMessage, run func(context.Context, P) (R, error)) (json.RawMessage, error) {
	p, err := decodeDesktop[P](raw)
	if err != nil {
		return nil, err
	}
	return marshalOwnedResult(run(ctx, p))
}

func runDesktopAction[P any](ctx context.Context, raw json.RawMessage, run func(context.Context, *P) (methods.ConversationAck, error)) (json.RawMessage, error) {
	p, err := decodeDesktop[P](raw)
	if err != nil {
		return nil, err
	}
	return marshalOwnedResult(run(ctx, &p))
}

func marshalOwnedResult[T any](value T, err error) (json.RawMessage, error) {
	if err != nil {
		return nil, conversationReadError(err)
	}
	return json.Marshal(value)
}

func targetedOwnedCLI(command string) bool {
	switch command {
	case "chat.open", "chat.send", "chat.steer", "chat.stop", "chat.poll", "chat.snapshot", "chat.output", "chat.inspect", "chat.config.list", "chat.config.set", "chat.rename", "chat.archive", "chat.restore", "chat.delete":
		return true
	}
	return false
}

func (h *CamberHandler) globalSource(ctx context.Context, endpoint, principal, instance, agent string) ownedwriter.Source {
	configs := h.activeACPAgentServers(ctx)
	folders := h.workspaceFolderPaths()
	slices.Sort(folders)
	var identity any = struct {
		Configs map[string]acpproxy.AgentServerConfig
		Folders []string
	}{configs, folders}
	if agent != "" {
		identity = configs[agent]
	}
	raw, _ := json.Marshal(identity)
	return ownedwriter.Source{Instance: instance, Principal: principal, Endpoint: endpoint, Workspace: h.config.AssistantHost, AgentConfig: fmt.Sprintf("%s:%x", agent, sha256.Sum256(raw))}
}

type desktopOwnedEndpoint struct {
	identity string
	watch    sync.Once
}

func (h *CamberHandler) ownedEndpoint(m *desktopConversations, ctx context.Context, s ownedwriter.Source) *desktopOwnedEndpoint {
	if v, ok := m.endpoints.Load(ctx); ok {
		return v.(*desktopOwnedEndpoint)
	}
	e := &desktopOwnedEndpoint{identity: s.Endpoint + "/" + uuid.NewString()}
	v, loaded := m.endpoints.LoadOrStore(ctx, e)
	if !loaded {
		s.Endpoint = e.identity
		context.AfterFunc(ctx, func() {
			m.endpoints.Delete(ctx)
			release, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			_, _ = m.writer.Call(release, ownedwriter.Request{Source: s, Method: "internal/dropEndpoint", Params: json.RawMessage("{}")})
		})
	}
	return v.(*desktopOwnedEndpoint)
}
func (h *CamberHandler) debugConversation(ctx context.Context, debug *acpproxy.OwnedDebug, owner string, p methods.ConversationDebugTarget) (methods.ACPNavConversation, error) {
	id := debug.Conversation(owner, p)
	if p.ConversationID != nil {
		id = *p.ConversationID
	}
	c, err := h.acpNavHandler.ControlConversation(ctx, id)
	if err != nil || acpproxy.NormalizeAgentServerName(c.AgentServer) != acpproxy.NormalizeAgentServerName(p.AgentServer) {
		return c, conversationError(methods.ConversationReasonNotFound)
	}
	return c, nil
}

// The elected capture registry is private to its process. Peers coalesce
// revision-only invalidations independently on each opted-in endpoint.
func (h *CamberHandler) watchDebug(m *desktopConversations, ctx context.Context, origin string, s ownedwriter.Source) {
	tick := time.NewTicker(250 * time.Millisecond)
	defer tick.Stop()
	seen := map[string]int64{}
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			raw, err := m.writer.Call(ctx, ownedwriter.Request{Source: s, Method: "internal/debugRevisions", Params: json.RawMessage("{}")})
			var revisions map[string]int64
			if err != nil || json.Unmarshal(raw, &revisions) != nil {
				continue
			}
			for id, rev := range revisions {
				if rev <= seen[id] {
					continue
				}
				change := methods.ConversationDebugDidChange{CaptureID: id, Revision: rev}
				if s.Principal == "desktop" {
					if err := m.primary.notifyEndpoint(ctx, origin, methods.ConversationDebugDidChangeMethod, change); err != nil {
						return
					}
				} else {
					h.remoteHub.NotifyClient(origin, methods.ConversationDebugDidChangeMethod, change)
				}
			}
			seen = revisions
		}
	}
}

// Check the cached prefix on each poll. In-place edits or a changed page
// boundary invalidate it, so the caller gets a replacement instead of a delta.
func subagentHistoryPage(updates []map[string]any, next, known string) (methods.ConversationSubagentHistory, error) {
	page := methods.ConversationSubagentHistory{Updates: updates, NextCursor: next}
	count, _, _ := strings.Cut(known, ":")
	cached, _ := strconv.Atoi(count)
	digest := sha256.New()
	revision := func(n int) string { return fmt.Sprintf("%d:%x", n, digest.Sum(nil)) }
	encoder := json.NewEncoder(digest)
	for i, update := range updates {
		if err := encoder.Encode(update); err != nil {
			return methods.ConversationSubagentHistory{}, err
		}
		if i+1 == cached && known == revision(cached) {
			page.Append = true
			page.Updates = updates[cached:]
		}
	}
	page.Revision = revision(len(updates))
	return page, nil
}
