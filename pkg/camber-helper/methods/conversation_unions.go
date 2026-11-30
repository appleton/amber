package methods

import (
	"encoding/json"
	"reflect"
	"slices"

	acpsdk "github.com/coder/acp-go-sdk"
	"github.com/danielgtaylor/huma/v2"
)

// ConversationContentBlock retains the exact ACP wire content, including
// extension metadata. At dispatch ACPContentBlock converts it to the SDK type.
type ConversationContentBlock struct {
	json.RawMessage
}

func (b ConversationContentBlock) ACPContentBlock() (acpsdk.ContentBlock, error) {
	var block acpsdk.ContentBlock
	err := json.Unmarshal(b.RawMessage, &block)
	return block, err
}

func (ConversationContentBlock) TransformSchema(r huma.Registry, _ *huma.Schema) *huma.Schema {
	resource := conversationVariant[acpsdk.ContentBlockResource](r, "type", "resource")
	resource.Properties["resource"] = &huma.Schema{OneOf: []*huma.Schema{
		conversationSchemaRef[ConversationTextResourceContents](r),
		conversationSchemaRef[ConversationBlobResourceContents](r),
	}}
	blocks := []*huma.Schema{
		conversationVariant[acpsdk.ContentBlockText](r, "type", "text"),
		conversationVariant[acpsdk.ContentBlockImage](r, "type", "image"),
		conversationVariant[acpsdk.ContentBlockAudio](r, "type", "audio"),
		conversationVariant[acpsdk.ContentBlockResourceLink](r, "type", "resource_link"),
		resource,
	}
	for _, block := range blocks {
		nullableConversationOptionals(block)
		block.Properties["annotations"] = conversationSchemaRef[ConversationContentAnnotations](r)
	}
	return &huma.Schema{OneOf: blocks}
}

type ConversationContentAnnotations acpsdk.Annotations

func (ConversationContentAnnotations) TransformSchema(_ huma.Registry, s *huma.Schema) *huma.Schema {
	nullableConversationOptionals(s)
	s.Nullable = true
	s.Properties["audience"].Items = &huma.Schema{Type: huma.TypeString, Enum: []any{"user", "assistant"}}
	return s
}

type ConversationTextResourceContents acpsdk.TextResourceContents

func (ConversationTextResourceContents) TransformSchema(_ huma.Registry, s *huma.Schema) *huma.Schema {
	return nullableConversationOptionals(s)
}

type ConversationBlobResourceContents acpsdk.BlobResourceContents

func (ConversationBlobResourceContents) TransformSchema(_ huma.Registry, s *huma.Schema) *huma.Schema {
	return nullableConversationOptionals(s)
}

// The ACP content schema permits null for optional fields. Preserve explicit
// nulls in raw content while keeping the owned envelope strict.
func nullableConversationOptionals(s *huma.Schema) *huma.Schema {
	for key, prop := range s.Properties {
		if prop.Ref == "" && !slices.Contains(s.Required, key) {
			nullable := *prop
			nullable.Nullable = true
			s.Properties[key] = &nullable
		}
	}
	return s
}

// ConversationConfigValue is an ACP value ID (string) or a boolean toggle.
type ConversationConfigValue json.RawMessage

func (v ConversationConfigValue) MarshalJSON() ([]byte, error) {
	return json.RawMessage(v).MarshalJSON()
}

func (v *ConversationConfigValue) UnmarshalJSON(data []byte) error {
	return (*json.RawMessage)(v).UnmarshalJSON(data)
}

func (ConversationConfigValue) Schema(huma.Registry) *huma.Schema {
	return &huma.Schema{OneOf: []*huma.Schema{{Type: huma.TypeString}, {Type: huma.TypeBoolean}}}
}

type ConversationConfigOption acpsdk.SessionConfigOption

func (o ConversationConfigOption) MarshalJSON() ([]byte, error) {
	return acpsdk.SessionConfigOption(o).MarshalJSON()
}

func (o *ConversationConfigOption) UnmarshalJSON(data []byte) error {
	return (*acpsdk.SessionConfigOption)(o).UnmarshalJSON(data)
}

func (ConversationConfigOption) TransformSchema(r huma.Registry, _ *huma.Schema) *huma.Schema {
	selectOption := conversationVariant[acpsdk.SessionConfigOptionSelect](r, "type", "select")
	selectOption.Properties["options"] = &huma.Schema{
		// Both forms can be empty, so either schema may match.
		AnyOf: []*huma.Schema{
			{Type: huma.TypeArray, Items: conversationSchemaRef[acpsdk.SessionConfigSelectOption](r)},
			{Type: huma.TypeArray, Items: conversationSchemaRef[acpsdk.SessionConfigSelectGroup](r)},
		},
	}
	return &huma.Schema{OneOf: []*huma.Schema{
		selectOption,
		conversationVariant[acpsdk.SessionConfigOptionBoolean](r, "type", "boolean"),
	}}
}

type ConversationAvailableCommand acpsdk.AvailableCommand

func (ConversationAvailableCommand) TransformSchema(r huma.Registry, s *huma.Schema) *huma.Schema {
	s.Properties["input"] = conversationSchemaRef[acpsdk.UnstructuredCommandInput](r)
	return s
}

type ConversationAgentAuthMethod acpsdk.AuthMethod

func (m ConversationAgentAuthMethod) MarshalJSON() ([]byte, error) {
	return acpsdk.AuthMethod(m).MarshalJSON()
}

func (m *ConversationAgentAuthMethod) UnmarshalJSON(data []byte) error {
	return (*acpsdk.AuthMethod)(m).UnmarshalJSON(data)
}

func (ConversationAgentAuthMethod) TransformSchema(r huma.Registry, _ *huma.Schema) *huma.Schema {
	agent := conversationVariant[acpsdk.AuthMethodAgent](r, "type", "agent")
	// The default agent auth mechanism omits type on the wire.
	agent.Required = []string{"id", "name"}
	return &huma.Schema{OneOf: []*huma.Schema{
		agent,
		conversationVariant[acpsdk.AuthMethodEnvVar](r, "type", "env_var"),
		conversationVariant[acpsdk.AuthMethodTerminal](r, "type", "terminal"),
	}}
}

type ConversationMCPOperation struct {
	Type         string  `json:"type" enum:"setServerDisabled,deleteSecrets,authenticate,setInputVariable"`
	ServerID     *string `json:"serverID,omitempty" minLength:"1"`
	ServerURL    *string `json:"serverURL,omitempty" minLength:"1"`
	ServerName   *string `json:"serverName,omitempty" minLength:"1"`
	Disabled     *bool   `json:"disabled,omitempty"`
	VariableName *string `json:"variableName,omitempty" minLength:"1"`
	Value        *string `json:"value,omitempty"`
}

func (ConversationMCPOperation) TransformSchema(_ huma.Registry, s *huma.Schema) *huma.Schema {
	return &huma.Schema{OneOf: []*huma.Schema{
		conversationMCPVariant(s, "setServerDisabled", "serverName", "disabled"),
		conversationMCPVariant(s, "deleteSecrets", "serverID", "serverURL"),
		conversationMCPVariant(s, "authenticate", "serverID", "serverURL", "serverName"),
		conversationMCPVariant(s, "setInputVariable", "serverID", "serverURL", "variableName", "value"),
	}}
}

func (ConversationOpenResult) TransformSchema(r huma.Registry, s *huma.Schema) *huma.Schema {
	return nullableConversationProperty(r, s, "binding")
}

func (ConversationRename) TransformSchema(r huma.Registry, s *huma.Schema) *huma.Schema {
	return nullableConversationProperty(r, s, "expectedBinding")
}

func (ConversationManage) TransformSchema(r huma.Registry, s *huma.Schema) *huma.Schema {
	return nullableConversationProperty(r, s, "expectedBinding")
}

func (ConversationHandoffSnapshot) TransformSchema(r huma.Registry, s *huma.Schema) *huma.Schema {
	return nullableConversationProperty(r, s, "plan")
}

func (ConversationHistoryRebased) TransformSchema(r huma.Registry, s *huma.Schema) *huma.Schema {
	return nullableConversationProperty(r, s, "stagedReplayRange")
}

func (ConversationLegacyLeg) TransformSchema(r huma.Registry, s *huma.Schema) *huma.Schema {
	return nullableConversationProperty(r, s, "plan")
}

func (ConversationConfigState) TransformSchema(r huma.Registry, s *huma.Schema) *huma.Schema {
	return nullableConversationProperty(r, s, "modes")
}

func (ConversationAgentStateResult) TransformSchema(r huma.Registry, s *huma.Schema) *huma.Schema {
	return nullableConversationProperty(r, s, "modes")
}

// Huma emits a bare reference for a pointer to a struct. Required nullable
// objects need an inline schema to distinguish null from an omitted field.
func nullableConversationProperty(r huma.Registry, s *huma.Schema, field string) *huma.Schema {
	resolved := *r.SchemaFromRef(s.Properties[field].Ref)
	resolved.Nullable = true
	s.Properties[field] = &resolved
	return s
}

func conversationSchemaRef[T any](r huma.Registry) *huma.Schema {
	return r.Schema(reflect.TypeFor[T](), true, "")
}

func conversationVariant[T any](r huma.Registry, key, value string) *huma.Schema {
	s := huma.SchemaFromType(r, reflect.TypeFor[T]())
	s.Properties[key] = &huma.Schema{Type: huma.TypeString, Enum: []any{value}}
	if _, ok := reflect.TypeFor[T]().FieldByName("Type"); !ok || key != "type" {
		s.Required = append(s.Required, key)
	}
	return s
}

func conversationMCPVariant(base *huma.Schema, kind string, fields ...string) *huma.Schema {
	s := &huma.Schema{
		Type:                 huma.TypeObject,
		AdditionalProperties: false,
		Properties:           map[string]*huma.Schema{"type": {Type: huma.TypeString, Enum: []any{kind}}},
		Required:             append([]string{"type"}, fields...),
	}
	for _, field := range fields {
		s.Properties[field] = base.Properties[field]
	}
	return s
}
