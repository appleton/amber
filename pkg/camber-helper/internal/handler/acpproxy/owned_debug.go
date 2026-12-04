package acpproxy

import (
	"container/list"
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"sync"

	acpsdk "github.com/coder/acp-go-sdk"
	"github.com/google/uuid"

	"github.com/appleton/camber/pkg/camber-helper/methods"
)

const (
	ownedDebugAgentBytes   = 32 << 20
	ownedDebugPageBytes    = 2 << 20 // fits an image prompt just above the 1 MiB inline-event limit
	ownedDebugCorrelations = 4096
)

var (
	ErrOwnedDebugTarget = errors.New("debug capture target not found")
	ErrOwnedDebugCursor = errors.New("debug capture cursor expired or invalid")
)

// OwnedDebugTurn separates publication to the Events pane from the durable
// session event queued by the proxy. A promoted prompt publishes its
// predecessor immediately after capturing the outgoing request.
type OwnedDebugTurn struct {
	mu       sync.Mutex
	released bool
	end      func()
}

type debugTurnKey struct{}
type debugTurnPublication struct{ current, previous *OwnedDebugTurn }

func WithOwnedDebugTurn(ctx context.Context, previous *OwnedDebugTurn) (context.Context, *OwnedDebugTurn) {
	t := &OwnedDebugTurn{}
	return context.WithValue(ctx, debugTurnKey{}, debugTurnPublication{t, previous}), t
}

func (t *OwnedDebugTurn) captureEnd(end func()) {
	if t != nil {
		t.mu.Lock()
		if !t.released {
			t.end = end
			t.mu.Unlock()
			return
		}
		t.mu.Unlock()
	}
	end()
}

func (t *OwnedDebugTurn) Publish() {
	if t == nil {
		return
	}
	t.mu.Lock()
	end := t.end
	t.end = nil
	t.released = true
	t.mu.Unlock()
	if end != nil {
		end()
	}
}

type debugPromptKey struct{ generation, session string }
type debugPrompt struct {
	content  []acpsdk.ContentBlock
	previous *OwnedDebugTurn
}

type OwnedDebug struct {
	prompts   sync.Map // debugPromptKey -> debugPrompt during one reserved prompt
	ordinals  map[string]int64
	mu        sync.Mutex
	sanitizer *OwnedSanitizer
	captures  map[string]*ownedDebugCapture
	agents    map[string]*ownedDebugAgent
	notify    func(endpoint string, change methods.ConversationDebugDidChange)
}

type ownedDebugCapture struct {
	state                                              methods.ConversationDebugState
	endpoint, agent, conversation, generation, session string
	epoch                                              int64
	evictedThrough                                     int64
	entries                                            list.List // *ownedDebugEntry
}

type ownedDebugEntry struct {
	capture                *ownedDebugCapture
	agentNode, captureNode *list.Element
	seq                    int64
	bytes                  int
	entry                  methods.ConversationDebugEntry
}

type ownedDebugAgent struct {
	entries      list.List // *ownedDebugEntry
	bytes        int
	requests     map[ownedDebugRPCKey]*list.Element
	requestOrder list.List // ownedDebugRequest
}

type ownedDebugRPCKey struct {
	generation, direction, id string
}

type ownedDebugRequest struct {
	key                           ownedDebugRPCKey
	method, session, conversation string
}

type ownedDebugFrame struct {
	ID     json.RawMessage
	Method string
	Params json.RawMessage
	Result json.RawMessage
	Error  *methods.ConversationFailure
}

type ownedDebugChange struct {
	endpoint string
	methods.ConversationDebugDidChange
}

// NewOwnedDebug constructs the elected helper's in-memory capture registry.
// The publisher sends revision-only invalidations to the given endpoint.
func NewOwnedDebug(h *Handler, notify func(string, methods.ConversationDebugDidChange)) *OwnedDebug {
	sanitizer := h.NewOwnedSanitizer()
	sanitizer.debug = true
	return &OwnedDebug{
		sanitizer: sanitizer, ordinals: map[string]int64{},
		captures: make(map[string]*ownedDebugCapture),
		agents:   make(map[string]*ownedDebugAgent),
		notify:   notify,
	}
}

// SetCapture receives the authorized endpoint and the driver's verified current
// binding. Draft captures have a conversation ID and no session yet.
func (d *OwnedDebug) SetCapture(endpoint string, p methods.ConversationDebugSetCapture, generation, session string) (methods.ConversationDebugState, error) {
	if endpoint == "" || p.AgentServer == "" {
		return methods.ConversationDebugState{}, ErrOwnedDebugTarget
	}
	d.mu.Lock()
	capture := d.lookup(endpoint, p.ConversationDebugTarget)
	if capture == nil {
		if p.CaptureID != nil || p.ConversationID == nil || *p.ConversationID == "" {
			d.mu.Unlock()
			return methods.ConversationDebugState{}, ErrOwnedDebugTarget
		}
		capture = &ownedDebugCapture{
			state:    methods.ConversationDebugState{CaptureID: uuid.NewString()},
			endpoint: endpoint, agent: normalizeServerName(p.AgentServer), conversation: *p.ConversationID,
			generation: generation, session: session,
		}
		d.captures[capture.state.CaptureID] = capture
	}
	var change ownedDebugChange
	if capture.state.Enabled != p.Enabled {
		capture.state.Enabled = p.Enabled
		change = capture.changed()
	}
	out := capture.state
	d.mu.Unlock()
	d.publish(change)
	return out, nil
}

// Bind attaches already-authorized captures to the committed draft/handoff
// binding. Only the current process generation supplies session traffic.
func (d *OwnedDebug) Bind(agent, conversation, generation, session string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	for _, c := range d.captures {
		if c.agent == normalizeServerName(agent) && c.conversation == conversation {
			c.generation, c.session = generation, session
		} else if c.conversation == conversation {
			c.generation, c.session = "", ""
		}
	}
}

func (d *OwnedDebug) Read(endpoint string, p methods.ConversationDebugRead) (methods.ConversationDebugReadResult, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	out := methods.ConversationDebugReadResult{Entries: []methods.ConversationDebugEntry{}}
	capture := d.lookup(endpoint, p.ConversationDebugTarget)
	if capture == nil {
		return out, ErrOwnedDebugTarget
	}
	out.State = capture.state
	after := capture.evictedThrough
	if p.Cursor != nil {
		epoch, last, err := decodeOwnedDebugCursor(*p.Cursor)
		if err != nil || epoch != capture.epoch || last < capture.evictedThrough || last > capture.state.Revision {
			return out, ErrOwnedDebugCursor
		}
		after = last
	}
	limit := methods.ConversationPageSize
	if p.Limit != nil {
		limit = *p.Limit
		if limit < 1 || limit > methods.ConversationPageSize {
			return out, ErrOwnedDebugCursor
		}
	}
	size := 512 // state, cursor and outer JSON framing
	for node := capture.entries.Front(); node != nil; node = node.Next() {
		entry := node.Value.(*ownedDebugEntry)
		if entry.seq <= after {
			continue
		}
		if len(out.Entries) >= limit || size+entry.bytes > ownedDebugPageBytes {
			break
		}
		out.Entries = append(out.Entries, cloneOwnedDebugEntry(entry.entry))
		size += entry.bytes
		after = entry.seq
	}
	if tail := capture.entries.Back(); tail != nil && tail.Value.(*ownedDebugEntry).seq > after {
		cursor := strconv.FormatInt(capture.epoch, 10) + ":" + strconv.FormatInt(after, 10)
		out.NextCursor = &cursor
	}
	return out, nil
}

func (d *OwnedDebug) Clear(endpoint string, p methods.ConversationDebugClear) (methods.ConversationDebugState, error) {
	d.mu.Lock()
	capture := d.lookup(endpoint, p)
	if capture == nil {
		d.mu.Unlock()
		return methods.ConversationDebugState{}, ErrOwnedDebugTarget
	}
	d.clearEntries(capture)
	capture.epoch++
	change := capture.changed()
	out := capture.state
	d.mu.Unlock()
	d.publish(change)
	return out, nil
}

func (d *OwnedDebug) DropEndpoint(endpoint string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	delete(d.ordinals, endpoint)
	for id, capture := range d.captures {
		if capture.endpoint == endpoint {
			d.clearEntries(capture)
			delete(d.captures, id)
		}
	}
}

func (d *OwnedDebug) DropProcess(agent, generation string) {
	agent = normalizeServerName(agent)
	d.mu.Lock()
	defer d.mu.Unlock()
	if a := d.agents[agent]; a != nil {
		for key, node := range a.requests {
			if key.generation == generation {
				delete(a.requests, key)
				a.requestOrder.Remove(node)
			}
		}
	}
	for _, capture := range d.captures {
		if capture.agent == agent && capture.generation == generation {
			capture.generation, capture.session = "", ""
		}
	}
	d.sanitizer.ClearSource(agent + "\x00" + generation + "\x00incoming")
	d.sanitizer.ClearSource(agent + "\x00" + generation + "\x00outgoing")
}

// Record captures one frame before ACP rewriting. Only the trusted outgoing
// session/new tap may provide a draft conversation ID.
func (d *OwnedDebug) Record(agent, generation, direction, conversation string, frame json.RawMessage) {
	if generation == "" || (direction != "incoming" && direction != "outgoing") || len(frame) > ownedDebugAgentBytes {
		return
	}
	var raw ownedDebugFrame
	if json.Unmarshal(frame, &raw) != nil {
		return
	}
	agent = normalizeServerName(agent)
	d.mu.Lock()
	var prompt *debugPrompt
	if direction == "outgoing" && raw.Method == "session/prompt" {
		key := debugPromptKey{generation, ownedDebugSession(raw.Params)}
		if v, ok := d.prompts.Load(key); ok {
			prompt = v.(*debugPrompt)
		}
	}
	changes := d.recordLocked(agent, generation, direction, conversation, frame, raw, prompt)
	d.mu.Unlock()
	for _, change := range changes {
		d.publish(change)
	}
	if prompt != nil {
		prompt.previous.Publish()
	}
}

func (d *OwnedDebug) recordLocked(agent, generation, direction, conversation string, frame json.RawMessage, raw ownedDebugFrame, prompt *debugPrompt) []ownedDebugChange {
	a := d.agents[agent]
	if a == nil {
		a = &ownedDebugAgent{requests: make(map[ownedDebugRPCKey]*list.Element)}
		d.agents[agent] = a
	}
	session := ownedDebugSession(raw.Params)
	method := raw.Method
	kind := "notification"
	if direction != "outgoing" || method != "session/new" {
		conversation = ""
	}
	if len(raw.ID) > 0 && string(raw.ID) != "null" {
		key := ownedDebugRPCKey{generation: generation, direction: direction, id: string(raw.ID)}
		if method != "" {
			kind = "request"
			a.correlate(ownedDebugRequest{key, method, session, conversation})
		} else {
			kind = "response"
			key.direction = "incoming"
			if direction == "incoming" {
				key.direction = "outgoing"
			}
			prior := a.requests[key]
			if prior == nil {
				return nil
			}
			req := prior.Value.(ownedDebugRequest)
			delete(a.requests, key)
			a.requestOrder.Remove(prior)
			method, session, conversation = req.method, req.session, req.conversation
		}
	}
	var captures []*ownedDebugCapture
	for _, c := range d.captures {
		if c.agent == agent && c.state.Enabled && ((conversation != "" && c.conversation == conversation) ||
			(session != "" && c.generation == generation && c.session == session)) {
			captures = append(captures, c)
		}
	}
	if len(captures) == 0 {
		return nil
	}
	// The legacy observer sees the client request before helper injection.
	if prompt != nil {
		var envelope, params map[string]json.RawMessage
		if json.Unmarshal(frame, &envelope) != nil || json.Unmarshal(raw.Params, &params) != nil {
			return nil
		}
		content, err := json.Marshal(prompt.content)
		if err != nil {
			return nil
		}
		params["prompt"] = content
		envelope["params"], _ = json.Marshal(params)
		frame, _ = json.Marshal(envelope)
	}
	clean, err := d.sanitizer.Notification(agent+"\x00"+generation+"\x00"+direction, session, method, frame)
	if err != nil {
		return nil
	}
	var safe ownedDebugFrame
	if json.Unmarshal(clean, &safe) != nil {
		return nil
	}
	entry := methods.ConversationDebugEntry{
		Direction: direction, Type: kind, ID: safe.ID, Method: method, Params: safe.Params, Error: safe.Error,
	}
	if kind == "response" {
		// Existing ACP dump readers use params for response results.
		entry.Params = safe.Result
	}
	encoded, err := json.Marshal(entry)
	if err == nil && len(encoded)+256 > ownedDebugPageBytes-512 {
		// IDs and method names are also provider-controlled and can exceed
		// the entire forwarding budget by themselves.
		entry = methods.ConversationDebugEntry{Direction: direction, Type: kind, Method: "truncated", Params: json.RawMessage(`{"truncated":true}`)}
		encoded, err = json.Marshal(entry)
	}
	if err != nil {
		return nil
	}
	changed := map[*ownedDebugCapture]ownedDebugChange{}
	endpoints := make(map[string]int64)
	for _, c := range captures {
		if _, seen := endpoints[c.endpoint]; !seen {
			d.ordinals[c.endpoint]++
			endpoints[c.endpoint] = d.ordinals[c.endpoint]
		}
		entry.Ordinal = endpoints[c.endpoint]
		changed[c] = c.changed()
		item := &ownedDebugEntry{capture: c, seq: c.state.Revision, bytes: len(encoded) + 256, entry: entry}
		item.captureNode = c.entries.PushBack(item)
		item.agentNode = a.entries.PushBack(item)
		a.bytes += item.bytes
		for a.bytes > ownedDebugAgentBytes {
			evicted := a.entries.Front().Value.(*ownedDebugEntry)
			a.removeEntry(evicted)
			evicted.capture.evictedThrough = evicted.seq
			changed[evicted.capture] = evicted.capture.changed()
		}
	}
	var changes []ownedDebugChange
	for _, change := range changed {
		changes = append(changes, change)
	}
	return changes
}

func (a *ownedDebugAgent) correlate(r ownedDebugRequest) {
	if prior := a.requests[r.key]; prior != nil {
		a.requestOrder.Remove(prior)
	} else if len(a.requests) >= ownedDebugCorrelations {
		oldest := a.requestOrder.Front()
		delete(a.requests, oldest.Value.(ownedDebugRequest).key)
		a.requestOrder.Remove(oldest)
	}
	a.requests[r.key] = a.requestOrder.PushBack(r)
}

func (a *ownedDebugAgent) removeEntry(e *ownedDebugEntry) {
	a.bytes -= e.bytes
	a.entries.Remove(e.agentNode)
	e.capture.entries.Remove(e.captureNode)
}

func (d *OwnedDebug) clearEntries(c *ownedDebugCapture) {
	for c.entries.Len() != 0 {
		e := c.entries.Front().Value.(*ownedDebugEntry)
		d.agents[c.agent].removeEntry(e)
		c.evictedThrough = e.seq
	}
}

func (d *OwnedDebug) lookup(endpoint string, p methods.ConversationDebugTarget) *ownedDebugCapture {
	agent := normalizeServerName(p.AgentServer)
	if p.CaptureID != nil {
		if c := d.captures[*p.CaptureID]; c != nil && c.endpoint == endpoint && c.agent == agent &&
			(p.ConversationID == nil || c.conversation == *p.ConversationID) {
			return c
		}
		return nil
	}
	if p.ConversationID != nil {
		for _, c := range d.captures {
			if c.endpoint == endpoint && c.agent == agent && c.conversation == *p.ConversationID {
				return c
			}
		}
	}
	return nil
}

func (c *ownedDebugCapture) changed() ownedDebugChange {
	c.state.Revision++
	return ownedDebugChange{c.endpoint, methods.ConversationDebugDidChange{CaptureID: c.state.CaptureID, Revision: c.state.Revision}}
}

func (d *OwnedDebug) publish(change ownedDebugChange) {
	if d.notify != nil && change.endpoint != "" {
		d.notify(change.endpoint, change.ConversationDebugDidChange)
	}
}

func ownedDebugSession(raw json.RawMessage) string {
	var p struct{ SessionID string }
	_ = json.Unmarshal(raw, &p)
	return p.SessionID
}

func cloneOwnedDebugEntry(entry methods.ConversationDebugEntry) methods.ConversationDebugEntry {
	entry.ID = append(json.RawMessage(nil), entry.ID...)
	entry.Params = append(json.RawMessage(nil), entry.Params...)
	if entry.Error != nil {
		err := *entry.Error
		err.Data = append(json.RawMessage(nil), err.Data...)
		entry.Error = &err
	}
	return entry
}

func decodeOwnedDebugCursor(cursor string) (int64, int64, error) {
	epoch, last, ok := strings.Cut(cursor, ":")
	if !ok {
		return 0, 0, ErrOwnedDebugCursor
	}
	generation, err := strconv.ParseInt(epoch, 10, 64)
	if err != nil {
		return 0, 0, ErrOwnedDebugCursor
	}
	seq, err := strconv.ParseInt(last, 10, 64)
	return generation, seq, err
}

// EnableOwnedDebug attaches the private registry before the writer starts agents.
func (h *Handler) EnableOwnedDebug(notify func(string, methods.ConversationDebugDidChange), exit func(context.Context, string)) *OwnedDebug {
	h.ownedDebug = NewOwnedDebug(h, notify)
	h.ownedExit = exit
	return h.ownedDebug
}
func (d *OwnedDebug) Conversation(endpoint string, p methods.ConversationDebugTarget) string {
	d.mu.Lock()
	defer d.mu.Unlock()
	if c := d.lookup(endpoint, p); c != nil {
		return c.conversation
	}
	return ""
}
func (d *OwnedDebug) Revisions(endpoint string) map[string]int64 {
	d.mu.Lock()
	defer d.mu.Unlock()
	out := make(map[string]int64)
	for id, c := range d.captures {
		if c.endpoint == endpoint {
			out[id] = c.state.Revision
		}
	}
	return out
}
