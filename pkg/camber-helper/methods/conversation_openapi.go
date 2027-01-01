package methods

import (
	"net/http"

	"github.com/danielgtaylor/huma/v2"
)

// RegisterConversationV2Schemas adds the owned wire dictionary to the helper's
// OpenAPI document. It declares schemas only. The handler controls availability
// and dispatch for each transport and protocol profile.
func RegisterConversationV2Schemas(api huma.API) {
	// The owned projection and the elicitation UI still share these payload types.
	// Register them independently of the retired RPC operations.
	schemas := api.OpenAPI().Components.Schemas
	conversationSchemaRef[ACPCompactionNotification](schemas)
	conversationSchemaRef[ACPElicitationParams](schemas)
	conversationSchemaRef[ACPElicitationOutput](schemas)
	registerConversationSchema[ConversationOpen, ConversationOpenResult](api, ConversationOpenMethod)
	registerConversationSchema[ConversationReadPreviews, ConversationPreviews](api, ConversationReadPreviewsMethod)
	registerConversationSchema[ConversationReadSubagent, ConversationSubagentHistory](api, ConversationReadSubagentMethod)
	registerConversationSchema[ConversationReadTurns, ConversationTurnPage](api, ConversationReadTurnsMethod)
	registerConversationSchema[ConversationSubscribeV2, ConversationSubscriptionV2](api, ConversationSubscribeV2Method)
	registerConversationSchema[ConversationActivateSubscription, ConversationEmpty](api, ConversationActivateSubscriptionMethod)
	registerConversationSchema[ConversationSetPresence, ConversationEmpty](api, ConversationSetPresenceMethod)
	registerConversationSchema[ConversationOverview, ConversationOverviewResult](api, ConversationOverviewMethod)
	registerConversationSchema[ConversationSendBlocks, ConversationAck](api, ConversationSendBlocksMethod)
	registerConversationSchema[ConversationUpdateQueue, ConversationAck](api, ConversationUpdateQueueMethod)
	registerConversationSchema[ConversationCancelTurn, ConversationAck](api, ConversationCancelTurnMethod)
	registerConversationSchema[ConversationRetry, ConversationAck](api, ConversationRetryMethod)
	registerConversationSchema[ConversationConfigure, ConversationAck](api, ConversationConfigureMethod)
	registerConversationSchema[ConversationStageHandoff, ConversationAck](api, ConversationStageHandoffMethod)
	registerConversationSchema[ConversationGoalAction, ConversationAck](api, ConversationGoalActionMethod)
	registerConversationSchema[ConversationRename, ConversationAck](api, ConversationRenameMethod)
	registerConversationSchema[ConversationManage, ConversationAck](api, ConversationManageMethod)
	registerConversationSchema[ConversationMarkRead, ConversationAck](api, ConversationMarkReadMethod)
	registerConversationSchema[ConversationMCPSettings, ConversationMCPSettingsResult](api, ConversationMCPSettingsMethod)
	registerConversationSchema[ConversationMCPChange, ConversationAck](api, ConversationMCPChangeMethod)
	registerConversationSchema[ConversationReadPayload, ConversationReadPayloadResult](api, ConversationReadPayloadMethod)
	registerConversationSchema[ConversationBeginUpload, ConversationEmpty](api, ConversationBeginUploadMethod)
	registerConversationSchema[ConversationWriteUpload, ConversationEmpty](api, ConversationWriteUploadMethod)
	registerConversationSchema[ConversationFinishUpload, ConversationFinishUploadResult](api, ConversationFinishUploadMethod)

	registerConversationSchema[ConversationAgentState, ConversationAgentStateResult](api, ConversationAgentStateMethod)
	registerConversationSchema[ConversationAgentHistory, ConversationAgentHistoryResult](api, ConversationAgentHistoryMethod)
	registerConversationSchema[ConversationAgentRefreshConfig, ConversationAgentStateResult](api, ConversationAgentRefreshConfigMethod)
	registerConversationSchema[ConversationAgentAuthenticate, ConversationAgentOperationResult](api, ConversationAgentAuthenticateMethod)
	registerConversationSchema[ConversationAgentLogout, ConversationAgentOperationResult](api, ConversationAgentLogoutMethod)
	registerConversationSchema[ConversationAgentRestart, ConversationAgentOperationResult](api, ConversationAgentRestartMethod)
	registerConversationSchema[ConversationDebugSetCapture, ConversationDebugState](api, ConversationDebugSetCaptureMethod)
	registerConversationSchema[ConversationDebugRead, ConversationDebugReadResult](api, ConversationDebugReadMethod)
	registerConversationSchema[ConversationDebugClear, ConversationDebugState](api, ConversationDebugClearMethod)

	publishConversationNotification[ConversationOverviewDidChange](api, ConversationOverviewDidChangeMethod)
	publishConversationNotification[ConversationAgentDidChange](api, ConversationAgentDidChangeMethod)
	publishConversationNotification[ConversationDebugDidChange](api, ConversationDebugDidChangeMethod)

	r := api.OpenAPI().Components.Schemas
	conversationSchemaRef[ConversationCapability](r)
	conversationSchemaRef[ConversationErrorData](r)
	// Both versions use the same didAppend method name.
	conversationSchemaRef[ConversationDeliveryV2](r)
	conversationSchemaRef[ConversationBatchV2](r)
	conversationSchemaRef[ConversationBatchAck](r)
}

func registerConversationSchema[In, Out any](api huma.API, method string) {
	spec := api.OpenAPI()
	path := "/" + method
	if op := spec.Paths[path]; op != nil && op.Post != nil {
		return
	}
	r := spec.Components.Schemas
	spec.AddOperation(&huma.Operation{
		OperationID: method,
		Method:      http.MethodPost,
		Path:        path,
		RequestBody: &huma.RequestBody{
			Required: true,
			Content:  conversationSchemaContent(conversationSchemaRef[In](r)),
		},
		Responses: map[string]*huma.Response{
			"200": {Description: "JSON-RPC result", Content: conversationSchemaContent(conversationSchemaRef[Out](r))},
		},
	})
}

func publishConversationNotification[In any](api huma.API, method string) {
	registerConversationSchema[In, ConversationEmpty](api, method)
	api.OpenAPI().Paths["/"+method].Post.Summary = method + " (client side)"
}

func conversationSchemaContent(s *huma.Schema) map[string]*huma.MediaType {
	return map[string]*huma.MediaType{"application/json": {Schema: s}}
}
