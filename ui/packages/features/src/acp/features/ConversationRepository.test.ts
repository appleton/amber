import { initializeStatefulModule as initializeHelperApi } from "@camber/helperapi";
import type { AppRemoveAgentServerOutput } from "@camber/helperapi/schemas";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { DEFAULT_AGENT_SERVER } from "../agentServers";
import { ACP_DESKTOP_CONVERSATIONS_EVENT, ACP_SESSION_CLOSE_EVENT } from "../navTypes";
import { ACPConversationRepositoryWriter } from "./ConversationRepository.svelte";

beforeEach(() => {
  initializeHelperApi({
    jsonrpcCall: vi.fn().mockImplementation(emptyHelperResponse),
    jsonrpcNotify: vi.fn().mockResolvedValue(undefined),
  });
});

describe("ACPConversationRepositoryWriter", () => {
  it("keeps archived sessions separate and removes restored rows on the next snapshot", () => {
    const repo = new ACPConversationRepositoryWriter();
    const archived = { ...navConversation("old", "echo", "s-old"), active: false, archived: true };
    repo.replaceConversations([
      archived,
      { ...navConversation("blank", "echo"), active: false, archived: true },
      navConversation("current", "echo", "s-current"),
    ]);
    expect(repo.archived).toEqual([archived]);
    expect(repo.sessions.map((row) => row.id)).toEqual(["current"]);
    repo.applyNavState({
      projects: [],
      conversations: [{ ...archived, active: true, archived: false }],
    });
    expect(repo.archived).toEqual([]);
    expect(repo.sessions.map((row) => row.id)).toEqual(["old"]);
  });

  it("previews a pending conversation before its nav upsert resolves", async () => {
    const upsert = deferredPromise<ReturnType<typeof pendingNavState>>();
    initializeHelperApi({
      jsonrpcCall: vi.fn().mockReturnValue(upsert.promise),
      jsonrpcNotify: vi.fn().mockResolvedValue(undefined),
    });

    const repo = new ACPConversationRepositoryWriter();
    const pending = repo.upsertConversation("/workspace", {
      id: "conversation:new",
      sessionId: null,
      agentServer: DEFAULT_AGENT_SERVER,
      cwd: "/workspace",
      workingDirectories: ["/workspace"],
      title: "New conversation",
      updatedAt: "2026-03-30T10:00:00Z",
      source: "native_session",
      readOnly: false,
      errorMessage: null,
      cancellationReason: null,
      conversationId: null,
      conversationKind: null,
      agentId: null,
      _meta: {},
    });

    expect(repo.sessions.map((session) => session.id)).toEqual(["conversation:new"]);

    upsert.resolve(pendingNavState());
    await pending;

    expect(repo.sessions.map((session) => session.id)).toEqual(["conversation:new"]);
  });

  it("adopts the helper title and recency without moving the chat out of its workspace", () => {
    const repo = new ACPConversationRepositoryWriter();
    const chat = {
      ...navConversation("chat", "poolside"),
      workspacePath: "CHAT",
      cwd: "/state/chat",
    };
    repo.replaceConversations([chat]);
    repo.setDraftTitle(chat.id, "preview");
    const promoted = {
      ...chat,
      sessionId: "bound",
      title: "hello",
      updatedAt: "2026-03-30T10:00:00Z",
    };
    repo.replaceConversations([promoted]);
    expect(repo.getSession("bound")).toMatchObject({
      title: "hello",
      workspacePath: "CHAT",
      updatedAt: promoted.updatedAt,
    });
    repo.replaceConversations([{ ...promoted, nickname: "Renamed by user" }]);
    expect(repo.getSession("bound")?.title).toBe("Renamed by user");
  });

  it("keeps the saved chat title when its editor clears after binding", () => {
    const repo = new ACPConversationRepositoryWriter();
    const bound = {
      ...navConversation("chat", "fixture", "session"),
      workspacePath: "CHAT",
      title: "First prompt",
    };
    repo.replaceConversations([bound]);
    repo.setDraftTitle("chat", "");
    expect(repo.sessions[0]?.title).toBe("First prompt");
    repo.replaceConversations([bound]);
    expect(repo.sessions[0]?.title).toBe("First prompt");
    expect(repo.draftTitleReset("chat")).toBeUndefined();
  });

  it("preserves a late cleared preview until the bound provider title changes", () => {
    const repo = new ACPConversationRepositoryWriter();
    const bound = { ...navConversation("chat", DEFAULT_AGENT_SERVER, "s"), title: "First prompt" };
    repo.replaceConversations([bound]);
    repo.setDraftTitle("chat", "");
    repo.replaceConversations([bound]);
    expect(repo.sessions[0]?.title).toBe("New conversation");
    expect(repo.draftTitleReset("chat")).toEqual({ sessionId: "s", expectedTitle: "First prompt" });
    repo.replaceConversations([{ ...bound, title: "Full provider title" }]);
    expect(repo.sessions[0]?.title).toBe("Full provider title");
    expect(repo.draftTitleReset("chat")).toBeUndefined();
  });

  it("renames through the helper and displays its persisted nickname", async () => {
    const renamed = {
      ...navConversation("s-new", DEFAULT_AGENT_SERVER, "session"),
      nickname: "Renamed session",
    };
    const jsonrpcCall = vi.fn(async (method: string) =>
      method === "camber/acpNav/list" ? { conversations: [renamed] } : { seq: 1 },
    );
    initializeHelperApi({ jsonrpcCall, jsonrpcNotify: vi.fn() });
    const repo = new ACPConversationRepositoryWriter();
    repo.replaceConversations([{ ...renamed, nickname: "" }]);
    await repo.renameConversation("s-new", "  Renamed session ");
    expect(jsonrpcCall).toHaveBeenCalledWith(
      "camber/conversation/rename",
      expect.objectContaining({ conversationId: "s-new", title: "Renamed session" }),
    );
    expect(repo.sessions[0]).toMatchObject({
      title: "Renamed session",
      nickname: "Renamed session",
    });
  });

  it("refreshes conversations when rename persistence fails", async () => {
    const jsonrpcCall = vi.fn().mockImplementation((method: string) => {
      if (method === "camber/conversation/rename") {
        return Promise.reject(new Error("rename failed"));
      }
      if (method === "camber/acpNav/list") {
        return Promise.resolve({
          projects: [],
          conversations: [
            {
              ...navConversation("s-new", DEFAULT_AGENT_SERVER),
              title: "Original",
            },
          ],
        });
      }
      return Promise.resolve({});
    });
    initializeHelperApi({
      jsonrpcCall,
      jsonrpcNotify: vi.fn().mockResolvedValue(undefined),
    });
    const repo = new ACPConversationRepositoryWriter();
    repo.replaceConversations([
      {
        ...navConversation("s-new", DEFAULT_AGENT_SERVER),
        title: "Original",
      },
    ]);

    await expect(repo.renameConversation("s-new", "Optimistic")).rejects.toThrow("rename failed");

    expect(jsonrpcCall).toHaveBeenCalledWith("camber/acpNav/list", {});
    expect(repo.sessions[0]?.title).toBe("Original");
    expect(repo.sessions[0]?.nickname).toBeNull();
  });

  it("applies a disabled agent's archive from the helper's shared remove operation", async () => {
    const archivedState = {
      projects: [],
      conversations: [navConversation("camber-conv", "poolside", "s-camber")],
    };
    const jsonrpcCall = vi.fn().mockImplementation(emptyHelperResponse);
    initializeHelperApi({
      jsonrpcCall,
      jsonrpcNotify: vi.fn().mockResolvedValue(undefined),
    });
    const repo = new ACPConversationRepositoryWriter();
    repo.replaceConversations([
      navConversation("camber-conv", "poolside", "s-camber"),
      navConversation("echo-conv", "echo", "s-echo"),
      navConversation("echo-pending", "echo"),
    ]);
    const closed = vi.fn();
    repo.emitter.addEventListener(ACP_SESSION_CLOSE_EVENT, closed);
    let finishRemove: (value: AppRemoveAgentServerOutput) => void = () => {};
    const remove = vi.fn(
      () =>
        new Promise<AppRemoveAgentServerOutput>((resolve) => {
          finishRemove = resolve;
        }),
    );

    const pending = repo.archiveAgentServer("echo", remove);

    // The agent's conversations leave the list before the helper answers.
    expect(repo.sessions.map((session) => session.agentServer)).toEqual(["poolside"]);
    finishRemove({
      state: { agentServers: { poolside: {} } },
      archived: [
        { conversationId: "echo-conv", agentServer: "echo", sessionId: "s-echo" },
        { conversationId: "echo-pending", agentServer: "echo" },
      ],
      navState: archivedState,
    });
    const removed = await pending;

    expect(remove).toHaveBeenCalledOnce();
    expect(removed.archived).toHaveLength(2);
    expect(repo.sessions.map((session) => session.id)).toEqual(["camber-conv"]);
    // The archive happened helper-side; the repository makes no calls of its own.
    expect(jsonrpcCall).not.toHaveBeenCalled();
    expect(closed).toHaveBeenCalledTimes(2);
    expect(closed.mock.calls.map(([event]) => (event as CustomEvent).detail)).toEqual([
      { agentServer: "echo", sessionId: "s-echo", conversationId: undefined },
      { agentServer: "echo", sessionId: null, conversationId: "echo-pending" },
    ]);
  });

  it("re-reads conversations when a disabled agent's archive fails", async () => {
    const consoleError = vi.spyOn(console, "error").mockImplementation(() => {});
    try {
      const listState = {
        projects: [],
        conversations: [
          navConversation("camber-conv", "poolside", "s-camber"),
          navConversation("echo-conv", "echo", "s-echo"),
        ],
      };
      const jsonrpcCall = vi.fn().mockResolvedValue(listState);
      initializeHelperApi({
        jsonrpcCall,
        jsonrpcNotify: vi.fn().mockResolvedValue(undefined),
      });
      const repo = new ACPConversationRepositoryWriter();
      repo.replaceConversations(listState.conversations);

      // The removal stood but an archive failed: log it and re-read the list.
      await repo.archiveAgentServer("echo", async () => ({
        state: { agentServers: { poolside: {} } },
        archived: [],
        archiveError: "archive failed",
      }));
      expect(consoleError).toHaveBeenCalled();
      expect(jsonrpcCall).toHaveBeenCalledWith("camber/acpNav/list", {});

      // The removal itself failed: re-read and rethrow.
      jsonrpcCall.mockClear();
      await expect(
        repo.archiveAgentServer("echo", () => Promise.reject(new Error("remove failed"))),
      ).rejects.toThrow("remove failed");
      expect(jsonrpcCall).toHaveBeenCalledWith("camber/acpNav/list", {});
      expect(repo.sessions.map((session) => session.id).sort()).toEqual([
        "camber-conv",
        "echo-conv",
      ]);
    } finally {
      consoleError.mockRestore();
    }
  });

  it("emits a close event when a session is archived", async () => {
    const repo = new ACPConversationRepositoryWriter();
    const closed = vi.fn();
    repo.emitter.addEventListener(ACP_SESSION_CLOSE_EVENT, closed);

    await repo.archiveSession("/repo", "s-echo", "echo", "echo-conv");

    expect(closed).toHaveBeenCalledWith(
      expect.objectContaining({
        detail: {
          sessionId: "s-echo",
          conversationId: "echo-conv",
          agentServer: "echo",
        },
      }),
    );
  });

  it.each(["receipt", "failed refresh", "legacy receipt"])(
    "closes each archived session once with its own binding (%s)",
    async (scenario) => {
      const parent = navConversation("parent", "echo", "s-parent");
      const child = { ...navConversation("child", "other", "s-child"), parentId: parent.id };
      const sibling = navConversation("unrelated", "echo", "s-other");
      const before = { projects: [], conversations: [parent, child, sibling] };
      const jsonrpcCall = vi
        .fn()
        .mockResolvedValueOnce(before)
        .mockResolvedValueOnce(
          scenario === "legacy receipt" ? {} : { archivedIds: ["parent", "child", "child"] },
        );
      if (scenario === "failed refresh") jsonrpcCall.mockRejectedValueOnce(new Error("offline"));
      else
        jsonrpcCall.mockResolvedValueOnce({
          projects: [],
          conversations: [{ ...parent, archived: true }, { ...child, archived: true }, sibling],
        });
      initializeHelperApi({ jsonrpcCall, jsonrpcNotify: vi.fn() });
      const repo = new ACPConversationRepositoryWriter();
      repo.replaceConversations(before.conversations);
      const closed: unknown[] = [];
      repo.emitter.addEventListener(ACP_SESSION_CLOSE_EVENT, (event) => {
        closed.push((event as CustomEvent).detail);
      });
      expect(await repo.archiveSession("/repo", "s-parent", "echo", "parent")).toEqual([
        "parent",
        "child",
      ]);
      expect(closed).toEqual([
        { conversationId: "parent", agentServer: "echo", sessionId: "s-parent" },
        { conversationId: "child", agentServer: "other", sessionId: "s-child" },
      ]);
      expect(repo.sessions.map((session) => session.id)).toEqual(["unrelated"]);
    },
  );

  it("archives through the helper's shared app archive, which closes the session", async () => {
    const jsonrpcCall = vi.fn().mockImplementation(emptyHelperResponse);
    initializeHelperApi({
      jsonrpcCall,
      jsonrpcNotify: vi.fn().mockResolvedValue(undefined),
    });
    const repo = new ACPConversationRepositoryWriter();

    await repo.archiveSession("/repo", "s-echo", "echo", "echo-conv");

    expect(jsonrpcCall).toHaveBeenCalledWith(
      "camber/conversation/manage",
      expect.objectContaining({ action: "archive", conversationId: "echo-conv" }),
    );
  });

  it("archives a pending conversation without a session", async () => {
    const jsonrpcCall = vi.fn().mockImplementation(emptyHelperResponse);
    initializeHelperApi({
      jsonrpcCall,
      jsonrpcNotify: vi.fn().mockResolvedValue(undefined),
    });
    const repo = new ACPConversationRepositoryWriter();

    await repo.archiveSession("/repo", null, "echo", "echo-pending");

    expect(jsonrpcCall).toHaveBeenCalledWith(
      "camber/conversation/manage",
      expect.objectContaining({ action: "archive", conversationId: "echo-pending" }),
    );
  });

  it("deletes through the helper's shared app delete", async () => {
    const jsonrpcCall = vi.fn().mockImplementation(emptyHelperResponse);
    initializeHelperApi({
      jsonrpcCall,
      jsonrpcNotify: vi.fn().mockResolvedValue(undefined),
    });
    const repo = new ACPConversationRepositoryWriter();
    repo.replaceConversations([
      navConversation("echo-conv", "echo", "s-echo"),
      navConversation("echo-pending", "echo"),
    ]);

    await repo.deleteConversation("echo-conv", "s-echo", "echo");
    await repo.deleteConversation("echo-pending", null, "echo");

    for (const conversationId of ["echo-conv", "echo-pending"]) {
      expect(jsonrpcCall).toHaveBeenCalledWith(
        "camber/conversation/manage",
        expect.objectContaining({ action: "delete", conversationId }),
      );
    }
    expect(repo.sessions).toEqual([]);
  });

  it("emits a close event when a pending conversation is archived", async () => {
    const repo = new ACPConversationRepositoryWriter();
    const closed = vi.fn();
    repo.emitter.addEventListener(ACP_SESSION_CLOSE_EVENT, closed);

    await repo.archiveSession("/repo", null, "echo", "echo-pending");

    expect(closed).toHaveBeenCalledWith(
      expect.objectContaining({
        detail: {
          sessionId: null,
          conversationId: "echo-pending",
          agentServer: "echo",
        },
      }),
    );
  });
});

describe("conversation draft projection", () => {
  const create = () => new ACPConversationRepositoryWriter();
  it("keeps the submitted title while the first session binds before its title arrives", () => {
    const repo = create();
    const draft = { ...navConversation("draft", DEFAULT_AGENT_SERVER), title: "New conversation" };
    repo.replaceConversations([draft]);
    repo.setDraftTitle(draft.id, "Fix the flaky test");
    repo.setDraftPromptPresence(draft.id, false);

    const bound = { ...draft, sessionId: "session" };
    repo.replaceConversations([bound]);
    expect(repo.sessions[0]).toMatchObject({
      sessionId: "session",
      title: "Fix the flaky test",
      draftPromptPresent: false,
    });

    repo.replaceConversations([{ ...bound, title: "Investigate test failures" }]);
    expect(repo.sessions[0]?.title).toBe("Investigate test failures");
    repo.replaceConversations([bound]);
    expect(repo.sessions[0]?.title).toBe("New conversation");
  });

  it("keeps wider project draft titles while preserving the compact Chats preview", () => {
    const repo = create();
    repo.replaceConversations([
      navConversation("project", DEFAULT_AGENT_SERVER),
      { ...navConversation("chat", DEFAULT_AGENT_SERVER), workspacePath: "CHAT" },
    ]);
    const prompt = "A longer project conversation title ".repeat(5).trim();
    repo.setDraftTitle("project", prompt);
    repo.setDraftTitle("chat", prompt);
    expect(repo.sessions.find((row) => row.id === "project")?.title).toBe(prompt);
    expect(repo.sessions.find((row) => row.id === "chat")?.title).toBe(prompt.slice(0, 77) + "...");
  });

  it("previews a draft title from typed text and falls back to 'New conversation' when empty", () => {
    const repo = create();
    repo.replaceConversations([
      { ...navConversation("draft-1", DEFAULT_AGENT_SERVER), title: "New conversation" },
    ]);

    repo.setDraftTitle("draft-1", "Fix the flaky test\nmore detail");
    expect(repo.sessions[0]?.title).toBe("Fix the flaky test more detail");
    expect(repo.sessions[0]?.draftPromptPresent).toBe(true);

    // Whitespace-only input reverts to the default (previously left it inconsistent).
    repo.setDraftTitle("draft-1", "   ");
    expect(repo.sessions[0]?.title).toBe("New conversation");
    expect(repo.sessions[0]?.draftPromptPresent).toBe(false);

    repo.setDraftTitle("draft-1", "Draft again");
    expect(repo.sessions[0]?.title).toBe("Draft again");
    expect(repo.sessions[0]?.draftPromptPresent).toBe(true);

    // Emptying the draft reverts to the fallback.
    repo.setDraftTitle("draft-1", "");
    expect(repo.sessions[0]?.title).toBe("New conversation");
    expect(repo.sessions[0]?.draftPromptPresent).toBe(false);
  });

  it("does not preview a draft title over a user nickname", () => {
    const repo = create();
    repo.replaceConversations([
      {
        ...navConversation("draft-1", DEFAULT_AGENT_SERVER),
        title: "Renamed by user",
        nickname: "Renamed by user",
      },
    ]);

    repo.setDraftTitle("draft-1", "Typed prompt");

    expect(repo.sessions[0]?.title).toBe("Renamed by user");
    expect(repo.sessions[0]?.nickname).toBe("Renamed by user");
    expect(repo.sessions[0]?.draftPromptPresent).toBe(true);
  });

  it("tracks draft text for session-backed conversations without changing the title", () => {
    const repo = create();
    repo.replaceConversations([
      {
        ...navConversation("conversation-1", DEFAULT_AGENT_SERVER, "session-1"),
        title: "Existing title",
      },
    ]);

    repo.setDraftPromptPresence("conversation-1", true);

    expect(repo.sessions[0]?.title).toBe("Existing title");
    expect(repo.sessions[0]?.draftPromptPresent).toBe(true);

    repo.setDraftPromptPresence("conversation-1", false);
    expect(repo.sessions[0]?.title).toBe("Existing title");
    expect(repo.sessions[0]?.draftPromptPresent).toBe(false);
  });

  it("does not emit conversation state when draft prompt presence is unchanged", () => {
    const repo = create();
    repo.replaceConversations([
      {
        ...navConversation("conversation-1", DEFAULT_AGENT_SERVER, "session-1"),
        title: "Existing title",
      },
    ]);
    const emitted = vi.fn();
    repo.emitter.addEventListener(ACP_DESKTOP_CONVERSATIONS_EVENT, emitted);

    repo.setDraftPromptPresence("conversation-1", true);
    repo.setDraftPromptPresence("conversation-1", true);
    repo.setDraftPromptPresence("conversation-1", true);

    expect(emitted).toHaveBeenCalledTimes(1);
  });

  it("does not emit conversation state when a draft title preview is unchanged", () => {
    const repo = create();
    repo.replaceConversations([
      { ...navConversation("draft-1", DEFAULT_AGENT_SERVER), title: "New conversation" },
    ]);
    const emitted = vi.fn();
    repo.emitter.addEventListener(ACP_DESKTOP_CONVERSATIONS_EVENT, emitted);

    repo.setDraftTitle("draft-1", "Draft title");
    repo.setDraftTitle("draft-1", "Draft title");
    repo.setDraftTitle("draft-1", "Draft title");

    expect(emitted).toHaveBeenCalledTimes(1);
  });

  it("applies a draft title preview recorded before the conversation appears", () => {
    const repo = create();
    const emitted = vi.fn();
    repo.emitter.addEventListener(ACP_DESKTOP_CONVERSATIONS_EVENT, emitted);

    repo.setDraftTitle("draft-1", "Queued draft");
    expect(emitted).not.toHaveBeenCalled();

    repo.replaceConversations([
      { ...navConversation("draft-1", DEFAULT_AGENT_SERVER), title: "New conversation" },
    ]);

    expect(repo.sessions[0]?.title).toBe("Queued draft");
    expect(repo.sessions[0]?.draftPromptPresent).toBe(true);
    expect(emitted).toHaveBeenCalledTimes(1);
  });

  it("applies draft prompt presence recorded before the conversation appears", () => {
    const repo = create();
    const emitted = vi.fn();
    repo.emitter.addEventListener(ACP_DESKTOP_CONVERSATIONS_EVENT, emitted);

    repo.setDraftPromptPresence("conversation-1", true);
    expect(emitted).not.toHaveBeenCalled();

    repo.replaceConversations([
      {
        ...navConversation("conversation-1", DEFAULT_AGENT_SERVER, "session-1"),
        title: "Existing title",
      },
    ]);

    expect(repo.sessions[0]?.title).toBe("Existing title");
    expect(repo.sessions[0]?.draftPromptPresent).toBe(true);
    expect(emitted).toHaveBeenCalledTimes(1);
  });
});

function deferredPromise<T>() {
  let resolve!: (value: T) => void;
  let reject!: (error: unknown) => void;
  const promise = new Promise<T>((res, rej) => {
    resolve = res;
    reject = rej;
  });
  return { promise, resolve, reject };
}

function emptyHelperResponse(method: string, params: { commandId?: string }) {
  if (method === "camber/conversation/manage") {
    return Promise.resolve({ commandId: params.commandId, seq: 1 });
  }
  return Promise.resolve({ projects: [], conversations: [] });
}

function pendingNavState() {
  return {
    projects: [],
    conversations: [
      {
        id: "conversation:new",
        workspacePath: "/workspace",
        agentServer: DEFAULT_AGENT_SERVER,
        cwd: "/workspace",
        title: "New conversation",
        updatedAt: "2026-03-30T10:00:00Z",
        active: true,
        archived: false,
        workingDirectories: ["/workspace"],
      },
    ],
  };
}

function navConversation(id: string, agentServer: string, sessionId?: string) {
  return {
    id,
    workspacePath: "/repo",
    agentServer,
    ...(sessionId ? { sessionId } : {}),
    cwd: "/repo",
    title: id,
    active: true,
    archived: false,
    workingDirectories: ["/repo"],
  };
}
