package methods

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/danielgtaylor/huma/v2"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	fixtureCommand      = `"conversationId":"conversation","commandId":"2a723282-93d5-445b-bfaa-e57f7653728c"`
	fixtureID           = `"2a723282-93d5-445b-bfaa-e57f7653728d"`
	fixtureDigest       = `"1111111111111111111111111111111111111111111111111111111111111111"`
	fixtureBinding      = `{"legId":"leg","agentServer":"claude","sessionId":"session"}`
	fixtureApproval     = `{"agentServer":"claude","sessionId":"session","kind":"permission","id":"tool","permission":{"toolCall":{"toolCallId":"tool"},"options":[{"optionId":"yes","name":"Allow","kind":"allow_once"}]}}`
	fixtureCapabilities = `{"auth":{},"mcpCapabilities":{},"promptCapabilities":{"image":true},"sessionCapabilities":{},"steer":true,"goal":false,"rename":false,"delete":false,"mcp":false}`
)

func TestConversationConfigModeWithoutAvailableModes(t *testing.T) {
	const persisted = `{"legId":"leg","options":[],"modes":{"currentModeId":"plan","availableModes":null},"availableCommands":[]}`
	var event ConversationConfigState
	require.NoError(t, json.Unmarshal([]byte(persisted), &event))
	require.NotNil(t, event.Modes)
	wire, err := json.Marshal(event)
	require.NoError(t, err)
	assert.JSONEq(t, strings.Replace(persisted, `"availableModes":null`, `"availableModes":[]`, 1), string(wire))
	assert.Nil(t, event.Modes.AvailableModes)
}

func TestConversationV2CommandUnions(t *testing.T) {
	t.Run("open", func(t *testing.T) {
		for _, fixture := range []string{
			`{"conversationId":"conversation","intent":"view"}`,
			`{"conversationId":"conversation","intent":"inspect"}`,
			`{"conversationId":"conversation","intent":"draft","agentServer":"claude","cwd":"/repo","workspace":"project","workingDirectories":["/repo"],"setup":{"newSessionMeta":{"claudeCode":{"options":{"promptSuggestions":true},"emitRawSDKMessages":[{"type":"prompt_suggestion"},{"type":"active_goal"}]}}}}`,
		} {
			roundTripConversationFixture[ConversationOpen](t, fixture)
		}
	})
	t.Run("sendBlocks", func(t *testing.T) {
		for _, fixture := range []string{
			`"dispatch":"start","text":"","content":[{"type":"image","data":"YQ==","mimeType":"image/png"}]`,
			`"dispatch":"queue","text":"message","content":[{"type":"text","text":"message"}],"itemId":` + fixtureID,
			`"dispatch":"steer","text":"message","content":[{"type":"text","text":"message"}],"turnId":"turn"`,
			`"dispatch":"start","text":"","content":[],"uploadHandle":"upload"`,
		} {
			roundTripConversationFixture[ConversationSendBlocks](t, commandFixture(fixture))
		}
	})
	t.Run("updateQueue", func(t *testing.T) {
		for _, fixture := range []string{
			`"action":"edit","text":"edited","content":[{"type":"text","text":"edited"}]`,
			`"action":"move"`,
			`"action":"move","beforeItemId":"2a723282-93d5-445b-bfaa-e57f7653728e"`,
			`"action":"remove"`,
			`"action":"dispatch","dispatchPolicy":"idle"`,
			`"action":"dispatch","dispatchPolicy":"steer"`,
			`"action":"dispatch","dispatchPolicy":"interrupt"`,
		} {
			roundTripConversationFixture[ConversationUpdateQueue](t, commandFixture(`"expectedQueueRevision":0,"itemId":`+fixtureID+","+fixture))
		}
	})
	t.Run("cancelTurn", func(t *testing.T) {
		for _, policy := range []string{"drop", "drain"} {
			roundTripConversationFixture[ConversationCancelTurn](t, commandFixture(fmt.Sprintf(`"turnId":"turn","queuePolicy":%q`, policy)))
		}
	})
	t.Run("configure", func(t *testing.T) {
		for _, fixture := range []string{
			`"modeId":"edit"`,
			`"optionId":"model","value":"sonnet"`,
			`"optionId":"confirm","value":false`,
		} {
			roundTripConversationFixture[ConversationConfigure](t, commandFixture(`"expectedLeg":"leg",`+fixture))
		}
	})
	t.Run("retry", func(t *testing.T) {
		roundTripConversationFixture[ConversationRetry](t, commandFixture(`"failedTurnId":"turn","intent":"restore"`))
		roundTripConversationFixture[ConversationRetry](t, commandFixture(`"draftAttemptId":"draft","intent":"resend"`))
	})
	t.Run("manage", func(t *testing.T) {
		for _, action := range []string{"archive", "restore", "delete"} {
			roundTripConversationFixture[ConversationManage](t, commandFixture(fmt.Sprintf(`"action":%q,"expectedBinding":%s`, action, fixtureBinding)))
		}
		roundTripConversationFixture[ConversationManage](t, commandFixture(`"action":"delete","expectedBinding":null`))
	})
	t.Run("goal", func(t *testing.T) {
		for _, action := range []string{"pause", "resume", "clear"} {
			roundTripConversationFixture[ConversationGoalAction](t, commandFixture(fmt.Sprintf(`"action":%q,"expectedLeg":"leg"`, action)))
		}
	})
	t.Run("mcp", func(t *testing.T) {
		for _, operation := range []string{
			`{"type":"setServerDisabled","serverName":"server","disabled":false}`,
			`{"type":"deleteSecrets","serverID":"id","serverURL":"https://example.com"}`,
			`{"type":"authenticate","serverID":"id","serverURL":"https://example.com","serverName":"server"}`,
			`{"type":"setInputVariable","serverID":"id","serverURL":"https://example.com","variableName":"name","value":""}`,
		} {
			roundTripConversationFixture[ConversationMCPChange](t, commandFixture(`"operation":`+operation))
		}
	})
	t.Run("approval", func(t *testing.T) {
		for _, answer := range []string{
			`{"kind":"permission","optionId":"allow"}`,
			`{"kind":"elicitation","action":"accept","content":{"name":"answer"}}`,
			`{"kind":"elicitation","action":"decline"}`,
			`{"kind":"elicitation","action":"cancel"}`,
		} {
			answer = strings.TrimPrefix(answer, "{")
			roundTripConversationFixture[ConversationRespond](t, commandFixture(`"requestSeq":1,"answer":{"agentServer":"claude","sessionId":"session","id":"card",`+answer))
		}
	})
	t.Run("payloadTarget", func(t *testing.T) {
		roundTripConversationFixture[ConversationReadPayload](t, `{"conversationId":"conversation","eventSeq":1,"offset":0,"length":262144}`)
		roundTripConversationFixture[ConversationReadPayload](t, `{"conversationId":"conversation","uploadHandle":"upload","offset":0,"length":12}`)
	})
	t.Run("debugTarget", func(t *testing.T) {
		roundTripConversationFixture[ConversationDebugRead](t, `{"agentServer":"claude","captureId":"capture","limit":10}`)
		roundTripConversationFixture[ConversationDebugSetCapture](t, `{"agentServer":"claude","conversationId":"conversation","enabled":false}`)
	})
}

func TestConversationV2ACPAndAgentUnions(t *testing.T) {
	t.Run("contentBlocks", func(t *testing.T) {
		for _, fixture := range []string{
			`{"type":"text","text":"hello","_meta":{"custom":{"counter":9007199254740993}},"annotations":{"audience":["user"],"priority":0.5}}`,
			`{"type":"image","data":"YQ==","mimeType":"image/png","uri":null,"annotations":null,"_meta":null}`,
			`{"type":"audio","data":"YQ==","mimeType":"audio/mp3"}`,
			`{"type":"resource_link","uri":"file:///repo/file","name":"file","size":5,"title":"File"}`,
			`{"type":"resource","resource":{"uri":"file:///repo/file","text":"body","mimeType":"text/plain"}}`,
			`{"type":"resource","resource":{"uri":"file:///repo/audio","blob":"YQ==","mimeType":null}}`,
		} {
			block := roundTripConversationFixture[ConversationContentBlock](t, fixture)
			_, err := block.ACPContentBlock()
			assert.NoError(t, err)
			if strings.Contains(fixture, "9007199254740993") {
				assert.Contains(t, string(block.RawMessage), "9007199254740993")
			}
		}
	})
	t.Run("configOptions", func(t *testing.T) {
		for _, fixture := range []string{
			`{"type":"boolean","id":"confirm","name":"Confirm","currentValue":false}`,
			`{"type":"select","id":"model","name":"Model","currentValue":"default","options":[{"name":"Default","value":"default"}]}`,
			`{"type":"select","id":"model","name":"Model","currentValue":"default","options":[{"group":"family","name":"Family","options":[{"name":"Default","value":"default"}]}]}`,
			`{"type":"select","id":"model","name":"Model","currentValue":"default","options":[]}`,
		} {
			roundTripConversationFixture[ConversationConfigOption](t, fixture)
		}
	})
	t.Run("authMethods", func(t *testing.T) {
		for _, fixture := range []string{
			`{"id":"oauth","name":"Open browser"}`,
			`{"type":"terminal","id":"cli","name":"Authenticate in terminal","args":["login"]}`,
			`{"type":"env_var","id":"api","name":"API key","vars":[{"name":"API_KEY","secret":true}]}`,
		} {
			roundTripConversationFixture[ConversationAgentAuthMethod](t, fixture)
		}
	})
	t.Run("debugEntries", func(t *testing.T) {
		for _, fixture := range []string{
			`{"_direction":"outgoing","_type":"request","id":1,"method":"session/new","params":{"cwd":"/repo"}}`,
			`{"_direction":"incoming","_type":"response","id":1,"method":"session/new","result":{"sessionId":"session"}}`,
			`{"_direction":"incoming","_type":"response","id":1,"error":{"code":-32603,"message":"failed"}}`,
			`{"_direction":"incoming","_type":"notification","method":"session/update","params":{"sessionId":"session","update":{}}}`,
		} {
			roundTripConversationFixture[ConversationDebugEntry](t, fixture)
		}
	})
}

func TestConversationV2EventUnions(t *testing.T) {
	legacyLeg := `{"schemaVersion":1,"events":[],"turns":[],"plan":null,"handoffId":"handoff","ordinal":0,"source":` + fixtureBinding + `,"target":` + fixtureBinding + `,"createdAt":null}`
	legacyUser := `"commandId":` + fixtureID + `,"turnId":"turn","text":"hi","dispatch":"start"`
	for _, test := range []struct{ kind, payload string }{
		{ConversationKindACP, `{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"sid","update":{"sessionUpdate":"future_extension","unknown":["a",3]},"_meta":{"x":4}},"extra":true}`},
		{ConversationKindACP, `{"jsonrpc":"2.0","method":"_poolside/compaction_update","params":{"id":"compact","phase":"completed","summary":"summary"}}`},
		{ConversationKindACP, `{"jsonrpc":"2.0","method":"_claude/sdkMessage","params":{"sessionId":"sid","message":{"type":"active_goal"}}}`},
		{ConversationKindACP, `{"payloadRef":{"digest":` + fixtureDigest + `,"size":300000}}`},
		{ConversationKindUserMessage, "{" + legacyUser + "}"},
		{ConversationKindUserMessage, "{" + legacyUser + `,"messageId":"message","retryOf":"original","content":[{"type":"text","text":"hi"}]}`},
		{ConversationKindTurnStarted, `{"turnId":"turn"}`},
		{ConversationKindTurnEnded, `{"turnId":"turn","status":"completed"}`},
		{ConversationKindTurnEnded, `{"turnId":"turn","status":"failed","error":{"code":-32040,"message":"failure","data":{"reason":"AGENT_REJECTED"}},"retryOf":"original"}`},
		{ConversationKindCancelRequested, `{"turnId":"turn"}`},
		{ConversationKindQueueChanged, `{"commandId":` + fixtureID + `,"text":"hi","action":"added"}`},
		{ConversationKindQueueChanged, `{"commandId":` + fixtureID + `,"text":"hi","action":"moved","itemId":` + fixtureID + `,"revision":1}`},
		{ConversationKindApprovalRequested, `{"approval":` + fixtureApproval + `}`},
		{ConversationKindApprovalRequested, `{"approval":` + fixtureApproval + `,"generation":"generation"}`},
		{ConversationKindApprovalRequested, `{"generation":"generation","approval":{"agentServer":"claude","sessionId":"session","kind":"elicitation","id":"form","elicitation":{"mode":"form","message":"Enter a label","elicitationId":"form","requestedSchema":{"type":"object","properties":{"label":{"type":"string"}}}}}}`},
		{ConversationKindApprovalRequested, `{"generation":"generation","approval":{"agentServer":"claude","sessionId":"session","kind":"elicitation","id":"browser","elicitation":{"mode":"url","message":"Continue in a browser","elicitationId":"browser","url":"https://example.com"}}}`},
		{ConversationKindApprovalResolved, `{"requestSeq":1,"reason":"replaced"}`},
		{ConversationKindApprovalResolved, `{"requestSeq":1,"reason":"answered","generation":"generation"}`},
		{ConversationKindSessionBound, `{"legId":"leg","agentServer":"claude","sessionId":"session","cwd":"/repo","workingDirectories":[]}`},
		{ConversationKindSessionState, `{"legId":"leg","loadState":"ready","historyState":"ready","readOnly":false,"capabilities":` + fixtureCapabilities + `}`},
		{ConversationKindLegacyLeg, legacyLeg},
		{ConversationKindImportCompleted, `{"legId":"leg","sourceBinding":` + fixtureBinding + `,"historyState":"ready","replayCount":1}`},
		{ConversationKindHandoffChanged, `{"handoffId":"handoff","sourceLeg":"leg","targetAgentServer":"codex","phase":"staged","sourceHeadSeq":1}`},
		{ConversationKindConfigState, `{"legId":"leg","options":[],"modes":null,"availableCommands":[{"name":"example","description":"Example","input":{"hint":"input"}}]}`},
		{ConversationKindSummaryChanged, `{"changedFields":["title"],"title":"Title"}`},
		{ConversationKindOperationSettled, `{"commandId":` + fixtureID + `,"operation":"rename","outcome":"succeeded"}`},
		{ConversationKindHistoryRebased, `{"previousRevision":0,"revision":1,"legacyLegs":[` + legacyLeg + `],"stagedReplayRange":{"firstSeq":1,"lastSeq":1},"activeLegId":"leg"}`},
	} {
		t.Run(test.kind, func(t *testing.T) {
			roundTripConversationFixture[ConversationEventV2](t, eventFixture(test.kind, 2, test.payload))
		})
	}
}

func TestConversationV2RejectsInvalidWire(t *testing.T) {
	for _, test := range []struct {
		name  string
		input string
		check func(json.RawMessage) error
	}{
		{"missing cursor", `{"conversationId":"conversation","subscriptionId":` + fixtureID + `,"storeId":` + fixtureID + `}`, rejectConversationFixture[ConversationSubscribeV2]},
		{"negative cursor", subscribeFixture("-1"), rejectConversationFixture[ConversationSubscribeV2]},
		{"fractional cursor", subscribeFixture("1.25"), rejectConversationFixture[ConversationSubscribeV2]},
		{"unsafe cursor", subscribeFixture("9007199254740992"), rejectConversationFixture[ConversationSubscribeV2]},
		{"wrong casing", strings.Replace(subscribeFixture("0"), "afterSeq", "AfterSeq", 1), rejectConversationFixture[ConversationSubscribeV2]},
		{"unknown field", commandFixture(`"throughSeq":1,"sourceEndpoint":"forged"`), rejectConversationFixture[ConversationMarkRead]},
		{"duplicate field", commandFixture(`"throughSeq":1,"throughSeq":2`), rejectConversationFixture[ConversationMarkRead]},
		{"null array", commandFixture(`"dispatch":"start","text":"hi","content":null`), rejectConversationFixture[ConversationSendBlocks]},
		{"blank prompt", commandFixture(`"dispatch":"queue","text":"hi","content":[{"type":"text","text":" " }]`), rejectConversationFixture[ConversationSendBlocks]},
		{"malformed block", `{"type":"image","data":"YQ=="}`, rejectConversationFixture[ConversationContentBlock]},
		{"unknown block", `{"type":"future","text":"message"}`, rejectConversationFixture[ConversationContentBlock]},
		{"two embedded resource variants", `{"type":"resource","resource":{"uri":"file:///repo/file","blob":"YQ==","text":"body"}}`, rejectConversationFixture[ConversationContentBlock]},
		{"steer lacks turn", commandFixture(`"dispatch":"steer","text":"hi","content":[{"type":"text","text":"hi"}]`), rejectConversationFixture[ConversationSendBlocks]},
		{"forged binding", commandFixture(`"dispatch":"start","text":"hi","content":[{"type":"text","text":"hi"}],"newSessionMeta":{"camber/conversation_id":"other"}`), rejectConversationFixture[ConversationSendBlocks]},
		{"forged host instructions", commandFixture(`"dispatch":"start","text":"hi","content":[{"type":"text","text":"hi"}],"newSessionMeta":{"claudeCode":{"options":{"appendSystemPrompt":"test secret"}}}`), rejectConversationFixture[ConversationSendBlocks]},
		{"both config branches", commandFixture(`"expectedLeg":"leg","modeId":"edit","optionId":"confirm","value":true`), rejectConversationFixture[ConversationConfigure]},
		{"wrong config value type", commandFixture(`"expectedLeg":"leg","optionId":"confirm","value":0`), rejectConversationFixture[ConversationConfigure]},
		{"wrong queue action fields", commandFixture(`"itemId":` + fixtureID + `,"expectedQueueRevision":1,"action":"remove","dispatchPolicy":"idle"`), rejectConversationFixture[ConversationUpdateQueue]},
		{"both retry targets", commandFixture(`"failedTurnId":"turn","draftAttemptId":"draft","intent":"resend"`), rejectConversationFixture[ConversationRetry]},
		{"both payload targets", `{"conversationId":"conversation","eventSeq":1,"uploadHandle":"upload","offset":0,"length":1}`, rejectConversationFixture[ConversationReadPayload]},
		{"unsafe payload range", `{"conversationId":"conversation","eventSeq":1,"offset":9007199254740991,"length":1}`, rejectConversationFixture[ConversationReadPayload]},
		{"oversized decoded chunk", `{"conversationId":"conversation","uploadId":` + fixtureID + `,"offset":0,"bytes":"` + strings.Repeat("A", 349528) + `"}`, rejectConversationFixture[ConversationWriteUpload]},
		{"bad MCP discriminator", commandFixture(`"operation":{"type":"deleteSecrets","serverID":"id","serverURL":"https://example.com","value":"test secret"}`), rejectConversationFixture[ConversationMCPChange]},
		{"approval action mismatch", commandFixture(`"requestSeq":1,"answer":{"agentServer":"claude","sessionId":"session","id":"card","kind":"permission","action":"accept"}`), rejectConversationFixture[ConversationRespond]},
		{"wrong event data", eventFixture("turnStarted", 2, `{"title":"not a turn"}`), rejectConversationFixture[ConversationEventV2]},
		{"zero event seq", eventFixture("turnStarted", 0, `{"turnId":"turn"}`), rejectConversationFixture[ConversationEventV2]},
		{"empty event turn", eventFixture("turnStarted", 2, `{"turnId":""}`), rejectConversationFixture[ConversationEventV2]},
		{"approval without display", eventFixture("approvalRequested", 2, `{"generation":"generation","approval":{"agentServer":"claude","sessionId":"session","kind":"permission","id":"permission"}}`), rejectConversationFixture[ConversationEventV2]},
		{"future approval seq", eventFixture("approvalResolved", 2, `{"requestSeq":2,"reason":"answered"}`), rejectConversationFixture[ConversationEventV2]},
		{"ACP request", eventFixture("acp", 2, `{"jsonrpc":"2.0","method":"session/request_permission","id":0,"params":{}}`), rejectConversationFixture[ConversationEventV2]},
		{"invalid session update", eventFixture("acp", 2, `{"jsonrpc":"2.0","method":"session/update","params":{"update":[]}}`), rejectConversationFixture[ConversationEventV2]},
		{"page gap", `{"subscriptionId":` + fixtureID + `,"storeId":` + fixtureID + `,"revision":0,"headSeq":3,"events":[` + eventFixture("turnStarted", 1, `{"turnId":"turn"}`) + "," + eventFixture("turnStarted", 3, `{"turnId":"turn2"}`) + `]}`, rejectConversationFixture[ConversationSubscriptionV2]},
	} {
		t.Run(test.name, func(t *testing.T) {
			err := test.check(json.RawMessage(test.input))
			require.Error(t, err)
			assert.NotContains(t, err.Error(), "test secret")
		})
	}
}

func TestConversationV2TransportFixtures(t *testing.T) {
	for _, cursor := range []string{"0", "9007199254740991"} {
		roundTripConversationFixture[ConversationSubscribeV2](t, subscribeFixture(cursor))
	}
	roundTripConversationFixture[ConversationActivateSubscription](t, `{"subscriptionId":`+fixtureID+`}`)
	roundTripConversationFixture[ConversationSetPresence](t, `{"subscriptionId":`+fixtureID+`,"visible":true,"focused":false}`)

	emptyPage := `{"subscriptionId":` + fixtureID + `,"headSeq":0,"events":[],"storeId":` + fixtureID + `,"revision":0}`
	roundTripConversationFixture[ConversationSubscriptionV2](t, emptyPage)
	first := eventFixture(ConversationKindTurnStarted, 1, `{"turnId":"turn"}`)
	second := eventFixture(ConversationKindTurnEnded, 2, `{"turnId":"turn","status":"completed"}`)
	inFlight := `{"subscriptionId":` + fixtureID + `,"headSeq":4,"events":[` + first + "," + second + `],"storeId":` + fixtureID + `,"revision":1}`
	roundTripConversationFixture[ConversationSubscriptionV2](t, inFlight)
	batch := roundTripConversationFixture[ConversationBatchV2](t, `{"subscriptionId":`+fixtureID+`,"events":[`+first+","+second+`]}`)
	assert.NoError(t, batch.CheckAck(ConversationBatchAck{AppliedSeq: 2}))
	assert.Error(t, batch.CheckAck(ConversationBatchAck{AppliedSeq: 1}))
	roundTripConversationFixture[ConversationDeliveryV2](t, `{"subscriptionId":`+fixtureID+`,"event":`+second+`}`)

	roundTripConversationFixture[ConversationOpenResult](t, `{"binding":null,"state":{"legId":null,"loadState":"idle","historyState":"empty","readOnly":false,"capabilities":`+fixtureCapabilities+`},"readOnly":false,"revision":0}`)
	roundTripConversationFixture[ConversationBeginUpload](t, `{"conversationId":"conversation","uploadId":`+fixtureID+`,"size":1,"digest":`+fixtureDigest+`}`)
	roundTripConversationFixture[ConversationWriteUpload](t, `{"conversationId":"conversation","uploadId":`+fixtureID+`,"offset":0,"bytes":"YQ=="}`)
	roundTripConversationFixture[ConversationFinishUpload](t, `{"conversationId":"conversation","uploadId":`+fixtureID+`,"digest":`+fixtureDigest+`}`)
	roundTripConversationFixture[ConversationReadPayloadResult](t, `{"bytes":"YQ==","total":1,"digest":`+fixtureDigest+`}`)
}

func TestConversationV2NegotiationAndLegacyAck(t *testing.T) {
	capability := roundTripConversationFixture[ConversationCapability](t, `{"pagedHistory":true,"deferSettledTools":true,"packedTail":true,"boundedTail":true,"turnPaging":true,"batchDelivery":true,"protocolVersion":2,"storeId":`+fixtureID+`,"mode":"owned"}`)
	assert.Equal(t, NewConversationCapability(capability.StoreID), capability)
	assert.True(t, capability.SupportsVersion(2))
	assert.False(t, capability.SupportsVersion(1))
	assert.False(t, (ConversationCapability{}).SupportsVersion(2))
	roundTripConversationFixture[ConversationErrorData](t, `{"reason":"CORRUPT_HISTORY","conversationId":"conversation","seq":1}`)

	// The v2 command result reuses the frozen Ack verbatim.
	roundTripConversationFixture[ConversationAck](t, `{"commandId":`+fixtureID+`,"seq":9007199254740991}`)
}

func TestConversationV2OpenAPIDictionary(t *testing.T) {
	api := conversationSchemaAPI{spec: huma.DefaultConfig("fixture", "1").OpenAPI}
	RegisterConversationV2Schemas(api)
	spec := api.OpenAPI()
	assert.Len(t, spec.Paths, 36)
	for _, method := range []string{ConversationReadPreviewsMethod, ConversationReadSubagentMethod, ConversationReadTurnsMethod, ConversationSubscribeV2Method, ConversationSendBlocksMethod, ConversationAgentStateMethod, ConversationDebugReadMethod} {
		require.Contains(t, spec.Paths, "/"+method)
		require.NotNil(t, spec.Paths["/"+method].Post.RequestBody)
		require.Contains(t, spec.Paths["/"+method].Post.Responses, "200")
	}
	for _, method := range []string{ConversationOverviewDidChangeMethod, ConversationAgentDidChangeMethod, ConversationDebugDidChangeMethod} {
		assert.Equal(t, method+" (client side)", spec.Paths["/"+method].Post.Summary)
	}
	assert.Contains(t, spec.Components.Schemas.Map(), "ConversationErrorData")
	assert.Contains(t, spec.Components.Schemas.Map(), "ConversationCapability")
	assert.Contains(t, spec.Components.Schemas.Map(), "ConversationDeliveryV2")
	assert.NotContains(t, spec.Paths, "/"+ConversationSendMethod)
	assert.NotContains(t, spec.Paths, "/"+ConversationCancelMethod)
}

type conversationSchemaAPI struct {
	huma.API
	spec *huma.OpenAPI
}

func (api conversationSchemaAPI) OpenAPI() *huma.OpenAPI { return api.spec }

func roundTripConversationFixture[T any](t *testing.T, input string) T {
	t.Helper()
	value, err := DecodeConversationV2[T](json.RawMessage(input))
	require.NoError(t, err, "%s", input)
	encoded, err := json.Marshal(value)
	require.NoError(t, err)
	assert.JSONEq(t, input, string(encoded))
	return value
}

func rejectConversationFixture[T any](raw json.RawMessage) error {
	var params T
	return ValidateConversationV2Params(raw, &params)
}

func commandFixture(fields string) string {
	return "{" + fixtureCommand + "," + fields + "}"
}

func subscribeFixture(cursor string) string {
	return `{"conversationId":"conversation","subscriptionId":` + fixtureID + `,"storeId":` + fixtureID + `,"afterSeq":` + cursor + "}"
}

func eventFixture(kind string, seq int, payload string) string {
	return fmt.Sprintf(`{"conversationId":"conversation","seq":%d,"at":"2026-11-29T13:00:00Z","kind":%q,"data":%s}`, seq, kind, payload)
}
