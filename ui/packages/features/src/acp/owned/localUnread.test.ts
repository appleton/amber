import { expect, it, vi } from "vitest";
import { ACPConversationStatusRepositoryWriter } from "../features/ConversationStatusRepository.svelte";
import { NotificationRepositoryWriter } from "../features/NotificationRepository.svelte";
import { ownedSessionFixture } from "../features/testSupport/ownedSession";

it("tracks the local submitter when a phone also observes the turn", async () => {
  const local = vi.spyOn(
    ACPConversationStatusRepositoryWriter.prototype,
    "markOwnedLocalCompletion",
  );
  const f = ownedSessionFixture();
  try {
    await f.open();
    f.methods.sendBlocks.mockImplementation(async (p) => {
      f.append("turnStarted", { turnId: "local-turn" });
      const seq = f.message(p.commandId, p.text, "local-turn");
      f.append("turnEnded", { turnId: "local-turn", status: "completed" });
      return { commandId: p.commandId, seq };
    });
    await f.scope.send("answer on the phone", undefined);
    expect(local).toHaveBeenCalledExactlyOnceWith(f.binding, expect.any(Number));
    f.append("turnStarted", { turnId: "phone-turn" });
    f.message("phone-command", "from phone", "phone-turn");
    f.append("turnEnded", { turnId: "phone-turn", status: "completed" });
    await vi.waitFor(() => expect(f.scope.turns).toHaveLength(2));
    expect(local).toHaveBeenCalledTimes(1);
  } finally {
    f.repo.dispose();
    local.mockRestore();
  }
});

it.each([false, true])(
  "delivers one local completion with shared read and focused=%s",
  async (focused) => {
    const close = vi.fn();
    const send = vi.fn(() => close);
    const notifications = new NotificationRepositoryWriter(
      vi.fn(),
      () => "Agent",
      () => true,
      () => focused,
      { isSupported: () => true, ensurePermission: async () => true, send },
    );
    const overview = { markRead: vi.fn(), refresh: vi.fn(async () => {}) };
    const status = new ACPConversationStatusRepositoryWriter(notifications, overview);
    const binding = {
      legId: "l",
      agentServer: "agent",
      sessionId: "s",
      cwd: "/repo",
      workingDirectories: [],
    };
    const sync = (unreadThrough: number) =>
      status.syncOwnedOverview(
        {
          revision: 1,
          pending: [],
          agentStates: [],
          summaries: [
            {
              binding,
              liveStatus: "idle",
              readOnly: false,
              draft: false,
              agentServer: "agent",
              conversationId: "chat",
              title: "Chat",
              unreadThrough,
            },
          ],
        },
        true,
      );
    sync(0);
    status.markOwnedLocalCompletion(binding, 7);
    sync(0);
    sync(7);
    sync(0);
    await vi.waitFor(() => expect(send).toHaveBeenCalledTimes(focused ? 0 : 1));
    expect(status.getConversationStatus("s", "agent").unread).toBe(true);
    const family = [
      { id: "root", sessionId: "p", agentServer: "agent" },
      { id: "chat", parentId: "root", sessionId: "s", agentServer: "agent" },
    ];
    status.clearDescendantUnread(
      "root",
      family.map((row) => ({
        ...row,
        liveStatus: { unread: true, waitingForUser: true, working: false },
      })),
    );
    expect(status.getConversationStatus("s", "agent").unread).toBe(true);
    status.clearDescendantUnread("root", family);
    sync(0);
    expect(close).toHaveBeenCalledTimes(focused ? 0 : 1);
    expect(status.getConversationStatus("s", "agent").unread).toBe(false);
    expect(overview.markRead).not.toHaveBeenCalled();
  },
);
