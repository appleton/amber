package acpproxy

import (
	"bufio"
	"encoding/json"
	"io"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestOwnedCaptureGeneration(t *testing.T) {
	const delta = `{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"s","update":{"sessionUpdate":"session_info_update","title":"candidate"}}}` + "\n"
	const reply = `{"jsonrpc":"2.0","id":1,"result":{"sessionId":"s"}}` + "\n"
	h := NewHandler(dummyConfig(), nil, nil)
	var captured []string
	h.SetOwnedCapture(func(_, _ string, raw json.RawMessage) error {
		captured = append(captured, string(raw))
		return nil
	})
	oldCache := &sessionConfigurationCache{}
	old := h.ownedProcessReader("agent", oldCache, bufio.NewReader(strings.NewReader(delta+reply+delta)))
	g, err := h.OwnedGeneration("agent")
	require.NoError(t, err)
	_, err = g.BeginSeed("draft")
	require.NoError(t, err)
	b := make([]byte, len(reply))
	_, err = io.ReadFull(old, b)
	require.NoError(t, err)
	assert.Equal(t, reply, string(b))
	assert.Equal(t, []string{delta}, captured)
	require.NoError(t, g.Bind("s", "original", func() error { return nil }))
	g.EndSeed()
	require.ErrorContains(t, g.Bind("s", "other", func() error { t.Fatal("conflicting publish"); return nil }), "different owner")
	oldCache.invalidate()
	_, err = io.ReadAll(old)
	require.ErrorContains(t, err, "exited")
	reader := h.ownedProcessReader("agent", &sessionConfigurationCache{}, bufio.NewReader(strings.NewReader(delta+reply+delta)))
	next, err := h.OwnedGeneration("agent")
	require.NoError(t, err)
	_, err = io.ReadFull(reader, b)
	require.NoError(t, err)
	assert.Equal(t, reply, string(b))
	assert.Equal(t, []string{delta}, captured)
	_, err = g.BeginSeed("draft")
	require.ErrorContains(t, err, "unavailable")
	require.NoError(t, next.Bind("s", "restored", func() error { return nil }))
	live, err := io.ReadAll(reader)
	require.NoError(t, err)
	assert.Equal(t, delta, string(live))
	assert.Equal(t, []string{delta, delta}, captured)
}

func TestOwnedAuthStatusNotifications(t *testing.T) {
	h := NewHandler(dummyConfig(), nil, nil)
	reader := h.ownedProcessReader("agent", &sessionConfigurationCache{}, nil)
	g, err := h.OwnedGeneration("agent")
	require.NoError(t, err)
	frame := func(method, params, status string) <-chan struct{} {
		t.Helper()
		forward, err := reader.accept([]byte(`{"jsonrpc":"2.0","method":"` + method + `","params":` + params + `}`))
		require.NoError(t, err)
		assert.False(t, forward)
		assert.True(t, ownedCredentialMethod(method))
		got, changed := g.AuthState()
		assert.Equal(t, status, got)
		return changed
	}
	frame("_auth/status_update", `{"authStatus":{"kind":"none"}}`, "unauthenticated")
	// Codex can use a provider without a login. Only the standard payload
	// distinguishes that from the legacy anonymous identity.
	changed := frame("auth/status_update", `{"state":"not_required"}`, "not_required")
	same := frame("_auth/status_update", `{"authStatus":{"kind":"none"}}`, "not_required")
	assert.Equal(t, changed, same)
	frame("auth/status_update", `{"state":"authenticated","accounts":[{"email":"private@example.test"}]}`, "authenticated")
	select {
	case <-changed:
	default:
		require.FailNow(t, "status change did not wake consumers")
	}
}

func TestOwnedCaptureLateReaderAfterReplacement(t *testing.T) {
	const frame = `{"jsonrpc":"2.0","method":"_future","params":{"sessionId":"session"}}` + "\n"
	h := NewHandler(dummyConfig(), nil, nil)
	var calls int
	h.SetOwnedCapture(func(string, string, json.RawMessage) error { calls++; return nil })
	open := func() io.Reader {
		return h.ownedProcessReader("test", &sessionConfigurationCache{}, bufio.NewReader(strings.NewReader(frame)))
	}
	old := open()
	prior, err := h.OwnedGeneration("test")
	require.NoError(t, err)
	require.NoError(t, prior.Bind("session", "incumbent", func() error { return nil }))
	newReader := open()
	current, err := h.OwnedGeneration("test")
	require.NoError(t, err)
	require.NoError(t, current.Bind("session", "restored", func() error { return nil }))
	_, err = io.ReadAll(old)
	require.ErrorContains(t, err, "exited")
	assert.Zero(t, calls)
	_, err = io.ReadAll(newReader)
	require.NoError(t, err)
	assert.Equal(t, 1, calls)
}

func TestOwnedCaptureProvisionalPermission(t *testing.T) {
	const request = `{"jsonrpc":"2.0","id":4,"method":"session/request_permission","params":{"sessionId":"s"}}` + "\n"
	h := NewHandler(dummyConfig(), nil, nil)
	var captured int
	h.SetOwnedCapture(func(string, string, json.RawMessage) error { captured++; return nil })
	r := h.ownedProcessReader("test", &sessionConfigurationCache{}, bufio.NewReader(strings.NewReader(request)))
	g, err := h.OwnedGeneration("test")
	require.NoError(t, err)
	require.NoError(t, g.Bind("s", "incumbent", func() error { return nil }))
	_, err = g.BeginSeed("draft")
	require.NoError(t, err)
	sdk, err := io.ReadAll(r)
	require.ErrorContains(t, err, "unconfirmed")
	assert.Empty(t, sdk)
	assert.Zero(t, captured)
}

func TestOwnedSeedQuarantinesIncumbentRequest(t *testing.T) {
	const request = `{"jsonrpc":"2.0","id":8,"method":"session/request_permission","params":{"sessionId":"parent"}}` + "\n"
	for _, id := range []string{"child", "parent"} {
		t.Run(id, func(t *testing.T) {
			reply := `{"jsonrpc":"2.0","id":1,"result":{"sessionId":"` + id + `"}}` + "\n"
			h := NewHandler(dummyConfig(), nil, nil)
			tr, reader, writer := h.ownedReplayIO("test", &sessionConfigurationCache{}, bufio.NewReader(strings.NewReader(request+reply)), io.Discard)
			require.NoError(t, tr.generation.Bind("parent", "incumbent", func() error { return nil }))
			_, err := tr.generation.BeginSeed("candidate")
			require.NoError(t, err)
			_, err = io.WriteString(writer, `{"jsonrpc":"2.0","id":1,"method":"session/new","params":{}}`)
			require.NoError(t, err)
			sdk, err := io.ReadAll(reader)
			if id == "parent" {
				require.ErrorContains(t, err, "ambiguous")
				require.Empty(t, sdk)
				return
			}
			require.NoError(t, err)
			require.Equal(t, request+reply, string(sdk))
		})
	}
}
