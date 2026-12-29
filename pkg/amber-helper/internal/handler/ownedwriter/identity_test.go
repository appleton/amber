package ownedwriter

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestLegacyFollowerUsesSameAuthenticatedElection(t *testing.T) {
	calls := make(chan Request, 1)
	owner, err := Open(filepath.Join(t.TempDir(), "nav.db"), func(string) (Dispatch, func(), error) {
		return func(_ context.Context, req Request) (json.RawMessage, error) {
			calls <- req
			return json.RawMessage(`{"_meta":{"amber/step_id":"step"}}`), nil
		}, func() {}, nil
	})
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, owner.Close()) })
	require.NotEmpty(t, owner.socketAlias)
	socket := filepath.Join(owner.socketAlias, "rpc")
	client := http.Client{Transport: &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", socket)
	}}}
	raw, err := json.Marshal(Request{Source: Source{Instance: "old", Endpoint: "window", Principal: "desktop"}, Method: "camber/test", Params: json.RawMessage(`{"_meta":{"camber/step_id":"input"},"text":"camber/test"}`)})
	require.NoError(t, err)
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, "http://writer/call", bytes.NewReader(raw))
	require.NoError(t, err)
	req.Header.Set("Authorization", owner.credential)
	response, err := client.Do(req)
	require.NoError(t, err)
	defer response.Body.Close()
	data, err := io.ReadAll(response.Body)
	require.NoError(t, err)
	assert.Contains(t, string(data), `"camber/step_id":"step"`)
	got := <-calls
	assert.Equal(t, "amber/test", got.Method)
	assert.JSONEq(t, `{"_meta":{"amber/step_id":"input"},"text":"camber/test"}`, string(got.Params))
	assert.Equal(t, "old", got.Source.Instance)
}
