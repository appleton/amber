import type { SessionConfigOption, SessionNotification } from "@agentclientprotocol/sdk";
import { initializeStatefulModule as initializeHelperApi } from "@camber/helperapi";
import { get, writable } from "svelte/store";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { DEFAULT_AGENT_SERVER } from "../agentServers";
import { ACP_DEBUG_DUMP_LOADED_EVENT, type ACPDebugDumpLoadedEventDetail } from "../debugDump";
import { ACPError } from "../errors";
import { appState } from "../hostAdapter";
import * as hostScope from "../hostScope";
import { ACPChatSessionScopeWriter } from "./ChatSessionScope.svelte";
import { ACP_SESSION_NEW_EVENT, ACP_SESSION_TURN_COMPLETED_EVENT } from "./Session.svelte";
import { HOST_CONTEXT_RESOURCE_URI } from "./session/hostContext";
import {
  ownedSessionFixture,
  pendingTurnFixture,
  sessionRepositoryFixture,
} from "./testSupport/ownedSession";

let helperJsonrpcCall: ReturnType<typeof vi.fn>;
beforeEach(() => {
  helperJsonrpcCall = vi.fn().mockResolvedValue({ entry: null });
  initializeHelperApi({ jsonrpcCall: helperJsonrpcCall, jsonrpcNotify: vi.fn() });
});
afterEach(() => vi.restoreAllMocks());

function sessionNotification(text: string, sessionId = "s-loaded"): SessionNotification {
  return {
    sessionId,
    update: {
      sessionUpdate: "agent_message_chunk",
      content: { type: "text", text },
    },
  } as SessionNotification;
}

function textBlock(text: string) {
  return { type: "text" as const, text };
}

function toolNotification(sessionId = "s-loaded"): SessionNotification {
  return {
    sessionId,
    update: {
      sessionUpdate: "tool_call",
      toolCallId: "tool-1",
      title: "Edit",
      kind: "edit",
      rawInput: { path: "/repo/src/app.ts" },
    },
  } as SessionNotification;
}

describe("session repository", () => {
  it("preserves the user message, streamed answer and selection across a background turn", async () => {
    const { repo, started, emitAgentUpdate, completeTurn } = await pendingTurnFixture();
    const session = repo.createSession("/repo", "codex", "a");
    const other = repo.createSession("/other", "codex", "b");
    const scope = new ACPChatSessionScopeWriter(repo, () => "a");
    const result = scope.send("hello", undefined);
    await vi.waitFor(() => expect(started).toHaveBeenCalledTimes(1));
    other.requestPromptFocus();
    const update = sessionNotification("reply", session.sessionId!);
    emitAgentUpdate(update);
    completeTurn();
    await result;
    expect(session.turns).toHaveLength(1);
    expect(JSON.stringify(session.events)).toContain("hello");
    expect(JSON.stringify(session.events)).toContain("reply");
    expect(session.isSending).toBe(false);
    expect(other.events).toHaveLength(0);
    expect(other.consumePromptFocusRequest()).toBe(true);
    repo.dispose();
  });
  it("creates independent local sessions", async () => {
    const repo = sessionRepositoryFixture();

    const first = repo.createSession("/repo/a", DEFAULT_AGENT_SERVER, "conv-a");
    const second = repo.createSession("/repo/b", DEFAULT_AGENT_SERVER, "conv-b");

    expect(first.conversationId).not.toBe(second.conversationId);
    expect(repo.getSessionByConversationId(first.conversationId)).toBe(first);
    expect(repo.getSessionByConversationId(second.conversationId)).toBe(second);
    expect(first).toMatchObject({
      sessionId: null,
      cwd: "/repo/a",
      conversationId: "conv-a",
    });
    expect(first.pendingConversationId).toBe("conv-a");
    expect(first.pendingCwd).toBe("/repo/a");
    repo.dispose();
  });
  it("loads ACP debug dumps as a returned read-only session", async () => {
    const repo = sessionRepositoryFixture();
    let loadedDetail: ACPDebugDumpLoadedEventDetail | null = null;
    repo.emitter.addEventListener(ACP_DEBUG_DUMP_LOADED_EVENT, (event) => {
      loadedDetail = (event as CustomEvent<ACPDebugDumpLoadedEventDetail>).detail;
    });

    const session = await repo.loadDebugDump(
      [
        {
          _direction: "incoming",
          method: "session/update",
          params: sessionNotification("from dump", "dump-session"),
        },
      ],
      DEFAULT_AGENT_SERVER,
    );

    expect(session.sessionId).toBe("dump-session");
    expect(session.sessionInfo?.readOnly).toBe(true);
    expect(session.events).toHaveLength(1);
    expect(loadedDetail).toEqual({
      agentServer: DEFAULT_AGENT_SERVER,
      conversationId: session.conversationId,
      sessionId: "dump-session",
    });
    repo.dispose();
  });
  it("removes a queued message without displaying it and settles a composer interrupt", async () => {
    const { repo, started } = await pendingTurnFixture();
    const session = repo.createSession("/repo", "codex", "a");
    const scope = new ACPChatSessionScopeWriter(repo, () => "a");
    const sent = scope.send("first", undefined);
    await vi.waitFor(() => expect(started).toHaveBeenCalledOnce());
    scope.enqueuePrompt({ text: "later", content: [textBlock("later")], cwd: "/repo" });
    await vi.waitFor(() => expect(scope.queuedPrompt?.text).toBe("later"));
    expect(JSON.stringify(session.events)).not.toContain("later");
    scope.clearQueuedPrompt(scope.queuedPrompt!.id);
    await vi.waitFor(() => expect(scope.queuedPrompt).toBeNull());
    await scope.cancel();
    await sent;
    expect(scope.isSending).toBe(false);
    expect(session.turns).toHaveLength(0);
    expect(session.events.map((event) => event.eventKind)).toEqual(["user_message"]);
    expect(JSON.stringify(session.events)).not.toContain("later");
    repo.dispose();
  });

  it("keeps independently focused drafts, reuses their IDs and releases both pane claims", () => {
    const repo = sessionRepositoryFixture();
    const a = repo.createSession("/repo", "codex", "a");
    const b = repo.createSession("/repo", "codex", "b");
    const releaseA = repo.claimVisibleConversation("a");
    const releaseB = repo.claimVisibleConversation("b");
    b.requestPromptFocus();
    expect(a.promptFocusRequested).toBe(false);
    expect(b.consumePromptFocusRequest()).toBe(true);
    releaseA();
    expect(repo.getSessionByConversationId("b")).toBe(b);
    expect(repo.getSessionByConversationId("a")).toBe(a);
    expect(b.consumePromptFocusRequest()).toBe(false);
    releaseB();
    repo.dispose();
  });
});

describe("draft config", () => {
  it("does not carry plan mode into a new draft for the same agent", async () => {
    const { repo } = ownedSessionFixture();
    vi.spyOn(repo.agents, "loadOrInitCachedConfig").mockResolvedValue(undefined);
    vi.spyOn(repo.agents, "ensureConfigProbe").mockResolvedValue(undefined);
    const modelOption = (currentValue: string) => ({
      id: "model",
      type: "select" as const,
      name: "Model",
      category: "model" as const,
      options: [
        { name: "Sonnet", value: "sonnet" },
        { name: "Opus", value: "opus" },
      ],
      currentValue,
    });
    const collaborationOption = (currentValue: string) => ({
      id: "collaboration_mode",
      type: "select" as const,
      name: "Collaboration mode",
      category: "collaboration_mode" as const,
      options: [
        { name: "Build", value: "build" },
        { name: "Plan", value: "plan" },
      ],
      currentValue,
    });
    repo.agents.configCacheByAgentServer = {
      [DEFAULT_AGENT_SERVER]: {
        agentServer: DEFAULT_AGENT_SERVER,
        configOptions: [modelOption("sonnet"), collaborationOption("build")],
        availableCommands: [],
        modes: null,
        promptCapabilities: null,
        agentInfo: null,
        cachedAt: "2026-08-04T00:00:00.000Z",
      },
    };

    const first = repo.createSession("/repo", DEFAULT_AGENT_SERVER, "conv-first");
    await first.setConfigOption("model", "opus");
    await first.togglePlanMode();
    expect(first.isPlanModeActive).toBe(true);

    const second = repo.createSession("/repo", DEFAULT_AGENT_SERVER, "conv-second");

    expect(second.isPlanModeActive).toBe(false);
    expect(second.configOptions).toEqual([
      expect.objectContaining({ id: "model", currentValue: "opus" }),
      expect.objectContaining({ id: "collaboration_mode", currentValue: "build" }),
    ]);
    expect(first.isPlanModeActive).toBe(true);
  });

  it("does not carry legacy plan mode into a new draft for the same agent", async () => {
    const { repo } = ownedSessionFixture();
    vi.spyOn(repo.agents, "loadOrInitCachedConfig").mockResolvedValue(undefined);
    vi.spyOn(repo.agents, "ensureConfigProbe").mockResolvedValue(undefined);
    repo.agents.configCacheByAgentServer = {
      [DEFAULT_AGENT_SERVER]: {
        agentServer: DEFAULT_AGENT_SERVER,
        configOptions: [],
        availableCommands: [],
        modes: {
          currentModeId: "build",
          availableModes: [
            { id: "build", name: "Build" },
            { id: "plan", name: "Plan" },
          ],
        },
        promptCapabilities: null,
        agentInfo: null,
        cachedAt: "2026-08-04T00:00:00.000Z",
      },
    };

    const first = repo.createSession("/repo", DEFAULT_AGENT_SERVER, "conv-first");
    await first.togglePlanMode();
    expect(first.isPlanModeActive).toBe(true);

    const second = repo.createSession("/repo", DEFAULT_AGENT_SERVER, "conv-second");

    expect(second.currentModeId).toBe("build");
    expect(second.isPlanModeActive).toBe(false);
    expect(first.isPlanModeActive).toBe(true);
  });

  it("persists model selections as last-used defaults but never mode-shaped ones", async () => {
    const { repo } = ownedSessionFixture();
    vi.spyOn(repo.agents, "loadOrInitCachedConfig").mockResolvedValue(undefined);
    vi.spyOn(repo.agents, "ensureConfigProbe").mockResolvedValue(undefined);
    repo.agents.configCacheByAgentServer = {
      [DEFAULT_AGENT_SERVER]: {
        agentServer: DEFAULT_AGENT_SERVER,
        configOptions: [
          {
            id: "model",
            type: "select",
            name: "Model",
            category: "model",
            options: [
              { name: "Sonnet", value: "sonnet" },
              { name: "Opus", value: "opus" },
            ],
            currentValue: "sonnet",
          },
          {
            id: "permission_mode",
            type: "select",
            name: "Mode",
            category: "mode",
            options: [
              { name: "Always ask", value: "default" },
              { name: "Bypass permissions", value: "yolo" },
            ],
            currentValue: "default",
          },
          {
            id: "collaboration_mode",
            type: "select",
            name: "Collaboration mode",
            category: "collaboration_mode",
            options: [
              { name: "Build", value: "build" },
              { name: "Plan", value: "plan" },
            ],
            currentValue: "build",
          },
          // Uncategorized "extras" option (e.g. Goose's provider picker): its
          // semantics are unknown to this client, so a pick must not persist.
          {
            id: "provider",
            type: "select",
            name: "Provider",
            options: [
              { name: "OpenAI", value: "openai" },
              { name: "Anthropic", value: "anthropic" },
            ],
            currentValue: "openai",
          },
          // Reserved model-tuning category the picker does not otherwise
          // classify (e.g. temperature): safe to persist by category alone.
          {
            id: "temperature",
            type: "select",
            name: "Temperature",
            category: "model_config",
            options: [
              { name: "0.2", value: "0.2" },
              { name: "1.0", value: "1.0" },
            ],
            currentValue: "0.2",
          },
        ],
        availableCommands: [],
        modes: null,
        promptCapabilities: null,
        agentInfo: null,
        cachedAt: "2026-08-04T00:00:00.000Z",
      },
    };
    const session = repo.createSession("/repo", DEFAULT_AGENT_SERVER, "conv-last-used");
    // Last-used defaults persist through the helper's shared
    // camber/app/setAgentDefaultConfigOption operation.
    const agentServersWrites = () =>
      helperJsonrpcCall.mock.calls.filter(([method]) =>
        String(method).includes("setAgentDefaultConfigOption"),
      );
    const flushPersistQueue = async () => {
      for (let i = 0; i < 10; i += 1) await Promise.resolve();
    };

    // Plan toggles and permission-mode picks are behavioral session state:
    // they must cause NO agent-servers store writes, or one bypass-style
    // session would silently become every future conversation's start state.
    await session.togglePlanMode();
    await session.setConfigOption("permission_mode", "yolo");
    await flushPersistQueue();
    expect(agentServersWrites()).toHaveLength(0);
    // Still recorded in memory, so a config probe preserves them for this
    // app run.
    const recorded = repo.agents.userConfigSelectionsFor(DEFAULT_AGENT_SERVER);
    expect(recorded.get("collaboration_mode")).toBe("plan");
    expect(recorded.get("permission_mode")).toBe("yolo");

    // A model selection persists as the agent's last-used default.
    await session.setConfigOption("model", "opus");
    await vi.waitFor(() => expect(agentServersWrites()).toHaveLength(1));
    expect(agentServersWrites()[0][1]).toEqual({
      agentServer: DEFAULT_AGENT_SERVER,
      optionId: "model",
      value: "opus",
    });

    // An uncategorized "extras" pick (unknown semantics to this client) is
    // recorded in memory only, causing no additional agent-servers write.
    await session.setConfigOption("provider", "anthropic");
    await flushPersistQueue();
    expect(agentServersWrites()).toHaveLength(1);
    expect(repo.agents.userConfigSelectionsFor(DEFAULT_AGENT_SERVER).get("provider")).toBe(
      "anthropic",
    );

    // A pick on a reserved model-tuning category persists even though the
    // option itself isn't one of the classified prompt-surface kinds: exactly
    // one more agent-servers write, on top of the model write above.
    await session.setConfigOption("temperature", "1.0");
    await vi.waitFor(() => expect(agentServersWrites()).toHaveLength(2));
    expect(agentServersWrites()[1][1]).toEqual({
      agentServer: DEFAULT_AGENT_SERVER,
      optionId: "temperature",
      value: "1.0",
    });
  });

  it("lets an untouched draft follow a newly remembered default", async () => {
    const { repo } = ownedSessionFixture();
    vi.spyOn(repo.agents, "loadOrInitCachedConfig").mockResolvedValue(undefined);
    vi.spyOn(repo.agents, "ensureConfigProbe").mockResolvedValue(undefined);
    const modelOption = (currentValue: string) => ({
      id: "model",
      type: "select" as const,
      name: "Model",
      category: "model" as const,
      options: [
        { name: "sonnet", value: "sonnet" },
        { name: "opus", value: "opus" },
      ],
      currentValue,
    });
    repo.agents.configCacheByAgentServer = {
      [DEFAULT_AGENT_SERVER]: {
        agentServer: DEFAULT_AGENT_SERVER,
        configOptions: [modelOption("sonnet")],
        availableCommands: [],
        modes: null,
        promptCapabilities: null,
        agentInfo: null,
        cachedAt: "2026-08-04T00:00:00.000Z",
      },
    };
    const draft = repo.createSession("/repo", DEFAULT_AGENT_SERVER, "conv-draft");
    expect(draft.configOptions).toEqual([
      expect.objectContaining({ id: "model", currentValue: "sonnet" }),
    ]);

    // Opus becomes the remembered default (e.g. picked in another draft)
    // without touching this draft's picker; a background re-apply must adopt
    // it rather than pin sonnet.
    repo.agents.defaultConfigOptionsByAgentServer = {
      [DEFAULT_AGENT_SERVER]: { model: "opus" },
    };
    repo.applyCachedConfigToLocalSessionsForAgent(DEFAULT_AGENT_SERVER);

    expect(draft.configOptions).toEqual([
      expect.objectContaining({ id: "model", currentValue: "opus" }),
    ]);
  });

  it("preserves a draft's own selections when re-applying refreshed config", async () => {
    const { repo } = ownedSessionFixture();
    vi.spyOn(repo.agents, "loadOrInitCachedConfig").mockResolvedValue(undefined);
    vi.spyOn(repo.agents, "ensureConfigProbe").mockResolvedValue(undefined);
    const modelOption = (currentValue: string, values: string[]) => ({
      id: "model",
      type: "select" as const,
      name: "Model",
      category: "model" as const,
      options: values.map((value) => ({ name: value, value })),
      currentValue,
    });
    repo.agents.configCacheByAgentServer = {
      [DEFAULT_AGENT_SERVER]: {
        agentServer: DEFAULT_AGENT_SERVER,
        configOptions: [modelOption("sonnet", ["sonnet", "opus"])],
        availableCommands: [],
        modes: null,
        promptCapabilities: null,
        agentInfo: null,
        cachedAt: "2026-08-04T00:00:00.000Z",
      },
    };
    // The remembered last-used value differs from what they picked on the draft.
    repo.agents.defaultConfigOptionsByAgentServer = {
      [DEFAULT_AGENT_SERVER]: { model: "sonnet" },
    };
    const draft = repo.createSession("/repo", DEFAULT_AGENT_SERVER, "conv-draft");
    await draft.setConfigOption("model", "opus");
    // The user picked opus here; only user-chosen options are preserved.

    // A re-probe lands new definitions (a released model) with the agent's
    // default as currentValue.
    repo.agents.configCacheByAgentServer = {
      [DEFAULT_AGENT_SERVER]: {
        ...repo.agents.configCacheByAgentServer[DEFAULT_AGENT_SERVER],
        configOptions: [modelOption("sonnet", ["sonnet", "opus", "new-model"])],
      },
    };
    repo.applyCachedConfigToLocalSessionsForAgent(DEFAULT_AGENT_SERVER);

    expect(draft.configOptions).toEqual([
      expect.objectContaining({
        id: "model",
        currentValue: "opus",
        options: [
          { name: "sonnet", value: "sonnet" },
          { name: "opus", value: "opus" },
          { name: "new-model", value: "new-model" },
        ],
      }),
    ]);
  });
});

describe("repository routing and restore", () => {
  it("keeps the three most recently used inactive sessions, releasing the oldest subscription and reloading it on demand", async () => {
    const f = ownedSessionFixture();
    const visible = await f.open("visible");
    const release = f.repo.claimVisibleConversation("visible");
    const first = await f.open("one");
    for (const id of ["two", "three", "four"]) await f.open(id);
    expect(f.repo.getSessionByConversationId("one")).toBeNull();
    for (const id of ["two", "three", "four"])
      expect(f.repo.getSessionByConversationId(id)).not.toBeNull();
    expect(f.repo.getSessionByConversationId("visible")).toBe(visible);
    expect(f.methods.unsubscribe).toHaveBeenCalledOnce();
    const reopened = await f.open("one");
    expect(reopened).not.toBe(first);
    expect(f.repo.getSessionByConversationId("two")).toBeNull();
    release();
    expect(f.repo.getSessionByConversationId("visible")).toBe(visible);
    f.repo.releaseClosedSession({
      conversationId: "visible",
      agentServer: "codex",
      sessionId: "session-visible",
    });
    expect(f.repo.getSessionByConversationId("visible")).toBeNull();
    expect(await f.open("visible")).not.toBe(visible);
    f.repo.dispose();
  });

  it("keeps non-claiming hosts, unsent drafts, queued items, approvals and remote work in memory", async () => {
    const f = ownedSessionFixture();
    for (const id of ["one", "two", "three", "four", "five"]) await f.open(id);
    expect(f.repo.getSessionByConversationId("one")).not.toBeNull();
    f.repo.claimVisibleConversation("one");
    const working = await f.open("working");
    const seq = f.append("turnStarted", { turnId: "turn" }, "working");
    await working!.stream.waitFor(() => working!.stream.cursor === seq);
    const draft = f.repo.createSession("/repo", "codex", "draft");
    const queued = await f.open("queued");
    const queueSeq = f.append(
      "queueChanged",
      { action: "added", itemId: "q", commandId: "q", text: "unsent", revision: 1 },
      "queued",
    );
    await queued!.stream.waitFor(() => queued!.stream.cursor === queueSeq);
    const pending = await f.open("approval");
    f.permissions.reconcile([
      {
        conversationId: "approval",
        generation: "g",
        requestSeq: 1,
        approval: {
          kind: "permission",
          agentServer: "codex",
          sessionId: "session-approval",
          id: "req",
          permission: {
            toolCall: { toolCallId: "call" },
            options: [{ kind: "allow_once", optionId: "allow", name: "Allow" }],
          },
        },
      },
    ]);
    for (const id of ["inactive1", "inactive2", "inactive3", "inactive4"]) await f.open(id);
    for (const session of [working, draft, queued, pending])
      expect(f.repo.getSessionByConversationId(session!.conversationId)).toBe(session);
    await expect(f.repo.handoffSession("working", "next")).rejects.toThrow(
      "Wait for the current turn",
    );
    await expect(f.repo.handoffSession("approval", "next")).rejects.toThrow(
      "Wait for the current turn",
    );
    expect(f.repo.promptingSessionsForAgent("codex")).toContain(working);
    expect(f.repo.hasActiveConversationsForAgent("codex")).toBe(true);
    expect(f.repo.hasActiveConversationsForAgent("other")).toBe(false);
    expect(f.repo.getSessionByConversationId("inactive1")).toBeNull();
    f.repo.dispose();
  });

  it("shows an unavailable history error without replacing the conversation", async () => {
    const f = ownedSessionFixture();
    f.methods.open.mockRejectedValue(new Error("no such directory"));
    expect(await f.open()).toBeNull();
    const session = f.repo.getSessionByConversationId("a");
    expect(session?.loadState).toMatchObject({
      status: "failure",
      error: { message: "no such directory" },
    });
    expect(f.methods.sendBlocks).not.toHaveBeenCalled();
    f.repo.dispose();
  });

  it("keeps the provider's read-only state and shows tool metadata without writing to nav", async () => {
    const f = ownedSessionFixture();
    const reply = await f.methods.open({ intent: "view", conversationId: "a" });
    f.methods.open.mockResolvedValue({ ...reply, readOnly: true });
    const session = await f.open();
    const reopened = await f.open();
    expect(reopened).toBe(session);
    expect(reopened?.sessionInfo?.readOnly).toBe(true);
    const seq = f.append("acp", {
      jsonrpc: "2.0",
      method: "session/update",
      params: toolNotification("session-a"),
    });
    await session!.stream.waitFor(() => session!.stream.cursor === seq);
    expect(session!.metadata.edited).toEqual([{ fileName: "app.ts", filePath: "./src/app.ts" }]);
    expect(helperJsonrpcCall.mock.calls.map(([m]) => m)).not.toContain(
      "camber/acpNav/upsertConversation",
    );
    f.repo.dispose();
  });
});

async function configFixture(options: SessionConfigOption[]) {
  const f = ownedSessionFixture();
  let current = options;
  const publish = (id = "a") =>
    f.append(
      "configState",
      { legId: "leg", options: current, availableCommands: [], modes: null },
      id,
    );
  publish();
  const session = (await f.open())!;
  const configure = vi.spyOn(f.methods, "configure").mockImplementation(async (p) => {
    current = current.map((o) =>
      o.id !== p.optionId ? o : { ...o, currentValue: p.value },
    ) as SessionConfigOption[];
    return { commandId: p.commandId, seq: publish(p.conversationId) };
  });
  return { ...f, session, configure };
}
describe("session configuration", () => {
  it("syncs backend mode updates into ACP session plan mode state", async () => {
    const f = await configFixture([
      {
        id: "mode",
        type: "select" as const,
        name: "Mode",
        options: [
          { name: "Default", value: "default" },
          { name: "Plan", value: "plan" },
        ],
        currentValue: "default",
      },
    ]);
    const session = f.session;
    expect(session?.isPlanModeActive).toBe(false);

    const seq = f.append("acp", {
      method: "session/update",
      params: {
        sessionId: "s-loaded",
        update: { sessionUpdate: "current_mode_update", currentModeId: "plan" },
      },
    });
    await session.stream.waitFor(() => session.stream.cursor >= seq);

    expect(session?.currentModeId).toBe("plan");
    expect(session?.isPlanModeActive).toBe(true);
    // Plan-as-permission-mode keeps the banner, not the collaboration chip.
    expect(session?.planModeViaCollaboration).toBe(false);
    expect(session?.configOptions).toEqual([
      expect.objectContaining({ id: "mode", currentValue: "plan" }),
    ]);
    f.repo.dispose();
  });
  it("reads and toggles plan mode on the collaboration option that owns it", async () => {
    const f = await configFixture([
      {
        id: "mode",
        type: "select" as const,
        name: "Mode",
        category: "mode",
        options: [
          { value: "default", name: "Always ask" },
          { value: "always-allow", name: "Allow all" },
        ],
        currentValue: "default",
      },
      {
        id: "agent_mode",
        type: "select" as const,
        name: "Agent mode",
        category: "collaboration_mode",
        options: [
          { value: "build", name: "Build" },
          { value: "plan", name: "Plan" },
        ],
        currentValue: "plan",
      },
    ]);
    const session = f.session;
    expect(session?.canTogglePlanMode).toBe(true);
    expect(session?.isPlanModeActive).toBe(true);
    // Two values, one of them plan: drives the compact plan chip and /plan
    // rather than the plan banner or a picker.
    expect(session?.planModeViaCollaboration).toBe(true);
    expect(session?.collaborationModeSurface).toBe("plan-toggle");
    // The approval option is untouched by the plan state.
    expect(session?.currentModeId).toBe("default");

    await session?.togglePlanMode();

    expect(f.configure).toHaveBeenCalledWith(
      expect.objectContaining({
        conversationId: "a",
        optionId: "agent_mode",
        value: "build",
      }),
    );
    expect(session?.isPlanModeActive).toBe(false);
    f.repo.dispose();
  });
  it("toggles a category-less collaboration option with an opaque Plan value", async () => {
    const f = await configFixture([
      {
        id: "collaboration_mode",
        type: "select" as const,
        name: "Collaboration mode",
        options: [
          { value: "planning", name: "Plan" },
          { value: "building", name: "Build" },
        ],
        currentValue: "building",
      },
    ]);
    const session = f.session;

    expect(session?.collaborationModeSurface).toBe("plan-toggle");
    expect(session?.canTogglePlanMode).toBe(true);
    expect(session?.isPlanModeActive).toBe(false);

    await session?.togglePlanMode();

    expect(f.configure).toHaveBeenLastCalledWith(
      expect.objectContaining({
        conversationId: "a",
        optionId: "collaboration_mode",
        value: "planning",
      }),
    );
    expect(session?.isPlanModeActive).toBe(true);

    await session?.togglePlanMode();

    expect(f.configure).toHaveBeenLastCalledWith(
      expect.objectContaining({
        conversationId: "a",
        optionId: "collaboration_mode",
        value: "building",
      }),
    );
    expect(session?.isPlanModeActive).toBe(false);
    f.repo.dispose();
  });
  it("asks for a picker when the collaboration option offers a third mode", async () => {
    const f = await configFixture([
      {
        id: "collaboration_mode",
        type: "select" as const,
        name: "Collaboration mode",
        category: "collaboration_mode",
        options: [
          { value: "default", name: "Default" },
          { value: "plan", name: "Plan" },
          { value: "review", name: "Review" },
        ],
        currentValue: "plan",
      },
    ]);
    const session = f.session;

    expect(session?.collaborationModeSurface).toBe("picker");
    // Plan still reads and toggles through the same option; only the surface
    // differs, and the banner stays suppressed either way.
    expect(session?.isPlanModeActive).toBe(true);
    expect(session?.planModeViaCollaboration).toBe(true);
    f.repo.dispose();
  });
  it("keeps backend mode and boolean config updates scoped to their conversation", async () => {
    const f = await configFixture([
      { type: "boolean", id: "thinking", name: "Think", currentValue: false },
    ]);
    const b = (await f.open("b"))!;
    const mode = {
      currentModeId: "default",
      availableModes: [
        { id: "default", name: "Default" },
        { id: "plan", name: "Plan" },
      ],
    };
    for (const [id, session] of [
      ["a", f.session],
      ["b", b],
    ] as const) {
      const seq = f.append(
        "configState",
        { legId: "leg", options: session.configOptions, availableCommands: [], modes: mode },
        id,
      );
      await session.stream.waitFor(() => session.stream.cursor >= seq);
    }
    const seq = f.append("acp", {
      method: "session/update",
      params: {
        sessionId: "session-a",
        update: { sessionUpdate: "current_mode_update", currentModeId: "plan" },
      },
    });
    await f.session.stream.waitFor(() => f.session.stream.cursor >= seq);
    expect(f.session.isPlanModeActive).toBe(true);
    expect(b.currentModeId).toBe("default");
    expect(b.isPlanModeActive).toBe(false);
    const change = f.session.setBooleanConfigOption("thinking", true);
    expect(f.session.pendingConfigOption("thinking")).toMatchObject({ value: "true", error: null });
    await change;
    expect(f.configure).toHaveBeenCalledWith(
      expect.objectContaining({
        conversationId: "a",
        expectedLeg: "leg",
        optionId: "thinking",
        value: true,
      }),
    );
    expect(f.session.configOptions[0]?.currentValue).toBe(true);
    expect(f.session.pendingConfigOption("thinking")).toBeNull();
    expect(b.configOptions).toEqual([]);
    f.repo.dispose();
  });
});

describe("goals and suggestions", () => {
  it("shows Claude goals and ephemeral prompt suggestions only on the originating session", async () => {
    const f = ownedSessionFixture();
    f.binding.agentServer = "claude-acp";
    const s = (await f.open())!;
    const b = (await f.open("b"))!;
    const raw = async (message: unknown) => {
      const seq = f.append("acp", {
        method: "_claude/sdkMessage",
        params: { sessionId: "session-a", message },
      });
      await s.stream.waitFor(() => s.stream.cursor >= seq);
    };
    await raw({
      type: "active_goal",
      value: { condition: "Get the branch ready", iterations: 2, set_at: 1, tokens_at_start: 0 },
    });
    expect(s.goal).toMatchObject({
      source: "claude",
      objective: "Get the branch ready",
      iterations: 2,
    });
    await raw({ type: "prompt_suggestion", uuid: "hint", suggestion: "Run the focused tests" });
    expect(s.promptSuggestion).toMatchObject({ id: "hint", text: "Run the focused tests" });
    expect(b.promptSuggestion).toBeNull();
    expect(b.goal).toBeNull();
    const seq = f.append("acp", {
      method: "session/update",
      params: sessionNotification("Starting", "session-a"),
    });
    await s.stream.waitFor(() => s.stream.cursor >= seq);
    expect(s.promptSuggestion).toBeNull();
    await raw({ type: "active_goal", value: null });
    expect(s.goal).toBeNull();
    f.repo.dispose();
  });
  it("keeps a Codex goal on unrelated updates, and routes pause, resume and clear to the bound leg", async () => {
    const f = ownedSessionFixture();
    const s = (await f.open())!;
    async function info(value: object) {
      const seq = f.append("acp", {
        method: "session/update",
        params: {
          sessionId: s.sessionId,
          update: { sessionUpdate: "session_info_update", ...value },
        },
      });
      await s.stream.waitFor(() => s.stream.cursor >= seq);
    }
    await info({
      _meta: {
        codex: {
          goal: {
            objective: "Release",
            status: "active",
            controlMethod: "_codex/session/goal_control",
          },
        },
      },
    });
    await info({ title: "Release work" });
    expect(s.goal).toMatchObject({ source: "codex", objective: "Release", status: "active" });
    const action = vi.spyOn(f.methods, "goalAction").mockImplementation(async (p) => ({
      commandId: p.commandId,
      seq: f.append("operationSettled", {
        commandId: p.commandId,
        operation: "goal",
        outcome: "succeeded",
      }),
    }));
    await s.pauseGoal();
    await s.resumeGoal();
    await s.clearGoal();
    expect(action.mock.calls.map(([p]) => [p.action, p.expectedLeg, p.conversationId])).toEqual(
      ["pause", "resume", "clear"].map((a) => [a, "leg", "a"]),
    );
    expect(s.pendingGoalAction).toBeNull();
    await info({ _meta: { codex: { goal: null } } });
    expect(s.goal).toBeNull();
    f.repo.dispose();
  });
  it("an agent exit invalidates the pending action, goal and late reply", async () => {
    const f = ownedSessionFixture();
    const s = (await f.open())!;
    let reject!: (e: Error) => void;
    const action = vi.spyOn(f.methods, "goalAction").mockReturnValue(
      new Promise((_, no) => {
        reject = no;
      }),
    );
    s.setGoal({ source: "codex", status: "active", objective: "Finish" });
    const result = s.pauseGoal().catch((e) => e);
    await vi.waitFor(() => expect(action).toHaveBeenCalledOnce());
    expect(s.pendingGoalAction).toBe("pause");
    f.repo.handleAgentServerDidExit("codex");
    expect(s.goal).toBeNull();
    expect(s.pendingGoalAction).toBeNull();
    s.setGoal({ source: "codex", status: "active", objective: "New process" });
    reject(new Error("agent exited"));
    expect(await result).toBeInstanceOf(Error);
    expect(s.goalActionError).toBeNull();
    expect(s.goal?.objective).toBe("New process");
    f.repo.dispose();
  });
  it("mirrors a standalone Claude goal only for its active turn", async () => {
    const f = ownedSessionFixture();
    f.binding.agentServer = "claude-acp";
    const s = (await f.open())!;
    f.append("turnStarted", { turnId: "t" });
    const seq = f.message("c", "/goal Ship it", "t");
    await s.stream.waitFor(() => s.stream.cursor >= seq);
    expect(s.goal).toMatchObject({ source: "claude", objective: "Ship it", status: "active" });
    const end = f.append("turnEnded", { turnId: "t", status: "completed" });
    await s.stream.waitFor(() => s.stream.cursor >= end);
    expect(s.goal).toBeNull();
    f.repo.dispose();
  });
});

describe("first prompt and terminal events", () => {
  it("uses the draft repository's host for project settings and prompt context", async () => {
    const local = hostScope.getHostScope();
    const initial = get(local.appState);
    const remoteState = writable({
      ...initial,
      environment: {
        ...initial.environment,
        isRemote: true,
        assistantHost: "desktop",
        assistantVersion: "remote-version",
      },
    });
    const getProjectSettings = vi
      .fn<typeof local.api.camberAcpNavGetProjectSettings>()
      .mockResolvedValue({
        settings: {
          path: "/repo",
          setupScript: "",
          teardownScript: "",
          userPrompt: "Remote workspace instructions",
        },
      });
    const getHostScope = vi.spyOn(hostScope, "getHostScope").mockReturnValue({
      ...local,
      hostId: "remote",
      appState: remoteState,
      api: { ...local.api, camberAcpNavGetProjectSettings: getProjectSettings },
    });
    const f = await pendingTurnFixture();
    getHostScope.mockReturnValue(local).mockClear();
    try {
      helperJsonrpcCall.mockResolvedValue({ handle: "remote-upload" });
      vi.spyOn(f.repo.agents, "promptCapabilitiesFor").mockReturnValue({ embeddedContext: true });
      const draft = f.repo.createSession("/repo", "codex", "a");
      const sending = draft.send("hello", undefined);
      await vi.waitFor(() => expect(f.started).toHaveBeenCalledOnce());
      f.completeTurn();
      await sending;

      expect(getHostScope).not.toHaveBeenCalled();
      expect(getProjectSettings).toHaveBeenCalledExactlyOnceWith({ path: "/repo" });
      expect(f.started).toHaveBeenCalledWith(
        expect.objectContaining({ content: [], uploadHandle: "remote-upload" }),
      );
      const upload = helperJsonrpcCall.mock.calls.find(
        ([method]) => method === "camber/conversation/writeUpload",
      );
      const content = JSON.parse(Buffer.from(upload?.[1].bytes, "base64").toString());
      expect(content[1]).toMatchObject({
        resource: { text: expect.stringContaining("Amber version: remote-version") },
      });
      expect(JSON.stringify(content[1])).toContain("Remote workspace instructions");
      expect(helperJsonrpcCall).not.toHaveBeenCalledWith(
        "camber/acpNav/getProjectSettings",
        expect.anything(),
      );
    } finally {
      f.repo.dispose();
    }
  });

  it("acknowledges a routed draft on admission with the selected config and workspace", async () => {
    const f = ownedSessionFixture();
    f.methods.sendBlocks.mockImplementation(async (params) => {
      f.append("sessionBound", f.binding);
      f.append("turnStarted", { turnId: "turn" });
      const seq = f.append("userMessage", {
        turnId: "turn",
        commandId: params.commandId,
        messageId: params.commandId,
        dispatch: "start",
        text: params.text,
        content: params.content,
      });
      return { commandId: params.commandId, seq };
    });
    const draft = f.repo.createSession("/imported", "codex", "a");
    const content = [
      textBlock("first"),
      { type: "image" as const, data: "AA==", mimeType: "image/png" },
    ];
    const routed = {
      commandId: "stable-command",
      draftConfig: { selections: { fast: true, model: "large" }, modeId: "plan" },
    };
    try {
      await expect(
        draft.send("first", undefined, undefined, "/imported", content, routed),
      ).resolves.toBe("a");
      expect(f.methods.sendBlocks).toHaveBeenCalledWith(
        expect.objectContaining({ text: "first", content, cwd: "/imported", ...routed }),
      );
      expect(draft.isPrompting).toBe(true);
      // A new surface can retry after the helper accepted the prompt but the ACK was lost.
      await expect(
        draft.send("first", undefined, undefined, "/imported", content, routed),
      ).resolves.toBe("a");
      expect(f.methods.sendBlocks).toHaveBeenCalledOnce();
    } finally {
      f.repo.dispose();
    }
  });

  it.each(["completed", "cancelled", "failed"] as const)(
    "announces binding once and emits completion only for a completed turn (%s)",
    async (status) => {
      const f = await pendingTurnFixture();
      const created = vi.fn(),
        completed = vi.fn();
      f.repo.emitter.addEventListener(ACP_SESSION_NEW_EVENT, created);
      f.repo.emitter.addEventListener(ACP_SESSION_TURN_COMPLETED_EVENT, completed);
      const draft = f.repo.createSession("/repo", "codex", "a");
      const result = draft.send("first", undefined);
      await vi.waitFor(() => expect(created).toHaveBeenCalledOnce());
      expect(created.mock.calls[0]?.[0].detail).toMatchObject({
        conversationId: "a",
        sessionId: "session-a",
        agentServer: "codex",
        cwd: "/repo",
      });
      expect(f.repo.getSessionByConversationId("a")).toBe(draft);
      f.completeTurn(status);
      await result;
      expect(completed).toHaveBeenCalledTimes(status === "completed" ? 1 : 0);
      expect(draft.compacting).toBe(false);
      expect(draft.isPrompting).toBe(false);
      expect(draft.promptError !== null).toBe(status === "failed");
      f.repo.dispose();
    },
  );
  it.each([false, true])(
    "routes a nested provider 401 to agent authentication (bound %s)",
    async (bound) => {
      const f = ownedSessionFixture();
      const s = bound ? (await f.open())! : f.repo.createSession("/repo", "codex", "a");
      f.methods.sendBlocks.mockRejectedValue(
        new ACPError({
          code: -32603,
          message: "Internal error",
          data: { error: "API request failed with status 401" },
        }),
      );
      expect(await s.send("hello", undefined)).toBeNull();
      expect(f.repo.agents.authRequiredForAgent("codex")).toBe(true);
      expect(s.promptError).toBeNull();
      expect(s.sessionId).toBe(bound ? "session-a" : null);
      f.repo.dispose();
    },
  );
  it.each([
    { agent: "codex", embedded: true, text: "hello", expectContext: true },
    { agent: "codex", embedded: false, text: "hello", expectContext: false },
    { agent: "claude-acp", embedded: true, text: "/goal Ship", expectContext: false },
  ])(
    "preserves first-prompt context and slash commands for $agent ($embedded, $text)",
    async ({ agent, embedded, text, expectContext }) => {
      const saved = get(appState);
      const f = await pendingTurnFixture();
      try {
        appState.update((s) => ({
          ...s,
          environment: { ...s.environment, assistantHost: "desktop", assistantVersion: "4.3.8" },
        }));
        helperJsonrpcCall.mockResolvedValue({
          settings: { userPrompt: "Always reply like a pirate." },
        });
        vi.spyOn(f.repo.agents, "promptCapabilitiesFor").mockReturnValue({
          embeddedContext: embedded,
        });
        const s = f.repo.createSession("/repo", agent, "a");
        const sending = s.send(text, undefined);
        await vi.waitFor(() => expect(f.started).toHaveBeenCalledTimes(1));
        f.completeTurn();
        await sending;
        const first = f.started.mock.calls[0]![0];
        expect(first.content[0]).toEqual(textBlock(text));
        if (expectContext) {
          expect(first.content[1]).toMatchObject({
            type: "resource",
            resource: {
              uri: HOST_CONTEXT_RESOURCE_URI,
              mimeType: "text/markdown",
              text: expect.stringContaining("Amber version: 4.3.8"),
            },
          });
          expect(JSON.stringify(first.content[1])).toContain("Always reply like a pirate.");
        } else expect(first.content).toHaveLength(1);
        expect(JSON.stringify(s.events)).not.toContain(HOST_CONTEXT_RESOURCE_URI);
        if (agent === "claude-acp")
          expect(first.newSessionMeta).toMatchObject({
            useHostContext: true,
            claudeCode: {
              options: { promptSuggestions: true },
              emitRawSDKMessages: [{ type: "prompt_suggestion" }, { type: "active_goal" }],
            },
          });
        if (!embedded)
          expect(helperJsonrpcCall).not.toHaveBeenCalledWith(
            "camber/acpNav/getProjectSettings",
            expect.anything(),
          );
        const next = s.send("again", undefined);
        await vi.waitFor(() => expect(f.started).toHaveBeenCalledTimes(2));
        f.completeTurn();
        await next;
        expect(f.started.mock.calls[1]?.[0].content).toEqual([textBlock("again")]);
      } finally {
        appState.set(saved);
        f.repo.dispose();
      }
    },
  );
});

it.each(["before binding", "after binding", "during draft config"])(
  "only sends the new prompt after failure %s",
  async (when) => {
    const f = ownedSessionFixture();
    const draft = f.repo.createSession("/repo", "codex", "a");
    f.methods.sendBlocks.mockImplementationOnce(async (p) => {
      if (when === "before binding")
        throw new ACPError({ code: -32603, message: "agent failed to start" });
      f.append("sessionBound", f.binding);
      if (when === "during draft config") {
        await draft.stream.waitFor(() => draft.sessionId === "session-a");
        throw new ACPError({ code: -32603, message: "cannot load model" });
      }
      f.append("turnStarted", { turnId: "failed" });
      const seq = f.message(p.commandId, p.text, "failed");
      f.append("turnEnded", { turnId: "failed", status: "failed", detail: "model overloaded" });
      return { commandId: p.commandId, seq };
    });
    await f.scope.send("original message", undefined);
    expect(draft.promptError?.prompt).toBe("original message");
    f.methods.sendBlocks.mockImplementationOnce(async (p) => {
      if (!draft.sessionId) f.append("sessionBound", f.binding);
      f.append("turnStarted", { turnId: "next" });
      const seq = f.append("userMessage", {
        turnId: "next",
        commandId: p.commandId,
        messageId: p.commandId,
        dispatch: "start",
        text: p.text,
        content: p.content,
      });
      f.append("turnEnded", { turnId: "next", status: "completed" });
      return { commandId: p.commandId, seq };
    });
    await f.scope.send("go", undefined);
    expect(f.methods.sendBlocks.mock.calls[1]?.[0]).toMatchObject({
      text: "go",
      content: [textBlock("go")],
    });
    expect(draft.promptError).toBeNull();
    expect(
      draft.events.filter((e) => e.eventKind === "user_message").map((e) => e.content),
    ).toEqual(
      when === "after binding"
        ? [[textBlock("original message")], [textBlock("go")]]
        : [[textBlock("go")]],
    );
    f.repo.dispose();
  },
);

it("publishes every signal for a running child once, before and after attaching", async () => {
  const f = ownedSessionFixture();
  f.select("selected");
  const other = f.repo.createSession("/other", "codex", "selected");
  f.append("sessionBound", f.binding);
  f.append("turnStarted", { turnId: "foreign" });
  f.message("start", "initial prompt", "foreign");
  const acp = (params: SessionNotification) =>
    f.append("acp", { method: "session/update", params });
  acp(sessionNotification("before", "session-a"));
  acp({
    sessionId: "session-a",
    update: {
      sessionUpdate: "tool_call",
      toolCallId: "tool",
      title: "Working",
      status: "in_progress",
    },
  });
  const load = f.repo.loadSessionRecord(
    "session-a",
    "/repo",
    { conversationId: "a", title: "Child" },
    "codex",
  );
  const session = f.repo.getSessionByConversationId("a")!;
  expect(session.loadState.status).toBe("loading");
  expect(f.repo.getSessionById("session-a", "codex")).toBe(session);
  expect(await load).toBe(session);
  expect(session.loadState.status).toBe("success");
  expect(session.isRemoteWorking).toBe(true);
  const seq = acp(sessionNotification("after", "session-a"));
  await session.stream.waitFor(() => session.stream.cursor >= seq);
  expect(
    session.events.filter((e) => e.eventKind === "agent_message").map((e) => e.content),
  ).toEqual([[textBlock("before")], [textBlock("after")]]);
  expect(
    session.events.filter((e) => e.eventKind === "user_message").map((e) => e.content),
  ).toEqual([[textBlock("initial prompt")]]);
  expect(session.events.find((e) => e.eventKind === "tool_call")).toMatchObject({
    status: "in_progress",
  });
  expect(other.events).toEqual([]);
  expect(f.scope.conversationId).toBe("selected");
  f.repo.dispose();
});

it.each([
  ["title: Better title\n\nReplayed reply", "Better title", "Replayed reply"],
  ["title: Greeting", "Greeting", ""],
])("uses the inline Devin title from the active leg (%s)", async (text, title, body) => {
  const f = ownedSessionFixture();
  f.binding.agentServer = "devin";
  f.append("sessionBound", f.binding);
  f.append("turnStarted", { turnId: "t" });
  f.append("acp", { method: "session/update", params: sessionNotification(text, "session-a") });
  f.append("turnEnded", { turnId: "t", status: "completed" });
  const s = await f.repo.loadSessionRecord(
    "session-a",
    "/repo",
    { conversationId: "a", title: "Initial prompt" },
    "devin",
  );
  expect(s?.sessionInfo?.title).toBe(title);
  expect(s?.loadState).toMatchObject({ status: "success", value: { sessionInfo: { title } } });
  expect(s?.events.find((e) => e.eventKind === "agent_message")?.content).toEqual([
    textBlock(body),
  ]);
  f.repo.dispose();
});

it("folds a held permission into its bound session and dismisses precisely the answered generation", async () => {
  const f = ownedSessionFixture();
  const card = (id: string, seq: number) => ({
    conversationId: id,
    requestSeq: seq,
    generation: String(seq),
    approval: {
      kind: "permission" as const,
      agentServer: "codex",
      sessionId: "session-" + id,
      id: "same-tool",
      permission: {
        toolCall: { toolCallId: "same-tool" },
        options: [{ optionId: "yes", name: "Allow", kind: "allow_once" }],
      },
    },
  });
  const a = card("a", 1),
    b = card("b", 2);
  f.permissions.reconcile([a, b]);
  const pending = f.repo.pendingApprovals;
  expect(f.repo.unboundPermissionRequestsFor("session-a", "codex")).toEqual([pending[0]]);
  const active = (await f.open())!;
  expect(f.repo.pendingApprovals).toBe(pending);
  expect(active.pendingPermissionRequests).toEqual([pending[0]]);
  expect(f.repo.unboundPermissionRequestsFor("session-a", "codex")).toEqual([]);
  expect(f.repo.unboundPermissionRequestsFor("session-b", "codex")).toEqual([pending[1]]);
  f.permissions.reconcile([a]);
  expect(active.pendingPermissionRequests[0]).toBe(pending[0]);
  expect(f.repo.unboundPermissionRequestsFor("session-b", "codex")).toEqual([]);
  const next = card("a", 3);
  f.permissions.reconcile([next]);
  f.repo.selectPermissionOption(pending[0]!.id, "yes");
  expect(f.overview.respond).not.toHaveBeenCalled();
  f.repo.selectPermissionOption(active.pendingPermissionRequests[0]!.id, "yes", ["allow /repo"]);
  expect(f.overview.respond).toHaveBeenCalledExactlyOnceWith(next, {
    optionId: "yes",
    overrideRules: ["allow /repo"],
  });
  f.permissions.reconcile([]);
  expect(active.pendingPermissionRequests).toEqual([]);
  f.repo.dispose();
});

it("focus probes the preferred draft once and skips fresh, working and auth-required agents", async () => {
  const f = ownedSessionFixture();
  const { agents } = f.repo;
  f.repo.createSession("/old", "codex", "old");
  f.repo.createSession("/focused", "codex", "focus");
  f.repo.createSession("/auth", "needs-auth", "auth");
  agents.markAuthRequired("needs-auth");
  const active = (await f.open("working"))!;
  const probe = vi.mocked(agents.ensureConfigProbe);
  probe.mockClear();
  const apply = vi.spyOn(f.repo, "applyCachedConfigToLocalSessionsForAgent");
  f.repo.refreshStaleConfigForLocalSessions("focus");
  await vi.waitFor(() => expect(probe).toHaveBeenCalledOnce());
  expect(probe).toHaveBeenCalledWith("codex", "/focused", { quiet: true });
  expect(apply).not.toHaveBeenCalled();
  probe.mockImplementation(async () => {
    agents.configCacheByAgentServer = {
      ...agents.configCacheByAgentServer,
      codex: {
        agentServer: "codex",
        configOptions: [],
        availableCommands: [],
        modes: null,
        promptCapabilities: null,
        agentInfo: null,
        cachedAt: new Date().toISOString(),
      },
    };
  });
  f.repo.refreshStaleConfigForLocalSessions("focus");
  await vi.waitFor(() => expect(apply).toHaveBeenCalledOnce());
  const seq = f.append("turnStarted", { turnId: "remote" }, "working");
  await active.stream.waitFor(() => active.stream.cursor >= seq);
  probe.mockClear();
  f.repo.refreshStaleConfigForLocalSessions("focus");
  expect(probe).not.toHaveBeenCalled();
  f.repo.dispose();
});

describe("handoff and adopted history", () => {
  it("stages, redirects and retries a target without losing the original transcript", async () => {
    const f = ownedSessionFixture();
    const s = (await f.open())!;
    f.append("turnStarted", { turnId: "source" });
    f.message("first", "Keep this transcript", "source");
    const end = f.append("turnEnded", { turnId: "source", status: "completed" });
    await s.stream.waitFor(() => s.stream.cursor >= end);
    vi.spyOn(f.repo.agents, "ensureCachedConfig").mockResolvedValue(undefined);
    const stage = vi.spyOn(f.methods, "stageHandoff").mockImplementation(async (p) => ({
      commandId: p.commandId,
      seq: f.append("handoffChanged", {
        phase: s.pendingHandoff ? "redirected" : "staged",
        handoffId: "handoff",
        sourceLeg: p.expectedLeg,
        targetAgentServer: p.targetAgentServer,
        sourceHeadSeq: p.sourceHeadSeq,
      }),
    }));
    expect(await f.repo.handoffSession("a", "target")).toBe(s);
    expect(s.sessionId).toBeNull();
    expect(s.pendingHandoff).toMatchObject({
      sourceAgentServer: "codex",
      sourceSessionId: "session-a",
      targetAgentServer: "target",
    });
    expect(s.events.map((e) => e.eventKind)).toEqual(["user_message", "handoff"]);
    expect(f.methods.sendBlocks).not.toHaveBeenCalled();
    await f.repo.handoffSession("a", "redirect");
    expect(s.agentServer).toBe("redirect");
    expect(s.events.at(-1)).toMatchObject({ targetAgentServer: "redirect" });
    f.methods.sendBlocks.mockRejectedValueOnce(
      new ACPError({ code: -32603, message: "target unavailable" }),
    );
    await f.scope.send("Try the target", undefined);
    expect(s.loadState).toMatchObject({
      status: "failure",
      error: { message: "target unavailable" },
    });
    expect(s.pendingHandoff?.targetAgentServer).toBe("redirect");
    expect(f.repo.getSessionByConversationId("a")).toBe(s);
    expect(s.events[0]).toMatchObject({ content: [textBlock("Keep this transcript")] });
    expect(stage.mock.calls[0]?.[0].snapshot?.events).toHaveLength(1);
    const original = f.methods.sendBlocks.mock.calls[0]?.[0];
    expect(original?.text).toBe("Try the target");
    f.methods.retry.mockImplementationOnce(async (p) => {
      f.append("handoffChanged", {
        phase: "committed",
        handoffId: "handoff",
        sourceLeg: "leg",
        targetAgentServer: "redirect",
        sourceHeadSeq: end,
      });
      f.append("sessionBound", {
        ...f.binding,
        legId: "target-leg",
        agentServer: "redirect",
        sessionId: "target-session",
      });
      f.append("turnStarted", { turnId: "target-turn" });
      const seq = f.message(
        p.commandId,
        "Try the target",
        "target-turn",
        "start",
        original!.commandId,
      );
      f.append("turnEnded", { turnId: "target-turn", status: "completed" });
      return { commandId: p.commandId, seq };
    });
    await s.retryAfterError();
    expect(s.sessionId).toBe("target-session");
    expect(s.pendingHandoff).toBeNull();
    expect(s.promptError).toBeNull();
    expect(f.methods.sendBlocks).toHaveBeenCalledOnce();
    expect(f.methods.retry).toHaveBeenCalledWith(
      expect.objectContaining({ draftAttemptId: original!.commandId, intent: "restore" }),
    );
    f.repo.dispose();
  });
  it("hydrates historical cross-agent legs before new replay and preserves their turn indexes", async () => {
    const f = ownedSessionFixture();
    const first = { ...f.binding, legId: "old", sessionId: "old-session", agentServer: "source" };
    const time = "2026-07-16T10:00:00Z";
    f.append("legacyLeg", {
      source: first,
      target: f.binding,
      handoffId: "h",
      schemaVersion: 1,
      ordinal: 1,
      createdAt: time,
      events: [
        { eventKind: "user_message", messageId: "old-user", content: [textBlock("First")] },
        { eventKind: "agent_message", messageId: "old-agent", content: [textBlock("Answer")] },
      ],
      turns: [{ startedAt: time, endedAt: time, startIndex: 0, endIndex: 1 }],
    });
    f.append("sessionBound", f.binding);
    f.append("acp", {
      method: "session/update",
      params: sessionNotification("Active agent replay", "session-a"),
    });
    const s = (await f.open())!;
    expect(s.events.map((e) => e.eventKind)).toEqual([
      "user_message",
      "agent_message",
      "handoff",
      "agent_message",
    ]);
    expect(s.turns).toMatchObject([{ startIndex: 0, endIndex: 1 }]);
    expect(s.events[3]).toMatchObject({ content: [textBlock("Active agent replay")] });
    f.repo.dispose();
  });
  it.each(["codex", "poolside"])(
    "publishes the helper's first-prompt fallback title for %s",
    async (agent) => {
      const f = ownedSessionFixture();
      f.binding.agentServer = agent;
      const s = (await f.open())!;
      const seq = f.append("summaryChanged", { changedFields: ["title"], title: "hello world" });
      await s.stream.waitFor(() => s.stream.cursor >= seq);
      expect(s.sessionInfo?.title).toBe("hello world");
      expect(s.agentServer).toBe(agent);
      f.repo.dispose();
    },
  );
});

describe("active turns and deferred work", () => {
  it("preserves model and boolean selections while a suspended session reattaches for concurrent changes", async () => {
    const f = await configFixture([
      {
        id: "model",
        name: "Model",
        type: "select",
        currentValue: "large",
        options: [
          { value: "large", name: "Large" },
          { value: "small", name: "Small" },
        ],
      },
      { id: "thinking", name: "Think", type: "boolean", currentValue: true },
    ]);
    const s = f.session;
    const reply = await f.methods.open.mock.results[0]!.value;
    const idle = f.append("sessionState", { ...reply.state, loadState: "idle" });
    await s.stream.waitFor(() => s.stream.cursor >= idle);
    let resume!: () => void;
    f.methods.open.mockImplementationOnce(async () => {
      await new Promise<void>((r) => {
        resume = r;
      });
      return reply;
    });
    const first = s.setConfigOption("model", "small"),
      second = s.setBooleanConfigOption("thinking", false);
    await vi.waitFor(() => expect(f.methods.open).toHaveBeenCalledTimes(2));
    expect(f.configure).not.toHaveBeenCalled();
    expect(s.configOptions.map((o) => o.currentValue)).toEqual(["large", true]);
    expect(s.pendingConfigOption("model")?.value).toBe("small");
    expect(s.pendingConfigOption("thinking")?.value).toBe("false");
    resume();
    await Promise.all([first, second]);
    expect(s.configOptions.map((o) => o.currentValue)).toEqual(["small", false]);
    expect(s.pendingConfigOption("thinking")).toBeNull();
    expect(f.methods.open).toHaveBeenCalledTimes(2);
    f.repo.dispose();
  });
  it("preserves a warm pane through a refused reload, then displays the helper's restored config", async () => {
    const f = await configFixture([
      { id: "thinking", name: "Think", type: "boolean", currentValue: true },
    ]);
    const s = f.session;
    const seq = f.append("acp", {
      method: "session/update",
      params: sessionNotification("Keep this", "session-a"),
    });
    await s.stream.waitFor(() => s.stream.cursor >= seq);
    f.methods.open.mockRejectedValueOnce(
      new ACPError({ code: -32040, message: "busy", data: { reason: "BUSY" } }),
    );
    expect(await f.repo.reloadLiveSession("session-a", "codex")).toBe(false);
    expect(s.events[0]).toMatchObject({ content: [textBlock("Keep this")] });
    expect(s.historyReloadPending).toBe(true);
    expect(s.configOptions[0]?.currentValue).toBe(true);
    await vi.waitFor(() => expect(s.historyReloadPending).toBe(false), { timeout: 2200 });
    expect(s.events).toHaveLength(1);
    expect(s.configOptions[0]?.currentValue).toBe(true);
    expect(f.configure).not.toHaveBeenCalled();
    f.repo.dispose();
  });
  it("enables restart again after queued work and compaction settle", async () => {
    const f = ownedSessionFixture();
    f.binding.agentServer = "poolside";
    const s = (await f.open())!;
    async function apply(kind: string, data: object) {
      const seq = f.append(kind, data);
      await s.stream.waitFor(() => s.stream.cursor >= seq);
    }
    await apply("acp", {
      method: "_poolside/compaction_update",
      params: { sessionId: s.sessionId, id: "compact", phase: "started" },
    });
    expect(s.compacting).toBe(true);
    expect(f.repo.hasActiveConversationsForAgent("poolside")).toBe(true);
    expect(f.repo.hasActiveConversations).toBe(true);
    await apply("acp", {
      method: "_poolside/compaction_update",
      params: { sessionId: s.sessionId, id: "compact", phase: "completed" },
    });
    expect(f.repo.hasActiveConversations).toBe(false);
    for (const [i, text] of ["one", "two"].entries())
      await apply("queueChanged", {
        action: "added",
        itemId: text,
        commandId: text,
        text,
        revision: i + 1,
      });
    expect(s.queuedPrompts.map((q) => q.text)).toEqual(["one", "two"]);
    expect(f.repo.hasActiveConversations).toBe(true);
    for (const [i, text] of ["one", "two"].entries()) {
      await apply("queueChanged", {
        action: "started",
        itemId: text,
        commandId: text,
        text,
        revision: i + 3,
      });
      await apply("turnStarted", { turnId: text });
      await apply("userMessage", {
        dispatch: "queue",
        turnId: text,
        text,
        commandId: text,
        messageId: text,
        content: [textBlock(text)],
      });
      await apply("turnEnded", { turnId: text, status: "completed" });
    }
    expect(s.events.filter((e) => e.eventKind === "user_message").map((e) => e.content)).toEqual([
      [textBlock("one")],
      [textBlock("two")],
    ]);
    expect(s.queuedPrompts).toEqual([]);
    expect(f.repo.hasActiveConversations).toBe(false);
    expect(f.methods.sendBlocks).not.toHaveBeenCalled();
    f.repo.dispose();
  });
  it("clears an in-flight steer on exit and ignores its late error", async () => {
    const f = ownedSessionFixture();
    const s = (await f.open())!;
    const seq = f.append("turnStarted", { turnId: "source" });
    await s.stream.waitFor(() => s.stream.cursor >= seq);
    const state = vi.spyOn(f.repo.agents, "readOwnedAgentState").mockResolvedValue(undefined);
    let reject!: (e: Error) => void;
    f.methods.sendBlocks.mockReturnValueOnce(
      new Promise((_, no) => {
        reject = no;
      }),
    );
    const action = s.steerPrompt("go");
    await vi.waitFor(() => expect(f.methods.sendBlocks).toHaveBeenCalledOnce());
    expect(s.isPromptActive).toBe(true);
    f.repo.handleAgentServerDidExit("codex", "provider quit");
    expect(s.isPromptActive).toBe(false);
    expect(state).toHaveBeenCalledWith("codex");
    reject(new ACPError({ code: -32603, message: "old reply" }));
    expect(await action).toBeNull();
    expect(s.promptError).toBeNull();
    f.repo.dispose();
  });
});

it("opens a pre-upgrade conversation by its existing nav ID, with its restored config and no synthetic draft", async () => {
  const f = ownedSessionFixture();
  helperJsonrpcCall.mockImplementation(async (method: string) =>
    method === "camber/acpNav/list"
      ? {
          projects: [],
          conversations: [{ id: "old-nav-id", agentServer: "codex", sessionId: "old-provider-id" }],
        }
      : { entry: null },
  );
  const times = "2026-07-16T10:00:00Z";
  f.append("sessionBound", { ...f.binding, sessionId: "old-provider-id" }, "old-nav-id");
  f.append(
    "acp",
    { method: "session/update", params: sessionNotification("Before upgrade", "old-provider-id") },
    "old-nav-id",
  );
  const options = [
    {
      id: "model",
      name: "Model",
      type: "select",
      category: "model",
      options: [{ value: "local", name: "Downloaded model" }],
      currentValue: "local",
    },
    { id: "thinking", type: "boolean", name: "Thinking", currentValue: true },
  ];
  f.append(
    "configState",
    {
      legId: "leg",
      options,
      availableCommands: [],
      modes: { availableModes: [{ name: "Plan", id: "plan" }], currentModeId: "plan" },
    },
    "old-nav-id",
  );
  f.append(
    "importCompleted",
    { legId: "leg", replayCount: 1, historyState: "ready" },
    "old-nav-id",
  );
  const s = await f.repo.loadSessionRecord(
    "old-provider-id",
    "/repo",
    { title: "Existing conversation", updatedAt: times },
    "codex",
  );
  expect(f.methods.open).toHaveBeenCalledExactlyOnceWith({
    conversationId: "old-nav-id",
    intent: "view",
  });
  expect(s?.sessionInfo).toMatchObject({
    sessionId: "old-provider-id",
    title: "Existing conversation",
  });
  expect(s?.events[0]).toMatchObject({ content: [textBlock("Before upgrade")] });
  expect(s?.configOptions).toEqual(options);
  expect(s?.currentModeId).toBe("plan");
  expect(f.methods.sendBlocks).not.toHaveBeenCalled();
  f.repo.dispose();
});

it("keeps steer disabled for an unsupported agent and surfaces provider rejection for a supported one", async () => {
  const f = ownedSessionFixture();
  const s = (await f.open())!;
  const reply = await f.methods.open.mock.results[0]!.value;
  f.append("turnStarted", { turnId: "t" });
  const capabilities = { ...reply.state.capabilities, steer: false };
  let seq = f.append("sessionState", { ...reply.state, capabilities });
  await s.stream.waitFor(() => s.stream.cursor >= seq);
  expect(await s.steerPrompt("go")).toBeNull();
  expect(f.methods.sendBlocks).not.toHaveBeenCalled();
  seq = f.append("sessionState", {
    ...reply.state,
    capabilities: { ...capabilities, steer: true },
  });
  await s.stream.waitFor(() => s.stream.cursor >= seq);
  f.methods.sendBlocks.mockRejectedValueOnce(
    new ACPError({ code: -32040, message: "Unexpected steering outcome: other" }),
  );
  expect(await s.steerPrompt("go")).toBeNull();
  expect(s.promptError?.error.message).toContain("other");
  expect(s.promptError?.prompt).toBe("go");
  expect(f.methods.cancelTurn).not.toHaveBeenCalled();
  f.repo.dispose();
});

it("keeps a changed live model authoritative across a catalog refresh, a config error and a later restore", async () => {
  const id = "downloaded-model";
  const opt = (value: string, choices: string[]) => ({
    type: "select" as const,
    id: "model",
    name: "Model",
    category: "model" as const,
    currentValue: value,
    options: choices.map((v) => ({ name: v, value: v })),
  });
  const f = await configFixture([opt(id, [id, "old"])]);
  const s = f.session;
  const current = async (options: typeof s.configOptions) => {
    const seq = f.append("configState", {
      legId: "leg",
      options,
      modes: null,
      availableCommands: [],
    });
    await s.stream.waitFor(() => s.stream.cursor >= seq);
  };
  const record = vi.spyOn(f.repo.agents, "recordUserConfigSelection");
  f.repo.applyCachedConfigToLocalSessionsForAgent("codex");
  expect(s.configOptions[0]?.currentValue).toBe(id);
  await current([opt("new", ["new"])]);
  expect(s.configOptions[0]?.currentValue).toBe("new");
  expect(f.configure).not.toHaveBeenCalled();
  expect(record).not.toHaveBeenCalled();
  f.configure.mockRejectedValueOnce(new ACPError({ code: -32603, message: "model unavailable" }));
  await s.setConfigOption("model", "old");
  expect(s.pendingConfigOption("model")?.error?.message).toBe("model unavailable");
  expect(s.configOptions[0]?.currentValue).toBe("new");
  await current([]);
  expect(s.configOptions).toEqual([]);
  await current([opt("new", ["new"])]);
  expect(s.configOptions[0]?.currentValue).toBe("new");
  f.repo.dispose();
});

it("keeps an unsent prompt retryable when an idle session cannot reattach", async () => {
  const f = ownedSessionFixture();
  const s = (await f.open())!;
  const result = await f.methods.open.mock.results[0]!.value;
  const idle = f.append("sessionState", { ...result.state, loadState: "idle" });
  await s.stream.waitFor(() => s.stream.cursor >= idle);
  expect(f.methods.open).toHaveBeenCalledTimes(1);
  f.methods.open.mockRejectedValueOnce(new Error("agent down"));
  await f.scope.send("Do not lose this", undefined);
  expect(s.promptError?.prompt).toBe("Do not lose this");
  expect(f.methods.sendBlocks).not.toHaveBeenCalled();
  f.methods.sendBlocks.mockImplementationOnce(async (p) => {
    f.append("turnStarted", { turnId: "retry" });
    const seq = f.message(p.commandId, p.text, "retry");
    f.append("turnEnded", { turnId: "retry", status: "completed" });
    return { commandId: p.commandId, seq };
  });
  await f.scope.retryLastPrompt();
  expect(f.methods.sendBlocks).toHaveBeenCalledExactlyOnceWith(
    expect.objectContaining({ text: "Do not lose this" }),
  );
  expect(f.methods.retry).not.toHaveBeenCalled();
  expect(s.events.filter((e) => e.eventKind === "user_message").map((e) => e.content)).toEqual([
    [textBlock("Do not lose this")],
  ]);
  expect(s.promptError).toBeNull();
  f.repo.dispose();
});

it("refuses a handoff while the source conversation is working or steering", async () => {
  const f = ownedSessionFixture();
  const s = (await f.open())!;
  const stage = vi.spyOn(f.methods, "stageHandoff");
  const seq = f.append("turnStarted", { turnId: "source" });
  await s.stream.waitFor(() => s.stream.cursor >= seq);
  await expect(f.repo.handoffSession("a", "other")).rejects.toThrow("Wait for the current turn");
  let reject!: (error: Error) => void;
  f.methods.sendBlocks.mockReturnValueOnce(
    new Promise((_, no) => {
      reject = no;
    }),
  );
  const steer = s.steerPrompt("change direction");
  await vi.waitFor(() => expect(f.methods.sendBlocks).toHaveBeenCalledOnce());
  const end = f.append("turnEnded", { turnId: "source", status: "completed" });
  await s.stream.waitFor(() => s.stream.cursor >= end);
  await expect(f.repo.handoffSession("a", "other")).rejects.toThrow("Wait for the current turn");
  expect(stage).not.toHaveBeenCalled();
  reject(new ACPError({ code: -32603, message: "rejected" }));
  await steer;
  f.repo.dispose();
});

it("displays native Claude suggestions after loading and resuming a registry alias", async () => {
  const f = ownedSessionFixture();
  f.binding.agentServer = "my-claude";
  const s = (await f.open())!;
  const result = await f.methods.open.mock.results[0]!.value;
  for (const hint of ["Loaded suggestion", "Resumed suggestion"]) {
    if (hint === "Resumed suggestion") {
      const idle = f.append("sessionState", { ...result.state, loadState: "idle" });
      await s.stream.waitFor(() => s.stream.cursor >= idle);
      await s.open();
    }
    const seq = f.append("acp", {
      method: "_claude/sdkMessage",
      params: {
        sessionId: "session-a",
        message: { type: "prompt_suggestion", uuid: hint, suggestion: hint },
      },
    });
    await s.stream.waitFor(() => s.stream.cursor >= seq);
    expect(s.agentServer).toBe("my-claude");
    expect(s.promptSuggestion?.text).toBe(hint);
  }
  expect(f.methods.open).toHaveBeenCalledTimes(2);
  f.repo.dispose();
});
