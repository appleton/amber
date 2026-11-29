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
    const backlog = this.log.filter((e) => e.seq > params.afterSeq).slice(0, this.pageSize);
    return { subscriptionId: params.subscriptionId, headSeq: this.log.length, events: backlog };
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
});
