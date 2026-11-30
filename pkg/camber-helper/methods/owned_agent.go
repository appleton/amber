package methods

import (
	"encoding/json"

	acpsdk "github.com/coder/acp-go-sdk"
)

const (
	ConversationAgentStateMethod         = "camber/conversation/agent/state"
	ConversationAgentHistoryMethod       = "camber/conversation/agent/history"
	ConversationAgentRefreshConfigMethod = "camber/conversation/agent/refreshConfig"
	ConversationAgentAuthenticateMethod  = "camber/conversation/agent/authenticate"
	ConversationAgentLogoutMethod        = "camber/conversation/agent/logout"
	ConversationAgentRestartMethod       = "camber/conversation/agent/restart"
	ConversationAgentDidChangeMethod     = "camber/conversation/agent/didChange"

	ConversationDebugSetCaptureMethod = "camber/conversation/debug/setCapture"
	ConversationDebugReadMethod       = "camber/conversation/debug/read"
	ConversationDebugClearMethod      = "camber/conversation/debug/clear"
	ConversationDebugDidChangeMethod  = "camber/conversation/debug/didChange"
)

type ConversationAgentState struct {
	AgentServer string  `json:"agentServer" minLength:"1"`
	Cwd         *string `json:"cwd,omitempty" minLength:"1"`
}

type ConversationAgentHistory struct {
	ConversationAgentState
	Cursor *string `json:"cursor,omitempty" minLength:"1"`
}

type ConversationAgentRefreshConfig = ConversationAgentState

type ConversationAgentStateResult struct {
	AvailableCommands []ConversationAvailableCommand `json:"availableCommands"`
	AgentServer       string                         `json:"agentServer" minLength:"1"`
	Revision          int64                          `json:"revision" minimum:"0" maximum:"9007199254740991"`
	Readiness         string                         `json:"readiness" enum:"idle,connecting,ready,authenticationRequired,failed"`
	Capabilities      ConversationCapabilities       `json:"capabilities"`
	Info              *acpsdk.Implementation         `json:"info,omitempty"`
	AuthMethods       []ConversationAgentAuthMethod  `json:"authMethods"`
	Options           []ConversationConfigOption     `json:"options"`
	Modes             *acpsdk.SessionModeState       `json:"modes"`
	Quota             *ACPReadQuotaOutput            `json:"quota,omitempty"`
	Error             *ConversationFailure           `json:"error,omitempty"`
}

type ConversationAgentHistoryResult struct {
	Revision   int64                `json:"revision" minimum:"0" maximum:"9007199254740991"`
	Sessions   []acpsdk.SessionInfo `json:"sessions"`
	NextCursor *string              `json:"nextCursor,omitempty" minLength:"1"`
	Complete   bool                 `json:"complete"`
	Error      *ConversationFailure `json:"error,omitempty"`
}

type ConversationAgentOperation struct {
	AgentServer string `json:"agentServer" minLength:"1"`
	RequestID   string `json:"requestId" format:"uuid"`
}

type ConversationAgentAuthenticate struct {
	ConversationAgentOperation
	MethodID string         `json:"methodId" minLength:"1"`
	Options  map[string]any `json:"options,omitempty"`
}

type ConversationAgentLogout = ConversationAgentOperation
type ConversationAgentRestart = ConversationAgentOperation

type ConversationAgentOperationResult struct {
	RequestID string               `json:"requestId" format:"uuid"`
	Outcome   string               `json:"outcome" enum:"succeeded,failed,deliveryUnknown"`
	Error     *ConversationFailure `json:"error,omitempty"`
}

type ConversationAgentDidChange struct {
	AgentServer string `json:"agentServer" minLength:"1"`
	Revision    int64  `json:"revision" minimum:"0" maximum:"9007199254740991"`
}

type ConversationDebugTarget struct {
	AgentServer    string  `json:"agentServer" minLength:"1"`
	ConversationID *string `json:"conversationId,omitempty" minLength:"1"`
	CaptureID      *string `json:"captureId,omitempty" minLength:"1"`
}

type ConversationDebugSetCapture struct {
	ConversationDebugTarget
	Enabled bool `json:"enabled"`
}

type ConversationDebugRead struct {
	ConversationDebugTarget
	Cursor *string `json:"cursor,omitempty" minLength:"1"`
	Limit  *int    `json:"limit,omitempty" minimum:"1" maximum:"128"`
}

type ConversationDebugClear = ConversationDebugTarget

type ConversationDebugState struct {
	CaptureID string `json:"captureId" minLength:"1"`
	Enabled   bool   `json:"enabled"`
	Revision  int64  `json:"revision" minimum:"0" maximum:"9007199254740991"`
}

type ConversationDebugReadResult struct {
	State      ConversationDebugState   `json:"state"`
	Entries    []ConversationDebugEntry `json:"entries" maxItems:"128"`
	NextCursor *string                  `json:"nextCursor,omitempty" minLength:"1"`
}

// ConversationDebugEntry matches the existing ACP dump entry format.
type ConversationDebugEntry struct {
	Ordinal   int64                `json:"ordinal,omitempty" minimum:"1" maximum:"9007199254740991"`
	Direction string               `json:"_direction" enum:"incoming,outgoing"`
	Type      string               `json:"_type" enum:"request,response,notification"`
	ID        json.RawMessage      `json:"id,omitempty"`
	Method    string               `json:"method,omitempty"`
	Params    json.RawMessage      `json:"params,omitempty"`
	Result    json.RawMessage      `json:"result,omitempty"`
	Error     *ConversationFailure `json:"error,omitempty"`
}

type ConversationDebugDidChange struct {
	CaptureID string `json:"captureId" minLength:"1"`
	Revision  int64  `json:"revision" minimum:"0" maximum:"9007199254740991"`
}
