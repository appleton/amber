package methods

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"reflect"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/danielgtaylor/huma/v2"
)

// DecodeConversationV2 validates the wire JSON before decoding it into a Go
// value. Use it on enabled v2 boundaries even when generic helper validation
// is disabled. Errors describe the constraint without echoing input values.
func DecodeConversationV2[T any](raw json.RawMessage) (T, error) {
	var value T
	err := decodeConversationV2(raw, &value)
	return value, err
}

func decodeConversationV2(raw json.RawMessage, dst any) error {
	if !utf8.Valid(raw) {
		return errors.New("expected UTF-8 JSON")
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	input, err := readConversationJSON(dec)
	if err != nil {
		return err
	}
	if _, err := dec.Token(); err != io.EOF {
		return errors.New("expected one JSON value")
	}

	typeOf := reflect.TypeOf(dst).Elem()
	entry, found := conversationSchemas.Load(typeOf)
	if !found {
		registry := huma.NewMapRegistry("#/components/schemas/", huma.DefaultSchemaNamer)
		schema := registry.Schema(typeOf, false, typeOf.Name())
		entry, _ = conversationSchemas.LoadOrStore(typeOf, conversationValidationSchema{registry, schema})
	}
	spec := entry.(conversationValidationSchema)
	var validation huma.ValidateResult
	huma.Validate(spec.registry, spec.schema, &huma.PathBuffer{}, huma.ModeWriteToServer, input, &validation)
	if len(validation.Errors) != 0 {
		// Huma can include submitted values in validation errors. Report the
		// schema failure without copying JSON params into an RPC error.
		return errors.New("conversation payload does not match its schema")
	}
	if !exactConversationShape(spec.registry, spec.schema, input) {
		return errors.New("invalid conversation field spelling or null value")
	}
	if err := json.Unmarshal(raw, dst); err != nil {
		return errors.New("invalid conversation value")
	}
	return validateConversationSemantics(dst)
}

// ValidateConversationV2Params checks a request already decoded by the helper
// dispatcher. The supplied value must be a pointer to the decoded param type.
func ValidateConversationV2Params(raw json.RawMessage, params any) error {
	typ := reflect.TypeOf(params)
	if typ == nil || typ.Kind() != reflect.Pointer {
		return errors.New("expected a conversation params pointer")
	}
	return decodeConversationV2(raw, reflect.New(typ.Elem()).Interface())
}

type conversationValidationSchema struct {
	registry huma.Registry
	schema   *huma.Schema
}

var conversationSchemas sync.Map

func readConversationJSON(dec *json.Decoder) (any, error) {
	token, err := dec.Token()
	if err != nil {
		return nil, errors.New("expected JSON")
	}
	switch token {
	case json.Delim('{'):
		object := make(map[string]any)
		for dec.More() {
			token, err := dec.Token()
			key, ok := token.(string)
			if err != nil || !ok {
				return nil, errors.New("expected a JSON property")
			}
			if _, duplicate := object[key]; duplicate {
				return nil, errors.New("duplicate JSON property")
			}
			value, err := readConversationJSON(dec)
			if err != nil {
				return nil, err
			}
			object[key] = value
		}
		if _, err := dec.Token(); err != nil {
			return nil, errors.New("expected end of JSON object")
		}
		return object, nil
	case json.Delim('['):
		list := make([]any, 0)
		for dec.More() {
			value, err := readConversationJSON(dec)
			if err != nil {
				return nil, err
			}
			list = append(list, value)
		}
		if _, err := dec.Token(); err != nil {
			return nil, errors.New("expected end of JSON array")
		}
		return list, nil
	default:
		return token, nil
	}
}

// Huma's shared validator accepts differently cased fields and explicit null
// for optional fields. Keep v2 exact without changing those legacy settings.
func exactConversationShape(r huma.Registry, s *huma.Schema, v any) bool {
	if s.Ref != "" {
		s = r.SchemaFromRef(s.Ref)
	}
	if !matchesConversationVariant(r, s.OneOf, v) || !matchesConversationVariant(r, s.AnyOf, v) {
		return false
	}
	switch v := v.(type) {
	case nil:
		return s.Nullable || (s.Type == "" && len(s.OneOf) == 0 && len(s.AnyOf) == 0)
	case map[string]any:
		for key, value := range v {
			if prop, ok := s.Properties[key]; ok {
				if !exactConversationShape(r, prop, value) {
					return false
				}
				continue
			}
			switch extra := s.AdditionalProperties.(type) {
			case bool:
				if !extra {
					return false
				}
			case *huma.Schema:
				if !exactConversationShape(r, extra, value) {
					return false
				}
			}
		}
	case []any:
		if s.Items != nil {
			for _, item := range v {
				if !exactConversationShape(r, s.Items, item) {
					return false
				}
			}
		}
	}
	return true
}

func matchesConversationVariant(r huma.Registry, variants []*huma.Schema, v any) bool {
	if len(variants) == 0 {
		return true
	}
	for _, variant := range variants {
		var validation huma.ValidateResult
		huma.Validate(r, variant, &huma.PathBuffer{}, huma.ModeWriteToServer, v, &validation)
		if len(validation.Errors) == 0 && exactConversationShape(r, variant, v) {
			return true
		}
	}
	return false
}

func validateConversationSemantics(dst any) error {
	switch p := dst.(type) {
	case *ConversationOpen:
		if p.ExpectedDraftCwd != nil && (p.Intent != "draft" || p.Cwd == nil || p.ExpectedDraftAgentServer != nil || p.Setup != nil) {
			return errors.New("invalid draft directory change")
		}
		if p.DiscoveredSessionID != nil {
			if p.Intent != "inspect" || p.AgentServer == nil || p.Workspace == nil || p.Setup != nil || p.WorkingDirectories != nil || p.ExpectedDraftAgentServer != nil {
				return errors.New("invalid discovered history inspection")
			}
			break
		}
		if p.Intent == "draft" && p.AgentServer == nil {
			return errors.New("draft intent requires agentServer")
		}
		if p.Intent != "draft" && (p.AgentServer != nil || p.Cwd != nil || p.Workspace != nil || p.WorkingDirectories != nil || p.Setup != nil) {
			return errors.New("creation fields require draft intent")
		}
	case *ConversationSendBlocks:
		if p.DraftTitleReset != nil && p.Dispatch != ConversationDispatchStart {
			return errors.New("draft title reset requires starting a turn")
		}
		if p.DraftConfig != nil && p.Dispatch != "start" {
			return errors.New("draft options require first send")
		}
		if (p.Dispatch == ConversationDispatchSteer) != (p.TurnID != nil) {
			return errors.New("turnId must be supplied exactly for steer")
		}
		if p.UploadHandle != nil {
			if len(p.Content) != 0 {
				return errors.New("uploadHandle and inline content are mutually exclusive")
			}
		} else if !hasConversationContent(p.Content) {
			return errors.New("content must contain a meaningful block")
		}
	case *ConversationUpdateQueue:
		switch p.Action {
		case "edit":
			if (p.Content == nil && p.Text == nil) || p.BeforeItemID != nil || p.DispatchPolicy != nil {
				return errors.New("edit requires content or text and forbids move and dispatch fields")
			}
			if p.Content != nil && !hasConversationContent(*p.Content) {
				return errors.New("content must contain a meaningful block")
			}
		case "move":
			if p.Content != nil || p.Text != nil || p.DispatchPolicy != nil ||
				(p.BeforeItemID != nil && strings.EqualFold(*p.BeforeItemID, p.ItemID)) {
				return errors.New("move accepts only a distinct beforeItemId, or none to move to the end")
			}
		case "remove", "dispatch":
			if p.Content != nil || p.Text != nil || p.BeforeItemID != nil || (p.Action == "dispatch") != (p.DispatchPolicy != nil) {
				return errors.New("dispatchPolicy must be supplied exactly for dispatch")
			}
		}
	case *ConversationConfigure:
		if (p.OptionID == nil) != (p.Value == nil) || (p.ModeID == nil) == (p.OptionID == nil) {
			return errors.New("supply modeId or optionId with value")
		}
	case *ConversationRetry:
		if (p.FailedTurnID == nil) == (p.DraftAttemptID == nil) {
			return errors.New("supply one retry target")
		}
	case *ConversationReadPayload:
		if (p.EventSeq == nil) == (p.UploadHandle == nil) {
			return errors.New("supply one payload target")
		}
		if p.Offset > ConversationMaxSeq-int64(p.Length) {
			return errors.New("payload range exceeds the safe integer limit")
		}
	case *ConversationWriteUpload:
		if len(p.Bytes) == 0 || len(p.Bytes) > ConversationPayloadChunkBytes {
			return errors.New("invalid decoded payload chunk size")
		}
		if p.Offset > ConversationMaxSeq-int64(len(p.Bytes)) {
			return errors.New("upload range exceeds the safe integer limit")
		}
	case *ConversationDebugSetCapture:
		return validateConversationDebugTarget(p.ConversationDebugTarget)
	case *ConversationDebugRead:
		return validateConversationDebugTarget(p.ConversationDebugTarget)
	case *ConversationDebugClear:
		return validateConversationDebugTarget(*p)
	case *ConversationRespond:
		return validateConversationAnswer(p.Answer)
	case *ConversationSubscriptionV2:
		for i := range p.Events {
			event := &p.Events[i]
			if event.Seq > p.HeadSeq || (i != 0 &&
				(event.Seq != p.Events[i-1].Seq+1 || event.ConversationID != p.Events[i-1].ConversationID)) {
				return errors.New("invalid conversation page sequence")
			}
			if err := validateConversationSemantics(event); err != nil {
				return fmt.Errorf("event %d: %w", event.Seq, err)
			}
		}
	case *ConversationDeliveryV2:
		return validateConversationSemantics(&p.Event)
	case *ConversationEventV2:
		return validateConversationEventPayload(*p)
	}
	return nil
}

func validateConversationDebugTarget(p ConversationDebugTarget) error {
	if (p.ConversationID == nil) == (p.CaptureID == nil) {
		return errors.New("supply one debug capture target")
	}
	return nil
}

// These existing approval shapes are shared with v1. Apply the stricter
// discriminator rules only when the caller selects the v2 profile.
func validateConversationAnswer(answer ACPApprovalsRespondParams) error {
	if answer.AgentServer == "" || answer.SessionID == "" || answer.ID == "" {
		return errors.New("approval answer requires a complete key")
	}
	switch answer.Kind {
	case ACPApprovalKindPermission:
		if answer.OptionID != "" && answer.Action == "" && answer.Content == nil {
			return nil
		}
	case ACPApprovalKindElicitation:
		if answer.OptionID == "" && answer.OverrideRules == nil &&
			(answer.Action == "accept" || ((answer.Action == "decline" || answer.Action == "cancel") && answer.Content == nil)) {
			return nil
		}
	}
	return errors.New("approval answer fields do not match its kind")
}

func hasConversationContent(blocks []ConversationContentBlock) bool {
	for _, block := range blocks {
		var p struct {
			Type string `json:"type"`
			Text string `json:"text"`
		}
		if json.Unmarshal(block.RawMessage, &p) == nil && (p.Type != "text" || strings.TrimSpace(p.Text) != "") {
			return true
		}
	}
	return false
}

func validateConversationEventPayload(event ConversationEventV2) error {
	var properties map[string]json.RawMessage
	if err := json.Unmarshal(event.Data, &properties); err == nil && len(properties) == 1 && properties["payloadRef"] != nil {
		return nil // Validate the original payload after digest-checked rehydration.
	}
	switch event.Kind {
	case ConversationKindACP:
		var frame ConversationACPFrame
		if err := json.Unmarshal(event.Data, &frame); err != nil {
			return errors.New("invalid ACP notification")
		}
		if frame.Method == "session/update" {
			var params struct {
				SessionID string `json:"sessionId"`
				Update    struct {
					Kind string `json:"sessionUpdate"`
				} `json:"update"`
			}
			if json.Unmarshal(frame.Params, &params) != nil || params.SessionID == "" || params.Update.Kind == "" {
				return errors.New("invalid session/update notification")
			}
		}
	case ConversationKindUserMessage, ConversationKindTurnStarted, ConversationKindTurnEnded, ConversationKindCancelRequested:
		var p ConversationTurnStarted
		if err := json.Unmarshal(event.Data, &p); err != nil || p.TurnID == "" {
			return errors.New("event requires a turnId")
		}
	case ConversationKindApprovalRequested:
		var p ConversationApprovalRequested
		if err := json.Unmarshal(event.Data, &p); err != nil || p.Approval.AgentServer == "" || p.Approval.SessionID == "" || p.Approval.ID == "" {
			return errors.New("approval event requires a complete key")
		}
		switch p.Approval.Kind {
		case ACPApprovalKindPermission:
			if p.Approval.Permission != nil && p.Approval.Elicitation == nil {
				return nil
			}
		case ACPApprovalKindElicitation:
			if p.Approval.Elicitation != nil && p.Approval.Permission == nil {
				return nil
			}
		}
		return errors.New("approval event fields do not match its kind")
	case ConversationKindApprovalResolved:
		var p ConversationApprovalResolved
		if err := json.Unmarshal(event.Data, &p); err != nil || p.RequestSeq <= 0 || p.RequestSeq >= event.Seq {
			return errors.New("invalid approval request sequence")
		}
	case ConversationKindHistoryRebased:
		var p ConversationHistoryRebased
		if err := json.Unmarshal(event.Data, &p); err != nil || p.Revision <= p.PreviousRevision ||
			(p.StagedReplayRange != nil && (p.StagedReplayRange.LastSeq < p.StagedReplayRange.FirstSeq || p.StagedReplayRange.LastSeq >= event.Seq)) {
			return errors.New("invalid history revision or staged replay range")
		}
	}
	return nil
}
