import type { SessionNotification } from "@agentclientprotocol/sdk";
import type { ConversationEventV2 } from "@camber/helperapi/schemas";
import { vi } from "vitest";
import { ownedAgentServices } from "../../owned/agentServices";
import {
  OwnedSessionRepository,
  type OwnedRepositoryOptions,
} from "../../owned/sessionRepository.svelte";
import { sessionMethods, type SessionTransport } from "../../owned/sessionTransport";
import { ACPAgentRepository } from "../AgentRepository.svelte";
import { ACPChatSessionScopeWriter } from "../ChatSessionScope.svelte";
import { ACPConversationStatusRepositoryWriter } from "../ConversationStatusRepository.svelte";
import { OwnedPermissionCoordinator } from "../PermissionCoordinator";

export function ownedSessionFixture(debug?: OwnedRepositoryOptions["debug"]) {
  const logs = new Map<string, ConversationEventV2[]>();
  const subscriptions = new Map<string, string>();
  const listeners = new Set<Parameters<SessionTransport["onAppend"]>[0]>();
  const reconnect = new Set<() => void>();
  const binding = {
    agentServer: "codex",
    cwd: "/repo",
    legId: "leg",
    sessionId: "session-a",
    workingDirectories: ["/repo"],
  };
  const state = {
    capabilities: { delete: false, goal: true, mcp: false, rename: true, steer: true },
    historyState: "ready" as const,
    loadState: "ready" as const,
    readOnly: false,
    legId: "leg",
  };
  const methods = {
    ...sessionMethods,
    open: vi.fn<typeof sessionMethods.open>().mockImplementation(async (p) => ({
      binding:
        p.intent === "draft" ? null : { ...binding, sessionId: "session-" + p.conversationId },
      state,
      revision: 1,
      readOnly: p.intent === "inspect",
    })),
    subscribeV2: vi.fn<typeof sessionMethods.subscribeV2>(
      async ({ conversationId, subscriptionId, afterSeq }) => {
        subscriptions.set(subscriptionId, conversationId);
        const log = logs.get(conversationId) ?? [];
        return {
          storeId: "store",
          revision: 1,
          headSeq: log.length,
          subscriptionId,
          events: log.slice(afterSeq),
        };
      },
    ),
    activateSubscription: vi.fn(async () => ({})),
    unsubscribe: vi.fn(async ({ subscriptionId }: { subscriptionId: string }) => {
      subscriptions.delete(subscriptionId);
      return {};
    }),
    setPresence: vi.fn<typeof sessionMethods.setPresence>().mockResolvedValue({}),
    sendBlocks: vi.fn<typeof sessionMethods.sendBlocks>(),
    cancelTurn: vi.fn<typeof sessionMethods.cancelTurn>(),
    retry: vi.fn<typeof sessionMethods.retry>(),
    updateQueue: vi.fn<typeof sessionMethods.updateQueue>(),
  };
  const port: SessionTransport = {
    methods,
    storeId: "store",
    onAppend: (fn) => {
      listeners.add(fn);
      return () => {
        listeners.delete(fn);
      };
    },
    onReconnect: (fn) => {
      reconnect.add(fn);
      return () => {
        reconnect.delete(fn);
      };
    },
  };
  const overview = {
    refresh: vi.fn(async () => {}),
    respond: vi.fn(async () => {}),
    approvalHidden: () => false,
  };
  const agents = new ACPAgentRepository(ownedAgentServices);
  vi.spyOn(agents, "loadOrInitCachedConfig").mockResolvedValue(undefined);
  vi.spyOn(agents, "ensureConfigProbe").mockResolvedValue(undefined);
  const permissions = new OwnedPermissionCoordinator(overview);
  const repo = new OwnedSessionRepository({
    debug,
    port,
    agents,
    status: new ACPConversationStatusRepositoryWriter().publicAPI(),
    permissions,
    overview,
  });
  let selected = "a";
  const scope = new ACPChatSessionScopeWriter(repo, () => selected);
  const append = (kind: string, data: unknown, id = "a") => {
    const log = logs.get(id) ?? [];
    logs.set(id, log);
    const event = {
      kind,
      data,
      conversationId: id,
      seq: log.length + 1,
      at: new Date().toISOString(),
    } as ConversationEventV2;
    log.push(event);
    for (const [subscriptionId, cid] of subscriptions)
      if (cid === id) for (const fn of listeners) fn({ subscriptionId, event });
    return event.seq;
  };
  const message = (
    commandId: string,
    text: string,
    turnId = "turn",
    dispatch = "start",
    messageId = commandId,
  ) =>
    append("userMessage", {
      turnId,
      commandId,
      dispatch,
      text,
      messageId,
      content: [{ type: "text", text }],
    });
  const open = (id = "a") =>
    repo.loadSessionRecord("session-" + id, "/repo", { conversationId: id }, "codex");
  return {
    port,
    binding,
    overview,
    permissions,
    repo,
    methods,
    scope,
    append,
    message,
    open,
    select: (id: string) => {
      selected = id;
    },
    reconnect,
    listeners,
  };
}

export function sessionRepositoryFixture() {
  return ownedSessionFixture().repo;
}

export async function pendingTurnFixture() {
  const f = ownedSessionFixture();
  let revision = 0;
  f.methods.updateQueue.mockImplementation(async (p) => {
    if (p.action !== "remove") throw new Error("Unexpected queue action");
    return {
      commandId: p.commandId,
      seq: f.append("queueChanged", {
        commandId: p.commandId,
        itemId: p.itemId,
        action: "dropped",
        text: "",
        revision: ++revision,
      }),
    };
  });
  f.methods.cancelTurn.mockImplementation(async (p) => {
    const seq = f.append("cancelRequested", { turnId: "turn" });
    f.append("turnEnded", { turnId: "turn", status: "cancelled" });
    return { commandId: p.commandId, seq };
  });
  f.methods.sendBlocks.mockImplementation(async (p) => {
    if (p.dispatch === "queue")
      return {
        commandId: p.commandId,
        seq: f.append("queueChanged", {
          action: "added",
          itemId: p.commandId,
          commandId: p.commandId,
          text: p.text,
          content: p.content,
          revision: ++revision,
        }),
      };

    if (!f.repo.getSessionByConversationId("a")?.sessionId)
      f.append("sessionBound", {
        ...f.binding,
        agentServer: f.repo.getSessionByConversationId("a")?.agentServer ?? "codex",
      });
    f.append("sessionState", {
      legId: f.binding.legId,
      loadState: "ready",
      historyState: "empty",
      readOnly: false,
      capabilities: {},
    });
    f.append("turnStarted", { turnId: "turn" });
    return { commandId: p.commandId, seq: f.message(p.commandId, p.text) };
  });
  return {
    repo: f.repo,
    started: f.methods.sendBlocks,
    emitAgentUpdate: (update: SessionNotification) => {
      f.append("acp", { jsonrpc: "2.0", method: "session/update", params: update });
    },
    completeTurn: (status: "completed" | "cancelled" | "failed" = "completed") => {
      f.append("turnEnded", { turnId: "turn", status });
    },
  };
}

export async function transcriptFixture() {
  const f = ownedSessionFixture();
  const session = (await f.open())!;
  const append = async (text: string) => {
    const seq = f.append("acp", {
      jsonrpc: "2.0",
      method: "session/update",
      params: {
        sessionId: session.sessionId,
        update: {
          sessionUpdate: "agent_message_chunk",
          content: { type: "text", text },
        },
      },
    });
    await session.stream.waitFor(() => session.stream.cursor >= seq);
  };
  return { ...f, session, appendChunk: append };
}
