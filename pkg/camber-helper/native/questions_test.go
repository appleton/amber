package native

import (
	"context"
	"encoding/json"
	"testing"

	acpsdk "github.com/coder/acp-go-sdk"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCodexQuestionOptions(t *testing.T) {
	h := &questionHost{t: t, reply: `{"action":"accept","content":{"scope":"Custom","color":"Blue","notes":"More"}}`}
	turn := &codexTurn{id: "turn"}
	s := codexSession{host: h, id: "thread", active: turn}
	f := codexFrame{Method: "item/tool/requestUserInput", Params: json.RawMessage(`{
		"threadId":"thread","turnId":"turn","itemId":"ask","questions":[
			{"id":"scope","header":"Tests","question":"Which tests should I run?","isOther":true,
			 "options":[{"label":"Focused","description":"Only changed packages"},{"label":"Full","description":"All packages"}]},
			{"id":"color","header":"Second","question":"Choose","options":[{"label":"Blue","description":"Cool"}]},
			{"id":"notes","header":"Third","question":"Type"}
		]}`)}
	reply, err := s.answer(t.Context(), turn, f)
	require.Nil(t, err)
	require.NotNil(t, h.form)
	assert.Equal(t, []any{"scope", "color", "notes"}, h.form.Meta["camber/field_order"])
	assert.JSONEq(t, `{"type":"object","required":["scope","color","notes"],"properties":{
		"scope":{"title":"Tests","description":"Which tests should I run?","anyOf":[
			{"oneOf":[{"title":"Focused","const":"Focused","description":"Only changed packages"},
			          {"title":"Full","const":"Full","description":"All packages"}]},
			{"type":"string"}]},
		"color":{"type":"string","title":"Second","description":"Choose","oneOf":[{"title":"Blue","const":"Blue","description":"Cool"}]},
		"notes":{"type":"string","title":"Third","description":"Type"}
	}}`, string(h.form.RequestedSchemaRaw))
	assert.Equal(t, codexObject{"answers": codexObject{
		"scope": codexObject{"answers": []string{"Custom"}},
		"color": codexObject{"answers": []string{"Blue"}},
		"notes": codexObject{"answers": []string{"More"}},
	}}, reply)
	h.reply = `{"action":"decline"}`
	reply, err = s.answer(t.Context(), turn, f)
	require.Nil(t, err)
	assert.Equal(t, codexObject{"answers": codexObject{}}, reply)
}

func TestCodexAsyncQuestions(t *testing.T) {
	const questions = `[{"title":"Which tests?","options":["Focused","Full"]},{"title":"Notes?","options":null}]`
	raw := json.RawMessage(`{"type":"agentMessage","delivery":"async","id":"ask","text":"Which tests?","questions":` + questions + `}`)
	for _, tc := range []struct {
		name     string
		streamed bool
		text     string
	}{
		{"complete or replayed", false, "Which tests?"},
		{"already streamed", true, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := &codexTestHost{}
			s := codexSession{host: h, id: "thread"}
			turn := &codexTurn{streamed: map[string]bool{"ask": tc.streamed}}
			require.NoError(t, s.item(turn, raw, false))
			assert.Empty(t, h.events())
			require.NoError(t, s.item(turn, raw, true))
			assert.JSONEq(t, `{"sessionId":"thread","update":{
				"sessionUpdate":"agent_message_chunk","messageId":"ask",
				"content":{"type":"text","text":"`+tc.text+`"},
				"_meta":{"codex":{"questions":`+questions+`}}}}`, h.events())
		})
	}
}

func TestClaudeQuestionOptions(t *testing.T) {
	h := &questionHost{t: t, reply: `{"action":"accept","content":{"q0":"Blue","q1":["Red","Green"]}}`}
	s := claudeSession{driver: &claudeDriver{host: h}}
	req := claudeRequest{ToolName: "AskUserQuestion", ToolID: "ask", Input: json.RawMessage(`{"questions":[
		{"header":"First","question":"Pick","options":[{"label":"Blue","description":"Cool"}]},
		{"header":"Second","question":"Choose","multiSelect":true,
		 "options":[{"label":"Red","description":"Warm"},{"label":"Green","description":"Fresh"}]}
	]}`)}
	reply := s.permission(t.Context(), req)
	require.NotNil(t, h.form)
	assert.JSONEq(t, `{"type":"object","required":["q0","q1"],"properties":{
		"q0":{"type":"string","title":"First","description":"Pick","oneOf":[{"title":"Blue","const":"Blue","description":"Cool"}]},
		"q1":{"type":"array","title":"Second","description":"Choose","items":{"type":"string","anyOf":[
			{"title":"Red","const":"Red","description":"Warm"},{"title":"Green","const":"Green","description":"Fresh"}]}}
	}}`, string(h.form.RequestedSchemaRaw))
	require.Equal(t, "allow", reply["behavior"])
	updated, ok := reply["updatedInput"].(map[string]json.RawMessage)
	require.True(t, ok)
	assert.JSONEq(t, `{"Pick":"Blue","Choose":"Red, Green"}`, string(updated["answers"]))
	h.reply = `{"action":"cancel"}`
	assert.Nil(t, s.permission(t.Context(), req))
}

func TestQuestionChoicesHaveUniqueValues(t *testing.T) {
	assert.Equal(t, []map[string]string{{"const": "A", "title": "A"}},
		questionChoices([]questionOption{{Label: "A"}, {Label: "A"}, {}}))
}

func TestInvalidQuestionsDoNotOpenForms(t *testing.T) {
	h := &questionHost{t: t}
	c := claudeSession{driver: &claudeDriver{host: h}}
	assert.Nil(t, c.permission(t.Context(), claudeRequest{ToolName: "AskUserQuestion", Input: json.RawMessage(
		`{"questions":[{"question":"Pick","multiSelect":true,"options":[{"label":""}]}]}`)}))
	s := codexSession{host: h}
	for _, raw := range []string{
		`{"questions":[{"id":"private","isSecret":true}]}`,
		`{"questions":[{"id":"same"},{"id":"same"}]}`,
	} {
		var p codexRequest
		require.NoError(t, json.Unmarshal([]byte(raw), &p))
		_, err := s.questions(t.Context(), p)
		require.NotNil(t, err)
	}
	assert.Nil(t, h.form)
}

type questionHost struct {
	Host
	t     *testing.T
	reply string
	form  *acpsdk.UnstableCreateElicitationForm
}

func (h *questionHost) Call(_ context.Context, method string, params, out any) error {
	h.t.Helper()
	require.Equal(h.t, "elicitation/create", method)
	data, err := json.Marshal(params)
	require.NoError(h.t, err)
	var request acpsdk.UnstableCreateElicitationRequest
	require.NoError(h.t, json.Unmarshal(data, &request))
	h.form = request.Form
	return json.Unmarshal([]byte(h.reply), out)
}
