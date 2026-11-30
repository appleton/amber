import type { ConversationBinding, ConversationOverviewResult } from "@camber/helperapi/schemas";
import { describe, expect, it, vi } from "vitest";
import { ACPConversationStatusRepositoryWriter } from "./ConversationStatusRepository.svelte";
import { NotificationRepositoryWriter } from "./NotificationRepository.svelte";

const sessionId = (id: string) => id;
interface Row {
  conversationId: string;
  sessionId: string;
  agentServer: string;
  working?: boolean;
  waitingForUser?: boolean;
  unreadThrough?: number;
}

function fixture() {
  const send = vi.fn(() => vi.fn());
  const notificationRepo = new NotificationRepositoryWriter(
    () => {},
    (a) => a,
    () => true,
    () => false,
    { isSupported: () => true, ensurePermission: async () => true, send },
  );
  vi.spyOn(notificationRepo, "dismiss");
  let snapshot: ConversationOverviewResult = {
    revision: 0,
    agentStates: [],
    summaries: [],
    pending: [],
  };
  const refresh = async () => {
    repo.syncOwnedOverview(snapshot, true);
  };
  const markRead = vi.fn(async (id: string, seq: number) => {
    const row = snapshot.summaries.find((s) => s.conversationId === id);
    if (row?.unreadThrough === seq) row.unreadThrough = 0;
  });
  const repo = new ACPConversationStatusRepositoryWriter(notificationRepo, { refresh, markRead });
  function publish(rows: Row[]) {
    snapshot = {
      revision: snapshot.revision + 1,
      agentStates: [],
      summaries: rows.map((r) => ({
        conversationId: r.conversationId,
        agentServer: r.agentServer,
        title: r.conversationId,
        draft: false,
        readOnly: false,
        liveStatus: r.working ? "running" : "idle",
        unreadThrough: r.unreadThrough ?? 0,
        binding: {
          legId: "leg",
          sessionId: r.sessionId,
          agentServer: r.agentServer,
          cwd: "/",
          workingDirectories: ["/"],
        },
      })),
      pending: rows
        .filter((r) => r.waitingForUser)
        .map((r) => ({
          conversationId: r.conversationId,
          requestSeq: 1,
          generation: "1",
          approval: {
            kind: "elicitation",
            sessionId: r.sessionId,
            agentServer: r.agentServer,
            id: "question",
          },
        })),
    };
    repo.syncOwnedOverview(snapshot, true);
  }
  function complete(id: string) {
    const row = snapshot.summaries.find((s) => s.conversationId === id)!;
    repo.markOwnedLocalCompletion(row.binding as ConversationBinding, 10);
  }
  return { repo, publish, complete, notificationRepo, send, markRead };
}
describe("conversation overview status", () => {
  it("scopes working sessions to their agent on both surfaces and clears removed rows", () => {
    const { repo, publish } = fixture();
    const a = { conversationId: "one", agentServer: "a", sessionId: "s", working: true };
    const b = { ...a, conversationId: "two", agentServer: "b" };
    for (const rows of [[a, b], [a], [], [b]]) {
      publish(rows);
      expect(repo.hasWorkingConversation).toBe(rows.length > 0);
      for (const agent of ["a", "b", "other"])
        expect(repo.hasWorkingConversationForAgent(agent)).toBe(
          rows.some((r) => r.agentServer === agent),
        );
    }
  });
  it("projects waiting independently from working and preserves identity across unchanged snapshots", async () => {
    const { repo, publish, send, notificationRepo } = fixture();
    const row = {
      conversationId: "a",
      sessionId: "s",
      agentServer: "a",
      working: true,
      waitingForUser: true,
      unreadThrough: 5,
    };
    publish([row]);
    const before = repo.getConversationStatus("s", "a");
    expect(before).toEqual({ working: true, waitingForUser: true, unread: true });
    await vi.waitFor(() =>
      expect(send).toHaveBeenCalledWith(
        expect.objectContaining({ body: "Input needed to continue" }),
      ),
    );
    publish([row]);
    expect(repo.getConversationStatus("s", "a")).toBe(before);
    publish([{ ...row, waitingForUser: false }]);
    expect(repo.getConversationStatus("s", "a")).toEqual({
      working: true,
      waitingForUser: false,
      unread: true,
    });
    expect(notificationRepo.dismiss).toHaveBeenCalledWith("s", "a");
    publish([]);
    expect(repo.getConversationStatus("s", "a")).toEqual({
      working: false,
      waitingForUser: false,
      unread: false,
    });
  });
  it("alerts for a local completion and acknowledges the observed unread sequence on read", async () => {
    const { repo, publish, complete, send, markRead, notificationRepo } = fixture();
    publish([{ conversationId: "a", sessionId: "s", agentServer: "a", unreadThrough: 10 }]);
    complete("a");
    expect(repo.getConversationStatus("s", "a").unread).toBe(true);
    await vi.waitFor(() =>
      expect(send).toHaveBeenCalledWith(
        expect.objectContaining({ body: "Agent finished responding" }),
      ),
    );
    repo.clearUnread("s", "a");
    await vi.waitFor(() => expect(repo.getConversationStatus("s", "a").unread).toBe(false));
    expect(markRead).toHaveBeenCalledWith("a", 10);
    expect(notificationRepo.dismiss).toHaveBeenCalledWith("s", "a");
  });
  describe("clearDescendantUnread", () => {
    function setup() {
      const { repo, publish, complete, notificationRepo } = fixture();
      const ids = ["parent", "child", "grandchild", "waiting", "other"];
      publish(
        ids.map((id) => ({
          conversationId: id,
          sessionId: sessionId(`s-${id}`),
          agentServer: "agent-a",
          working: false,
          waitingForUser: id === "waiting",
        })),
      );
      const summaries = [
        { id: "parent", sessionId: "s-parent", agentServer: "agent-a" },
        { id: "child", parentId: "parent", sessionId: "s-child", agentServer: "agent-a" },
        { id: "grandchild", parentId: "child", sessionId: "s-grandchild", agentServer: "agent-a" },
        { id: "waiting", parentId: "parent", sessionId: "s-waiting", agentServer: "agent-a" },
        { id: "other", sessionId: "s-other", agentServer: "agent-a" },
      ];
      const unread = (id: string) =>
        repo.getConversationStatus(sessionId(`s-${id}`), "agent-a").unread;
      return { repo, notificationRepo, summaries, unread, complete };
    }

    it("clears descendants but not waiting or unrelated conversations", () => {
      const { repo, notificationRepo, summaries, unread, complete } = setup();
      for (const id of ["child", "grandchild", "waiting", "other"]) {
        complete(id);
      }
      vi.mocked(notificationRepo.dismiss).mockClear();

      repo.clearDescendantUnread("parent", summaries);

      expect(unread("child")).toBe(false);
      expect(unread("grandchild")).toBe(false);
      expect(unread("waiting")).toBe(true);
      expect(unread("other")).toBe(true);
      expect(notificationRepo.dismiss).toHaveBeenCalledWith(sessionId("s-child"), "agent-a");
      expect(notificationRepo.dismiss).toHaveBeenCalledWith(sessionId("s-grandchild"), "agent-a");
      expect(notificationRepo.dismiss).not.toHaveBeenCalledWith(sessionId("s-waiting"), "agent-a");
      expect(notificationRepo.dismiss).not.toHaveBeenCalledWith(sessionId("s-other"), "agent-a");
    });

    it("leaves other-worktree descendants but clears same-group ones below them", () => {
      const { repo, publish, complete, notificationRepo } = fixture();
      const ids = ["parent", "elsewhere", "back-home"];
      publish(
        ids.map((id) => ({
          conversationId: id,
          sessionId: sessionId(`s-${id}`),
          agentServer: "agent-a",
          working: false,
          waitingForUser: false,
        })),
      );
      for (const id of ["elsewhere", "back-home"]) {
        complete(id);
      }
      vi.mocked(notificationRepo.dismiss).mockClear();
      const summary = (id: string, cwd: string, parentId?: string) => ({
        id,
        parentId,
        workspacePath: "/ws",
        cwd,
        sessionId: `s-${id}`,
        agentServer: "agent-a",
      });

      repo.clearDescendantUnread("parent", [
        summary("parent", "/ws"),
        summary("elsewhere", "/wt", "parent"),
        summary("back-home", "/ws", "elsewhere"),
      ]);

      const unread = (id: string) =>
        repo.getConversationStatus(sessionId(`s-${id}`), "agent-a").unread;
      expect(unread("elsewhere")).toBe(true);
      expect(unread("back-home")).toBe(false);
      expect(notificationRepo.dismiss).not.toHaveBeenCalledWith(
        sessionId("s-elsewhere"),
        "agent-a",
      );
    });

    it("survives parent cycles", () => {
      const { repo, summaries, unread, complete } = setup();
      complete("child");
      const cyclic = summaries.map((s) =>
        s.id === "parent" ? { ...s, parentId: "grandchild" } : s,
      );

      repo.clearDescendantUnread("parent", cyclic);

      expect(unread("child")).toBe(false);
    });

    it("does not clear a child completion that happens after the parent was viewed", () => {
      const { repo, summaries, unread, complete } = setup();
      repo.clearDescendantUnread("parent", summaries);

      complete("child");

      expect(unread("child")).toBe(true);
    });
  });
});
