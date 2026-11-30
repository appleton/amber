import type { ConversationOverviewSummary } from "@camber/helperapi/schemas";
import { expect, it, vi } from "vitest";
import { ACPConversationStatusRepositoryWriter } from "../features/ConversationStatusRepository.svelte";
import { NotificationRepositoryWriter } from "../features/NotificationRepository.svelte";

const binding = {
  legId: "leg",
  agentServer: "agent",
  sessionId: "s",
  cwd: "/repo",
  workingDirectories: [],
};

function setup() {
  const close = vi.fn();
  const send = vi.fn(() => close);
  const notifications = new NotificationRepositoryWriter(
    vi.fn(),
    () => "Agent",
    () => true,
    () => false,
    { isSupported: () => true, ensurePermission: async () => true, send },
  );
  const status = new ACPConversationStatusRepositoryWriter(notifications, {
    markRead: vi.fn(async () => {}),
    refresh: vi.fn(async () => {}),
  });
  let revision = 0;
  const sync = (liveStatus: ConversationOverviewSummary["liveStatus"], unreadThrough: number) =>
    status.syncOwnedOverview(
      {
        revision: ++revision,
        pending: [],
        agentStates: [],
        summaries: [
          {
            binding,
            liveStatus,
            readOnly: false,
            draft: false,
            agentServer: "agent",
            conversationId: "chat",
            title: "Chat",
            unreadThrough,
            notifyCompletion: true,
          },
        ],
      },
      true,
    );
  return { status, send, close, sync };
}

// 6K-attention phase 7: main and default-off raise no desktop notification
// when a CLI turn finishes. Legacy markUnread runs only for this surface's prompt.
it("does not alert for a completion this surface did not submit", async () => {
  const { status, send, sync } = setup();
  sync("idle", 0);
  sync("running", 0);
  sync("idle", 9);
  await new Promise((resolve) => setTimeout(resolve, 0));
  expect(send).not.toHaveBeenCalled();
  expect(status.getConversationStatus("s", "agent").unread).toBe(true);
});

it("keeps this surface's completion alert through a later CLI turn", async () => {
  const { status, send, close, sync } = setup();
  sync("idle", 0);
  status.markOwnedLocalCompletion(binding, 4);
  sync("idle", 0);
  await vi.waitFor(() => expect(send).toHaveBeenCalledTimes(1));
  sync("running", 0);
  sync("idle", 9);
  await new Promise((resolve) => setTimeout(resolve, 0));
  expect(send).toHaveBeenCalledTimes(1);
  expect(close).not.toHaveBeenCalled();
  status.clearUnread("s", "agent");
  sync("idle", 0);
  expect(close).toHaveBeenCalledTimes(1);
});
