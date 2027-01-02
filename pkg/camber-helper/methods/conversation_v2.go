package methods

import (
	"encoding/json"

	acpsdk "github.com/coder/acp-go-sdk"

	"github.com/appleton/camber/pkg/acp"
)

const (
	ConversationOpenMethod                 = "camber/conversation/open"
	ConversationReadPreviewsMethod         = "camber/conversation/readPreviews"
	ConversationReadSubagentMethod         = "camber/conversation/readSubagent"
	ConversationReadTurnsMethod            = "camber/conversation/readTurns"
	ConversationSubscribeV2Method          = "camber/conversation/subscribeV2"
	ConversationActivateSubscriptionMethod = "camber/conversation/activateSubscription"
	ConversationSetPresenceMethod          = "camber/conversation/setPresence"
	ConversationOverviewMethod             = "camber/conversation/overview"
	ConversationSendBlocksMethod           = "camber/conversation/sendBlocks"
	ConversationUpdateQueueMethod          = "camber/conversation/updateQueue"
	ConversationCancelTurnMethod           = "camber/conversation/cancelTurn"
	ConversationRetryMethod                = "camber/conversation/retry"
	ConversationConfigureMethod            = "camber/conversation/configure"
	ConversationStageHandoffMethod         = "camber/conversation/stageHandoff"
	ConversationGoalActionMethod           = "camber/conversation/goalAction"
	ConversationRenameMethod               = "camber/conversation/rename"
	ConversationManageMethod               = "camber/conversation/manage"
	ConversationMarkReadMethod             = "camber/conversation/markRead"
	ConversationMCPSettingsMethod          = "camber/conversation/mcpSettings"
	ConversationMCPChangeMethod            = "camber/conversation/mcpChange"
	ConversationReadPayloadMethod          = "camber/conversation/readPayload"
	ConversationBeginUploadMethod          = "camber/conversation/beginUpload"
	ConversationWriteUploadMethod          = "camber/conversation/writeUpload"
	ConversationFinishUploadMethod         = "camber/conversation/finishUpload"
	ConversationOverviewDidChangeMethod    = "camber/conversation/overviewDidChange"

	ConversationProtocolVersion   = 2
	ConversationModeOwned         = "owned"
	ConversationFirstTailBytes    = 400 << 10
	ConversationInlinePageBytes   = 1 << 20
	ConversationPayloadChunkBytes = 256 << 10
)

const (
	ConversationReasonStaleRevision      = "STALE_REVISION"
	ConversationReasonReadOnly           = "READ_ONLY"
	ConversationReasonUnsupportedVersion = "UNSUPPORTED_VERSION"
	ConversationReasonPayloadTooLarge    = "PAYLOAD_TOO_LARGE"
	ConversationReasonStorageFull        = "STORAGE_FULL"
	ConversationReasonCorruptHistory     = "CORRUPT_HISTORY"
)

// ConversationCapability is advertised only by an enabled v2 instance.
type ConversationCapability struct {
	// PagedHistory supports leg-aware prepend, absolute source reads and subscription-scoped hydration.
	PagedHistory      bool   `json:"pagedHistory,omitempty"`
	DeferSettledTools bool   `json:"deferSettledTools,omitempty"`
	PackedTail        bool   `json:"packedTail,omitempty"`
	BoundedTail       bool   `json:"boundedTail,omitempty"`
	TurnPaging        bool   `json:"turnPaging,omitempty"`
	BatchDelivery     bool   `json:"batchDelivery,omitempty"`
	ProtocolVersion   int    `json:"protocolVersion" enum:"2"`
	StoreID           string `json:"storeId" format:"uuid"`
	Mode              string `json:"mode" enum:"owned"`
}

func NewConversationCapability(storeID string) ConversationCapability {
	return ConversationCapability{
		PagedHistory:      true,
		DeferSettledTools: true,
		ProtocolVersion:   ConversationProtocolVersion,
		BatchDelivery:     true,
		TurnPaging:        true,
		BoundedTail:       true,
		PackedTail:        true,
		StoreID:           storeID,
		Mode:              ConversationModeOwned,
	}
}

func (c ConversationCapability) SupportsVersion(version int) bool {
	return c.ProtocolVersion == version && version == ConversationProtocolVersion && c.Mode == ConversationModeOwned
}

type ConversationErrorData struct {
	Reason         string `json:"reason" enum:"NOT_FOUND,BUSY,STALE_TURN,ALREADY_RESOLVED,CURSOR_AHEAD,ID_CONFLICT,FORBIDDEN,UNSUPPORTED,AGENT_REJECTED,DELIVERY_UNKNOWN,STALE_REVISION,READ_ONLY,UNSUPPORTED_VERSION,PAYLOAD_TOO_LARGE,STORAGE_FULL,CORRUPT_HISTORY"`
	ConversationID string `json:"conversationId,omitempty" minLength:"1"`
	Seq            *int64 `json:"seq,omitempty" minimum:"1" maximum:"9007199254740991"`
}

type ConversationOpen struct {
	// On inspection, resolve this provider-listed session to a hidden archive row.
	DiscoveredSessionID *string `json:"discoveredSessionId,omitempty" minLength:"1"`
	// ExpectedDraftAgentServer requests an explicit compare-and-set agent switch on a persisted draft.
	ExpectedDraftAgentServer *string `json:"expectedDraftAgentServer,omitempty" minLength:"1"`
	// ExpectedDraftCwd moves an unsent draft only if it is still in this directory.
	ExpectedDraftCwd *string `json:"expectedDraftCwd,omitempty" minLength:"1"`

	ConversationID     string                  `json:"conversationId" minLength:"1"`
	Intent             string                  `json:"intent" enum:"view,draft,inspect"`
	AgentServer        *string                 `json:"agentServer,omitempty" minLength:"1"`
	Cwd                *string                 `json:"cwd,omitempty" minLength:"1"`
	Workspace          *string                 `json:"workspace,omitempty" minLength:"1"`
	WorkingDirectories []string                `json:"workingDirectories,omitempty"`
	Setup              *ConversationDraftSetup `json:"setup,omitempty"`
}

type ConversationDraftSetup struct {
	SandboxDefinitionID *string                     `json:"sandboxDefinitionId,omitempty" minLength:"1"`
	NewSessionMeta      *ConversationNewSessionMeta `json:"newSessionMeta,omitempty"`
}

// ConversationNewSessionMeta contains the session presentation options the
// client may request. The helper supplies host context and binding metadata.
type ConversationNewSessionMeta struct {
	// Request helper-derived host instructions for standalone Claude commands.
	UseHostContext bool                     `json:"useHostContext,omitempty"`
	ClaudeCode     *ConversationClaudeSetup `json:"claudeCode,omitempty"`
}

type ConversationClaudeSetup struct {
	Options            *ConversationClaudeOptions     `json:"options,omitempty"`
	EmitRawSDKMessages []ConversationClaudeRawMessage `json:"emitRawSDKMessages,omitempty" nullable:"false"`
}

type ConversationClaudeOptions struct {
	PromptSuggestions *bool `json:"promptSuggestions,omitempty"`
}

type ConversationClaudeRawMessage struct {
	Type string `json:"type" enum:"prompt_suggestion,active_goal"`
}

type ConversationOpenResult struct {
	Binding  *ConversationBinding     `json:"binding"`
	State    ConversationSessionState `json:"state"`
	ReadOnly bool                     `json:"readOnly"`
	Revision int64                    `json:"revision" minimum:"0" maximum:"9007199254740991"`
}

type ConversationReadPreviews struct {
	ConversationIDs []string `json:"conversationIds" minItems:"1" maxItems:"32" nullable:"false"`
}

type ConversationPreviews struct {
	Previews map[string]string `json:"previews" nullable:"false"`
	// Recent tool activity for running conversations, newest first.
	Tools map[string][]ConversationPreviewTool `json:"tools,omitempty"`
}

type ConversationPreviewTool struct {
	ToolCallID string `json:"toolCallId"`
	Title      string `json:"title"`
	Kind       string `json:"kind,omitempty"`
	Status     string `json:"status,omitempty"`
}

type ConversationReadSubagent struct {
	ConversationID string `json:"conversationId" minLength:"1"`
	ThreadID       string `json:"threadId" format:"uuid"`
	Cursor         string `json:"cursor,omitempty" maxLength:"8192"`
	KnownRevision  string `json:"knownRevision,omitempty" maxLength:"96"`
}

// When Append is true, Updates only contains the suffix after KnownRevision.
// Revision identifies the reconstructed page, including the reused prefix.
type ConversationSubagentHistory struct {
	Revision   string           `json:"revision,omitempty"`
	Append     bool             `json:"append,omitempty"`
	NextCursor string           `json:"nextCursor,omitempty"`
	Updates    []map[string]any `json:"updates" nullable:"false"`
}

// Cursor is absent on open. PreviousCursor selects an older window; NextCursor
// continues the current immutable window at the next bounded transport slice.
// StartSeq selects a bounded source slice directly and excludes Cursor.
type ConversationReadTurns struct {
	StartSeq          int64  `json:"startSeq,omitempty" minimum:"1" maximum:"9007199254740991"`
	PagedHistory      bool   `json:"pagedHistory,omitempty"`
	DeferSettledTools bool   `json:"deferSettledTools,omitempty"`
	ConversationID    string `json:"conversationId" minLength:"1"`
	StoreID           string `json:"storeId" format:"uuid"`
	Turns             int    `json:"turns" minimum:"1" maximum:"100"`
	Cursor            string `json:"cursor,omitempty" maxLength:"4096"`
}
type ConversationTurnPage struct {
	FirstSeq       int64                 `json:"firstSeq"`
	ThroughSeq     int64                 `json:"throughSeq"`
	Boundary       []ConversationEventV2 `json:"boundary,omitempty" nullable:"true"`
	Events         []ConversationEventV2 `json:"events" nullable:"false"`
	PreviousCursor string                `json:"previousCursor,omitempty"`
	NextCursor     string                `json:"nextCursor,omitempty"`
}

type ConversationSubscribeV2 struct {
	PagedHistory      bool `json:"pagedHistory,omitempty"`
	DeferSettledTools bool `json:"deferSettledTools,omitempty"`
	PackedTail        bool `json:"packedTail,omitempty"`
	BoundedTail       bool `json:"boundedTail,omitempty"`
	TailTurns         int  `json:"tailTurns,omitempty" minimum:"1" maximum:"100"`
	BatchDelivery     bool `json:"batchDelivery,omitempty"`
	ConversationSubscribe
	StoreID string `json:"storeId" format:"uuid"`
}

type ConversationSubscriptionV2 struct {
	PagedHistory bool `json:"pagedHistory,omitempty"`
	// Gzip-compressed JSON event array, base64 on the wire. Mutually exclusive with Events.
	PackedEvents   []byte                `json:"packedEvents,omitempty"`
	TailPreview    []ConversationEventV2 `json:"tailPreview,omitempty"`
	FirstSeq       int64                 `json:"firstSeq,omitempty"`
	Boundary       []ConversationEventV2 `json:"boundary,omitempty" nullable:"false"`
	PreviousCursor string                `json:"previousCursor,omitempty"`
	SubscriptionID string                `json:"subscriptionId" format:"uuid"`
	HeadSeq        int64                 `json:"headSeq" minimum:"0" maximum:"9007199254740991"`
	Events         []ConversationEventV2 `json:"events" nullable:"false" maxItems:"128"`
	StoreID        string                `json:"storeId" format:"uuid"`
	Revision       int64                 `json:"revision" minimum:"0" maximum:"9007199254740991"`
}

type ConversationActivateSubscription struct {
	SubscriptionID string `json:"subscriptionId" format:"uuid"`
}

type ConversationSetPresence struct {
	SubscriptionID string `json:"subscriptionId" format:"uuid"`
	Visible        bool   `json:"visible"`
	Focused        bool   `json:"focused"`
}

type ConversationOverview struct {
	Cursor *string `json:"cursor,omitempty" minLength:"1"`
}

type ConversationOverviewResult struct {
	Revision    int64                          `json:"revision" minimum:"0" maximum:"9007199254740991"`
	Summaries   []ConversationOverviewSummary  `json:"summaries"`
	Pending     []ConversationPendingApproval  `json:"pending"`
	AgentStates []ConversationAgentStateResult `json:"agentStates"`
	NextCursor  *string                        `json:"nextCursor,omitempty" minLength:"1"`
}

type ConversationOverviewSummary struct {
	HeadAt           string `json:"headAt,omitempty"`
	HeadSeq          int64  `json:"headSeq,omitempty"`
	NotifyCompletion *bool  `json:"notifyCompletion,omitempty"`
	ConversationSummary
	Binding       *ConversationBinding `json:"binding,omitempty"`
	LiveStatus    string               `json:"liveStatus" enum:"idle,running,cancelling,interrupted"`
	UnreadThrough int64                `json:"unreadThrough" minimum:"0" maximum:"9007199254740991"`
	Draft         bool                 `json:"draft"`
	ReadOnly      bool                 `json:"readOnly"`
}

type ConversationPendingApproval struct {
	ConversationID string `json:"conversationId" minLength:"1"`
	RequestSeq     int64  `json:"requestSeq" minimum:"1" maximum:"9007199254740991"`
	ConversationApprovalRequestedV2
}

type ConversationOverviewDidChange struct {
	Revision int64 `json:"revision" minimum:"0" maximum:"9007199254740991"`
}

type ConversationDraftConfig struct {
	Selections map[string]ConversationConfigValue `json:"selections" nullable:"false"`
	ModeID     string                             `json:"modeId,omitempty" minLength:"1"`
}
type ConversationDraftTitleReset struct {
	SessionID     string `json:"sessionId" minLength:"1"`
	ExpectedTitle string `json:"expectedTitle" minLength:"1"`
}

type ConversationSendBlocks struct {
	DraftTitleReset *ConversationDraftTitleReset `json:"draftTitleReset,omitempty"`
	DraftConfig     *ConversationDraftConfig     `json:"draftConfig,omitempty"`
	ConversationCommand
	ConversationDraftSetup
	Dispatch     string                     `json:"dispatch" enum:"start,queue,steer"`
	Content      []ConversationContentBlock `json:"content" nullable:"false"`
	Text         string                     `json:"text"`
	TurnID       *string                    `json:"turnId,omitempty" minLength:"1"`
	ItemID       *string                    `json:"itemId,omitempty" format:"uuid"`
	Cwd          *string                    `json:"cwd,omitempty" minLength:"1"`
	UploadHandle *string                    `json:"uploadHandle,omitempty" minLength:"1"`
}

type ConversationUpdateQueue struct {
	ConversationCommand
	ItemID                string                      `json:"itemId" format:"uuid"`
	Action                string                      `json:"action" enum:"edit,move,remove,dispatch"`
	ExpectedQueueRevision int64                       `json:"expectedQueueRevision" minimum:"0" maximum:"9007199254740991"`
	BeforeItemID          *string                     `json:"beforeItemId,omitempty" format:"uuid"`
	Content               *[]ConversationContentBlock `json:"content,omitempty" nullable:"false"`
	Text                  *string                     `json:"text,omitempty"`
	DispatchPolicy        *string                     `json:"dispatchPolicy,omitempty" enum:"idle,steer,interrupt"`
}

type ConversationCancelTurn struct {
	ConversationCommand
	TurnID      string `json:"turnId" minLength:"1"`
	QueuePolicy string `json:"queuePolicy" enum:"drop,drain"`
}

type ConversationRetry struct {
	ConversationCommand
	FailedTurnID   *string `json:"failedTurnId,omitempty" minLength:"1"`
	DraftAttemptID *string `json:"draftAttemptId,omitempty" minLength:"1"`
	Intent         string  `json:"intent" enum:"restore,resend"`
}

type ConversationConfigure struct {
	ConversationCommand
	ExpectedLeg string                   `json:"expectedLeg" minLength:"1"`
	ModeID      *string                  `json:"modeId,omitempty" minLength:"1"`
	OptionID    *string                  `json:"optionId,omitempty" minLength:"1"`
	Value       *ConversationConfigValue `json:"value,omitempty"`
}

type ConversationStageHandoff struct {
	ConversationCommand
	ExpectedLeg       string                       `json:"expectedLeg" minLength:"1"`
	TargetAgentServer string                       `json:"targetAgentServer" minLength:"1"`
	SourceHeadSeq     int64                        `json:"sourceHeadSeq" minimum:"0" maximum:"9007199254740991"`
	Snapshot          *ConversationHandoffSnapshot `json:"snapshot,omitempty"`
}

// ConversationHandoffSnapshot carries materialized display data. Only the
// helper can resolve or change the authoritative source and target bindings.
type ConversationHandoffSnapshot struct {
	ConversationMaterializedHistory
	Context *ConversationContentBlock `json:"context,omitempty"`
}

type ConversationMaterializedHistory struct {
	SchemaVersion int               `json:"schemaVersion" minimum:"1"`
	Events        []json.RawMessage `json:"events" nullable:"false"`
	Turns         []json.RawMessage `json:"turns" nullable:"false"`
	Plan          *acpsdk.Plan      `json:"plan"`
}

type ConversationGoalAction struct {
	ConversationCommand
	ExpectedLeg string `json:"expectedLeg" minLength:"1"`
	Action      string `json:"action" enum:"pause,resume,clear"`
}

type ConversationBindingIdentity struct {
	LegID       string `json:"legId" minLength:"1"`
	AgentServer string `json:"agentServer" minLength:"1"`
	SessionID   string `json:"sessionId" minLength:"1"`
}

type ConversationBinding struct {
	ConversationBindingIdentity
	Cwd                string   `json:"cwd" minLength:"1"`
	WorkingDirectories []string `json:"workingDirectories"`
}

type ConversationRename struct {
	ExpectedSessionID string `json:"expectedSessionId,omitempty" minLength:"1"`
	ConversationCommand
	Title           string                       `json:"title" minLength:"1"`
	ExpectedBinding *ConversationBindingIdentity `json:"expectedBinding"`
}

type ConversationManage struct {
	ExpectedSessionID string  `json:"expectedSessionId,omitempty" minLength:"1"`
	RestoreWorkspace  *string `json:"restoreWorkspace,omitempty" minLength:"1"`
	ConversationCommand
	Action          string                       `json:"action" enum:"archive,restore,delete"`
	ExpectedBinding *ConversationBindingIdentity `json:"expectedBinding"`
}

type ConversationMarkRead struct {
	ConversationCommand
	ThroughSeq int64 `json:"throughSeq" minimum:"0" maximum:"9007199254740991"`
}

type ConversationMCPSettings struct {
	ConversationID string `json:"conversationId,omitempty" minLength:"1"`
	AgentServer    string `json:"agentServer,omitempty" minLength:"1" doc:"Private settings probe when no conversation is selected."`
}

type ConversationMCPSettingsResult = acp.MCPSettingsResponse

type ConversationMCPChange struct {
	ConversationID string                   `json:"conversationId,omitempty" minLength:"1"`
	AgentServer    string                   `json:"agentServer,omitempty" minLength:"1"`
	CommandID      string                   `json:"commandId" format:"uuid"`
	Operation      ConversationMCPOperation `json:"operation"`
}

type ConversationReadPayload struct {
	SubscriptionID string  `json:"subscriptionId,omitempty" format:"uuid"`
	ConversationID string  `json:"conversationId" minLength:"1"`
	EventSeq       *int64  `json:"eventSeq,omitempty" minimum:"1" maximum:"9007199254740991"`
	UploadHandle   *string `json:"uploadHandle,omitempty" minLength:"1"`
	Offset         int64   `json:"offset" minimum:"0" maximum:"9007199254740991"`
	Length         int     `json:"length" minimum:"1" maximum:"262144"`
}

type ConversationReadPayloadResult struct {
	Bytes  []byte `json:"bytes" doc:"Base64-encoded chunk."`
	Total  int64  `json:"total" minimum:"1" maximum:"9007199254740991"`
	Digest string `json:"digest" pattern:"^[0-9a-f]{64}$"`
}

type ConversationUploadIdentity struct {
	ConversationID string `json:"conversationId" minLength:"1"`
	UploadID       string `json:"uploadId" format:"uuid"`
}

type ConversationBeginUpload struct {
	ConversationUploadIdentity
	Size   int64  `json:"size" minimum:"1" maximum:"9007199254740991"`
	Digest string `json:"digest" pattern:"^[0-9a-f]{64}$"`
}

type ConversationWriteUpload struct {
	ConversationUploadIdentity
	Offset int64  `json:"offset" minimum:"0" maximum:"9007199254740991"`
	Bytes  []byte `json:"bytes" minLength:"4" maxLength:"349528" doc:"Base64-encoded chunk."`
}

type ConversationFinishUpload struct {
	ConversationUploadIdentity
	Digest string `json:"digest" pattern:"^[0-9a-f]{64}$"`
}

type ConversationFinishUploadResult struct {
	Handle string `json:"handle" minLength:"1"`
}

// ConversationSessionState is both the open projection and sessionState payload.
type ConversationSessionState struct {
	LegID        *string                  `json:"legId" minLength:"1"`
	LoadState    string                   `json:"loadState" enum:"idle,loading,ready,failed"`
	HistoryState string                   `json:"historyState" enum:"empty,loading,ready,unavailable,corrupt"`
	ReadOnly     bool                     `json:"readOnly"`
	Capabilities ConversationCapabilities `json:"capabilities"`
	Error        *ConversationFailure     `json:"error,omitempty"`
}

// ConversationACPCapabilities keeps the ACP fields without promoting the SDK's
// JSON methods, which would omit the helper's capability flags.
type ConversationACPCapabilities acpsdk.AgentCapabilities

type ConversationCapabilities struct {
	ConversationACPCapabilities
	Steer  bool `json:"steer"`
	Goal   bool `json:"goal"`
	Rename bool `json:"rename"`
	Delete bool `json:"delete"`
	MCP    bool `json:"mcp"`
}

type ConversationFailure struct {
	Code    int64           `json:"code"`
	Message string          `json:"message" minLength:"1"`
	Data    json.RawMessage `json:"data,omitempty"`
}
