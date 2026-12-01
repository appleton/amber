package control

import (
	"context"
	"encoding/json"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/appleton/camber/pkg/camber-helper/internal/handler/approvals"
	"github.com/appleton/camber/pkg/camber-helper/methods"
)

func TestOwnedInteractionForm(t *testing.T) {
	f := newReplacementFixture(t)
	defer f.end(t)
	require.NoError(t, f.EnableOwnedInteractions(f.path))
	// Nonalphabetical order, a nested optional enum, and a Codex-masked field.
	schema := json.RawMessage(`{"type":"object","properties":{"z":{"anyOf":[{"oneOf":[{"const":"red","title":"Red"}]},{"type":"string"}],"default":"red"},"password":{"type":"string","_meta":{"codex":{"isSecret":true}},"default":"private-default"},"a":{"type":"boolean","default":false}},"required":["password"]}`)
	p := methods.ACPElicitationParams{ACPAgentServerParams: methods.ACPAgentServerParams{AgentServer: "test"}, ElicitationRequest: methods.ElicitationRequest{SessionID: "session", ElicitationID: "ask", Mode: "form", RequestedSchema: schema}}
	result := make(chan methods.ACPElicitationOutput, 1)
	go func() {
		out, err := f.store.RequestElicitation(t.Context(), p)
		assert.NoError(t, err)
		result <- out
	}()
	seq := waitForInteraction(t, f)
	_, rows, err := f.nav.OwnedHeadPage(t.Context(), "demo", seq-1, 1)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	var req methods.ConversationApprovalRequestedV2
	require.NoError(t, json.Unmarshal(rows[0].Data, &req))
	require.Equal(t, strconv.FormatInt(seq, 10), req.Generation)
	require.Empty(t, f.store.Pending())
	require.NotNil(t, req.Approval.Elicitation)
	assert.Equal(t, strings.Replace(string(schema), `,"default":"private-default"`, "", 1), string(req.Approval.Elicitation.RequestedSchema))
	// Trusted live state retains the actual form. An invalid answer leaves it pending.
	pending := f.store.PendingOwned("demo")
	require.Len(t, pending, 1)
	require.NotNil(t, pending[0].Approval.Elicitation)
	require.Equal(t, schema, pending[0].Approval.Elicitation.RequestedSchema)
	assert.Empty(t, f.store.PendingOwned("other-chat"))
	response := methods.ConversationRespond{ConversationCommand: replacementCommand(), RequestSeq: seq, Answer: methods.ACPApprovalsRespondParams{ID: "ask", SessionID: "session", AgentServer: "test", Kind: "elicitation", Action: "decline", Content: map[string]any{"password": "private-answer"}}}
	_, err = f.OwnedRespond(t.Context(), &response)
	require.Error(t, err)
	require.Len(t, f.store.PendingOwned("demo"), 1)
	response.Answer.Action = "accept"
	type decision struct {
		p   methods.ConversationRespond
		ack methods.ConversationAck
		err error
	}
	decisions := make(chan decision, 2)
	start := make(chan struct{})
	for range 2 {
		p := response
		p.ConversationCommand = replacementCommand()
		go func() {
			<-start
			ack, err := f.OwnedRespond(t.Context(), &p)
			decisions <- decision{p, ack, err}
		}()
	}
	close(start)
	first, second := receiveReplacement(t, decisions), receiveReplacement(t, decisions)
	if first.err != nil {
		first, second = second, first
	}
	require.NoError(t, first.err)
	requireReplacementReason(t, second.err, "ALREADY_RESOLVED")
	answer := receiveReplacement(t, result)
	assert.Equal(t, response.Answer.Content, answer.Content)
	require.NoError(t, f.EnableOwnedInteractions(f.path)) // reload durable receipt key
	again, err := f.OwnedRespond(t.Context(), &first.p)
	require.NoError(t, err)
	assert.Equal(t, first.ack, again)
	first.p.Answer.Content = map[string]any{"password": "changed"}
	_, err = f.OwnedRespond(t.Context(), &first.p)
	requireReplacementReason(t, err, "ID_CONFLICT")
	for _, suffix := range []string{"", "-wal"} {
		data, err := os.ReadFile(f.path + suffix)
		if suffix == "-wal" && os.IsNotExist(err) {
			continue
		}
		require.NoError(t, err)
		assert.NotContains(t, string(data), "private-answer")
		assert.NotContains(t, string(data), "private-default")
	}
}

func TestOwnedInteractionURL(t *testing.T) {
	f := newReplacementFixture(t)
	defer f.end(t)
	require.NoError(t, f.EnableOwnedInteractions(f.path))
	p := methods.ACPElicitationParams{ACPAgentServerParams: methods.ACPAgentServerParams{AgentServer: "test"}, ElicitationRequest: methods.ElicitationRequest{SessionID: "session", ElicitationID: "oauth", Mode: "url", URL: "https://example.test/signin?code=private"}}
	var old, newConnection approvals.URLSource
	result := make(chan methods.ACPElicitationOutput, 2)
	ask := func(ctx context.Context, source *approvals.URLSource) {
		out, err := f.store.RequestElicitationFrom(ctx, p, source)
		assert.NoError(t, err)
		result <- out
	}
	ctx, cancel := context.WithCancel(t.Context())
	go ask(ctx, &old)
	oldSeq := waitForInteraction(t, f)
	displayed, err := f.LiveElicitationURL(t.Context(), "demo", oldSeq)
	require.NoError(t, err)
	require.Equal(t, p.URL, displayed)
	cancel()
	require.Equal(t, methods.ElicitationActionCancel, receiveReplacement(t, result).Action)
	_, err = f.store.RequestElicitationFrom(t.Context(), p, &old)
	require.Error(t, err)
	go ask(t.Context(), &newConnection)
	seq := waitForInteraction(t, f)
	require.Greater(t, seq, oldSeq)
	displayed, err = f.LiveElicitationURL(t.Context(), "demo", oldSeq)
	require.NoError(t, err)
	require.Empty(t, displayed)
	require.NoError(t, f.store.CompleteURL(&old, "oauth"))
	pAnswer := methods.ConversationRespond{ConversationCommand: replacementCommand(), RequestSeq: seq, Answer: methods.ACPApprovalsRespondParams{ID: "oauth", SessionID: "session", AgentServer: "test", Kind: "elicitation", Action: "accept"}}
	_, err = f.OwnedRespond(t.Context(), &pAnswer)
	require.Error(t, err)
	require.Len(t, f.store.PendingOwned("demo"), 1)
	require.NoError(t, f.store.CompleteURL(&newConnection, "oauth"))
	require.NoError(t, f.store.CompleteURL(&newConnection, "oauth"))
	require.Equal(t, methods.ElicitationActionAccept, receiveReplacement(t, result).Action)
	_, rows, err := f.nav.OwnedHeadPage(t.Context(), "demo", oldSeq-1, 10)
	require.NoError(t, err)
	require.Len(t, rows, 4)
	for _, want := range []struct {
		row    int
		seq    int64
		reason string
	}{{1, oldSeq, "abandoned"}, {3, seq, "answered"}} {
		var resolution methods.ConversationApprovalResolvedV2
		require.NoError(t, json.Unmarshal(rows[want.row].Data, &resolution))
		assert.Equal(t, want.seq, resolution.RequestSeq)
		assert.Equal(t, want.reason, resolution.Reason)
		assert.Equal(t, strconv.FormatInt(want.seq, 10), resolution.Generation)
	}
	for _, r := range rows {
		assert.NotContains(t, string(r.Data), p.URL)
	}
}

func waitForInteraction(t *testing.T, f *replacementFixture) int64 {
	t.Helper()
	var pending []approvals.LiveApproval
	require.Eventually(t, func() bool { pending = f.store.PendingOwned("demo"); return len(pending) == 1 }, time.Second, time.Millisecond)
	return pending[0].RequestSeq
}

func TestSecretDefinitionDefaults(t *testing.T) {
	raw := json.RawMessage(`{"properties":{"token":{"$ref":"#/$defs/token","default":"private-use"}},"$defs":{"token":{"format":"password","default":"private-definition"}}}`)
	clean, err := safeSchema(raw)
	require.NoError(t, err)
	assert.NotContains(t, string(clean), "private-")
	// A constraint in an unsupported subschema can mask a field declared elsewhere.
	raw = json.RawMessage(`{"properties":{"token":{"type":"string","default":"private-use"}},"patternProperties":{"^token$":{"format":"password"}}}`)
	clean, err = safeSchema(raw)
	require.NoError(t, err)
	assert.NotContains(t, string(clean), "private-")
}
