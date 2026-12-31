package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/appleton/amber/pkg/common/identity"
)

type scenario struct {
	ID          string         `json:"id"`
	ExpectedACP []scenarioCall `json:"expectedACP"`
	next        int
	audit       string
}

type scenarioCall struct {
	Method   string           `json:"method"`
	Params   object           `json:"params"`
	Actions  []scenarioAction `json:"actions"`
	Reply    object           `json:"reply"`
	Error    object           `json:"error"`
	Replay   bool             `json:"replay"`
	Remember []object         `json:"rememberPrompt"`
}

type scenarioAction struct {
	Update object `json:"update"`
	Frame  object `json:"frame"`
	Answer object `json:"answer"`
	Gate   string `json:"gate"`
	Exit   bool   `json:"exit"`
}

type scenarioProgress struct {
	Step   int    `json:"step"`
	Method string `json:"method"`
	Error  string `json:"error,omitempty"`
}

func loadScenario(file, counter string) (*scenario, error) {
	data, err := os.ReadFile(file)
	if err != nil {
		return nil, err
	}
	s := &scenario{audit: counter + ".scenario"}
	if err := json.Unmarshal(data, s); err != nil {
		return nil, err
	}
	if s.ID == "" || len(s.ExpectedACP) == 0 {
		return nil, errors.New("scenario needs an id and expectedACP")
	}
	for i, call := range s.ExpectedACP {
		if call.Method == "" {
			return nil, fmt.Errorf("%s step %d has no method", s.ID, i+1)
		}
		if call.Replay && (call.Method != "session/load" || call.Error != nil || call.Reply != nil || len(call.Remember)+len(call.Actions) != 0) {
			return nil, fmt.Errorf("%s step %d: replay must be the only action on session/load", s.ID, i+1)
		}
		if call.Reply != nil && call.Error != nil {
			return nil, fmt.Errorf("%s step %d has both a result and an error", s.ID, i+1)
		}
		for j, action := range call.Actions {
			if err := action.validate(j == len(call.Actions)-1); err != nil {
				return nil, fmt.Errorf("%s step %d action %d: %w", s.ID, i+1, j+1, err)
			}
		}
	}
	calls, err := os.ReadFile(counter)
	if err != nil {
		return nil, err
	}
	// A restarted agent continues the same script, including the next initialize.
	s.next = bytes.Count(calls, []byte("\n"))
	return s, nil
}

func (a scenarioAction) validate(last bool) error {
	n := 0
	for _, set := range []bool{a.Exit, a.Gate != "", a.Update != nil, a.Frame != nil} {
		if set {
			n++
		}
	}
	switch {
	case n != 1:
		return errors.New("expected one of update, frame, gate or exit")
	case a.Exit && !last:
		return errors.New("exit must be the last action")
	case a.Gate != "" && (filepath.Base(a.Gate) != a.Gate || a.Gate == "." || a.Gate == ".."):
		return errors.New("gate must be a filename")
	case a.Answer != nil && a.Frame == nil:
		return errors.New("answer requires a frame")
	case a.Frame != nil:
		if method, _ := a.Frame["method"].(string); method == "" || a.Frame["id"] != nil {
			return errors.New("frame requires a method and must leave ID allocation to the fixture")
		}
	}
	return nil
}

func (f *fixture) dispatchScenario(ctx context.Context, req request, raw []byte) error {
	s := f.scenario
	s.next++
	n := s.next
	step, err := s.matchCall(n, req, raw)
	if err != nil {
		return errors.Join(err, s.progress(n, req.Method, err))
	}
	run := func() {
		exit, err := f.runScenarioCall(ctx, n, req, step)
		if auditErr := s.progress(n, req.Method, err); auditErr != nil {
			err = errors.Join(err, auditErr)
		}
		if err != nil {
			f.fail(req, -32603, err.Error())
			return
		}
		if exit {
			os.Exit(17)
		}
		if step.Error != nil {
			f.write(object{"id": req.ID, "error": step.Error})
		} else if !step.Replay {
			result := step.Reply
			if result == nil {
				result = object{}
			}
			f.reply(req, result)
		}
	}
	if len(step.Actions) > 0 || step.Replay {
		f.workers.Go(run)
	} else {
		run()
	}
	return nil
}

func (s *scenario) matchCall(n int, req request, raw []byte) (scenarioCall, error) {
	if n > len(s.ExpectedACP) {
		return scenarioCall{}, fmt.Errorf("%s step %d: unexpected %s", s.ID, n, req.Method)
	}
	step := s.ExpectedACP[n-1]
	if step.Method != req.Method {
		return scenarioCall{}, fmt.Errorf("%s step %d: expected %s, received %s", s.ID, n, step.Method, req.Method)
	}
	if step.Params != nil {
		var incoming struct{ Params object }
		if err := json.Unmarshal(raw, &incoming); err != nil {
			return scenarioCall{}, err
		}
		want := expand(step.Params, req.Params.SessionID, identity.Getenv("AMBER_FIXTURE_WORKSPACE"))
		if !matches(want, incoming.Params) {
			// Avoid printing host-injected credentials or user configuration.
			return scenarioCall{}, fmt.Errorf("%s step %d: %s parameters did not match the fixture", s.ID, n, req.Method)
		}
	}
	return step, nil
}

func (f *fixture) runScenarioCall(ctx context.Context, n int, req request, step scenarioCall) (bool, error) {
	id := req.Params.SessionID
	if req.Method == "session/new" && step.Error == nil {
		var ok bool
		id, ok = step.Reply["sessionId"].(string)
		if !ok || id == "" {
			return false, errors.New("scripted session/new needs a sessionId")
		}
		f.mu.Lock()
		f.sessions[id] = &session{Cwd: req.Params.Cwd}
		err := f.saveLocked(id)
		f.mu.Unlock()
		if err != nil {
			return false, err
		}
	}
	if step.Replay || len(step.Remember) != 0 || len(step.Actions) != 0 && id != "" {
		f.mu.Lock()
		known := f.sessions[id] != nil
		f.mu.Unlock()
		if !known {
			return false, errors.New("unknown fixture session")
		}
	}
	if step.Replay {
		if f.history == "" {
			return false, errors.New("scripted replay needs --history-dir")
		}
		f.open(ctx, req)
		return false, ctx.Err()
	}
	for _, block := range step.Remember {
		update := object{
			"sessionUpdate": "user_message_chunk", "content": block,
			"messageId": fmt.Sprintf("script-user-%d", n),
		}
		if err := f.record(id, update, false); err != nil {
			return false, err
		}
	}
	for i, action := range step.Actions {
		if err := ctx.Err(); err != nil {
			return false, err
		}
		if action.Exit {
			return true, nil
		}
		if action.Gate != "" {
			if err := f.barrier(ctx, action.Gate); err != nil {
				return false, err
			}
		}
		if action.Update != nil {
			if id == "" {
				return false, errors.New("scripted session update needs a session ID")
			}
			update := expand(action.Update, id, req.Params.Cwd).(object)
			if err := f.record(id, update, true); err != nil {
				return false, err
			}
		}
		if action.Frame != nil {
			frame := expand(action.Frame, id, req.Params.Cwd).(object)
			if action.Answer == nil {
				f.write(frame)
			} else if err := f.scenarioRequest(ctx, fmt.Sprintf("fixture-%d-%d", n, i), frame, action.Answer); err != nil {
				return false, err
			}
		}
	}
	return false, nil
}

func (f *fixture) scenarioRequest(ctx context.Context, id string, frame, answer object) error {
	key, _ := json.Marshal(id)
	response := make(chan request, 1)
	f.mu.Lock()
	f.replies[string(key)] = response
	f.mu.Unlock()
	defer func() {
		f.mu.Lock()
		delete(f.replies, string(key))
		f.mu.Unlock()
	}()
	frame["id"] = id
	f.write(frame)
	select {
	case <-ctx.Done():
		return ctx.Err()
	case result := <-response:
		var value object
		if len(result.Error) > 0 || json.Unmarshal(result.Result, &value) != nil || !matches(answer, value) {
			return fmt.Errorf("%s: %v response did not match the fixture", id, frame["method"])
		}
		return nil
	}
}

func (s *scenario) progress(n int, method string, failure error) error {
	row := scenarioProgress{Step: n, Method: method}
	if failure != nil {
		row.Error = failure.Error()
	}
	file, err := os.OpenFile(s.audit, os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	return errors.Join(json.NewEncoder(file).Encode(row), file.Close())
}

func expand(value any, sessionID, cwd string) any {
	switch v := value.(type) {
	case object:
		out := make(object, len(v))
		for key, item := range v {
			out[key] = expand(item, sessionID, cwd)
		}
		return out
	case []any:
		out := make([]any, len(v))
		for i, item := range v {
			out[i] = expand(item, sessionID, cwd)
		}
		return out
	case string:
		switch v {
		case "$sessionId":
			return sessionID
		case "$workspace":
			return cwd
		}
	}
	return value
}

// Objects match named fields, ordinary arrays match exactly, and explicit
// predicates allow a visible prefix followed by helper-injected context.
func matches(want, got any) bool {
	switch expected := want.(type) {
	case object:
		if prefix, ok := expected["$prefix"].([]any); ok {
			actual, ok := got.([]any)
			return ok && len(actual) >= len(prefix) && matches(prefix, actual[:len(prefix)])
		}
		if needle, ok := expected["$containsOnce"].(string); ok {
			actual, ok := got.(string)
			return ok && strings.Count(actual, needle) == 1
		}
		actual, ok := got.(object)
		if !ok {
			return false
		}
		for key, value := range expected {
			field, exists := actual[key]
			if !exists || !matches(value, field) {
				return false
			}
		}
		return true
	case []any:
		actual, ok := got.([]any)
		if !ok || len(actual) != len(expected) {
			return false
		}
		for i := range expected {
			if !matches(expected[i], actual[i]) {
				return false
			}
		}
		return true
	default:
		return want == got
	}
}
