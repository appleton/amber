package main

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/appleton/amber/pkg/common/identity"
)

func TestScenarioStrictSequence(t *testing.T) {
	root := t.TempDir()
	counter := filepath.Join(root, "calls")
	script := filepath.Join(root, "case.json")
	require.NoError(t, os.WriteFile(counter, []byte("{\"method\":\"initialize\"}\n"), 0600))
	require.NoError(t, os.WriteFile(script, []byte(`{
		"id":"strict",
		"expectedACP":[{"method":"initialize"},{"method":"session/prompt","params":{
			"sessionId":"session-1",
			"prompt":{"$prefix":[{"type":"image","data":"aGVsbG8="},
				{"type":"text","text":{"$containsOnce":"fixture project"}}]}
		}}]
	}`), 0600))
	s, err := loadScenario(script, counter)
	require.NoError(t, err)
	assert.Equal(t, 1, s.next, "the script resumes at the next ACP request after a restart")

	for _, tc := range []struct {
		name, method, prompt, failure string
		offset                        int
	}{
		{"matching-prefix", "session/prompt", `[{"type":"image","data":"aGVsbG8="},{"type":"text","text":"fixture project"},{"type":"text","text":"injected"}]`, "", 1},
		{"reordered", "session/load", "[]", "expected session/prompt, received session/load", 1},
		{"wrong-image", "session/prompt", `[{"type":"image","data":"AA=="},{"type":"text","text":"fixture project"}]`, "parameters did not match", 1},
		{"duplicate-context", "session/prompt", `[{"type":"image","data":"aGVsbG8="},{"type":"text","text":"fixture project fixture project"}]`, "parameters did not match", 1},
		{"extra-request", "session/prompt", "[]", "unexpected session/prompt", 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			raw := []byte(`{"method":"` + tc.method + `","params":{"sessionId":"session-1","prompt":` + tc.prompt + `}}`)
			var req request
			require.NoError(t, json.Unmarshal(raw, &req))
			_, err := s.matchCall(s.next+tc.offset, req, raw)
			if tc.failure != "" {
				require.ErrorContains(t, err, tc.failure)
				return
			}
			require.NoError(t, err)
		})
	}
}

func TestFixtureHelperScenarios(t *testing.T) {
	if identity.Getenv("AMBER_FIXTURE_HELPER_TEST") != "1" {
		t.Skip("set AMBER_FIXTURE_HELPER_TEST=1 for the real helper matrix")
	}
	// The JS driver shares the JSON cases with the fixture executable and runs
	// the real stdio helper. Failure output includes the fixture evidence path.
	runner := filepath.Join("..", "..", "..", "..", "ui", "packages", "amberqa",
		"scripts", "owned-parity", "cases", "headless.mjs")
	out, err := exec.CommandContext(t.Context(), "node", runner).CombinedOutput()
	t.Log(string(out))
	require.NoError(t, err)
}
