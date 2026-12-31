//go:build integration

package handler

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/appleton/amber/pkg/amber-helper/methods"
	"github.com/appleton/amber/pkg/common/identity"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

func TestPublishedOverviewPush(t *testing.T) {
	addr := identity.Getenv("AMBER_TEST_DAEMON_ADDR")
	if addr == "" {
		t.Skip("requires private external daemon")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	client := newDaemonTestClient(t, ctx, addr, identity.Getenv("AMBER_TEST_DAEMON_CA"))
	code, err := os.ReadFile(identity.Getenv("AMBER_TEST_DAEMON_CODE_FILE"))
	require.NoError(t, err)
	var device struct{ DeviceToken string }
	client.request("/api/enroll", transportObject{"code": strings.TrimSpace(string(code)), "deviceName": "overview fixture"}, 200, &device)
	client.request("/api/session", transportObject{"deviceToken": device.DeviceToken}, 200, nil)
	writer, _ := client.dial()
	viewer, _ := client.dial()
	var before methods.ConversationOverviewResult
	require.NoError(t, viewer.conn.Call(ctx, methods.ConversationOverviewMethod, transportObject{}, &before))
	id := uuid.NewString()
	root := identity.Getenv("AMBER_TEST_DAEMON_PROJECT")
	require.NoError(t, writer.conn.Call(ctx, methods.ConversationOpenMethod, transportObject{"intent": "draft", "conversationId": id, "cwd": root, "workspace": root, "agentServer": "fixture"}, nil))
	require.Eventually(t, func() bool { return viewer.overviewRevision.Load() > before.Revision }, 2*time.Second, 5*time.Millisecond)
	var after methods.ConversationOverviewResult
	require.NoError(t, viewer.conn.Call(ctx, methods.ConversationOverviewMethod, transportObject{}, &after))
	for _, summary := range after.Summaries {
		if summary.ConversationID == id {
			return
		}
	}
	require.FailNow(t, "new conversation missing from pushed overview")
}
