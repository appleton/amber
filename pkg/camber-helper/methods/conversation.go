package methods

import "encoding/json"

// The conversation API is scoped to a standalone helper's durable sessions.
const (
	ConversationListMethod        = "camber/conversation/list"
	ConversationSubscribeMethod   = "camber/conversation/subscribe"
	ConversationUnsubscribeMethod = "camber/conversation/unsubscribe"
	ConversationSendMethod        = "camber/conversation/send"
	ConversationCancelMethod      = "camber/conversation/cancel"
	ConversationRespondMethod     = "camber/conversation/respond"
	ConversationDidAppendMethod   = "camber/conversation/didAppend"

	ConversationPageSize        = 128
	ConversationMaxSeq    int64 = 1<<53 - 1
	ConversationErrorCode       = -32040
)

const (
	ConversationDispatchStart = "start"
	ConversationDispatchQueue = "queue"
	ConversationDispatchSteer = "steer"

	ConversationKindACP               = "acp"
	ConversationKindUserMessage       = "userMessage"
	ConversationKindTurnStarted       = "turnStarted"
	ConversationKindTurnEnded         = "turnEnded"
	ConversationKindApprovalRequested = "approvalRequested"
	ConversationKindApprovalResolved  = "approvalResolved"
	ConversationKindQueueChanged      = "queueChanged"
	ConversationKindCancelRequested   = "cancelRequested"
)

const (
	ConversationTurnCompleted   = "completed"
	ConversationTurnCancelled   = "cancelled"
	ConversationTurnFailed      = "failed"
	ConversationTurnInterrupted = "interrupted"

	ConversationApprovalAnswered  = "answered"
	ConversationApprovalAbandoned = "abandoned"
	ConversationApprovalReplaced  = "replaced"

	ConversationQueueAdded   = "added"
	ConversationQueueStarted = "started"
	ConversationQueueDropped = "dropped"
)

// Stable data.reason values for ConversationErrorCode.
const (
	ConversationReasonNotFound        = "NOT_FOUND"
	ConversationReasonBusy            = "BUSY"
	ConversationReasonStaleTurn       = "STALE_TURN"
	ConversationReasonAlreadyResolved = "ALREADY_RESOLVED"
	ConversationReasonCursorAhead     = "CURSOR_AHEAD"
	ConversationReasonIDConflict      = "ID_CONFLICT"
	ConversationReasonForbidden       = "FORBIDDEN"
	ConversationReasonUnsupported     = "UNSUPPORTED"
	ConversationReasonAgentRejected   = "AGENT_REJECTED"
	ConversationReasonDeliveryUnknown = "DELIVERY_UNKNOWN"
)

type ConversationEmpty struct{}

type ConversationSummary struct {
	ConversationID string `json:"conversationId"`
	Title          string `json:"title"`
	AgentServer    string `json:"agentServer"`
}

type ConversationListResult struct {
	Conversations []ConversationSummary `json:"conversations"`
}

type ConversationSubscribe struct {
	ConversationID string `json:"conversationId" minLength:"1"`
	SubscriptionID string `json:"subscriptionId" format:"uuid"`
	AfterSeq       int64  `json:"afterSeq" minimum:"0" maximum:"9007199254740991" doc:"Exclusive cursor; zero requests the entire history."`
}

type ConversationSubscription struct {
	SubscriptionID string              `json:"subscriptionId"`
	HeadSeq        int64               `json:"headSeq"`
	Events         []ConversationEvent `json:"events"`
}

type ConversationUnsubscribe struct {
	SubscriptionID string `json:"subscriptionId" format:"uuid"`
}

type ConversationDelivery struct {
	SubscriptionID string            `json:"subscriptionId"`
	Event          ConversationEvent `json:"event"`
}

type ConversationCommand struct {
	ConversationID string `json:"conversationId" minLength:"1"`
	CommandID      string `json:"commandId" format:"uuid" doc:"Client-generated idempotency key scoped to this conversation."`
}

type ConversationSend struct {
	ConversationCommand
	Dispatch string  `json:"dispatch" enum:"start,queue,steer"`
	Text     string  `json:"text" minLength:"1"`
	TurnID   *string `json:"turnId,omitempty"`
}

type ConversationCancel struct {
	ConversationCommand
	TurnID string `json:"turnId" minLength:"1"`
}

type ConversationRespond struct {
	ConversationCommand
	RequestSeq int64                     `json:"requestSeq" minimum:"1" maximum:"9007199254740991"`
	Answer     ACPApprovalsRespondParams `json:"answer"`
}

type ConversationAck struct {
	ArchivedIDs []string `json:"archivedIds,omitempty"`
	CommandID   string   `json:"commandId"`
	Seq         int64    `json:"seq"`
}

// ConversationEvent stores the original notification object for kind "acp".
type ConversationEvent struct {
	ConversationID string          `json:"conversationId"`
	Seq            int64           `json:"seq"`
	At             string          `json:"at" format:"date-time"`
	Kind           string          `json:"kind" enum:"acp,userMessage,turnStarted,turnEnded,approvalRequested,approvalResolved,queueChanged,cancelRequested"`
	Data           json.RawMessage `json:"data"`
}

type ConversationAgentNotification struct {
	JSONRPC string          `json:"jsonrpc"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params"`
}

type ConversationUserMessage struct {
	TurnID    string `json:"turnId"`
	CommandID string `json:"commandId"`
	Text      string `json:"text"`
	Dispatch  string `json:"dispatch" enum:"start,queue,steer"`
}

// ConversationTurnStarted is also the payload of cancelRequested.
type ConversationTurnStarted struct {
	TurnID string `json:"turnId"`
}

type ConversationTurnEnded struct {
	TurnID string  `json:"turnId"`
	Status string  `json:"status" enum:"completed,cancelled,failed,interrupted"`
	Detail *string `json:"detail,omitempty"`
}

type ConversationApprovalRequested struct {
	Approval ACPApproval `json:"approval"`
}

type ConversationApprovalResolved struct {
	RequestSeq int64  `json:"requestSeq"`
	Reason     string `json:"reason" enum:"answered,abandoned,replaced"`
}

type ConversationQueueChanged struct {
	CommandID string `json:"commandId"`
	Text      string `json:"text"`
	Action    string `json:"action" enum:"added,started,dropped"`
}
