package native

import (
	"context"
	"errors"
	"fmt"
	"html"
	"strings"
	"time"

	acpsdk "github.com/coder/acp-go-sdk"
)

type codexBlock struct {
	Type, Text, Data, MimeType, URI string
	Resource                        struct {
		URI, Blob, MimeType string
		Text                *string
	}
}

func codexInput(blocks []codexBlock) ([]codexObject, error) {
	var input []codexObject
	if len(blocks) == 0 {
		return nil, acpsdk.NewInvalidParams("empty prompt")
	}
	for _, b := range blocks {
		switch b.Type {
		case "text":
		case "resource_link":
			if b.URI == "" {
				return nil, acpsdk.NewInvalidParams("missing resource URI")
			}
			b.Text = b.URI
		case "resource":
			r := b.Resource
			if r.Text != nil {
				b.Text = fmt.Sprintf("<context ref=\"%s\">\n%s\n</context>", html.EscapeString(r.URI), *r.Text)
				break
			}
			b.Data, b.MimeType = r.Blob, r.MimeType
			fallthrough
		case "image":
			if !strings.HasPrefix(b.MimeType, "image/") || b.Data == "" {
				return nil, acpsdk.NewInvalidParams("expected an embedded image or text resource")
			}
			input = append(input, codexObject{"type": "image", "url": "data:" + b.MimeType + ";base64," + b.Data})
			continue
		default:
			return nil, acpsdk.NewInvalidParams("unsupported Codex prompt block: " + b.Type)
		}
		input = append(input, codexObject{"type": "text", "text": b.Text, "text_elements": []any{}})
	}
	return input, nil
}

type codexTurn struct {
	ctx         context.Context
	cancel      context.CancelFunc
	id, amberID string
	ready       chan struct{}
	done        chan codexCompletion
	// The stdout reader alone accumulates headings, per-item deltas and usage.
	activity *toolActivity
	streamed map[string]bool
	finished bool
	usage    *acpsdk.Usage
	failure  string
}

type codexCompletion struct {
	ID, Status string
	Error      *struct{ Message string }
}

func (s *codexSession) prompt(ctx context.Context, p codexParams) (any, error) {
	input, err := codexInput(p.Prompt)
	if err != nil {
		return nil, err
	}
	turnCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	t := &codexTurn{ctx: turnCtx, cancel: cancel, ready: make(chan struct{}), done: make(chan codexCompletion, 1), streamed: map[string]bool{}}
	t.amberID, _ = p.Meta["camber/turnId"].(string)
	params := codexObject{"threadId": s.id, "input": input}
	s.mu.Lock()
	if s.retired {
		s.mu.Unlock()
		return nil, acpsdk.NewInvalidRequest("Codex thread is reopening")
	}
	if s.active != nil {
		s.mu.Unlock()
		return nil, acpsdk.NewInvalidRequest("Codex turn already running")
	}
	if s.disconnected {
		s.mu.Unlock()
		return nil, errSessionNotFound
	}
	s.active = t
	s.config.apply(params)
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		s.active = nil
		s.mu.Unlock()
	}()
	var start struct{ Turn codexCompletion }
	err = s.rpc.call(ctx, "turn/start", params, &start)
	s.mu.Lock()
	t.id = start.Turn.ID
	close(t.ready)
	s.mu.Unlock()
	if err != nil {
		if ctx.Err() != nil {
			s.rpc.close()
		}
		return nil, err
	}
	if start.Turn.ID == "" {
		return nil, errors.New("missing Codex turn ID")
	}
	var end codexCompletion
	select {
	case end = <-t.done:
	case <-s.rpc.done:
		// A final turn/completed can already be queued when the server exits.
		select {
		case end = <-t.done:
		default:
			return nil, s.rpc.err
		}
	case <-ctx.Done():
		stopCtx, stop := context.WithTimeout(context.Background(), 5*time.Second)
		defer stop()
		if err := s.interrupt(stopCtx); err != nil {
			s.rpc.close()
		}
		select {
		case <-t.done:
		case <-s.rpc.done:
		case <-stopCtx.Done():
			s.rpc.close()
		}
		return nil, ctx.Err()
	}
	if end.ID != t.id {
		return nil, errors.New("native Codex completed an unexpected turn")
	}
	result := acpsdk.PromptResponse{Usage: t.usage}
	switch end.Status {
	case "completed":
		result.StopReason = acpsdk.StopReasonEndTurn
	case "interrupted", "cancelled":
		result.StopReason = acpsdk.StopReasonCancelled
	default:
		if end.Error != nil && end.Error.Message != "" {
			return nil, errors.New(end.Error.Message)
		}
		if t.failure != "" {
			return nil, errors.New(t.failure)
		}
		return nil, fmt.Errorf("native Codex turn ended with status %q", end.Status)
	}
	return result, nil
}

func (s *codexSession) running(ctx context.Context) (*codexTurn, error) {
	s.mu.Lock()
	t := s.active
	s.mu.Unlock()
	if t == nil {
		return nil, nil
	}
	select {
	case <-t.ready:
		if t.id == "" {
			return nil, nil
		}
		return t, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-s.rpc.done:
		return nil, s.rpc.err
	}
}

func (s *codexSession) interrupt(ctx context.Context) error {
	t, err := s.running(ctx)
	if err != nil || t == nil {
		return err
	}
	t.cancel()
	return s.rpc.call(ctx, "turn/interrupt", codexObject{"threadId": s.id, "turnId": t.id}, nil)
}

func (s *codexSession) steer(ctx context.Context, p codexParams) (any, error) {
	input, err := codexInput(p.Prompt)
	if err != nil {
		return nil, err
	}
	t, err := s.running(ctx)
	if err != nil {
		return nil, err
	}
	if t == nil {
		return codexObject{"outcome": "promptRequired"}, nil
	}
	if expected, _ := p.Meta["camber/expectedTurnId"].(string); expected != "" && t.amberID != expected {
		return codexObject{"outcome": "failed"}, nil
	}
	err = s.rpc.call(ctx, "turn/steer", codexObject{"threadId": s.id, "expectedTurnId": t.id, "input": input}, nil)
	if err != nil {
		return nil, err
	}
	return codexObject{"outcome": "injected"}, nil
}

func (s *codexSession) goal(ctx context.Context, action string) error {
	params := codexObject{"threadId": s.id, "origin": "user"}
	switch action {
	case "pause":
		params["status"] = "paused"
		return s.rpc.call(ctx, "thread/goal/set", params, nil)
	case "clear":
		return s.rpc.call(ctx, "thread/goal/clear", params, nil)
	default:
		return acpsdk.NewInvalidParams("unknown Codex goal action")
	}
}
