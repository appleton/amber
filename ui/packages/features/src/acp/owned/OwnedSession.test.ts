import { describe, expect, it } from "vitest";
import { OwnedSession, type OwnedTransport } from "./OwnedSession.svelte";
import type {
  Ack,
  ACPApproval,
  Cancel,
  Delivery,
  Event,
  Payloads,
  Respond,
  Send,
  Subscribe,
  Subscription,
} from "./wire";
import { decodeEvent } from "./wire";

const CONVERSATION = "demo";
const TURN = `${CONVERSATION}/cmd-1`;

class FakeTransport implements OwnedTransport {
  log: Event[] = [];
  subscribeCalls: Subscribe[] = [];
  unsubscribed: string[] = [];
  sent: Send[] = [];
  cancels: Cancel[] = [];
  responds: Respond[] = [];
  listeners = new Set<(delivery: Delivery) => void>();
  nextAck: (() => Promise<Ack>) | null = null;
  /** Limits how many backlog events the subscribe reply carries. */
  pageSize = 128;
  /** Replaces the subscribe reply, e.g. to inject a corrupt or gapped page. */
  replyOverride: ((params: Subscribe, honest: Subscription) => Subscription) | null = null;
  reconnectListeners = new Set<() => void>();

  append<K extends keyof Payloads>(kind: K, data: Payloads[K]): Event {
    const event = {
      conversationId: CONVERSATION,
      seq: this.log.length + 1,
      at: `2026-11-29T12:00:${String(this.log.length).padStart(2, "0")}Z`,
      kind,
      data,
    } as Event;
    this.log.push(event);
    return event;
  }

  deliver(subscriptionId: string, event: Event): void {
    for (const listener of this.listeners) listener({ subscriptionId, event });
  }

  get currentSubscription(): string {
    return this.subscribeCalls.at(-1)!.subscriptionId;
  }

  async subscribe(params: Subscribe): Promise<Subscription> {
    this.subscribeCalls.push(params);
    if (params.afterSeq > this.log.length) {
      throw Object.assign(new Error("cursor ahead"), {
        code: -32040,
        data: { reason: "CURSOR_AHEAD" },
      });
    }
    const backlog = this.log.filter((e) => e.seq > params.afterSeq).slice(0, this.pageSize);
    const honest = {
      subscriptionId: params.subscriptionId,
      headSeq: this.log.length,
      events: backlog,
    };
    return this.replyOverride ? this.replyOverride(params, honest) : honest;
  }
  onReconnect(listener: () => void): () => void {
    this.reconnectListeners.add(listener);
    return () => this.reconnectListeners.delete(listener);
  }
  reconnect(): void {
    for (const listener of this.reconnectListeners) listener();
  }
  async unsubscribe(params: { subscriptionId: string }): Promise<unknown> {
    this.unsubscribed.push(params.subscriptionId);
    return {};
  }
  async send(params: Send): Promise<Ack> {
    this.sent.push(params);
    return this.ack(params.commandId);
  }
  async cancel(params: Cancel): Promise<Ack> {
    this.cancels.push(params);
    return this.ack(params.commandId);
  }
  async respond(params: Respond): Promise<Ack> {
    this.responds.push(params);
    return this.ack(params.commandId);
  }
  onEvent(listener: (delivery: Delivery) => void): () => void {
    this.listeners.add(listener);
    return () => this.listeners.delete(listener);
  }

  private ack(commandId: string): Promise<Ack> {
    if (this.nextAck) {
      const next = this.nextAck;
      this.nextAck = null;
      return next();
    }
    return Promise.resolve({ commandId, seq: this.log.length + 1 });
  }
}

function ids(): () => string {
  let n = 0;
  return () => `id-${++n}`;
}

function agentChunk(text: string): Payloads["acp"] {
  return {
    jsonrpc: "2.0",
    method: "session/update",
    params: {
      sessionId: "agent-42",
      update: { sessionUpdate: "agent_message_chunk", content: { type: "text", text } },
    },
  };
}

function seedExchange(t: FakeTransport): void {
  t.append("turnStarted", { turnId: TURN });
  t.append("userMessage", { turnId: TURN, commandId: "cmd-1", text: "hi", dispatch: "start" });
  t.append("acp", agentChunk("Hel"));
  t.append("acp", agentChunk("lo"));
  t.append("turnEnded", { turnId: TURN, status: "completed" });
}

function texts(session: OwnedSession): string[] {
  return session.events.map((event) =>
    "content" in event && Array.isArray(event.content)
      ? `${event.eventKind}:${event.content.map((c) => ("text" in c ? c.text : "")).join("")}`
      : event.eventKind,
  );
}

const tick = () => new Promise((resolve) => setTimeout(resolve, 0));

describe("OwnedSession", () => {
  it("replays history from zero through the materializer", async () => {
    const t = new FakeTransport();
    seedExchange(t);
    const session = new OwnedSession(CONVERSATION, t, { newId: ids() });
    await session.resubscribe();

    expect(t.subscribeCalls[0]).toMatchObject({ conversationId: CONVERSATION, afterSeq: 0 });
    expect(session.status).toBe("live");
    expect(session.cursor).toBe(5);
    expect(texts(session)).toEqual(["user_message:hi", "agent_message:Hello"]);
    expect(session.events[0]).toMatchObject({ messageId: "cmd-1" });
    expect(session.turns).toHaveLength(1);
    expect(session.activeTurnId).toBeNull();
  });

  it("applies live deliveries and ignores duplicates and retired subscriptions", async () => {
    const t = new FakeTransport();
    seedExchange(t);
    const session = new OwnedSession(CONVERSATION, t, { newId: ids() });
    await session.resubscribe();
    const sid = t.currentSubscription;

    const turn2 = `${CONVERSATION}/cmd-2`;
    t.deliver(sid, t.append("turnStarted", { turnId: turn2 }));
    t.deliver(
      sid,
      t.append("userMessage", {
        turnId: turn2,
        commandId: "cmd-2",
        text: "again",
        dispatch: "start",
      }),
    );
    const chunk = t.append("acp", agentChunk("Sure"));
    t.deliver(sid, chunk);
    t.deliver(sid, chunk); // duplicate
    t.deliver(sid, t.log[2]!); // old event
    t.deliver("retired", t.append("acp", agentChunk("!")));

    expect(session.cursor).toBe(8);
    expect(session.activeTurnId).toBe(turn2);
    expect(texts(session)).toEqual([
      "user_message:hi",
      "agent_message:Hello",
      "user_message:again",
      "agent_message:Sure",
    ]);
  });

  it("resubscribes from the cursor on a gap", async () => {
    const t = new FakeTransport();
    seedExchange(t);
    const session = new OwnedSession(CONVERSATION, t, { newId: ids() });
    await session.resubscribe();
    const first = t.currentSubscription;

    t.append("turnStarted", { turnId: `${CONVERSATION}/cmd-2` });
    t.append("userMessage", {
      turnId: `${CONVERSATION}/cmd-2`,
      commandId: "cmd-2",
      text: "more",
      dispatch: "start",
    });
    const missedThenSeen = t.append("acp", agentChunk("ok"));
    t.deliver(first, missedThenSeen); // seq 8 while cursor is 5
    await tick();

    expect(t.subscribeCalls).toHaveLength(2);
    expect(t.subscribeCalls[1]).toMatchObject({ afterSeq: 5 });
    expect(t.subscribeCalls[1]!.subscriptionId).not.toBe(first);
    expect(t.unsubscribed).toContain(first);
    expect(session.cursor).toBe(8);
    expect(texts(session)).toEqual([
      "user_message:hi",
      "agent_message:Hello",
      "user_message:more",
      "agent_message:ok",
    ]);
  });

  it("keeps a sent prompt pending until its userMessage arrives, with no optimistic append", async () => {
    const t = new FakeTransport();
    seedExchange(t);
    const session = new OwnedSession(CONVERSATION, t, { newId: ids() });
    await session.resubscribe();
    const sid = t.currentSubscription;

    const commandId = session.sendPrompt("next");
    expect(t.sent[0]).toMatchObject({ commandId, dispatch: "start", text: "next" });
    expect(session.commands).toMatchObject([{ commandId, state: "sending" }]);
    await tick();
    expect(session.commands).toMatchObject([{ commandId, state: "acked", ackSeq: 6 }]);
    expect(texts(session)).toHaveLength(2);

    const turn = `${CONVERSATION}/${commandId}`;
    t.append("turnStarted", { turnId: turn });
    t.deliver(sid, t.log[5]!);
    t.deliver(
      sid,
      t.append("userMessage", { turnId: turn, commandId, text: "next", dispatch: "start" }),
    );
    expect(session.commands).toEqual([]);
    expect(texts(session).at(-1)).toBe("user_message:next");
  });

  it("marks a lost reply uncertain and retries with the same commandId", async () => {
    const t = new FakeTransport();
    const session = new OwnedSession(CONVERSATION, t, { newId: ids() });
    await session.resubscribe();

    t.nextAck = () => Promise.reject(new Error("connection lost"));
    const commandId = session.sendPrompt("hello");
    await tick();
    expect(session.commands).toMatchObject([{ commandId, state: "uncertain" }]);

    session.retry(commandId);
    await tick();
    expect(t.sent.map((s) => s.commandId)).toEqual([commandId, commandId]);
    expect(session.commands).toMatchObject([{ commandId, state: "acked" }]);
  });

  it("tracks approvals from request to resolution", async () => {
    const t = new FakeTransport();
    t.append("turnStarted", { turnId: TURN });
    const approval: ACPApproval = {
      agentServer: "claude-acp",
      sessionId: "agent-42",
      kind: "permission",
      id: "tool-1",
      permission: {
        toolCall: { toolCallId: "tool-1", title: "Run ls" },
        options: [{ optionId: "allow", name: "Allow", kind: "allow_once" }],
      },
    };
    const requested = t.append("approvalRequested", { approval });
    const session = new OwnedSession(CONVERSATION, t, { newId: ids() });
    await session.resubscribe();
    const sid = t.currentSubscription;

    expect(session.approvals).toEqual([{ requestSeq: requested.seq, approval }]);

    const commandId = session.respond(requested.seq, { optionId: "allow" });
    expect(t.responds[0]).toEqual({
      conversationId: CONVERSATION,
      commandId,
      requestSeq: requested.seq,
      answer: {
        agentServer: "claude-acp",
        sessionId: "agent-42",
        kind: "permission",
        id: "tool-1",
        optionId: "allow",
      },
    });
    await tick();
    expect(session.approvals).toHaveLength(1);

    t.deliver(sid, t.append("approvalResolved", { requestSeq: requested.seq, reason: "answered" }));
    expect(session.approvals).toEqual([]);
    expect(session.commands).toEqual([]);
  });

  it("tracks the queue and cancels the active turn", async () => {
    const t = new FakeTransport();
    t.append("turnStarted", { turnId: TURN });
    t.append("userMessage", { turnId: TURN, commandId: "cmd-1", text: "hi", dispatch: "start" });
    t.append("queueChanged", { commandId: "cmd-q", text: "later", action: "added" });
    const session = new OwnedSession(CONVERSATION, t, { newId: ids() });
    await session.resubscribe();
    const sid = t.currentSubscription;
    expect(session.queue).toEqual([{ commandId: "cmd-q", text: "later" }]);

    session.cancelTurn();
    expect(t.cancels[0]).toMatchObject({ turnId: TURN });
    t.deliver(sid, t.append("cancelRequested", { turnId: TURN }));
    expect(session.cancelRequested).toBe(true);
    t.deliver(sid, t.append("turnEnded", { turnId: TURN, status: "cancelled" }));
    t.deliver(
      sid,
      t.append("queueChanged", { commandId: "cmd-q", text: "later", action: "started" }),
    );
    expect(session.activeTurnId).toBeNull();
    expect(session.turns[0]).toMatchObject({ interrupted: true });
    expect(session.queue).toEqual([]);
  });

  it("advances past unknown kinds and stops after close", async () => {
    const t = new FakeTransport();
    t.log.push({
      conversationId: CONVERSATION,
      seq: 1,
      at: "2026-11-29T12:00:00Z",
      kind: "futureThing",
      data: {},
    } as unknown as Event);
    const session = new OwnedSession(CONVERSATION, t, { newId: ids() });
    await session.resubscribe();
    expect(session.cursor).toBe(1);

    const sid = t.currentSubscription;
    session.close();
    t.deliver(sid, t.append("acp", agentChunk("late")));
    expect(session.cursor).toBe(1);
    expect(t.unsubscribed).toContain(sid);
  });

  describe("decodeEvent", () => {
    const envelope = (kind: string, data: unknown, over: Record<string, unknown> = {}) => ({
      conversationId: CONVERSATION,
      seq: 1,
      at: "2026-11-29T12:00:00Z",
      kind,
      data,
      ...over,
    });
    const status = (raw: unknown, expected?: string) => decodeEvent(raw, expected).status;

    it.each([
      ["acp standard update", "acp", agentChunk("x")],
      [
        "acp unknown update variant",
        "acp",
        {
          jsonrpc: "2.0",
          method: "session/update",
          params: { sessionId: "s", update: { sessionUpdate: "future_variant", extra: 1 } },
        },
      ],
      [
        "acp extension method with arbitrary params",
        "acp",
        { jsonrpc: "2.0", method: "_claude/sdkMessage", params: { sessionId: "s", message: 1 } },
      ],
      ["userMessage", "userMessage", { turnId: "t", commandId: "c", text: "", dispatch: "queue" }],
      ["turnStarted", "turnStarted", { turnId: "t" }],
      ["cancelRequested", "cancelRequested", { turnId: "t" }],
      ["turnEnded with detail", "turnEnded", { turnId: "t", status: "failed", detail: "boom" }],
      [
        "approvalRequested",
        "approvalRequested",
        { approval: { agentServer: "a", sessionId: "s", kind: "permission", id: "i" } },
      ],
      ["approvalResolved", "approvalResolved", { requestSeq: 3, reason: "replaced" }],
      ["queueChanged", "queueChanged", { commandId: "c", text: "t", action: "dropped" }],
    ])("accepts a valid %s as known", (_name, kind, data) => {
      expect(status(envelope(kind, data), CONVERSATION)).toBe("known");
    });

    it.each([
      ["future kind", "futureThing", {}],
      ["future kind with null data", "futureThing", null],
      ["inherited object key", "toString", {}],
    ])("treats a %s with a valid envelope as unknown, not malformed", (_n, kind, data) => {
      expect(status(envelope(kind, data))).toBe("unknown");
    });

    it.each([
      ["non-object", 42],
      ["null", null],
      ["array", []],
      ["missing seq", { ...envelope("turnStarted", { turnId: "t" }), seq: undefined }],
      ["zero seq", envelope("turnStarted", { turnId: "t" }, { seq: 0 })],
      ["fractional seq", envelope("turnStarted", { turnId: "t" }, { seq: 1.5 })],
      ["string seq", envelope("turnStarted", { turnId: "t" }, { seq: "1" })],
      ["unsafe seq", envelope("turnStarted", { turnId: "t" }, { seq: 2 ** 53 })],
      ["missing conversationId", envelope("turnStarted", { turnId: "t" }, { conversationId: "" })],
      ["missing at", envelope("turnStarted", { turnId: "t" }, { at: undefined })],
      ["missing kind", envelope("", { turnId: "t" })],
    ])("rejects an invalid envelope: %s", (_name, raw) => {
      expect(status(raw)).toBe("malformed");
    });

    it.each([
      ["acp without method", "acp", { params: {} }],
      ["acp with array params", "acp", { method: "session/update", params: [] }],
      ["session/update without update", "acp", { method: "session/update", params: {} }],
      [
        "session/update with non-string discriminator",
        "acp",
        { method: "session/update", params: { update: { sessionUpdate: 3 } } },
      ],
      ["acp with null data", "acp", null],
      [
        "userMessage with unknown dispatch",
        "userMessage",
        { turnId: "t", commandId: "c", text: "x", dispatch: "shout" },
      ],
      [
        "userMessage without commandId",
        "userMessage",
        { turnId: "t", text: "x", dispatch: "start" },
      ],
      [
        "userMessage with non-string text",
        "userMessage",
        { turnId: "t", commandId: "c", text: 1, dispatch: "start" },
      ],
      ["turnStarted with empty turnId", "turnStarted", { turnId: "" }],
      ["turnEnded with unknown status", "turnEnded", { turnId: "t", status: "bogus" }],
      [
        "turnEnded with non-string detail",
        "turnEnded",
        { turnId: "t", status: "failed", detail: 1 },
      ],
      [
        "approvalRequested without approval id",
        "approvalRequested",
        { approval: { agentServer: "a", sessionId: "s", kind: "permission" } },
      ],
      [
        "approvalResolved with fractional requestSeq",
        "approvalResolved",
        { requestSeq: 1.5, reason: "answered" },
      ],
      [
        "approvalResolved with zero requestSeq",
        "approvalResolved",
        { requestSeq: 0, reason: "answered" },
      ],
      [
        "approvalResolved with unknown reason",
        "approvalResolved",
        { requestSeq: 1, reason: "meh" },
      ],
      [
        "queueChanged with unknown action",
        "queueChanged",
        { commandId: "c", text: "t", action: "teleported" },
      ],
    ])("rejects a known kind with an invalid payload: %s", (_name, kind, data) => {
      expect(status(envelope(kind, data))).toBe("malformed");
    });

    it("rejects an event from another conversation and reports its seq", () => {
      const result = decodeEvent(envelope("turnStarted", { turnId: "t" }, { seq: 7 }), "other");
      expect(result).toMatchObject({ status: "malformed", seq: 7 });
    });
  });

  describe("history validation", () => {
    function corruptFinalRow(t: FakeTransport): void {
      seedExchange(t); // seq 1-5
      t.log[4] = { ...t.log[4]!, data: { turnId: TURN, status: "bogus" } } as unknown as Event;
    }

    it("stops at the preceding seq with an error when the final row is corrupt and nothing follows", async () => {
      const t = new FakeTransport();
      corruptFinalRow(t);
      const session = new OwnedSession(CONVERSATION, t, { newId: ids() });
      await session.resubscribe();
      await tick();

      expect(session.status).toBe("error");
      expect(session.cursor).toBe(4);
      expect(session.historyError).toMatchObject({
        conversationId: CONVERSATION,
        seq: 5,
        kind: "invalid",
      });
      expect(session.error).toContain("seq 5");
      expect(session.activeTurnId).toBe(TURN); // the corrupt turnEnded was not applied
      expect(texts(session)).toEqual(["user_message:hi", "agent_message:Hello"]);
      // One fresh page was tried, then it stopped for good.
      expect(t.subscribeCalls.map((c) => c.afterSeq)).toEqual([0, 4]);
      expect(t.unsubscribed).toContain(t.currentSubscription);
    });

    it("recovers when the refetched page is clean", async () => {
      const t = new FakeTransport();
      seedExchange(t);
      let first = true;
      t.replyOverride = (_p, honest) => {
        if (!first) return honest;
        first = false;
        const events = honest.events.map((e) =>
          e.seq === 3 ? ({ ...e, data: { method: 1 } } as unknown as Event) : e,
        );
        return { ...honest, events };
      };
      const session = new OwnedSession(CONVERSATION, t, { newId: ids() });
      await session.resubscribe();
      await tick();

      expect(session.status).toBe("live");
      expect(session.historyError).toBeNull();
      expect(session.cursor).toBe(5);
      expect(texts(session)).toEqual(["user_message:hi", "agent_message:Hello"]);
    });

    it("advances past unknown kinds and unknown well-formed ACP variants", async () => {
      const t = new FakeTransport();
      t.append("turnStarted", { turnId: TURN });
      t.append("acp", {
        jsonrpc: "2.0",
        method: "session/update",
        params: { sessionId: "s", update: { sessionUpdate: "from_the_future", x: [1] } },
      });
      t.append("acp", { jsonrpc: "2.0", method: "_vendor/extension", params: { anything: true } });
      t.log.push({
        conversationId: CONVERSATION,
        seq: 4,
        at: "2026-11-29T12:00:09Z",
        kind: "futureKind",
        data: "opaque",
      } as unknown as Event);
      t.append("acp", agentChunk("after"));
      const session = new OwnedSession(CONVERSATION, t, { newId: ids() });
      await session.resubscribe();
      await tick();

      expect(session.historyError).toBeNull();
      expect(session.cursor).toBe(5);
      expect(texts(session)).toEqual(["agent_message:after"]);
    });

    it("rejects a live delivery from another conversation without applying it", async () => {
      const t = new FakeTransport();
      seedExchange(t);
      const session = new OwnedSession(CONVERSATION, t, { newId: ids() });
      await session.resubscribe();
      const sid = t.currentSubscription;

      t.deliver(sid, {
        conversationId: "someone-else",
        seq: 6,
        at: "2026-11-29T12:01:00Z",
        kind: "acp",
        data: agentChunk("leak"),
      } as Event);
      await tick();

      expect(session.cursor).toBe(5);
      expect(texts(session)).toEqual(["user_message:hi", "agent_message:Hello"]);
      // Refetched once (clean page, nothing new), so the view is still healthy.
      expect(t.subscribeCalls).toHaveLength(2);
      expect(session.historyError).toBeNull();
    });

    it("fails permanently on persistently wrong-conversation rows", async () => {
      const t = new FakeTransport();
      seedExchange(t);
      t.log[4] = { ...t.log[4]!, conversationId: "other" } as Event;
      const session = new OwnedSession(CONVERSATION, t, { newId: ids() });
      await session.resubscribe();
      await tick();
      expect(session.historyError).toMatchObject({ seq: 5 });
      expect(session.cursor).toBe(4);
    });

    it("bounds gap refetches instead of looping forever", async () => {
      const t = new FakeTransport();
      seedExchange(t);
      const session = new OwnedSession(CONVERSATION, t, { newId: ids() });
      await session.resubscribe();
      // From here the server only ever returns a page that skips seq 6.
      t.append("acp", agentChunk("six"));
      t.append("acp", agentChunk("seven"));
      t.replyOverride = (_p, honest) => ({
        ...honest,
        events: honest.events.filter((e) => e.seq > 6),
      });
      t.deliver(t.currentSubscription, t.log[6]!);
      await tick();
      await tick();

      expect(session.historyError).toMatchObject({ kind: "gap", seq: 6 });
      expect(session.status).toBe("error");
      expect(session.cursor).toBe(5);
      // Initial subscribe + the gap's three refetches.
      expect(t.subscribeCalls).toHaveLength(1 + 3);
    });

    it("resets the retry budget once the cursor makes progress", async () => {
      const t = new FakeTransport();
      seedExchange(t);
      const session = new OwnedSession(CONVERSATION, t, { newId: ids() });
      await session.resubscribe();
      for (let round = 0; round < 3; round++) {
        const base = t.log.length;
        t.append("acp", agentChunk(`a${round}`));
        t.append("acp", agentChunk(`b${round}`));
        // seq base+2 arrives first: one gap, healed by the refetch.
        t.deliver(t.currentSubscription, t.log[base + 1]!);
        await tick();
        expect(session.historyError).toBeNull();
        expect(session.cursor).toBe(base + 2);
      }
    });

    it("drops duplicates inside a page and across the reply boundary", async () => {
      const t = new FakeTransport();
      seedExchange(t);
      t.replyOverride = (_p, honest) => ({
        ...honest,
        events: [...honest.events, honest.events[3]!, honest.events[4]!, honest.events[0]!],
      });
      const session = new OwnedSession(CONVERSATION, t, { newId: ids() });
      await session.resubscribe();
      expect(session.historyError).toBeNull();
      expect(session.cursor).toBe(5);
      expect(texts(session)).toEqual(["user_message:hi", "agent_message:Hello"]);
      expect(session.turns).toHaveLength(1);
    });

    it("applies none of a bad row: a dangling approvalResolved leaves cards, queue and cursor untouched", async () => {
      const t = new FakeTransport();
      t.append("turnStarted", { turnId: TURN });
      t.append("queueChanged", { commandId: "q1", text: "later", action: "added" });
      const approval: ACPApproval = {
        agentServer: "a",
        sessionId: "s",
        kind: "permission",
        id: "p",
      };
      const requested = t.append("approvalRequested", { approval });
      t.append("approvalResolved", { requestSeq: 999, reason: "answered" }); // never requested
      t.append("acp", agentChunk("unreached"));
      const session = new OwnedSession(CONVERSATION, t, { newId: ids() });
      await session.resubscribe();
      await tick();

      expect(session.historyError).toMatchObject({ seq: 4, kind: "invalid" });
      expect(session.cursor).toBe(3);
      expect(session.approvals).toEqual([{ requestSeq: requested.seq, approval }]);
      expect(session.queue).toEqual([{ commandId: "q1", text: "later" }]);
      expect(session.events).toEqual([]);
    });

    it("publishes the valid prefix of a batch that ends in a bad row", async () => {
      const t = new FakeTransport();
      t.append("turnStarted", { turnId: TURN });
      t.append("userMessage", { turnId: TURN, commandId: "cmd-1", text: "hi", dispatch: "start" });
      t.append("acp", agentChunk("partial"));
      t.log.push({
        ...t.log[2]!,
        seq: 4,
        kind: "queueChanged",
        data: { commandId: "q" },
      } as unknown as Event);
      t.append("acp", agentChunk("never"));
      const session = new OwnedSession(CONVERSATION, t, { newId: ids() });
      await session.resubscribe();
      await tick();
      expect(session.cursor).toBe(3);
      expect(texts(session)).toEqual(["user_message:hi", "agent_message:partial"]);
      expect(session.queue).toEqual([]);
    });

    it("treats a structurally bad subscribe reply as an unusable page", async () => {
      const t = new FakeTransport();
      seedExchange(t);
      t.replyOverride = (p) => ({ subscriptionId: "not-mine", headSeq: p.afterSeq, events: [] });
      const session = new OwnedSession(CONVERSATION, t, { newId: ids() });
      await session.resubscribe();
      await tick();
      expect(session.historyError).toMatchObject({ kind: "invalid", seq: 1 });
      expect(session.cursor).toBe(0);
    });

    it("disables writes on a stopped view, and a reconnect does not revive it", async () => {
      const t = new FakeTransport();
      corruptFinalRow(t);
      const session = new OwnedSession(CONVERSATION, t, { newId: ids() });
      await session.resubscribe();
      await tick();
      expect(session.writable).toBe(false);

      const commandId = session.sendPrompt("hello?");
      expect(session.cancelTurn()).not.toBeNull(); // turn still looks active
      expect(t.sent).toEqual([]);
      expect(t.cancels).toEqual([]);
      expect(session.commands.find((c) => c.commandId === commandId)).toMatchObject({
        state: "failed",
        attempts: 0,
      });

      const calls = t.subscribeCalls.length;
      t.reconnect();
      await tick();
      expect(t.subscribeCalls).toHaveLength(calls);
      expect(session.status).toBe("error");
    });

    it("rebuilds from zero on reload() once the log is repaired", async () => {
      const t = new FakeTransport();
      corruptFinalRow(t);
      const session = new OwnedSession(CONVERSATION, t, { newId: ids() });
      await session.resubscribe();
      await tick();
      expect(session.historyError).not.toBeNull();

      t.log[4] = { ...t.log[4]!, data: { turnId: TURN, status: "completed" } } as Event;
      session.reload();
      await tick();

      expect(t.subscribeCalls.at(-1)).toMatchObject({ afterSeq: 0 });
      expect(session.historyError).toBeNull();
      expect(session.writable).toBe(true);
      expect(session.status).toBe("live");
      expect(session.cursor).toBe(5);
      expect(session.activeTurnId).toBeNull();
      expect(texts(session)).toEqual(["user_message:hi", "agent_message:Hello"]);
    });

    it("replays from zero when the server reports the cursor ahead of its store", async () => {
      const t = new FakeTransport();
      seedExchange(t);
      const session = new OwnedSession(CONVERSATION, t, { newId: ids() });
      await session.resubscribe();
      expect(session.cursor).toBe(5);

      // A different store now backs this conversation id.
      t.log = [];
      t.append("turnStarted", { turnId: TURN });
      t.append("userMessage", {
        turnId: TURN,
        commandId: "cmd-1",
        text: "fresh",
        dispatch: "start",
      });
      await session.resubscribe();
      await tick();

      expect(t.subscribeCalls.map((c) => c.afterSeq)).toEqual([0, 5, 0]);
      expect(session.cursor).toBe(2);
      expect(texts(session)).toEqual(["user_message:fresh"]);
    });
  });

  describe("crash recovery", () => {
    /** What the helper writes on restart for a turn that was mid-flight. */
    function crashedMidTurn(t: FakeTransport): ACPApproval {
      const approval: ACPApproval = {
        agentServer: "a",
        sessionId: "s",
        kind: "permission",
        id: "tool-9",
      };
      t.append("turnStarted", { turnId: TURN });
      t.append("userMessage", {
        turnId: TURN,
        commandId: "cmd-1",
        text: "do it",
        dispatch: "start",
      });
      t.append("acp", agentChunk("Working on"));
      t.append("acp", {
        jsonrpc: "2.0",
        method: "session/update",
        params: {
          sessionId: "s",
          update: {
            sessionUpdate: "tool_call",
            toolCallId: "tool-9",
            title: "Run it",
            status: "in_progress",
          },
        },
      });
      const requested = t.append("approvalRequested", { approval });
      t.append("queueChanged", { commandId: "cmd-q", text: "next", action: "added" });
      // Recovery:
      t.append("approvalResolved", { requestSeq: requested.seq, reason: "abandoned" });
      t.append("queueChanged", { commandId: "cmd-q", text: "next", action: "dropped" });
      t.append("turnEnded", { turnId: TURN, status: "interrupted", detail: "helper restarted" });
      return approval;
    }

    it("shows prior text, an interrupted turn, cleared queue and cards, and closed tools", async () => {
      const t = new FakeTransport();
      crashedMidTurn(t);
      const session = new OwnedSession(CONVERSATION, t, { newId: ids() });
      await session.resubscribe();

      expect(texts(session).slice(0, 2)).toEqual([
        "user_message:do it",
        "agent_message:Working on",
      ]);
      expect(session.activeTurnId).toBeNull();
      expect(session.queue).toEqual([]);
      expect(session.approvals).toEqual([]);
      expect(session.turns[0]).toMatchObject({ interrupted: true });
      const tool = session.events.find((e) => e.eventKind === "tool_call");
      expect(tool).toBeDefined();
      expect(tool).not.toMatchObject({ status: "in_progress" });
      expect(session.lastTurnEnd).toMatchObject({
        turnId: TURN,
        status: "interrupted",
        detail: "helper restarted",
        seq: 9,
      });
      expect(session.interruptedTurn).toMatchObject({
        turnId: TURN,
        detail: "helper restarted",
        promptText: "do it",
      });
    });

    it("retries only on explicit request, as a new command, and only once", async () => {
      const t = new FakeTransport();
      crashedMidTurn(t);
      const session = new OwnedSession(CONVERSATION, t, { newId: ids() });
      await session.resubscribe();
      await tick();
      expect(t.sent).toEqual([]); // nothing is resent automatically

      const id = session.retryInterrupted();
      expect(id).not.toBeNull();
      expect(id).not.toBe("cmd-1");
      expect(session.retryInterrupted()).toBe(id); // double click: same command
      await tick();
      expect(t.sent).toHaveLength(1);
      expect(t.sent[0]).toMatchObject({ commandId: id, dispatch: "start", text: "do it" });

      // Its turn starting clears the interrupted marker.
      const turn = `${CONVERSATION}/${id}`;
      t.deliver(t.currentSubscription, t.append("turnStarted", { turnId: turn }));
      expect(session.interruptedTurn).toBeNull();
      expect(session.retryInterrupted()).toBeNull();
    });

    it("offers no retry when the last turn completed or a turn is running", async () => {
      const t = new FakeTransport();
      seedExchange(t);
      const session = new OwnedSession(CONVERSATION, t, { newId: ids() });
      await session.resubscribe();
      expect(session.interruptedTurn).toBeNull();
      expect(session.retryInterrupted()).toBeNull();
      expect(session.lastTurnEnd).toMatchObject({ status: "completed" });
    });

    it("keeps an uncertain send uncertain, retries it with the same id and counts attempts", async () => {
      const t = new FakeTransport();
      const session = new OwnedSession(CONVERSATION, t, { newId: ids() });
      await session.resubscribe();

      t.nextAck = () =>
        Promise.reject(
          Object.assign(new Error("unknown"), {
            code: -32040,
            data: { reason: "DELIVERY_UNKNOWN" },
          }),
        );
      const commandId = session.sendPrompt("once");
      await tick();
      expect(session.commands).toMatchObject([{ commandId, state: "uncertain", attempts: 1 }]);
      expect(session.commands[0]!.error).toContain("may or may not");

      session.retry(commandId);
      session.retry(commandId); // already in flight: ignored
      await tick();
      expect(t.sent.map((s) => s.commandId)).toEqual([commandId, commandId]);
      expect(session.commands).toMatchObject([{ commandId, state: "acked", attempts: 2 }]);
    });
  });
});
