import { describe, expect, it, vi } from "vitest";
import { ElicitationRepository } from "./ElicitationRepository.svelte";

const request = (elicitationId: string) => ({
  mode: "form" as const,
  elicitationId,
  message: "test",
});

describe("ElicitationRepository", () => {
  it.each(["local", "owned"])(
    "%s preserves form drafts and routes the answer to the matching chat",
    async (driver) => {
      const repo = new ElicitationRepository();
      const form = {
        ...request("question"),
        sessionId: "s",
        agentServer: "agent-a",
        requestedSchema: {
          type: "object" as const,
          properties: { name: { type: "string" as const } },
        },
      };
      const answer = vi.fn();
      if (driver === "local") void repo.register(form).then(answer);
      else
        repo.reconcileOwnedApprovals(
          [
            {
              conversationId: "nav",
              requestSeq: 3,
              generation: "3",
              approval: {
                id: "question",
                kind: "elicitation",
                sessionId: "s",
                agentServer: "agent-a",
                elicitation: form,
              },
            },
          ],
          {
            respond: async (_card, response) => {
              answer({ action: response.action, content: response.content });
            },
            approvalHidden: () => false,
          },
        );
      const id = repo.firstPendingForChat("s", "agent-a")!.elicitationId;
      expect(repo.firstPendingForChat("other", "agent-a")).toBeUndefined();
      repo.rememberAnswer(id, "name", "Alice");
      expect(repo.draftFor(id)).toEqual({ name: "Alice" });
      repo.accept(id, { name: "Alice" });
      await vi.waitFor(() =>
        expect(answer).toHaveBeenCalledWith({ action: "accept", content: { name: "Alice" } }),
      );
    },
  );

  it("accept resolves the registered promise with content", async () => {
    const repo = new ElicitationRepository();
    const promise = repo.register(request("tc-1"));
    repo.accept("tc-1", { q0: "yes" });

    const response = await promise;
    expect(response).toEqual({ action: "accept", content: { q0: "yes" } });
  });

  it("decline resolves without content", async () => {
    const repo = new ElicitationRepository();
    const promise = repo.register(request("tc-2"));
    repo.decline("tc-2");

    expect(await promise).toEqual({ action: "decline" });
  });

  it("cancel resolves without content", async () => {
    const repo = new ElicitationRepository();
    const promise = repo.register(request("tc-3"));
    repo.cancel("tc-3");

    expect(await promise).toEqual({ action: "cancel" });
  });

  it("removes the entry after resolution", async () => {
    const repo = new ElicitationRepository();
    const promise = repo.register(request("tc-4"));
    repo.accept("tc-4", {});
    await promise;

    expect(repo.isElicitationPending("tc-4")).toBe(false);
  });

  it("declineAllForChat resolves entries without routing info", async () => {
    const repo = new ElicitationRepository();
    const promise = repo.register(request("tc-5"));

    repo.declineAllForChat(null, null);

    expect(await promise).toEqual({ action: "decline" });
    expect(repo.isElicitationPending("tc-5")).toBe(false);
  });

  it("declineAllForChat leaves other sessions' entries pending", async () => {
    const repo = new ElicitationRepository();
    const mine = repo.register({
      ...request("tc-mine"),
      sessionId: "session-1",
      agentServer: "agent-a",
    });
    repo.register({ ...request("tc-other"), sessionId: "session-2", agentServer: "agent-a" });

    repo.declineAllForChat("session-1", "agent-a");

    expect(await mine).toEqual({ action: "decline" });
    expect(repo.isElicitationPending("tc-mine")).toBe(false);
    expect(repo.isElicitationPending("tc-other")).toBe(true);
  });

  it("ignores accept/decline/cancel for unknown toolCallId", () => {
    const repo = new ElicitationRepository();
    repo.register(request("tc-6"));

    expect(repo.isElicitationPending("tc-6")).toBe(true);

    repo.accept("unknown", {});
    repo.decline("unknown");
    repo.cancel("unknown");

    expect(repo.isElicitationPending("tc-6")).toBe(true);
  });

  it("detects pending elicitations for a session", () => {
    const repo = new ElicitationRepository();
    repo.register({
      ...request("tc-7"),
      sessionId: "session-1",
      agentServer: "agent-a",
    });

    expect(repo.hasPendingForSession("session-1", "agent-a")).toBe(true);
    expect(repo.hasPendingForSession("session-1", "agent-b")).toBe(false);
  });

  it("scopes chat visibility to the tagged session", () => {
    const repo = new ElicitationRepository();
    repo.register({
      ...request("tc-8"),
      sessionId: "session-1",
      agentServer: "agent-a",
    });

    expect(repo.firstPendingForChat("session-1", "agent-a")?.elicitationId).toBe("tc-8");
    expect(repo.hasPendingForChat("session-1", "agent-a")).toBe(true);
    expect(repo.firstPendingForChat("session-2", "agent-a")).toBeUndefined();
    expect(repo.hasPendingForChat("session-2", "agent-a")).toBe(false);
    expect(repo.hasPendingForChat(null, null)).toBe(false);
  });

  it("shows unattributed elicitations in every chat", () => {
    const repo = new ElicitationRepository();
    repo.register(request("tc-9"));

    expect(repo.firstPendingForChat("session-1", "agent-a")?.elicitationId).toBe("tc-9");
    expect(repo.firstPendingForChat(null, null)?.elicitationId).toBe("tc-9");
  });

  it("treats an empty-string sessionId as unattributed", () => {
    // Helper-pushed approvals always carry a string sessionId; it is "" when
    // the helper had no active session to attribute the elicitation to.
    const repo = new ElicitationRepository();
    repo.register({ ...request("tc-10"), sessionId: "", agentServer: "agent-a" });

    expect(repo.firstPendingForChat("session-1", "agent-a")?.elicitationId).toBe("tc-10");
    expect(repo.firstPendingForChat(null, null)?.elicitationId).toBe("tc-10");
  });

  it("waits for the provider-facing decline before interrupting a hidden form", async () => {
    const repo = new ElicitationRepository();
    const card = {
      conversationId: "nav",
      requestSeq: 4,
      generation: "4",
      approval: {
        kind: "elicitation" as const,
        id: "card",
        sessionId: "s",
        agentServer: "agent",
        elicitation: request("card"),
      },
    };
    let acknowledged!: () => void;
    const reply = new Promise<void>((resolve) => {
      acknowledged = resolve;
    });
    repo.reconcileOwnedApprovals([card], {
      respond: vi.fn(() => reply),
      approvalHidden: () => false,
    });
    const interrupt = vi.fn();
    const declines = repo.declineAllForChat("s", "agent");
    expect(declines).toBeDefined();
    const stopped = declines!.then(interrupt);
    await Promise.resolve();
    expect(interrupt).not.toHaveBeenCalled();
    acknowledged();
    await stopped;
    expect(interrupt).toHaveBeenCalledOnce();
  });

  it("discards a form draft when another surface answers", () => {
    const repo = new ElicitationRepository();
    const card = {
      conversationId: "nav",
      requestSeq: 4,
      generation: "4",
      approval: {
        kind: "elicitation" as const,
        id: "card",
        sessionId: "s",
        agentServer: "agent",
        elicitation: request("card"),
      },
    };
    const overview = { respond: vi.fn(), approvalHidden: () => false };
    repo.reconcileOwnedApprovals([card], overview);
    const id = repo.firstPendingForChat("s", "agent")!.elicitationId;
    repo.rememberAnswer(id, "answer", "purple");
    repo.reconcileOwnedApprovals([], overview);
    expect(repo.draftFor(id)).toBeUndefined();
    expect(repo.isElicitationPending(id)).toBe(false);
  });
});
