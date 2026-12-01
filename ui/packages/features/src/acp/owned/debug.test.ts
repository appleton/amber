import type {
  ConversationAgentStateResult,
  ConversationDebugEntry,
  ConversationDebugReadResult,
  ConversationDebugState,
} from "@camber/helperapi/schemas";
import { afterEach, describe, expect, it, vi } from "vitest";
import type { ACPDumpEntry } from "../debugDump";
import { buildTrajectoryRows, scopeTrajectoryToConversation } from "../trajectory";
import { OwnedDebug, type OwnedDebugChange, type OwnedDebugTransport } from "./debug";
import { createOwnedConnectionPoolHandle } from "./debugReady";
import { materializeLocalDebugDump } from "./debugReplay";

const agentServer = "codex";
const conversationId = "conversation:draft";
const sessionId = "session-1";
const target = { agentServer, conversationId };

type WireEntry = ConversationDebugEntry & ACPDumpEntry;

const prompt: WireEntry = {
  _type: "request",
  _direction: "outgoing",
  method: "session/prompt",
  id: 1,
  params: { sessionId, prompt: [{ type: "text", text: "Question" }] },
};

const reply: WireEntry = {
  _type: "response",
  _direction: "incoming",
  method: "session/prompt",
  id: 1,
  params: { stopReason: "end_turn" },
};

function answer(text: string, session = sessionId): WireEntry {
  return {
    _type: "notification",
    _direction: "incoming",
    method: "session/update",
    params: {
      sessionId: session,
      update: { sessionUpdate: "agent_message_chunk", content: { type: "text", text } },
    },
  };
}

function captureState(revision: number, enabled = true, captureId = "capture-1") {
  return { captureId, enabled, revision };
}

function deferred<T>() {
  let resolve!: (value: T) => void;
  const promise = new Promise<T>((done) => {
    resolve = done;
  });
  return { promise, resolve };
}

function fixture(isConversationPersisted?: (conversation: string) => boolean) {
  vi.useFakeTimers();
  let notify: (change: OwnedDebugChange) => void = () => {};
  let reconnect: () => void = () => {};
  const off = vi.fn();
  const offReconnect = vi.fn();
  const transport = {
    setCapture: vi
      .fn<OwnedDebugTransport["setCapture"]>()
      .mockImplementation(async (params) => captureState(1, params.enabled)),
    read: vi.fn<OwnedDebugTransport["read"]>().mockResolvedValue({
      state: captureState(1),
      entries: [],
    }),
    clear: vi.fn<OwnedDebugTransport["clear"]>().mockResolvedValue(captureState(2)),
    restart: vi.fn<OwnedDebugTransport["restart"]>().mockImplementation(async ({ requestId }) => ({
      requestId,
      outcome: "succeeded",
    })),
    onDidChange(listener) {
      notify = listener;
      return off;
    },
    onReconnect(listener) {
      reconnect = listener;
      return offReconnect;
    },
  } satisfies OwnedDebugTransport;

  const loadLocalDump = vi.fn(async (entries: ACPDumpEntry[], agent: string) =>
    materializeLocalDebugDump(entries, agent),
  );
  const reportError = vi.fn();
  const debug = new OwnedDebug({
    transport,
    defaultAgentServer: () => agentServer,
    isConversationPersisted,
    loadLocalDump,
    reportError,
  });
  return {
    debug,
    transport,
    off,
    offReconnect,
    loadLocalDump,
    reportError,
    change: (revision: number, captureId = "capture-1") => notify({ revision, captureId }),
    reconnect: () => reconnect(),
  };
}

afterEach(() => vi.useRealTimers());

describe("OwnedDebug", () => {
  it("keeps an unsaved opt-in local until preparation and follows the bound session", async () => {
    const { debug, transport } = fixture();
    const listener = vi.fn();
    const unsubscribe = debug.capture.subscribe(listener);
    debug.capture.setConversationCollecting(agentServer, conversationId, null, true);
    expect(listener.mock.lastCall?.[0].pendingConversations).toEqual([target]);
    expect(transport.setCapture).not.toHaveBeenCalled();

    await debug.prepareConversation(agentServer, conversationId);
    expect(transport.setCapture).toHaveBeenCalledExactlyOnceWith({ ...target, enabled: true });
    debug.capture.bindConversationSession(agentServer, conversationId, sessionId);
    expect(debug.capture.state()).toEqual({
      collecting: false,
      pendingConversations: [],
      sessions: [{ agentServer, sessionId, collecting: true }],
    });
    debug.capture.resetSessionCollecting(agentServer, sessionId);
    await debug.prepareConversation(agentServer, conversationId);
    expect(transport.setCapture).toHaveBeenLastCalledWith({ ...target, enabled: false });
    expect(debug.capture.isCollecting(agentServer, sessionId)).toBe(false);
    unsubscribe();
    debug.dispose();
  });

  it("cancels an unsaved opt-in before binding and serializes an in-flight disable", async () => {
    const { debug, transport } = fixture();
    debug.capture.setConversationCollecting(agentServer, conversationId, null, true);
    debug.capture.resetConversationCollecting(agentServer, conversationId, null);
    await debug.prepareConversation(agentServer, conversationId);
    expect(transport.setCapture).not.toHaveBeenCalled();

    const enable = deferred<ConversationDebugState>();
    transport.setCapture.mockReturnValueOnce(enable.promise);
    debug.capture.setConversationCollecting(agentServer, conversationId, null, true);
    await Promise.resolve();
    debug.capture.resetConversationCollecting(agentServer, conversationId, null);
    expect(debug.capture.isConversationCollecting(agentServer, conversationId, null)).toBe(false);
    expect(transport.setCapture).toHaveBeenCalledTimes(1);
    enable.resolve(captureState(1));
    await debug.prepareConversation(agentServer, conversationId);
    expect(transport.setCapture.mock.calls.map(([params]) => params.enabled)).toEqual([
      true,
      false,
    ]);
    debug.dispose();
  });

  it("publishes paged bidirectional frames through the synchronous dump and trajectory", async () => {
    const { debug, transport, change } = fixture();
    const entry = answer("Answer");
    transport.read
      .mockResolvedValueOnce({
        state: captureState(4),
        entries: [prompt, entry],
        nextCursor: "next",
      })
      .mockResolvedValueOnce({ state: captureState(4), entries: [reply] });

    debug.capture.setConversationCollecting(agentServer, conversationId, sessionId, true);
    await debug.prepareConversation(agentServer, conversationId);
    change(4);
    change(4, "foreign-capture");
    expect(debug.dumpJSON()).toBe("[]");
    const changed = vi.fn();
    const unsubscribe = debug.subscribeEntries(changed);
    await vi.advanceTimersByTimeAsync(50);

    expect(transport.read.mock.calls).toEqual([
      [{ agentServer, captureId: "capture-1", cursor: undefined }],
      [{ agentServer, captureId: "capture-1", cursor: "next" }],
    ]);
    expect(changed).toHaveBeenCalledExactlyOnceWith(agentServer);
    expect(debug.dumpJSON()).toBe(JSON.stringify([prompt, entry, reply], null, 2));
    const scoped = scopeTrajectoryToConversation(debug.dump(), sessionId);
    expect(buildTrajectoryRows(scoped, { collapse: true }).map((row) => row.title)).toEqual([
      "Prompt",
      "Assistant",
    ]);
    change(4);
    change(5, "foreign-capture");
    await vi.advanceTimersByTimeAsync(50);
    expect(transport.read).toHaveBeenCalledTimes(2);
    unsubscribe();
    debug.dispose();
  });

  it("publishes new frames promptly after an idle capture and bounds reads during a burst", async () => {
    const { debug, transport, change } = fixture();
    debug.capture.setConversationCollecting(agentServer, conversationId, sessionId, true);
    await debug.prepareConversation(agentServer, conversationId);
    await vi.advanceTimersByTimeAsync(100);
    transport.read.mockResolvedValueOnce({ state: captureState(2), entries: [prompt] });
    change(2);
    await vi.advanceTimersByTimeAsync(0);
    expect(debug.dump()).toEqual([prompt]);
    transport.read.mockResolvedValueOnce({
      state: captureState(4),
      entries: [prompt, answer("ok")],
    });
    change(3);
    change(4);
    await vi.advanceTimersByTimeAsync(10);
    expect(transport.read).toHaveBeenCalledTimes(2);
    await vi.advanceTimersByTimeAsync(40);
    expect(transport.read).toHaveBeenCalledTimes(3);
    expect(debug.dump()).toEqual([prompt, answer("ok")]);
    debug.dispose();
  });

  it("refreshes the settled conversation before the next private capture notification", async () => {
    const { debug, transport, change } = fixture();
    debug.capture.setConversationCollecting(agentServer, conversationId, sessionId, true);
    await debug.prepareConversation(agentServer, conversationId);
    await vi.advanceTimersByTimeAsync(50);
    transport.read.mockResolvedValueOnce({ state: captureState(3), entries: [prompt, reply] });
    await debug.refreshAfterTurn(agentServer, "uncaptured");
    expect(transport.read).toHaveBeenCalledTimes(1);
    await debug.refreshAfterTurn(agentServer, conversationId);
    expect(debug.dump()).toEqual([prompt, reply]);
    change(3);
    await vi.advanceTimersByTimeAsync(250);
    expect(transport.read).toHaveBeenCalledTimes(2);
    debug.dispose();
  });

  it("coalesces adjacent reply chunks within a publication and keeps later chunks separate", async () => {
    const { debug, transport, change } = fixture();
    const pair = [
      { ...answer("Hello"), ordinal: 1 },
      { ...answer(" world"), ordinal: 2 },
    ];
    transport.read.mockResolvedValueOnce({ state: captureState(3), entries: pair });
    debug.capture.setConversationCollecting(agentServer, conversationId, sessionId, true);
    await debug.prepareConversation(agentServer, conversationId);
    await vi.advanceTimersByTimeAsync(50);
    expect(debug.dump()).toEqual([answer("Hello world")]);
    transport.read.mockResolvedValueOnce({
      state: captureState(4),
      entries: [...pair, { ...answer("!"), ordinal: 3 }],
    });
    change(4);
    await vi.advanceTimersByTimeAsync(50);
    expect(debug.dump()).toEqual([answer("Hello world"), answer("!")]);
    debug.dispose();
  });

  it("orders overlapping captures once per provider frame and exports only ACP fields", async () => {
    const { debug, transport } = fixture();
    transport.setCapture.mockImplementation(async (p) => captureState(1, true, p.conversationId!));
    transport.read.mockImplementation(async (p) => ({
      state: captureState(1, true, p.captureId!),
      entries:
        p.captureId === "first"
          ? [
              { ...prompt, ordinal: 1 },
              { ...answer("last"), ordinal: 3 },
            ]
          : [
              { ...answer("middle"), ordinal: 2 },
              { ...answer("last"), ordinal: 3 },
            ],
    }));
    for (const id of ["first", "second"]) {
      debug.capture.setConversationCollecting(agentServer, id, sessionId, true);
      await debug.prepareConversation(agentServer, id);
    }
    await vi.advanceTimersByTimeAsync(50);
    expect(debug.dump()).toEqual([prompt, answer("middle"), answer("last")]);
    debug.dispose();
  });

  it("retries an expired page cursor from the beginning without publishing a partial dump", async () => {
    const { debug, transport, reportError } = fixture();
    const replacement = answer("Retained");
    transport.read
      .mockResolvedValueOnce({ state: captureState(2), entries: [prompt], nextCursor: "evicted" })
      .mockRejectedValueOnce(new Error("debug capture cursor expired or invalid"))
      .mockResolvedValueOnce({ state: captureState(3), entries: [replacement] });
    debug.capture.setConversationCollecting(agentServer, conversationId, sessionId, true);
    await debug.prepareConversation(agentServer, conversationId);
    const changed = vi.fn();
    debug.subscribeEntries(changed);
    await vi.advanceTimersByTimeAsync(50);
    expect(changed).toHaveBeenCalledTimes(1);
    expect(debug.dump()).toEqual([replacement]);
    expect(reportError).not.toHaveBeenCalled();
    debug.dispose();
  });

  it("keeps valid pages when frames arrive between reads", async () => {
    const { debug, transport, reportError } = fixture();
    const replacement = answer("New head");
    transport.read
      .mockResolvedValueOnce({ state: captureState(2), entries: [prompt], nextCursor: "next" })
      .mockResolvedValueOnce({ state: captureState(3), entries: [replacement] });
    debug.capture.setConversationCollecting(agentServer, conversationId, sessionId, true);
    await debug.prepareConversation(agentServer, conversationId);
    const changed = vi.fn();
    debug.subscribeEntries(changed);
    await vi.advanceTimersByTimeAsync(50);
    expect(changed).toHaveBeenCalledTimes(1);
    expect(transport.read).toHaveBeenCalledTimes(2);
    expect(debug.dump()).toEqual([prompt, replacement]);
    expect(reportError).not.toHaveBeenCalled();
    debug.dispose();
  });

  it("resumes a multipage capture at the last page boundary and drops evicted entries", async () => {
    const { debug, transport, change } = fixture();
    const frame = (ordinal: number) => ({ ...prompt, ordinal, id: ordinal });
    transport.read
      .mockResolvedValueOnce({ state: captureState(4), entries: [frame(1)], nextCursor: "one" })
      .mockResolvedValueOnce({ state: captureState(4), entries: [frame(2)], nextCursor: "two" })
      .mockResolvedValueOnce({ state: captureState(4), entries: [frame(3)] });
    debug.capture.setConversationCollecting(agentServer, conversationId, sessionId, true);
    await debug.prepareConversation(agentServer, conversationId);
    await vi.advanceTimersByTimeAsync(50);
    transport.read.mockClear();
    transport.read
      .mockResolvedValueOnce({ state: captureState(5), entries: [frame(2)], nextCursor: "two" })
      .mockResolvedValueOnce({ state: captureState(5), entries: [frame(3), frame(4)] });
    change(5);
    await vi.advanceTimersByTimeAsync(50);
    expect(transport.read.mock.calls.map(([p]) => p.cursor)).toEqual([undefined, "two"]);
    expect(debug.dump().map((entry) => entry.id)).toEqual([2, 3, 4]);
    debug.dispose();
  });
  it("clears synchronously and ignores a read already in flight", async () => {
    const { debug, transport } = fixture();
    const page = deferred<ConversationDebugReadResult>();
    transport.read.mockReturnValueOnce(page.promise);
    debug.capture.setConversationCollecting(agentServer, conversationId, sessionId, true);
    await debug.prepareConversation(agentServer, conversationId);
    const dumps: string[] = [];
    debug.subscribeEntries(() => dumps.push(debug.dumpJSON()));
    await vi.advanceTimersByTimeAsync(50);
    debug.clear();
    expect(debug.dumpJSON()).toBe("[]");
    page.resolve({ state: captureState(1), entries: [prompt] });
    await vi.advanceTimersByTimeAsync(0);
    expect(transport.clear).toHaveBeenCalledExactlyOnceWith({
      agentServer,
      captureId: "capture-1",
    });
    expect(dumps).toEqual(["[]"]);
    debug.dispose();
  });

  it("rearms a persisted draft after reconnect and releases listeners on dispose", async () => {
    const { debug, transport, off, offReconnect, reconnect, change } = fixture();
    debug.capture.setConversationCollecting(agentServer, conversationId, null, true);
    await debug.prepareConversation(agentServer, conversationId);
    transport.setCapture.mockResolvedValueOnce(captureState(1, true, "capture-2"));
    transport.read.mockResolvedValueOnce({
      state: captureState(1, true, "capture-2"),
      entries: [prompt],
    });
    reconnect();
    await vi.advanceTimersByTimeAsync(50);
    expect(transport.setCapture).toHaveBeenCalledTimes(2);
    expect(debug.dump()).toEqual([prompt]);
    expect(transport.read).toHaveBeenCalledExactlyOnceWith({
      agentServer,
      captureId: "capture-2",
      cursor: undefined,
    });

    debug.dispose();
    expect(off).toHaveBeenCalledTimes(1);
    expect(offReconnect).toHaveBeenCalledTimes(1);
    change(2, "capture-2");
    await vi.advanceTimersByTimeAsync(50);
    expect(transport.read).toHaveBeenCalledTimes(1);
  });

  it("keeps imported dumps under the selected agent and clears only the default agent", async () => {
    const { debug, loadLocalDump } = fixture();
    const entries = [prompt, answer("hello")];
    await debug.load(entries, "selected-agent");
    expect(loadLocalDump).toHaveBeenCalledWith(entries, "selected-agent");
    expect(debug.dumpJSON("selected-agent")).toBe(JSON.stringify(entries, null, 2));
    await debug.load(JSON.stringify([prompt]));
    expect(loadLocalDump).toHaveBeenCalledWith([prompt], agentServer);
    debug.clear();
    expect(debug.dump()).toEqual([]);
    expect(debug.dump("selected-agent")).toEqual(entries);
    debug.dispose();
  });

  it("loads locally without touching live history or sending a helper request", async () => {
    const { debug, transport, loadLocalDump } = fixture((id) => id === conversationId);
    const live = materializeLocalDebugDump([prompt, answer("Live")], agentServer);
    const expected = structuredClone(live);
    const imported = [prompt, answer("Offline")];
    await debug.load(JSON.stringify(imported));
    expect(loadLocalDump).toHaveBeenCalledExactlyOnceWith(imported, agentServer);
    const local = await loadLocalDump.mock.results[0].value;
    expect(local.sessionInfo.readOnly).toBe(true);
    expect(local.conversationId).not.toBe(live.conversationId);
    expect(local.events).toHaveLength(2);
    expect(live).toEqual(expected);
    expect(transport.setCapture).not.toHaveBeenCalled();
    expect(transport.read).not.toHaveBeenCalled();
    expect(transport.clear).not.toHaveBeenCalled();
    expect(transport.restart).not.toHaveBeenCalled();
    expect(debug.dumpJSON()).toBe(JSON.stringify(imported, null, 2));
    await expect(debug.load("{}")).rejects.toThrow("ACP dump must be a JSON array");
    expect(debug.dump()).toEqual(imported);
    debug.capture.setConversationCollecting(agentServer, local.conversationId, sessionId, true);
    expect(
      debug.capture.isConversationCollecting(agentServer, local.conversationId, sessionId),
    ).toBe(false);
    expect(transport.setCapture).not.toHaveBeenCalled();
    debug.dispose();
  });

  it("uses a new typed restart request ID and surfaces helper operation failure", async () => {
    const { debug, transport } = fixture();
    await debug.restartServer();
    transport.restart.mockResolvedValueOnce({
      requestId: "failed",
      outcome: "failed",
      error: { code: -1, message: "Agent is busy" },
    });
    await expect(debug.restartServer(agentServer)).rejects.toThrow("Agent is busy");
    const requests = transport.restart.mock.calls.map(([request]) => request);
    expect(requests.map((request) => request.agentServer)).toEqual([agentServer, agentServer]);
    expect(new Set(requests.map((request) => request.requestId)).size).toBe(2);
    debug.dispose();
  });
});

it("protects an imported preview from live session aliases and resolves only matched dump cards", () => {
  const permission = (id: number): ACPDumpEntry => ({
    _direction: "incoming",
    _type: "request",
    method: "session/request_permission",
    id,
    params: { sessionId, toolCall: { toolCallId: `tool-${id}` }, options: [] },
  });
  const updateWithoutType = { ...answer("Local") };
  delete (updateWithoutType as Partial<ACPDumpEntry>)._type;
  const entries: ACPDumpEntry[] = [
    prompt,
    updateWithoutType,
    answer("Foreign", "another-session"),
    permission(1),
    permission(2),
    { _direction: "outgoing", _type: "response", method: "session/request_permission", id: 1 },
  ];
  const preview = materializeLocalDebugDump(entries, agentServer);
  expect(preview.sessionId).toBe(sessionId);
  expect(preview.sessionInfo.readOnly).toBe(true);
  expect(preview.events).toMatchObject([
    { eventKind: "user_message", content: [{ type: "text", text: "Question" }] },
    { eventKind: "agent_message", content: [{ type: "text", text: "Local" }] },
  ]);
  expect(preview.pendingPermissionRequests).toMatchObject([{ toolCall: { toolCallId: "tool-2" } }]);
  expect(preview.pendingPermissionRequests[0].toolCall).not.toBe(
    (entries[4].params as { toolCall: unknown }).toolCall,
  );
});

it("shares helper readiness in flight and checks again after a later agent change", async () => {
  const { debug } = fixture();
  const response = (readiness: ConversationAgentStateResult["readiness"]) => ({
    agentServer,
    revision: 0,
    readiness,
    capabilities: { steer: false, mcp: false, delete: false, rename: false, goal: false },
    availableCommands: [],
    options: [],
    authMethods: [],
    modes: null,
  });
  const requests = {
    state: vi.fn().mockResolvedValueOnce(response("idle")).mockResolvedValueOnce(response("ready")),
    refresh: vi.fn().mockResolvedValue(response("ready")),
  };
  const handle = createOwnedConnectionPoolHandle(debug, requests);
  expect(handle.debug).toBe(debug);
  const pending = handle.ensureReady(agentServer);
  expect(handle.ensureReady(agentServer)).toBe(pending);
  await pending;
  await handle.ensureReady(agentServer);
  expect(requests.state).toHaveBeenCalledTimes(2);
  expect(requests.refresh).toHaveBeenCalledExactlyOnceWith({ agentServer });
  debug.dispose();
});
