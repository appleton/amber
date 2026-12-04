package methods

import (
	"encoding/json"
	"errors"
	"maps"

	acpsdk "github.com/coder/acp-go-sdk"
	"github.com/danielgtaylor/huma/v2"
)

const (
	ConversationKindSessionBound     = "sessionBound"
	ConversationKindSessionState     = "sessionState"
	ConversationKindLegacyLeg        = "legacyLeg"
	ConversationKindImportCompleted  = "importCompleted"
	ConversationKindHandoffChanged   = "handoffChanged"
	ConversationKindConfigState      = "configState"
	ConversationKindSummaryChanged   = "summaryChanged"
	ConversationKindOperationSettled = "operationSettled"
	ConversationKindHistoryRebased   = "historyRebased"

	ConversationQueueEdited = "edited"
	ConversationQueueMoved  = "moved"
)

// ConversationEventV2 retains the v1 envelope. Replacement rows can carry a
// revision so a client can build the replacement projection before rebasing.
type ConversationEventV2 struct {
	ConversationEvent
	Revision *int64 `json:"revision,omitempty" minimum:"1" maximum:"9007199254740991"`
}

type ConversationDeliveryV2 struct {
	SubscriptionID string              `json:"subscriptionId" format:"uuid"`
	Event          ConversationEventV2 `json:"event"`
}

// ConversationBatchV2 is the opted-in didAppend request. OwnedV2Page bounds
// its event array by encoded bytes and row count before delivery.
type ConversationBatchV2 struct {
	SubscriptionID string                `json:"subscriptionId" format:"uuid"`
	Events         []ConversationEventV2 `json:"events" minItems:"1" maxItems:"128"`
}

type ConversationBatchAck struct {
	AppliedSeq int64 `json:"appliedSeq"`
}

func (b ConversationBatchV2) CheckAck(ack ConversationBatchAck) error {
	if len(b.Events) == 0 || ack.AppliedSeq != b.Events[len(b.Events)-1].Seq {
		return errors.New("conversation batch acknowledgement cursor mismatch")
	}
	return nil
}

type ConversationPayloadReference struct {
	Digest string `json:"digest" pattern:"^[0-9a-f]{64}$"`
	Size   int64  `json:"size" minimum:"1" maximum:"9007199254740991"`
}

// ConversationExternalPayload replaces data, retaining the original event kind.
type ConversationExternalPayload struct {
	PayloadRef ConversationPayloadReference `json:"payloadRef"`
}

type ConversationSessionBound = ConversationBinding

type ConversationLegacyLeg struct {
	ConversationMaterializedHistory
	HandoffID string                      `json:"handoffId" minLength:"1"`
	Ordinal   int                         `json:"ordinal" minimum:"0"`
	Source    ConversationBindingIdentity `json:"source"`
	Target    ConversationBindingIdentity `json:"target"`
	CreatedAt *string                     `json:"createdAt" format:"date-time"`
}

type ConversationImportCompleted struct {
	LegID         string                      `json:"legId" minLength:"1"`
	SourceBinding ConversationBindingIdentity `json:"sourceBinding"`
	HistoryState  string                      `json:"historyState" enum:"empty,ready,unavailable"`
	ReplayCount   int64                       `json:"replayCount" minimum:"0" maximum:"9007199254740991"`
}

type ConversationHandoffChanged struct {
	HandoffID         string `json:"handoffId" minLength:"1"`
	SourceLeg         string `json:"sourceLeg" minLength:"1"`
	TargetAgentServer string `json:"targetAgentServer" minLength:"1"`
	Phase             string `json:"phase" enum:"staged,redirected,reverted,committed"`
	SourceHeadSeq     int64  `json:"sourceHeadSeq" minimum:"0" maximum:"9007199254740991"`
}

type ConversationConfigState struct {
	LegID             string                         `json:"legId" minLength:"1"`
	Options           []ConversationConfigOption     `json:"options"`
	Modes             *acpsdk.SessionModeState       `json:"modes"`
	AvailableCommands []ConversationAvailableCommand `json:"availableCommands"`
	RequestID         *string                        `json:"requestId,omitempty" format:"uuid"`
}

// A current_mode_update may arrive before the provider lists its modes.
func (c ConversationConfigState) MarshalJSON() ([]byte, error) {
	if c.Modes != nil && c.Modes.AvailableModes == nil {
		modes := *c.Modes
		modes.AvailableModes = []acpsdk.SessionMode{}
		c.Modes = &modes
	}
	type wire ConversationConfigState
	return json.Marshal(wire(c))
}

type ConversationSummaryChanged struct {
	ChangedFields []string       `json:"changedFields" minItems:"1"`
	Title         *string        `json:"title,omitempty"`
	Metadata      map[string]any `json:"metadata,omitempty"`
	UnreadThrough *int64         `json:"unreadThrough,omitempty" minimum:"0" maximum:"9007199254740991"`
	LiveStatus    *string        `json:"liveStatus,omitempty" enum:"idle,running,cancelling,interrupted"`
}

type ConversationOperationSettled struct {
	CommandID string               `json:"commandId" format:"uuid"`
	Operation string               `json:"operation" minLength:"1"`
	Outcome   string               `json:"outcome" enum:"succeeded,failed,deliveryUnknown"`
	Error     *ConversationFailure `json:"error,omitempty"`
}

type ConversationUserMessageV2 struct {
	ConversationUserMessage
	Content   []ConversationContentBlock `json:"content"`
	MessageID string                     `json:"messageId" minLength:"1"`
	RetryOf   *string                    `json:"retryOf,omitempty" minLength:"1"`
	SourceAt  *string                    `json:"sourceAt,omitempty" format:"date-time"`
}

type ConversationTurnEndedV2 struct {
	QueuePending bool `json:"queuePending,omitempty"`
	ConversationTurnEnded
	StopReason *string              `json:"stopReason,omitempty" enum:"end_turn,max_tokens,max_turn_requests,refusal,cancelled"`
	Error      *ConversationFailure `json:"error,omitempty"`
	RetryOf    *string              `json:"retryOf,omitempty" minLength:"1"`
}

type ConversationQueueChangedV2 struct {
	CommandID    string                      `json:"commandId" format:"uuid"`
	Text         string                      `json:"text"`
	Action       string                      `json:"action" enum:"added,edited,moved,started,dropped"`
	ItemID       string                      `json:"itemId" format:"uuid"`
	Revision     int64                       `json:"revision" minimum:"1" maximum:"9007199254740991"`
	Content      *[]ConversationContentBlock `json:"content,omitempty"`
	Options      *ConversationDraftSetup     `json:"options,omitempty"`
	BeforeItemID *string                     `json:"beforeItemId,omitempty" format:"uuid"`
}

type ConversationApprovalRequestedV2 struct {
	// Approval contains a display projection with sensitive defaults removed.
	Approval   ACPApproval `json:"approval"`
	Generation string      `json:"generation" minLength:"1"`
}

type ConversationApprovalResolvedV2 struct {
	ConversationApprovalResolved
	Generation string `json:"generation" minLength:"1"`
}

type ConversationHistoryRebased struct {
	PreviousRevision  int64                   `json:"previousRevision" minimum:"0" maximum:"9007199254740991"`
	Revision          int64                   `json:"revision" minimum:"1" maximum:"9007199254740991"`
	LegacyLegs        []ConversationLegacyLeg `json:"legacyLegs"`
	StagedReplayRange *ConversationSeqRange   `json:"stagedReplayRange"`
	ActiveLegID       string                  `json:"activeLegId" minLength:"1"`
}

type ConversationSeqRange struct {
	FirstSeq int64 `json:"firstSeq" minimum:"1" maximum:"9007199254740991"`
	LastSeq  int64 `json:"lastSeq" minimum:"1" maximum:"9007199254740991"`
}

// ConversationACPFrame retains the complete original JSON-RPC notification.
// Params can contain an ACP update unknown to this helper version.
type ConversationACPFrame struct {
	JSONRPC string          `json:"jsonrpc" enum:"2.0"`
	Method  string          `json:"method" minLength:"1"`
	Params  json.RawMessage `json:"params"`
}

func (ConversationEventV2) TransformSchema(r huma.Registry, s *huma.Schema) *huma.Schema {
	external := conversationSchemaRef[ConversationExternalPayload](r)
	s.Properties["seq"] = &huma.Schema{Type: huma.TypeInteger, Minimum: new(float64(1)), Maximum: new(float64(ConversationMaxSeq))}
	s.Properties["conversationId"] = &huma.Schema{Type: huma.TypeString, MinLength: new(1)}
	event := func(kind string, payloads ...*huma.Schema) *huma.Schema {
		variant := *s
		variant.Properties = maps.Clone(s.Properties)
		variant.Properties["kind"] = &huma.Schema{Type: huma.TypeString, Enum: []any{kind}}
		variant.Properties["data"] = &huma.Schema{OneOf: append(payloads, external)}
		return &variant
	}
	return &huma.Schema{OneOf: []*huma.Schema{
		event(ConversationKindACP, conversationSchemaRef[ConversationACPFrame](r)),
		event(ConversationKindUserMessage, conversationSchemaRef[ConversationUserMessageV2](r), conversationSchemaRef[ConversationUserMessage](r)),
		event(ConversationKindTurnStarted, conversationSchemaRef[ConversationTurnStarted](r)),
		event(ConversationKindTurnEnded, &huma.Schema{AnyOf: []*huma.Schema{
			conversationSchemaRef[ConversationTurnEndedV2](r), conversationSchemaRef[ConversationTurnEnded](r),
		}}),
		event(ConversationKindCancelRequested, conversationSchemaRef[ConversationTurnStarted](r)),
		event(ConversationKindQueueChanged, conversationSchemaRef[ConversationQueueChangedV2](r), conversationSchemaRef[ConversationQueueChanged](r)),
		event(ConversationKindApprovalRequested, conversationSchemaRef[ConversationApprovalRequestedV2](r), conversationSchemaRef[ConversationApprovalRequested](r)),
		event(ConversationKindApprovalResolved, conversationSchemaRef[ConversationApprovalResolvedV2](r), conversationSchemaRef[ConversationApprovalResolved](r)),
		event(ConversationKindSessionBound, conversationSchemaRef[ConversationSessionBound](r)),
		event(ConversationKindSessionState, conversationSchemaRef[ConversationSessionState](r)),
		event(ConversationKindLegacyLeg, conversationSchemaRef[ConversationLegacyLeg](r)),
		event(ConversationKindImportCompleted, conversationSchemaRef[ConversationImportCompleted](r)),
		event(ConversationKindHandoffChanged, conversationSchemaRef[ConversationHandoffChanged](r)),
		event(ConversationKindConfigState, conversationSchemaRef[ConversationConfigState](r)),
		event(ConversationKindSummaryChanged, conversationSchemaRef[ConversationSummaryChanged](r)),
		event(ConversationKindOperationSettled, conversationSchemaRef[ConversationOperationSettled](r)),
		event(ConversationKindHistoryRebased, conversationSchemaRef[ConversationHistoryRebased](r)),
	}}
}

func (ConversationACPFrame) TransformSchema(_ huma.Registry, s *huma.Schema) *huma.Schema {
	s.Properties["params"] = &huma.Schema{Type: huma.TypeObject, AdditionalProperties: true}
	s.AdditionalProperties = true
	// A request or a response is never a transcript notification, even when
	// it happens to carry method and params fields.
	for _, key := range []string{"id", "result", "error"} {
		s.AllOf = append(s.AllOf, &huma.Schema{
			Not: &huma.Schema{Type: huma.TypeObject, Required: []string{key}, Properties: map[string]*huma.Schema{key: {}}},
		})
	}
	return s
}
