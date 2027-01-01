package acpproxy

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"os"
	"strings"

	acpsdk "github.com/coder/acp-go-sdk"
	"github.com/tliron/glsp"

	"github.com/appleton/camber/pkg/camber-helper/methods"
)

const emptySkillCatalog = "\nNo skills are installed in Amber. This replaces any earlier Amber skill list.\n"

const controlHostContextURI = "camber://host-context.md"

// controlContext identifies the caller independently of the user's focused
// conversation. Agent processes can serve several sessions, so conversation
// identity belongs in each prompt rather than process-wide environment.
type controlContext struct {
	InstanceID     string `json:"instanceId"`
	ConversationID string `json:"conversationId"`
	AgentServer    string `json:"agentServer"`
	WorkspacePath  string `json:"workspacePath"`
	// CallerToken proves this conversation's identity to the control
	// dispatcher. It appears only in this prompt's host context.
	CallerToken string `json:"callerToken,omitempty"`
	// skills is the catalog to append this turn, empty when already sent.
	skills string
}

type controlConversationSource interface {
	List(context.Context, *methods.ACPNavListParams, *glsp.Context) (methods.ACPNavState, error)
}

type controlInstanceKey struct{}

// WithControlInstance identifies the native instance that admitted a forwarded
// owned prompt. Only authenticated ingress supplies this value.
func WithControlInstance(ctx context.Context, instance string) context.Context {
	return context.WithValue(ctx, controlInstanceKey{}, instance)
}
func ControlInstance(ctx context.Context) string {
	instance, _ := ctx.Value(controlInstanceKey{}).(string)
	return instance
}

func (h *Handler) promptControlContext(ctx context.Context, serverName, sessionID string) *controlContext {
	instanceID := ControlInstance(ctx)
	if instanceID == "" {
		instanceID = os.Getenv("CAMBER_INSTANCE_ID")
	}
	source, ok := h.liveStatusSink.(controlConversationSource)
	if instanceID == "" || !ok {
		return nil
	}
	state, err := source.List(ctx, &methods.ACPNavListParams{}, nil)
	if err != nil {
		return nil
	}
	for _, conversation := range state.Conversations {
		if conversation.SessionID == sessionID && normalizeServerName(conversation.AgentServer) == serverName {
			return &controlContext{
				InstanceID:     instanceID,
				ConversationID: conversation.ID,
				AgentServer:    serverName,
				WorkspacePath:  conversation.Cwd,
				CallerToken:    h.callerTokenForSession(conversation.ID, promptSessionKey{agentServer: serverName, sessionID: sessionID}),
			}
		}
	}
	return nil
}

// skillCatalogForPrompt returns the skill catalog if this session does not have it yet,
// and records it as sent. A failed prompt forces a retry.
func (h *Handler) skillCatalogForPrompt(serverName, sessionID, workspacePath string, prompt []acpsdk.ContentBlock) string {
	if h.skillCatalog == nil {
		return ""
	}
	var text strings.Builder
	for _, block := range prompt {
		if block.Text != nil {
			text.WriteString(block.Text.Text)
			text.WriteByte('\n')
		}
	}
	catalog := h.skillCatalog(workspacePath, text.String())
	key := promptSessionKey{normalizeServerName(serverName), sessionID}
	if catalog == "" {
		if _, sent := h.sentSkills.LoadAndDelete(key); sent {
			return emptySkillCatalog
		}
		return ""
	}
	digest := sha256.Sum256([]byte(catalog))
	previous, _ := h.sentSkills.Swap(key, digest)
	if previous == digest {
		return ""
	}
	return catalog
}

// A failed turn may leave the provider with a previous catalog even when
// this prompt carried no update. Keep that information until replacement.
func (h *Handler) retrySkillCatalog(serverName, sessionID, update string) {
	key := promptSessionKey{normalizeServerName(serverName), sessionID}
	if update == emptySkillCatalog {
		h.sentSkills.LoadOrStore(key, struct{}{})
	} else if previous, ok := h.sentSkills.Load(key); ok {
		h.sentSkills.CompareAndSwap(key, previous, struct{}{})
	}
}

func (h *Handler) clearSkillCatalogCache(serverName, sessionID string) {
	h.sentSkills.Delete(promptSessionKey{normalizeServerName(serverName), sessionID})
}

func withControlContext(prompt []acpsdk.ContentBlock, origin *controlContext, embedded bool) []acpsdk.ContentBlock {
	if origin == nil {
		return prompt
	}
	identity, _ := json.Marshal(origin)
	text := "\nAmber CLI origin (the conversation running this agent, independent of UI focus):\n" +
		string(identity) +
		"\nUse `amber skill show` for current CLI instructions. Pass the instanceId with --instance.\n" +
		"Use `chat subagent CONVERSATION_ID` (your conversationId as the parent) for a sub-task of your own work in your workspace; it is nested under you and archived with you.\n" +
		"When asked to create a workspace for a task, start the task in an independent conversation under that workspace with `chat new --project ROOT --new-worktree NAME --text TASK`. For an existing workspace, continue the conversation for that task or start one with `chat new --workspace PATH --text TASK`. Pass the relevant context and leave the work to that conversation.\n" +
		"For this turn, set CAMBER_CALLER_TOKEN to callerToken in the environment of the individual amber invocation for `chat subagent`, `chat new`, `chat config set`, `chat send` and `chat steer` so the desktop can verify which conversation is asking; it is required to give a sub-agent or new conversation a permission-bypass mode, and to send to or steer a conversation that is (or would resume) in one, and it records you as the origin of a `chat new` conversation. Keep the token private: do not write it to files, task text, or other conversations. Use explicit target IDs; do not infer your origin from the focused desktop conversation.\n" +
		origin.skills
	out := append([]acpsdk.ContentBlock(nil), prompt...)
	for i, block := range out {
		if block.Resource == nil || block.Resource.Resource.TextResourceContents == nil {
			continue
		}
		resource := *block.Resource.Resource.TextResourceContents
		if resource.Uri != controlHostContextURI {
			continue
		}
		if strings.Contains(resource.Text, "</camber-system-instructions>") {
			resource.Text = strings.Replace(resource.Text, "</camber-system-instructions>", text+"</camber-system-instructions>", 1)
		} else {
			resource.Text += text
		}
		wrapper := *block.Resource
		wrapper.Resource.TextResourceContents = &resource
		out[i].Resource = &wrapper
		return out
	}
	text = "<camber-system-instructions>" + text + "</camber-system-instructions>"
	if embedded {
		mime := "text/markdown"
		return append(out, acpsdk.ResourceBlock(acpsdk.EmbeddedResourceResource{
			TextResourceContents: &acpsdk.TextResourceContents{
				Uri: controlHostContextURI, MimeType: &mime, Text: text,
			},
		}))
	}
	return append(out, acpsdk.TextBlock(text))
}
