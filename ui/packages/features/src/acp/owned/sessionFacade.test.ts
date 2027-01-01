import type { ContentBlock } from "@agentclientprotocol/sdk";
import type { ConversationAck, ConversationSubscriptionV2 } from "@camber/helperapi/schemas";
import { gzipSync } from "node:zlib";
import { describe, expect, it, vi } from "vitest";
import { handoffContextText } from "../features/session/handoffContext";
import { ownedSessionFixture as fixture } from "../features/testSupport/ownedSession";
import { sessionMethods, type SessionTransport } from "./sessionTransport";
import boundaryFixture from "./turnBoundary.fixture.json";
function deferred<T>() {
  let resolve!: (v: T) => void;
  let reject!: (e: Error) => void;
  const promise = new Promise<T>((yes, no) => {
    resolve = yes;
    reject = no;
  });
  return { resolve, reject, promise };
}

describe("owned repository and pane", () => {
  it("projects the helper turn boundary and suffix like the same ledger in full", async () => {
    const f = fixture();
    f.port.turnPaging = true;
    for (const { kind, data } of boundaryFixture.rows) f.append(kind, data);
    const subscribe = f.methods.subscribeV2.getMockImplementation()!;
    const ledger = (
      await subscribe({
        conversationId: "a",
        subscriptionId: "snapshot",
        storeId: "store",
        afterSeq: 0,
      })
    ).events;
    const complete = fixture();
    complete.methods.subscribeV2.mockImplementationOnce(async (p) => ({
      subscriptionId: p.subscriptionId,
      storeId: p.storeId,
      revision: 1,
      headSeq: ledger.length,
      events: ledger,
    }));
    const { firstSeq, boundarySeqs } = boundaryFixture;
    f.methods.subscribeV2.mockImplementationOnce(async (p) => ({
      ...(await subscribe(p)),
      firstSeq,
      previousCursor: "older",
      events: ledger.slice(firstSeq - 1),
      boundary: boundarySeqs.map((seq) => ledger[seq - 1]!),
    }));
    f.methods.readTurns = vi.fn(async () => ({
      firstSeq: 1,
      throughSeq: firstSeq - 1,
      events: ledger.slice(0, firstSeq - 1),
    }));
    const full = (await complete.open())!;
    const paged = (await f.open())!;
    const state = (session: typeof paged) => ({
      binding: session.model.binding,
      info: session.sessionInfo,
      plan: session.plan,
      queue: session.queuedPrompts,
      activeTurn: session.activeTurnId,
      metadata: session.metadata,
      events: session.events,
    });
    expect(state(paged)).toEqual(state(full));
    await paged.loadOlder();
    expect(paged.turns).toEqual(full.turns);
    expect(state(paged)).toEqual(state(full));
    complete.repo.dispose();
    f.repo.dispose();
  });

  it("reopens a partial history when a live handoff supersedes its boundary headers", async () => {
    const f = fixture();
    f.port.turnPaging = true;
    const leg = (ordinal: number) => ({
      handoffId: "handoff-" + ordinal,
      ordinal,
      schemaVersion: 1,
      source: f.binding,
      target: f.binding,
      turns: [],
      events: [
        {
          eventKind: "agent_message",
          messageId: "m" + ordinal,
          content: [{ type: "text", text: "leg " + ordinal }],
        },
      ],
    });
    f.append("legacyLeg", leg(1));
    f.append("sessionBound", f.binding);
    f.message("q", "current");
    const subscribe = f.methods.subscribeV2.getMockImplementation()!;
    f.methods.subscribeV2.mockImplementationOnce(async (params) => {
      const page = await subscribe(params);
      return {
        ...page,
        firstSeq: 3,
        previousCursor: "prev",
        boundary: [{ ...page.events[0]!, data: { ...leg(1), events: [] } }, page.events[1]!],
        events: page.events.slice(2),
      } as ConversationSubscriptionV2;
    });
    const s = (await f.open())!;
    f.methods.sendBlocks.mockImplementationOnce(async (params) => {
      f.append("legacyLeg", leg(2));
      f.append("turnStarted", { turnId: "new" });
      const seq = f.message(params.commandId, params.text, "new");
      f.append("turnEnded", { turnId: "new", status: "completed" });
      return { commandId: params.commandId, seq };
    });
    await f.scope.send("new", undefined);
    expect(f.scope.isSending).toBe(false);
    await vi.waitFor(() =>
      expect(s.events.filter((e) => e.eventKind === "agent_message")).toHaveLength(2),
    );
    expect(f.methods.subscribeV2.mock.lastCall?.[0]).toMatchObject({ afterSeq: 0, tailTurns: 20 });
    f.repo.dispose();
  });

  it.each(["handoff", "replacement"])(
    "pages across a %s without appending the superseded transcript",
    async (kind) => {
      const f = fixture();
      f.port.turnPaging = true;
      f.append("sessionBound", f.binding);
      f.message("old", "superseded");
      const leg = (ordinal: number) => ({
        handoffId: "leg" + ordinal,
        ordinal,
        schemaVersion: 1,
        source: f.binding,
        target: f.binding,
        turns: [],
        events: [
          {
            eventKind: "agent_message",
            messageId: "f" + ordinal,
            content: [{ type: "text", text: "frozen " + ordinal }],
          },
        ],
      });
      f.append("legacyLeg", leg(1));
      f.message("middle", "old leg");
      if (kind === "handoff") f.append("legacyLeg", leg(2));
      else {
        f.append("sessionBound", f.binding);
        f.message("replacement", "replacement");
        f.append("historyRebased", {
          previousRevision: 1,
          revision: 2,
          activeLegId: f.binding.legId,
          stagedReplayRange: null,
          legacyLegs: [leg(2)],
        });
      }
      f.message("current", "current");
      const subscribe = f.methods.subscribeV2.getMockImplementation()!;
      const full = await subscribe({
        subscriptionId: "snapshot",
        conversationId: "a",
        storeId: "store",
        afterSeq: 0,
      });
      const complete = fixture();
      complete.methods.subscribeV2.mockImplementationOnce(async (p) => ({
        ...full,
        subscriptionId: p.subscriptionId,
      }));
      const oracle = (await complete.open())!;
      f.methods.subscribeV2.mockImplementationOnce(
        async (p) =>
          ({
            ...full,
            subscriptionId: p.subscriptionId,
            pagedHistory: true,
            firstSeq: 5,
            previousCursor: "prev",
            boundary: [full.events[0]!, { ...full.events[2]!, data: { ...leg(1), events: [] } }],
            events: full.events.slice(4),
          }) as ConversationSubscriptionV2,
      );
      f.methods.readTurns = vi.fn(async ({ startSeq }) => {
        expect(startSeq).toBe(3);
        return { firstSeq: 3, throughSeq: 3, events: full.events.slice(2, 3) };
      });
      const paged = (await f.open())!;
      const frozenIndex = () =>
        paged.events.findIndex(
          (event) => event.eventKind === "agent_message" && event.messageId === "f2",
        );
      expect(frozenIndex()).toBeGreaterThanOrEqual(0);
      const anchor = paged.eventRowId(frozenIndex());
      if (kind === "replacement") expect(paged.hasOlder).toBe(false);
      await paged.loadOlder();
      expect(paged.hasOlder).toBe(false);
      expect(f.methods.readTurns).toHaveBeenCalledTimes(kind === "replacement" ? 0 : 1);
      expect(paged.eventRowId(frozenIndex())).toBe(anchor);
      expect(f.methods.subscribeV2).toHaveBeenCalledTimes(1);
      expect(paged.events).toEqual(oracle.events);
      expect(paged.turns).toEqual(oracle.turns);
      f.repo.dispose();
      complete.repo.dispose();
    },
  );

  it("resubscribes from the applied cursor when activation expires", async () => {
    const { createHash, webcrypto } = await import("node:crypto");
    vi.stubGlobal("crypto", webcrypto);
    const f = fixture();
    try {
      const bytes = Buffer.from(JSON.stringify(f.binding));
      const digest = createHash("sha256").update(bytes).digest("hex");
      const slow = deferred<void>();
      f.methods.readPayload = vi.fn(async () => {
        await slow.promise;
        return { bytes: bytes.toString("base64"), total: bytes.length, digest };
      });
      f.append("sessionBound", { payloadRef: { size: bytes.length, digest } });
      f.methods.activateSubscription.mockRejectedValueOnce({
        code: -32040,
        data: { reason: "NOT_FOUND" },
      });
      const opening = f.open();
      await vi.waitFor(() => expect(f.methods.readPayload).toHaveBeenCalledOnce());
      expect(f.methods.activateSubscription).not.toHaveBeenCalled();
      slow.resolve();
      const s = (await opening)!;
      expect(f.methods.subscribeV2.mock.lastCall?.[0].afterSeq).toBe(1);
      expect(f.methods.readPayload).toHaveBeenCalledOnce();
      const seq = f.message("next", "live");
      await s.stream.waitFor(() => s.stream.cursor === seq);
      expect(s.events).toMatchObject([{ content: [{ text: "live" }] }]);
    } finally {
      f.repo.dispose();
      vi.unstubAllGlobals();
    }
  });

  it("retains an admitted send across a cursor-ahead restart", async () => {
    const f = fixture();
    f.append("sessionBound", f.binding);
    f.append("turnStarted", { turnId: "prior" });
    f.message("previous", "previous", "prior");
    f.append("turnEnded", { turnId: "prior", status: "completed" });
    const s = (await f.open())!;
    f.methods.sendBlocks.mockImplementationOnce(async (params) => {
      f.append("turnStarted", { turnId: "turn" });
      const seq = f.message(params.commandId, params.text);
      await s.stream.waitFor(() => s.stream.cursor === seq);
      f.methods.subscribeV2.mockRejectedValueOnce({
        code: -32040,
        data: { reason: "CURSOR_AHEAD" },
      });
      await s.stream.connect();
      f.append("turnEnded", { turnId: "turn", status: "completed" });
      return { commandId: params.commandId, seq };
    });
    await f.scope.send("continue", undefined);
    expect(f.methods.sendBlocks).toHaveBeenCalledOnce();
    expect(f.methods.subscribeV2).toHaveBeenCalledTimes(3);
    expect(f.scope.isSending).toBe(false);
    f.repo.dispose();
  });

  it("settles an admitted send when the restored ledger no longer contains its turn", async () => {
    const f = fixture();
    f.append("sessionBound", f.binding);
    const s = (await f.open())!;
    const subscribe = f.methods.subscribeV2.getMockImplementation()!;
    f.methods.sendBlocks.mockImplementationOnce(async (params) => {
      f.append("turnStarted", { turnId: "lost" });
      const seq = f.message(params.commandId, params.text, "lost");
      return { commandId: params.commandId, seq };
    });
    const sent = f.scope.send("lost", undefined);
    await s.stream.waitFor(() => s.stream.cursor === 3);
    f.methods.subscribeV2
      .mockRejectedValueOnce({ code: -32040, data: { reason: "CURSOR_AHEAD" } })
      .mockImplementationOnce(async (p) => {
        const full = await subscribe(p);
        return { ...full, events: full.events.slice(0, 1), headSeq: 1 };
      });
    await s.stream.connect();
    await sent;
    expect(s.isSending).toBe(false);
    expect(s.promptError).not.toBeNull();
    expect(f.methods.sendBlocks).toHaveBeenCalledTimes(1);
    f.repo.dispose();
  });

  it("stops automatic fill after repeated failures and allows an explicit retry", async () => {
    vi.useFakeTimers();
    const f = fixture();
    try {
      f.port.turnPaging = f.port.boundedTail = true;
      f.message("1", "older");
      f.message("2", "newer");
      const subscribe = f.methods.subscribeV2.getMockImplementation()!;
      f.methods.subscribeV2.mockImplementationOnce(async (p) => {
        const full = await subscribe(p);
        f.methods.readTurns = vi.fn(async () => {
          throw new Error("older page unavailable");
        });
        return { ...full, firstSeq: 2, previousCursor: "prev", events: full.events.slice(1) };
      });
      const s = (await f.open())!;
      await vi.advanceTimersByTimeAsync(30_000);
      expect(f.methods.readTurns).toHaveBeenCalledTimes(3);
      expect(s.stream.ready).toBe(true);
      expect(s.stream.olderError?.message).toContain("older page unavailable");
      f.methods.readTurns = vi.fn(async () => ({
        firstSeq: 1,
        throughSeq: 1,
        events: (
          await subscribe({
            conversationId: "a",
            storeId: "store",
            subscriptionId: "snapshot",
            afterSeq: 0,
          })
        ).events.slice(0, 1),
      }));
      await s.loadOlder();
      expect(s.stream.olderError).toBeNull();
      expect(s.events).toHaveLength(2);
    } finally {
      f.repo.dispose();
      vi.useRealTimers();
    }
  });

  it("reads a continuation by absolute sequence without allocating a subscription", async () => {
    const f = fixture();
    f.port.turnPaging = true;
    f.append("sessionBound", f.binding);
    const chunk = (text: string) =>
      f.append("acp", {
        method: "session/update",
        params: {
          update: {
            sessionUpdate: "agent_message_chunk",
            messageId: "id",
            content: { type: "text", text },
          },
        },
      });
    chunk("first");
    chunk("s".repeat(65536));
    const subscribe = f.methods.subscribeV2.getMockImplementation()!;
    f.methods.subscribeV2.mockImplementationOnce(async (p) => {
      const full = await subscribe(p);
      f.methods.readTurns = vi.fn(async (request) =>
        request.startSeq
          ? { firstSeq: 3, throughSeq: 3, events: full.events.slice(2) }
          : { firstSeq: 1, throughSeq: 2, events: full.events.slice(0, 2) },
      );
      return {
        ...full,
        pagedHistory: true,
        firstSeq: 3,
        previousCursor: "prev",
        boundary: [full.events[0]!],
        events: full.events.slice(2),
      };
    });
    const session = (await f.open())!;
    await session.loadOlder();
    expect(f.methods.readTurns).toHaveBeenCalledWith(expect.objectContaining({ startSeq: 3 }));
    expect(f.methods.subscribeV2).toHaveBeenCalledTimes(1);
    expect(session.events).toMatchObject([{ content: [{ text: "first" + "s".repeat(65536) }] }]);
    f.repo.dispose();
  });

  it("discards an in-flight older page when a live import promotes a replacement leg", async () => {
    const f = fixture();
    f.port.turnPaging = true;
    f.append("sessionBound", f.binding);
    f.message("p", "superseded prefix");
    f.message("q", "superseded head");
    const gate = deferred<void>();
    const subscribe = f.methods.subscribeV2.getMockImplementation()!;
    f.methods.subscribeV2.mockImplementationOnce(async (p) => {
      const page = await subscribe(p);
      f.methods.readTurns = vi.fn(async () => {
        await gate.promise;
        return { firstSeq: 1, throughSeq: 2, events: page.events.slice(0, 2) };
      });
      return {
        ...page,
        firstSeq: 3,
        previousCursor: "prev",
        boundary: [page.events[0]!],
        events: page.events.slice(2),
      };
    });
    const s = (await f.open())!;
    const loading = s.loadOlder();
    f.append("sessionBound", f.binding);
    f.message("replacement", "imported");
    f.append("importCompleted", { legId: f.binding.legId, replayCount: 1, historyState: "ready" });
    await vi.waitFor(() => expect(f.methods.subscribeV2).toHaveBeenCalledTimes(2));
    gate.resolve();
    await expect(loading).rejects.toThrow(/retired|changed/);
    expect(s.events).toMatchObject([{ content: [{ text: "imported" }] }]);
    expect(s.historyStart).toBe(1);
    f.repo.dispose();
  });

  it("rejects an empty previous page and suppresses repeat reads until reconnect", async () => {
    const f = fixture();
    f.port.turnPaging = true;
    f.message("1", "older");
    f.message("2", "newer");
    const subscribe = f.methods.subscribeV2.getMockImplementation()!;
    f.methods.subscribeV2.mockImplementationOnce(async (p) => {
      const page = await subscribe(p);
      return { ...page, events: page.events.slice(1), firstSeq: 2, previousCursor: "prev" };
    });
    const read = vi.fn(async () => ({
      firstSeq: 2,
      throughSeq: 1,
      previousCursor: "prev",
      events: [],
    }));
    f.methods.readTurns = read;
    const s = (await f.open())!;
    await expect(s.loadOlder()).rejects.toThrow();
    await s.loadOlder();
    expect(read).toHaveBeenCalledTimes(1);
    await s.stream.connect();
    await expect(s.loadOlder()).rejects.toThrow();
    expect(read).toHaveBeenCalledTimes(2);
    f.repo.dispose();
  });

  it("preserves the initial fill across early scroll, a failed read, and a reconnect during the next slice", async () => {
    const f = fixture();
    f.port.turnPaging = true;
    f.port.boundedTail = true;
    f.message("a", "one");
    f.message("b", "two");
    f.message("c", "three");
    const activation = deferred<void>();
    f.methods.activateSubscription.mockImplementationOnce(async () => {
      await activation.promise;
      return {};
    });
    const subscribe = f.methods.subscribeV2.getMockImplementation()!;
    const blocked = deferred<void>();
    const secondSlice = deferred<void>();
    const replacement = deferred<void>();
    f.methods.subscribeV2.mockImplementationOnce(async (p) => {
      const page = await subscribe(p);
      let attempts = 0;
      let slices = 0;
      f.methods.readTurns = vi.fn(async ({ cursor, turns }) => {
        expect(turns).toBe(20);
        if (cursor === "older") {
          if (++attempts === 1) throw new Error("temporarily unavailable");
          return {
            firstSeq: 1,
            throughSeq: 2,
            events: page.events.slice(0, 1),
            nextCursor: "second",
          };
        }
        expect(cursor).toBe("second");
        if (++slices === 1) {
          secondSlice.resolve();
          await blocked.promise;
        } else await replacement.promise;
        return { firstSeq: 2, throughSeq: 2, events: page.events.slice(1, 2) };
      });
      return { ...page, firstSeq: 3, events: page.events.slice(2), previousCursor: "older" };
    });
    const opening = f.open();
    await vi.waitFor(() => expect(f.methods.activateSubscription).toHaveBeenCalled());
    const s = f.repo.getSessionByConversationId("a")!;
    await s.loadOlder();
    expect(f.methods.readTurns).not.toHaveBeenCalled();
    activation.resolve();
    await opening;
    await secondSlice.promise;
    const obsolete = s.loadOlder();
    await s.stream.connect();
    const current = s.loadOlder();
    expect(current).not.toBe(obsolete);
    blocked.resolve();
    await expect(obsolete).rejects.toThrow(/retired|changed/);
    expect(s.loadOlder()).toBe(current);
    expect(s.events).toHaveLength(1);
    replacement.resolve();
    await current;
    expect(s.events.map((e) => "content" in e && e.content)).toEqual(
      ["one", "two", "three"].map((text) => [{ type: "text", text }]),
    );
    f.repo.dispose();
  });

  it.each(["conversation", "sequence"])(
    "rejects a foreign boundary %s before publication",
    async (invalid) => {
      const f = fixture();
      f.port.turnPaging = true;
      f.append("sessionBound", f.binding);
      f.message("q", "visible");
      const subscribe = f.methods.subscribeV2.getMockImplementation()!;
      f.methods.subscribeV2.mockImplementation(async (p) => {
        const page = await subscribe(p);
        const row = {
          ...page.events[0]!,
          ...(invalid === "conversation" ? { conversationId: "other" } : { seq: 2 }),
        };
        return {
          ...page,
          firstSeq: 2,
          boundary: [row],
          events: page.events.slice(1),
          previousCursor: "prev",
        };
      });
      expect(await f.open()).toBeNull();
      expect(f.methods.activateSubscription).not.toHaveBeenCalled();
      f.repo.dispose();
    },
  );

  it.each([false, true])(
    "prepends complete turns during live delivery (automatic fill %s)",
    async (automatic) => {
      const f = fixture();
      f.port.turnPaging = true;
      f.port.boundedTail = automatic;
      f.append("sessionBound", f.binding);
      f.append("turnStarted", { turnId: "older" });
      f.message("q1", "old question", "older");
      f.append("approvalRequested", {
        approval: { kind: "permission", agentServer: "codex", sessionId: "session-a", id: "p" },
      });
      f.append("queueChanged", { commandId: "q", text: "queued", action: "added" });
      f.append("turnEnded", { turnId: "older", status: "completed" });
      f.append("turnStarted", { turnId: "head" });
      f.message("q2", "current question", "head");
      const subscribe = f.methods.subscribeV2.getMockImplementation()!;
      const gate = deferred<void>();
      f.methods.subscribeV2.mockImplementationOnce(async (params) => {
        expect(params.tailTurns).toBe(20);
        expect(!!params.boundedTail).toBe(automatic);
        const full = await subscribe(params);
        f.methods.readTurns = vi.fn(async (p) => {
          expect(p.cursor).toBe("previous");
          expect(p.turns).toBe(automatic ? 19 : 20);
          await gate.promise;
          return { firstSeq: 1, throughSeq: 6, events: full.events.slice(0, 6) };
        });
        return {
          ...full,
          firstSeq: 7,
          previousCursor: "previous",
          boundary: [full.events[0]!, full.events[3]!, full.events[4]!],
          events: full.events.slice(6),
        };
      });
      const s = (await f.open())!;
      expect(s.events).toHaveLength(1);
      expect(s.model.activeTurnId).toBe("head");
      expect(s.queuedPrompts.map((p) => p.text)).toEqual(["queued"]);
      if (automatic) await vi.waitFor(() => expect(f.methods.readTurns).toHaveBeenCalledTimes(1));
      const focused = document.activeElement;
      const loading = s.loadOlder();
      expect(s.loadOlder()).toBe(loading);
      expect(s.loadingOlder).toBe(!automatic);
      f.append("approvalResolved", { requestSeq: 4, reason: "answered" });
      f.append("queueChanged", { commandId: "q", text: "queued", action: "dropped" });
      f.append("acp", {
        method: "session/update",
        params: {
          update: {
            sessionUpdate: "agent_message_chunk",
            content: { type: "text", text: "live response" },
          },
        },
      });
      await s.stream.waitFor(() => s.stream.cursor === 11);
      expect(s.events).toHaveLength(2);
      gate.resolve();
      await loading;
      expect(document.activeElement).toBe(focused);
      expect(s.events.map((e) => e.eventKind)).toEqual([
        "user_message",
        "user_message",
        "agent_message",
      ]);
      expect(s.activeTurnStartIndex).toBe(1);
      expect(s.turns).toMatchObject([{ startIndex: 0, endIndex: 0 }]);
      expect(s.queuedPrompts).toEqual([]);
      expect(s.model.activeTurnId).toBe("head");
      expect(s.stream.cursor).toBe(11);
      expect(s.stream.hasOlder).toBe(false);
      expect(s.loadingOlder).toBe(false);
      f.repo.dispose();
    },
  );

  it.each([false, true])(
    "replays a named continuation from the ledger (crossing introduced live: %s)",
    async (live) => {
      const f = fixture();
      const append = (content: ContentBlock, thought: boolean) =>
        f.append("acp", {
          method: "session/update",
          params: {
            update: {
              sessionUpdate: thought ? "agent_thought_chunk" : "agent_message_chunk",
              messageId: thought ? "thought" : "reply",
              content,
            },
          },
        });
      const text = (text: string) => ({ type: "text" as const, text });
      const suffix = () => {
        append(text("s".repeat(65536)), true);
        append({ type: "image", data: "i".repeat(100000), mimeType: "image/png" }, true);
        return append(text(" + continued"), false);
      };
      f.append("sessionBound", f.binding);
      append(text("old thought"), true);
      append(text("old response"), false);
      f.message("q", "follow-up");
      if (!live) suffix();

      const subscribe = f.methods.subscribeV2.getMockImplementation()!;
      const pageGate = deferred<void>();
      f.methods.subscribeV2.mockImplementationOnce(async (params) => {
        const full = await subscribe(params);
        f.methods.readTurns = vi.fn(async () => {
          await pageGate.promise;
          return { firstSeq: 1, throughSeq: 3, events: full.events.slice(0, 3) };
        });
        return {
          ...full,
          firstSeq: 4,
          previousCursor: "older",
          boundary: [full.events[0]!],
          events: full.events.slice(3),
        };
      });
      const paged = (await f.open())!;
      const loading = paged.loadOlder();
      if (live) {
        const seq = suffix();
        await paged.stream.waitFor(() => paged.stream.cursor >= seq);
      }
      const visible = [...paged.events];
      if (live) {
        f.methods.subscribeV2.mockRejectedValueOnce(new Error("source unavailable"));
      } else {
        // Apply one source block to the private page before validation and cleanup both fail.
        f.methods.subscribeV2
          .mockImplementationOnce(async (p) => {
            const source = await subscribe(p);
            return { ...source, events: source.events.slice(0, 1) };
          })
          .mockImplementationOnce(async (p) => ({ ...(await subscribe(p)), storeId: "wrong" }));
        f.methods.unsubscribe
          .mockResolvedValueOnce({})
          .mockRejectedValueOnce(new Error("cleanup failed"));
      }
      pageGate.resolve();
      await expect(loading).rejects.toThrow(
        live ? "source unavailable" : "Invalid continuation source page",
      );
      expect(paged.events).toEqual(visible);
      expect(f.methods.unsubscribe).toHaveBeenCalledTimes(live ? 0 : 2);
      await paged.stream.connect();
      const readGate = deferred<void>();
      const reading = deferred<void>();
      f.methods.subscribeV2.mockImplementationOnce(async (params) => {
        const page = await subscribe(params);
        expect(params.afterSeq).toBe(4);
        reading.resolve();
        await readGate.promise;
        return page;
      });
      const retrying = paged.loadOlder();
      await reading.promise;
      const seq = append(text(" thinking"), true);
      await paged.stream.waitFor(() => paged.stream.cursor >= seq);
      readGate.resolve();
      await retrying;
      expect(f.methods.activateSubscription).toHaveBeenCalledTimes(2);
      expect(f.methods.unsubscribe).toHaveBeenCalledTimes(live ? 3 : 5);

      const compareFull = async () => {
        const complete = fixture();
        const page = await subscribe({
          subscriptionId: "snapshot",
          conversationId: "a",
          storeId: "store",
          afterSeq: 0,
        });
        complete.methods.subscribeV2.mockImplementationOnce(async (params) => ({
          ...page,
          subscriptionId: params.subscriptionId,
        }));
        const full = (await complete.open())!;
        const handoff = (session: typeof full) =>
          handoffContextText(
            {
              ...f.binding,
              events: session.events,
              metadata: session.metadata,
              plan: session.plan,
            },
            "target",
          );
        expect(handoff(paged)).toBe(handoff(full));
        expect(paged.events).toEqual(full.events);
        expect(paged.turns).toEqual(full.turns);
        complete.repo.dispose();
      };
      await compareFull();
      const last = append(text(" + live"), false);
      await paged.stream.waitFor(() => paged.stream.cursor >= last);
      await compareFull();
      f.repo.dispose();
    },
  );

  it("clears the initial excerpt when catch-up repeatedly rejects a corrupt row", async () => {
    const f = fixture();
    f.message("one", "excerpt");
    f.append("turnStarted", {});
    const subscribe = f.methods.subscribeV2.getMockImplementation()!;
    f.methods.subscribeV2.mockImplementationOnce(async (p) => {
      const page = await subscribe(p);
      return { ...page, firstSeq: 1, tailPreview: [page.events[0]!] };
    });
    expect(await f.open()).toBeNull();
    const session = f.repo.getSessionByConversationId("a")!;
    expect(session.stream.error?.message).toContain("turnId");
    expect(session.fillingInitialWindow).toBe(false);
    f.repo.dispose();
  });

  it("checks the subscription identity before decoding a packed response", async () => {
    const f = fixture();
    f.port.turnPaging = f.port.packedTail = f.port.boundedTail = true;
    const decode = vi.spyOn(globalThis, "atob");
    try {
      f.methods.subscribeV2.mockImplementation(async (p) => ({
        subscriptionId: p.subscriptionId,
        storeId: "wrong",
        revision: 1,
        headSeq: 1,
        firstSeq: 1,
        events: [],
        packedEvents: "invalid",
      }));
      expect(await f.open()).toBeNull();
      expect(decode).not.toHaveBeenCalled();
    } finally {
      decode.mockRestore();
      f.repo.dispose();
    }
  });

  it("applies a packed window at its absolute head before consuming live appends", async () => {
    const f = fixture();
    f.port.turnPaging = true;
    f.port.boundedTail = true;
    f.port.packedTail = true;
    for (let i = 0; i < 150; i++) f.message(String(i), "part " + i);
    const subscribe = f.methods.subscribeV2.getMockImplementation()!;
    f.methods.subscribeV2.mockImplementationOnce(async (params) => {
      expect(params.packedTail).toBe(true);
      const page = await subscribe(params);
      return {
        ...page,
        firstSeq: 1,
        events: [],
        packedEvents: gzipSync(JSON.stringify(page.events)).toString("base64"),
      };
    });
    const s = (await f.open())!;
    expect(s.events).toHaveLength(150);
    f.message("live", "next");
    await s.stream.waitFor(() => s.stream.cursor === 151);
    expect(s.events).toHaveLength(151);
    expect(s.events.at(-1)).toMatchObject({ content: [{ text: "next" }] });
    f.repo.dispose();
  });

  it("shows the oversized turn excerpt until full replay reaches the subscription head", async () => {
    const f = fixture();
    f.port.turnPaging = true;
    f.port.boundedTail = true;
    for (let i = 1; i <= 132; i++) f.message(String(i), "part " + i);
    const subscribe = f.methods.subscribeV2.getMockImplementation()!;
    const page = deferred<ConversationSubscriptionV2>();
    f.methods.subscribeV2.mockImplementationOnce(async (params) => {
      const full = await subscribe(params);
      page.resolve(full);
      return {
        ...full,
        firstSeq: 1,
        tailPreview: full.events.slice(-1),
        events: full.events.slice(0, 128),
      };
    });
    const opening = f.open();
    const full = await page.promise;
    const session = f.repo.getSessionByConversationId("a")!;
    await session.stream.waitFor(() => session.stream.cursor === 128);
    expect(session.events).toMatchObject([{ content: [{ text: "part 132" }] }]);
    expect(session.model.events).toHaveLength(0);
    for (const listener of f.listeners)
      await listener({ subscriptionId: full.subscriptionId, events: full.events.slice(128) });
    await opening;
    expect(session.events).toHaveLength(132);
    expect(session.events.at(-1)).toMatchObject({ content: [{ text: "part 132" }] });
    f.repo.dispose();
  });

  it("publishes a paged transcript once at the subscribe head, then publishes live rows", async () => {
    const f = fixture();
    for (let i = 0; i < 132; i++) f.message(String(i), "history");
    const subscribe = f.methods.subscribeV2.getMockImplementation()!;
    const page = deferred<ConversationSubscriptionV2>();
    f.methods.subscribeV2.mockImplementationOnce(async (params) => {
      const full = await subscribe(params);
      page.resolve(full);
      return { ...full, events: full.events.slice(0, 128) };
    });
    const opening = f.open();
    const full = await page.promise;
    const s = f.repo.getSessionByConversationId("a")!;
    const initialEvents = s.model.events;
    await s.stream.waitFor(() => s.stream.cursor === 128);
    expect(s.loadState.status).toBe("loading");
    expect(s.model.events).toBe(initialEvents);
    const advances: number[] = [];
    const published = s.stream.waitFor(() => {
      advances.push(s.stream.cursor);
      return s.stream.cursor === full.headSeq;
    });
    for (const listener of f.listeners) {
      expect(
        await listener({ subscriptionId: full.subscriptionId, events: full.events.slice(128) }),
      ).toEqual({ appliedSeq: 132 });
    }
    await published;
    expect(advances).not.toContain(129);
    expect(advances.at(-1)).toBe(132);
    await opening;
    expect(s.events).toHaveLength(132);
    for (const count of [133, 134]) {
      f.message(String(count), "live");
      await s.stream.waitFor(() => s.stream.cursor === count);
      expect(s.events).toHaveLength(count);
    }
    f.repo.dispose();
  });

  it.each([false, true])(
    "publishes composer activity only at the replay head (running: %s)",
    async (running) => {
      const { createHash, webcrypto } = await import("node:crypto");
      vi.stubGlobal("crypto", webcrypto);
      const f = fixture();
      try {
        f.append("sessionBound", f.binding);
        const bytes = Buffer.from(
          JSON.stringify({
            jsonrpc: "2.0",
            method: "session/update",
            params: {
              sessionId: f.binding.sessionId,
              update: {
                sessionUpdate: "agent_message_chunk",
                content: { type: "text", text: "reply" },
              },
            },
          }),
        );
        const digest = createHash("sha256").update(bytes).digest("hex");
        f.methods.readPayload = vi
          .fn()
          .mockResolvedValue({ bytes: bytes.toString("base64"), total: bytes.length, digest });
        for (let i = 0; i < 50; i++) {
          const id = String(i);
          f.append("turnStarted", { turnId: id });
          f.message(id, "question", id);
          for (let chunk = 0; chunk < 3; chunk++)
            f.append("acp", { payloadRef: { size: bytes.length, digest } });
          f.append("turnEnded", { turnId: id, status: "completed" });
        }
        if (running) f.append("turnStarted", { turnId: "unfinished" });

        const subscribe = f.methods.subscribeV2.getMockImplementation()!;
        const page = deferred<ConversationSubscriptionV2>();
        f.methods.subscribeV2.mockImplementationOnce(async (params) => {
          const full = await subscribe(params);
          page.resolve(full);
          return { ...full, events: full.events.slice(0, 128) };
        });
        const opening = f.open();
        const full = await page.promise;
        const session = f.repo.getSessionByConversationId("a")!;
        const transitions: { state: string; seq: number }[] = [];
        const sample = () => {
          if (!session.stream.ready) {
            expect(f.scope.canEnqueuePrompt).toBe(false);
            expect(f.scope.canSteerPrompt).toBe(false);
          }
          // Prompt renders Stop for an active turn even while setup disables Send.
          const state =
            f.scope.isPrompting || f.scope.isRemoteWorking
              ? "working"
              : f.scope.isSessionSetupPending
                ? "loading"
                : "ready";
          if (state !== transitions.at(-1)?.state)
            transitions.push({ state, seq: session.stream.cursor });
        };
        const caughtUp = session.stream.waitFor(() => {
          sample();
          return session.stream.cursor === full.headSeq;
        });
        for (let start = 128; start < full.headSeq; start += 128) {
          await session.stream.waitFor(() => session.stream.cursor === start);
          for (const event of full.events.slice(start, start + 128))
            for (const listener of f.listeners)
              listener({ subscriptionId: full.subscriptionId, event });
        }
        await caughtUp;
        await opening;
        sample();
        expect(f.scope.canEnqueuePrompt).toBe(running);
        expect(f.methods.readPayload).toHaveBeenCalledTimes(150);
        expect(transitions).toEqual([
          { state: "loading", seq: 0 },
          { state: running ? "working" : "ready", seq: full.headSeq },
        ]);
      } finally {
        f.repo.dispose();
        vi.unstubAllGlobals();
      }
    },
  );

  it("keeps the rendered pane mounted through a short resume", async () => {
    const f = fixture();
    const chunk = (text: string) =>
      f.append("acp", {
        jsonrpc: "2.0",
        method: "session/update",
        params: {
          sessionId: "session-a",
          update: { sessionUpdate: "agent_message_chunk", content: { type: "text", text } },
        },
      });
    chunk("first");
    const s = (await f.open())!;
    const original = s.events;
    await f.methods.unsubscribe(f.methods.subscribeV2.mock.calls[0]![0]);
    chunk(" extended");
    f.message("second", "second");
    let intermediate = false;
    const head = s.stream.waitFor(() => {
      if (s.stream.cursor === 2) intermediate = true;
      return s.stream.cursor === 3;
    });
    const resume = s.stream.connect();
    expect(s.loadState.status).toBe("success");
    await head;
    expect(intermediate).toBe(false);
    expect(JSON.stringify(original)).not.toContain("extended");
    expect(JSON.stringify(s.events)).toContain("extended");
    await resume;
    expect(s.events).toHaveLength(2);
    f.repo.dispose();
  });

  it("waits for an ongoing history import after reaching the subscribe head", async () => {
    const f = fixture();
    const state = { legId: "leg", loadState: "ready", capabilities: {}, readOnly: false };
    f.append("sessionState", { ...state, historyState: "loading" });
    f.message("first", "imported");
    const s = (await f.open())!;
    expect(s.loadState.status).toBe("loading");
    expect(s.events).toHaveLength(0);
    const ready = f.append("sessionState", { ...state, historyState: "ready" });
    await s.stream.waitFor(() => s.stream.cursor === ready);
    expect(s.loadState.status).toBe("success");
    expect(s.events).toHaveLength(1);
    f.repo.dispose();
  });

  it.each(["saved", "other"])(
    "reconciles the Codex resume warning against provider model %s",
    async (model) => {
      const f = fixture();
      f.append("sessionBound", f.binding);
      f.append("sessionState", {
        legId: "leg",
        loadState: "ready",
        historyState: "ready",
        readOnly: false,
        capabilities: { delete: false, goal: true, mcp: false, rename: true, steer: true },
      });
      const session = await f.open();
      if (!session) throw new Error("Missing fixture session");
      const update = (payload: object) =>
        f.append("acp", {
          jsonrpc: "2.0",
          method: "session/update",
          params: { sessionId: "session-a", update: payload },
        });
      const warning =
        "Warning: This session was recorded with model `saved` but is resuming with `other`. Consider switching back to `saved` as it may affect Codex performance.";
      update({ sessionUpdate: "agent_message_chunk", content: { type: "text", text: warning } });
      update({
        sessionUpdate: "config_option_update",
        configOptions: [
          {
            id: "model",
            name: "Model",
            type: "select",
            category: "model",
            currentValue: model,
            options: [{ value: model, name: model }],
          },
        ],
      });
      f.append("turnStarted", { turnId: "turn" });
      await vi.waitFor(() => expect(f.repo.getSessionByConversationId("a")?.stream.cursor).toBe(5));
      expect(JSON.stringify(session.events).includes(warning)).toBe(model !== "saved");
      update({ sessionUpdate: "agent_message_chunk", content: { type: "text", text: warning } });
      await vi.waitFor(() => expect(JSON.stringify(session.events)).toContain(warning));
      f.repo.dispose();
    },
  );

  it("keeps a declined form's settled tab waiting until the next turn", async () => {
    const f = fixture();
    const session = await f.open();
    if (!session) throw new Error("Missing fixture session");
    f.append("turnStarted", { turnId: "form-turn" });
    await vi.waitFor(() => expect(session.activeTurnStartIndex).not.toBeNull());
    f.methods.cancelTurn.mockImplementation(async (p) => ({
      commandId: p.commandId,
      seq: f.append("turnEnded", { turnId: "form-turn", status: "cancelled" }),
    }));
    await session.cancel({ declinedForm: true });
    expect(session.waitingAfterInteraction).toBe(true);
    f.append("turnStarted", { turnId: "next" });
    await vi.waitFor(() => expect(session.waitingAfterInteraction).toBe(false));
    f.repo.dispose();
  });

  it("retains the waiting tab when an attached permission is answered live", async () => {
    const f = fixture();
    f.append("sessionBound", f.binding);
    f.append("turnStarted", { turnId: "remote" });
    const requestSeq = f.append("approvalRequested", {
      generation: "1",
      approval: {
        id: "tool",
        kind: "permission",
        agentServer: "codex",
        sessionId: "session-a",
        permission: { toolCall: { toolCallId: "tool", title: "Approve" }, options: [] },
      },
    });
    const session = await f.open();
    if (!session) throw new Error("Missing fixture session");
    f.append("approvalResolved", { requestSeq, generation: "1", reason: "answered" });
    f.append("turnEnded", { turnId: "remote", status: "completed" });
    await vi.waitFor(() => expect(session.waitingAfterInteraction).toBe(true));
    expect(session.pendingPermissionRequests).toEqual([]);
    f.append("turnStarted", { turnId: "new" });
    await vi.waitFor(() => expect(session.waitingAfterInteraction).toBe(false));
    f.repo.dispose();
  });

  it("keeps the editable draft visible during its first background save", async () => {
    const f = fixture();
    const save = deferred<void>();
    const open = f.methods.open.getMockImplementation()!;
    f.methods.open.mockImplementationOnce(async (params) => {
      await save.promise;
      return open(params);
    });
    const draft = f.repo.createSession("/repo", "codex", "a");
    draft.persistPendingConversation();
    await vi.waitFor(() => expect(f.methods.open).toHaveBeenCalledTimes(1));
    expect(draft.loadState.status).toBe("waiting");
    expect(f.scope.isSessionSetupPending).toBe(false);
    save.resolve();
    await draft.open();
    expect(draft.persisted).toBe(true);
    f.repo.dispose();
  });

  it("moves the same draft after its first save finishes, then reopens normally", async () => {
    const f = fixture();
    const save = deferred<void>();
    const open = f.methods.open.getMockImplementation()!;
    f.methods.open.mockImplementationOnce(async (p) => {
      await save.promise;
      return open(p);
    });
    f.repo.createSession("/chat", "codex", "a", { isChat: true });
    f.scope.ensureDraftPersisted();
    f.scope.selectPendingProject("/repo");
    const moved = f.repo.getSessionByConversationId("a")!;
    await vi.waitFor(() => expect(f.methods.open).toHaveBeenCalledOnce());
    save.resolve();
    await moved.open();
    expect(f.methods.open).toHaveBeenCalledTimes(2);
    expect(f.methods.open.mock.lastCall?.[0]).toMatchObject({
      conversationId: "a",
      cwd: "/repo",
      expectedDraftCwd: "/chat",
      agentServer: "codex",
    });
    expect(moved.isChat).toBe(false);
    await moved.reopen();
    expect(f.methods.open.mock.lastCall?.[0]).not.toHaveProperty("expectedDraftCwd");
    f.repo.dispose();
  });

  it.each([false, true])(
    "keeps explicit selections when moving a draft (saved %s)",
    async (saved) => {
      const f = fixture();
      vi.spyOn(f.repo.agents, "cachedConfigFor").mockReturnValue({
        agentServer: "codex-acp",
        modes: null,
        availableCommands: [],
        promptCapabilities: null,
        agentInfo: null,
        cachedAt: "",
        configOptions: [
          {
            id: "mode",
            name: "Mode",
            type: "select",
            category: "mode",
            currentValue: "workspace-write",
            options: [
              { value: "workspace-write", name: "Workspace access" },
              { value: "read-only", name: "Read-only" },
            ],
          },
        ],
      });
      const s = f.repo.createSession("/chat", "codex-acp", "a", { isChat: true });
      if (saved) await s.open();
      await f.scope.setConfigOption("mode", "read-only");
      f.scope.selectPendingProject("/repo");
      if (!saved) expect(f.methods.open).not.toHaveBeenCalled();
      const moved = f.repo.getSessionByConversationId("a")!;
      await moved.open();
      expect(moved.configOptions[0]).toMatchObject({ currentValue: "read-only" });
      f.methods.sendBlocks.mockImplementationOnce(async (p) => {
        f.append("turnStarted", { turnId: "turn" });
        const seq = f.message(p.commandId, p.text);
        f.append("turnEnded", { turnId: "turn", status: "completed" });
        return { seq, commandId: p.commandId };
      });
      await f.scope.send("test", undefined);
      expect(f.methods.sendBlocks.mock.calls[0]![0]).toMatchObject({
        cwd: "/repo",
        draftConfig: { selections: { mode: "read-only" } },
      });
      f.repo.dispose();
    },
  );

  it("keeps a modes-only agent's draft selection across moves", async () => {
    const f = fixture();
    const s = f.repo.createSession("/chat", "local", "a", { isChat: true });
    await s.setMode("plan");
    f.scope.selectPendingProject("/repo");
    f.scope.selectPendingProject("/other");
    f.methods.sendBlocks.mockImplementationOnce(async (p) => {
      f.append("turnStarted", { turnId: "turn" });
      const seq = f.message(p.commandId, p.text);
      f.append("turnEnded", { turnId: "turn", status: "completed" });
      return { seq, commandId: p.commandId };
    });
    await f.scope.send("test", undefined);
    expect(f.methods.sendBlocks.mock.calls[0]![0].draftConfig?.modeId).toBe("plan");
    f.repo.dispose();
  });

  it.each([false, true])(
    "checks the previous directory after a lost first save response (already settled %s)",
    async (settled) => {
      const f = fixture();
      f.methods.open
        .mockRejectedValueOnce(new Error("lost response"))
        .mockRejectedValueOnce({ code: -32040, data: { reason: "ID_CONFLICT" } });
      const draft = f.repo.createSession("/first", "codex", "a");
      draft.persistPendingConversation();
      if (settled) await expect(draft.open()).rejects.toThrow("lost response");
      f.scope.selectPendingProject("/second");
      await f.repo.getSessionByConversationId("a")!.open();
      expect(f.methods.open.mock.calls[1]?.[0]).not.toHaveProperty("expectedDraftCwd");
      expect(f.methods.open.mock.lastCall?.[0]).toMatchObject({
        conversationId: "a",
        expectedDraftCwd: "/first",
        cwd: "/second",
      });
      f.repo.dispose();
    },
  );

  it("does not move a saved draft when restoring a stale sidebar row", async () => {
    const f = fixture();
    f.repo.createSession("/first", "codex", "a");
    f.scope.selectPendingProject("/repo");
    expect(f.methods.open).not.toHaveBeenCalled();
    await f.repo.getSessionByConversationId("a")!.open();
    const restored = f.repo.createSession("/first", "codex", "a", {
      isPendingConversationPersisted: true,
    });
    await restored.open();
    expect(f.methods.open.mock.lastCall?.[0]).not.toHaveProperty("expectedDraftCwd");
    f.repo.dispose();
  });

  it("switches the agent of a persisted draft without sending creation fields or replaying the switch", async () => {
    const f = fixture();
    await f.repo.createSession("/repo", "codex", "a").open();
    const local = f.repo.createSession("/repo", "local", "a");
    await local.open();
    expect(f.methods.open).toHaveBeenLastCalledWith({
      conversationId: "a",
      intent: "draft",
      expectedDraftAgentServer: "codex",
      agentServer: "local",
    });
    await local.reopen();
    const request = f.methods.open.mock.lastCall?.[0];
    expect(request).toMatchObject({ intent: "draft", agentServer: "local", cwd: "/repo" });
    expect(request).not.toHaveProperty("expectedDraftAgentServer");
    f.repo.dispose();
  });

  it("settles a first send on its own terminal row and preserves one bubble across a delayed Ack", async () => {
    const f = fixture();
    f.repo.createSession("/repo", "codex", "a");
    expect(f.methods.open).not.toHaveBeenCalled();
    const gate = deferred<ConversationAck>();
    f.methods.sendBlocks.mockReturnValue(gate.promise);
    const done = vi.fn();
    const sent = f.scope.send("hello", undefined).then((id) => {
      done(id);
      return id;
    });
    await vi.waitFor(() => expect(f.methods.sendBlocks).toHaveBeenCalledTimes(1));
    const [{ commandId }] = f.methods.sendBlocks.mock.calls[0]!;
    f.append("sessionBound", f.binding);
    f.append("turnStarted", { turnId: "turn" });
    const ack = f.message(commandId, "hello");
    f.append("acp", {
      jsonrpc: "2.0",
      method: "session/update",
      params: {
        sessionId: "session-a",
        update: {
          sessionUpdate: "user_message_chunk",
          messageId: commandId,
          content: { type: "text", text: "hello" },
        },
      },
    });
    await vi.waitFor(() => expect(f.scope.events).toHaveLength(1));
    expect(done).not.toHaveBeenCalled();
    f.append("turnEnded", { turnId: "turn", status: "completed" });
    expect(await sent).toBe("session-a");
    gate.resolve({ seq: ack, commandId });
    expect(f.scope.events).toHaveLength(1);
    expect(f.scope.turns).toHaveLength(1);
    expect(f.scope.isSending).toBe(false);
    f.repo.dispose();
  });

  it("releases a follow-up when admitted so another can queue during the same turn", async () => {
    const f = fixture();
    await f.open();
    f.methods.sendBlocks.mockImplementationOnce(async (p) => {
      f.append("turnStarted", { turnId: "turn" });
      return { commandId: p.commandId, seq: f.message(p.commandId, p.text) };
    });
    expect(await f.scope.sendFollowUp("one")).toBe(true);
    expect(f.scope.isSending).toBe(false);
    expect(f.scope.isPrompting).toBe(true);
    expect(f.scope.canEnqueuePrompt).toBe(true);
    f.methods.sendBlocks.mockImplementationOnce(async (p) => ({
      commandId: p.commandId,
      seq: f.append("queueChanged", {
        action: "added",
        commandId: p.commandId,
        itemId: "two",
        text: p.text,
        content: p.content,
        revision: 1,
      }),
    }));
    expect(
      await f.scope.enqueuePrompt({
        text: "two",
        content: [{ type: "text", text: "two" }],
        cwd: "/repo",
      }),
    ).toBe(true);
    expect(f.methods.sendBlocks.mock.calls[1]?.[0].dispatch).toBe("queue");
    f.append("turnEnded", { turnId: "turn", status: "completed" });
    f.repo.dispose();
  });

  it("reports a rejected queue admission to the caller", async () => {
    const f = fixture();
    await f.open();
    f.append("turnStarted", { turnId: "turn" });
    f.message("first", "first");
    await vi.waitFor(() => expect(f.scope.canEnqueuePrompt).toBe(true));
    f.methods.sendBlocks.mockRejectedValueOnce(new Error("Queue unavailable"));
    expect(
      await f.scope.enqueuePrompt({
        text: "later",
        content: [{ type: "text", text: "later" }],
        cwd: "/repo",
      }),
    ).toBe(false);
    expect(f.scope.promptError?.error.message).toContain("Queue unavailable");
    f.repo.dispose();
  });

  it("admits queue and steer against the current turn and drains on composer interrupt", async () => {
    const f = fixture();
    await f.open();
    f.append("turnStarted", { turnId: "turn" });
    f.message("first", "first");
    await vi.waitFor(() => expect(f.scope.isRemoteWorking).toBe(true));
    expect(f.scope.isPrompting).toBe(false);
    expect(f.scope.canEnqueuePrompt).toBe(true);
    expect(f.scope.canSteerPrompt).toBe(true);
    f.methods.sendBlocks.mockImplementation(async (p) => {
      const seq =
        p.dispatch === "queue"
          ? f.append("queueChanged", {
              action: "added",
              commandId: p.commandId,
              itemId: "item",
              text: p.text,
              content: p.content,
              revision: 3,
            })
          : f.message(p.commandId, p.text, "turn", "steer");
      return { commandId: p.commandId, seq };
    });
    const admitted = f.scope.enqueuePrompt({
      text: "later",
      content: [{ type: "text", text: "later" }],
      cwd: "/repo",
    });
    expect(await admitted).toBe(true);
    await vi.waitFor(() => expect(f.scope.queuedPrompt?.id).toBe("item"));
    expect(f.scope.events).toHaveLength(1);
    await f.scope.steerPrompt("now");
    expect(f.methods.sendBlocks.mock.calls[1]?.[0]).toMatchObject({
      dispatch: "steer",
      turnId: "turn",
    });
    expect(f.scope.events).toHaveLength(2);
    f.methods.cancelTurn.mockImplementation(async (p) => ({
      commandId: p.commandId,
      seq: f.append("cancelRequested", { turnId: "turn" }),
    }));
    await f.scope.cancel({ sendQueuedPrompt: true });
    expect(f.methods.cancelTurn.mock.calls[0]?.[0]).toMatchObject({
      turnId: "turn",
      queuePolicy: "drain",
    });
    f.append("turnEnded", { turnId: "turn", status: "cancelled" });
    await vi.waitFor(() => expect(f.scope.isRemoteWorking).toBe(false));
    f.repo.dispose();
  });

  it("keeps a running turn non-writable in inspection mode", async () => {
    const f = fixture();
    try {
      f.append("turnStarted", { turnId: "turn" });
      await f.repo.loadSessionRecord("session-a", "/repo", { conversationId: "a" }, "codex", {
        readOnlyInspection: true,
      });
      expect(f.scope.isRemoteWorking).toBe(true);
      expect(f.scope.canEnqueuePrompt).toBe(false);
      expect(f.scope.canSteerPrompt).toBe(false);
    } finally {
      f.repo.dispose();
    }
  });

  it("allows queueing without advertising steering when the session cannot steer", async () => {
    const f = fixture();
    try {
      const session = (await f.open())!;
      const seq = f.append("sessionState", {
        legId: f.binding.legId,
        loadState: "ready",
        historyState: "ready",
        readOnly: false,
        capabilities: { steer: false },
      });
      await session.stream.waitFor(() => session.stream.cursor >= seq);
      const start = f.append("turnStarted", { turnId: "turn" });
      await session.stream.waitFor(() => session.stream.cursor >= start);
      expect(f.scope.canEnqueuePrompt).toBe(true);
      expect(f.scope.canSteerPrompt).toBe(false);
    } finally {
      f.repo.dispose();
    }
  });

  it("replays an interrupted turn and explicitly retries the original message without a second echo", async () => {
    const f = fixture();
    f.append("turnStarted", { turnId: "turn" });
    f.message("original", "hello");
    f.append("turnEnded", { turnId: "turn", status: "interrupted" });
    await f.open();
    expect(f.scope.promptError?.error.message).toMatch(/interrupted/i);
    expect(f.methods.sendBlocks).not.toHaveBeenCalled();
    f.methods.retry.mockImplementation(async (p) => {
      f.append("turnStarted", { turnId: "replacement" });
      const seq = f.message(p.commandId, "hello", "replacement", "start", "original");
      f.append("turnEnded", { turnId: "replacement", status: "completed" });
      return { seq, commandId: p.commandId };
    });
    await f.scope.retryLastPrompt();
    expect(f.methods.retry.mock.calls[0]?.[0]).toMatchObject({
      intent: "resend",
      failedTurnId: "turn",
    });
    expect(f.scope.events).toHaveLength(1);
    expect(f.scope.promptError).toBeNull();
    f.repo.dispose();
  });

  it("invalidates the session silently when the helper stops an agent for an update", async () => {
    const f = fixture();
    const session = await f.open();
    f.repo.handleAgentServerDidExit("codex");
    expect(f.scope.error).toBeNull();
    await session!.open();
    expect(f.methods.open).toHaveBeenCalledTimes(2);
    expect(f.scope.error).toBeNull();
    f.repo.dispose();
  });

  it.each([false, true])(
    "clears the restored agent exit unless a newer exit arrived: %s",
    async (exitDuringOpen) => {
      const f = fixture();
      const session = await f.open();
      f.repo.handleAgentServerDidExit("codex", "old process");
      const open = f.methods.open.getMockImplementation()!;
      f.methods.open.mockImplementationOnce(async (params) => {
        expect(f.scope.error).toBeNull();
        if (exitDuringOpen) {
          f.repo.handleAgentServerDidExit("codex", "new process");
          expect(f.scope.error?.message).toBe("ACP agent server exited");
        }
        return open(params);
      });
      // Selecting the cached conversation follows normal open, including after an exit.
      await session!.open();
      expect(f.methods.open).toHaveBeenCalledTimes(2);
      if (exitDuringOpen) expect(f.scope.error?.message).toBe("ACP agent server exited");
      else expect(f.scope.error).toBeNull();
      expect(f.methods.sendBlocks).not.toHaveBeenCalled();
      f.repo.dispose();
    },
  );

  it.each([true, false])(
    "reconnects without resending when process exit precedes settlement: %s",
    async (exitFirst) => {
      const f = fixture();
      await f.open();
      f.append("turnStarted", { turnId: "crashed" });
      f.message("one", "first", "crashed");
      await vi.waitFor(() => expect(f.scope.isRemoteWorking).toBe(true));
      const exit = () => f.repo.handleAgentServerDidExit("codex", "exit status 17");
      if (exitFirst) exit();
      f.append("turnEnded", { turnId: "crashed", status: "failed" });
      await vi.waitFor(() => expect(f.scope.isRemoteWorking).toBe(false));
      if (!exitFirst) exit();
      expect(f.scope.error?.message).toBe("ACP agent server exited");
      expect(f.scope.promptError).toBeNull();
      f.methods.retry.mockImplementation(async ({ commandId }) => ({
        commandId,
        seq: f.append("operationSettled", { commandId, operation: "retry", outcome: "succeeded" }),
      }));
      const opens = f.methods.open.mock.calls.length;
      await f.scope.retryAfterError();
      expect(f.methods.open).toHaveBeenCalledTimes(opens);
      expect(f.methods.retry).toHaveBeenCalledWith(
        expect.objectContaining({ failedTurnId: "crashed", intent: "restore" }),
      );
      expect(f.scope.error).toBeNull();
      expect(f.scope.promptError).toBeNull();
      expect(f.methods.sendBlocks).not.toHaveBeenCalled();
      f.repo.dispose();
    },
  );

  it("preserves a provider error across replay and sends only the next message on a bound session", async () => {
    const f = fixture();
    f.append("turnStarted", { turnId: "turn" });
    f.message("original", "first");
    f.append("futureEvent", null);
    f.append("turnEnded", {
      turnId: "turn",
      status: "failed",
      error: { code: -32000, message: "Model unavailable", data: { model: "selected" } },
    });
    await f.open();
    expect(f.scope.promptError?.error).toMatchObject({
      code: -32000,
      message: "Model unavailable",
      data: { model: "selected" },
    });
    f.methods.sendBlocks.mockImplementation(async (p) => {
      f.append("turnStarted", { turnId: "next" });
      const seq = f.message(p.commandId, p.text, "next");
      f.append("turnEnded", { turnId: "next", status: "completed" });
      return { commandId: p.commandId, seq };
    });
    await f.scope.send("second", undefined);
    expect(f.methods.sendBlocks.mock.calls[0]?.[0]).toMatchObject({
      text: "second",
      content: [{ type: "text", text: "second" }],
    });
    f.repo.dispose();
  });

  it("keeps the selected pane claimed while the document is hidden", async () => {
    const f = fixture();
    const release = f.repo.claimVisibleConversation("a");
    await f.open();
    const hidden = vi.spyOn(document, "hidden", "get").mockReturnValue(true);
    try {
      document.dispatchEvent(new Event("visibilitychange"));
      expect(f.methods.setPresence).toHaveBeenLastCalledWith({
        subscriptionId: f.methods.subscribeV2.mock.calls[0]![0].subscriptionId,
        visible: true,
        focused: false,
      });
    } finally {
      hidden.mockRestore();
      release();
      f.repo.dispose();
    }
  });

  it("renders an autonomous Claude message after the prompt has ended", async () => {
    const f = fixture();
    f.binding.agentServer = "claude-acp";
    f.append("sessionBound", f.binding);
    f.append("turnStarted", { turnId: "turn" });
    f.append("turnEnded", { turnId: "turn", status: "completed" });
    const s = (await f.open())!;
    f.append("acp", {
      jsonrpc: "2.0",
      method: "session/update",
      params: {
        sessionId: f.binding.sessionId,
        update: {
          sessionUpdate: "agent_message_chunk",
          content: { type: "text", text: "Background command finished" },
          _meta: { "_claude/origin": { kind: "task-notification" } },
        },
      },
    });
    await vi.waitFor(() =>
      expect(JSON.stringify(s.events)).toContain("Background command finished"),
    );
    expect(s.isPromptActive).toBe(false);
    f.repo.dispose();
  });

  it("keeps split routes and presence independent when a first page arrives after switching panes", async () => {
    const f = fixture();
    const gate = deferred<ConversationSubscriptionV2>();
    f.methods.subscribeV2.mockImplementationOnce(() => gate.promise);
    const releaseA = f.repo.claimVisibleConversation("a");
    const loadingA = f.open();
    await vi.waitFor(() => expect(f.methods.subscribeV2).toHaveBeenCalledTimes(1));
    const { subscriptionId } = f.methods.subscribeV2.mock.calls[0]![0];
    releaseA();
    f.select("b");
    const releaseB = f.repo.claimVisibleConversation("b");
    await f.open("b");
    gate.resolve({
      subscriptionId,
      headSeq: 1,
      storeId: "store",
      revision: 1,
      events: [
        {
          conversationId: "a",
          seq: 1,
          at: "2026-01-01T00:00:00Z",
          kind: "turnStarted",
          data: { turnId: "only-a" },
        },
      ],
    });
    await loadingA;
    expect(f.scope.isPrompting).toBe(false);
    expect(f.methods.setPresence).toHaveBeenCalledWith({
      subscriptionId,
      visible: false,
      focused: false,
    });
    f.select("a");
    expect(f.scope.isRemoteWorking).toBe(true);
    releaseB();
    f.repo.dispose();
    expect(f.listeners.size).toBe(0);
    expect(f.reconnect.size).toBe(0);
  });

  it("promotes an inspected conversation once and keeps its writable pane when another preview opens", async () => {
    const f = fixture();
    const inspect = () =>
      f.repo.loadSessionRecord("session-a", "/repo", { conversationId: "a" }, "codex", {
        readOnlyInspection: true,
      });
    const preview = await inspect();
    expect(preview?.sessionInfo?.readOnly).toBe(true);
    expect(await f.open()).toBe(preview);
    expect(preview?.sessionInfo?.readOnly).toBe(false);
    expect(await inspect()).toBe(preview);
    expect(preview?.sessionInfo?.readOnly).toBe(false);
    expect(f.methods.open.mock.calls.map(([p]) => p.intent)).toEqual(["inspect", "view"]);
    f.repo.dispose();
  });

  it("opens saved mode-only history with a null provider mode list", async () => {
    const f = fixture();
    f.append("configState", {
      legId: "leg",
      options: [],
      availableCommands: [],
      modes: { currentModeId: "plan", availableModes: null },
    });
    const session = await f.open();
    expect(session?.modes).toEqual({ currentModeId: "plan", availableModes: [] });
    f.repo.dispose();
  });

  it.each([
    ["configState", { legId: "leg", options: "broken" }],
    ["cancelRequested", {}],
    ["turnEnded", { turnId: "t", status: "invalid" }],
    ["approvalRequested", { approval: { id: "missing-identity" } }],
    ["approvalResolved", { requestSeq: 0, reason: "answered" }],
  ])("retains the good prefix and fences writes after malformed %s", async (kind, data) => {
    const f = fixture();
    f.message("one", "first");
    f.append(kind as string, data);
    expect(await f.open()).toBeNull();
    expect(f.scope.events).toHaveLength(1);
    expect(f.scope.error?.message).toContain("a seq 2");
    expect(f.methods.subscribeV2).toHaveBeenCalledTimes(2);
    await f.scope.send("next", undefined);
    expect(f.methods.sendBlocks).not.toHaveBeenCalled();
    f.repo.dispose();
  });
});

describe("owned session recovery and presentation", () => {
  it.each(["retry", "new"])(
    "keeps a rejected resume separate from the next send (%s)",
    async (action) => {
      const f = fixture();
      await f.open();
      f.methods.sendBlocks.mockRejectedValueOnce({ code: -32603, message: "no rollout found" });
      await f.scope.send("original", undefined);
      expect(f.scope.promptError?.prompt).toBe("original");
      const original = f.methods.sendBlocks.mock.calls[0]![0];
      f.methods.sendBlocks.mockImplementationOnce(async (p) => {
        f.append("turnStarted", { turnId: "turn" });
        const seq = f.message(p.commandId, p.text);
        f.append("turnEnded", { turnId: "turn", status: "completed" });
        return { seq, commandId: p.commandId };
      });
      if (action === "retry") await f.scope.retryLastPrompt();
      else await f.scope.send("replacement", undefined);
      expect(f.methods.sendBlocks).toHaveBeenCalledTimes(2);
      const next = f.methods.sendBlocks.mock.calls[1]![0];
      if (action === "retry") {
        expect(next.commandId).not.toBe(original.commandId);
        expect(next).toEqual({ ...original, commandId: next.commandId });
      } else {
        expect(next.text).toBe("replacement");
        expect(JSON.stringify(next.content)).not.toContain("original");
      }
      expect(f.scope.promptError).toBeNull();
      expect(f.scope.events).toHaveLength(1);
      f.repo.dispose();
    },
  );

  it.each([
    { code: -32603, message: "no rollout found" },
    { code: -32040, message: "busy", data: { reason: "BUSY" } },
  ])("retries the displayed prompt after an earlier failed turn ($message)", async (error) => {
    const f = fixture();
    try {
      f.append("turnStarted", { turnId: "turn" });
      f.message("original", "first");
      f.append("turnEnded", { turnId: "turn", status: "failed", detail: "first failed" });
      await f.open();
      f.methods.sendBlocks.mockRejectedValueOnce(error);
      await f.scope.send("second", undefined);
      const original = f.methods.sendBlocks.mock.calls[0]![0];
      expect(f.scope.promptError?.prompt).toEqual("second");
      f.methods.sendBlocks.mockImplementationOnce(async (p) => {
        if (p.commandId === original.commandId) throw error;
        f.append("turnStarted", { turnId: "replacement" });
        const seq = f.message(p.commandId, p.text, "replacement");
        f.append("turnEnded", { turnId: "replacement", status: "completed" });
        return { seq, commandId: p.commandId };
      });
      await f.scope.retryLastPrompt();
      expect(f.methods.retry).not.toHaveBeenCalled();
      expect(f.methods.sendBlocks.mock.calls[1]?.[0].text).toEqual("second");
      expect(f.scope.promptError).toBeNull();
      expect(f.scope.events).toHaveLength(2);
    } finally {
      f.repo.dispose();
    }
  });

  it.each(["first", "second"])(
    "keeps Retry on the second prompt when the %s reply was lost",
    async (lost) => {
      const f = fixture();
      try {
        if (lost === "second") {
          f.append("turnStarted", { turnId: "old" });
          f.message("original", "first", "old");
          f.append("turnEnded", { turnId: "old", status: "failed", detail: "first failed" });
        }
        await f.open();
        f.methods.sendBlocks.mockRejectedValueOnce(new Error("connection lost"));
        await f.scope.send(lost, undefined);
        const rejected = { code: -32040, message: "busy", data: { reason: "BUSY" } };
        f.methods.sendBlocks.mockRejectedValueOnce(rejected);
        if (lost === "first") await f.scope.send("second", undefined);
        else await f.scope.retryLastPrompt();
        expect(f.scope.promptError?.prompt).toEqual("second");
        const rejectedCommand = f.methods.sendBlocks.mock.calls[1]![0];
        expect(rejectedCommand.text).toBe("second");
        if (lost === "second")
          expect(rejectedCommand).toEqual(f.methods.sendBlocks.mock.calls[0]![0]);
        f.methods.sendBlocks.mockImplementationOnce(async (p) => {
          f.append("turnStarted", { turnId: "next" });
          const seq = f.message(p.commandId, p.text, "next");
          f.append("turnEnded", { turnId: "next", status: "completed" });
          return { seq, commandId: p.commandId };
        });
        await f.scope.retryLastPrompt();
        expect(f.methods.retry).not.toHaveBeenCalled();
        const retry = f.methods.sendBlocks.mock.calls[2]![0];
        expect(retry.text).toBe("second");
        expect(retry.commandId).not.toBe(rejectedCommand.commandId);
        expect(f.scope.promptError).toBeNull();
      } finally {
        f.repo.dispose();
      }
    },
  );

  it("retries a lost reply with the identical payload and command ID", async () => {
    const f = fixture();
    await f.open();
    f.methods.sendBlocks.mockRejectedValueOnce(new Error("connection lost"));
    await f.scope.send("once", undefined);
    const original = f.methods.sendBlocks.mock.calls[0]![0];
    expect(f.scope.promptError?.error.message).toContain("connection lost");
    f.methods.sendBlocks.mockImplementationOnce(async (p) => {
      f.append("turnStarted", { turnId: "turn" });
      const seq = f.message(p.commandId, p.text);
      f.append("turnEnded", { turnId: "turn", status: "completed" });
      return { seq, commandId: p.commandId };
    });
    await f.scope.retryLastPrompt();
    expect(f.methods.sendBlocks.mock.calls[1]![0]).toEqual(original);
    expect(f.methods.retry).not.toHaveBeenCalled();
    expect(f.scope.events).toHaveLength(1);
    expect(f.scope.promptError).toBeNull();
    f.repo.dispose();
  });

  it("restarts a warm subscription from its cursor and mutes catch-up completion events", async () => {
    const f = fixture();
    f.append("turnStarted", { turnId: "turn" });
    f.message("first", "first");
    await f.open();
    const completed = vi.fn();
    f.repo.emitter.addEventListener("session:turn-completed", completed);
    const callbacks = [...f.listeners];
    f.listeners.clear();
    f.append("turnEnded", { turnId: "turn", status: "completed" });
    callbacks.forEach((fn) => f.listeners.add(fn));
    f.reconnect.forEach((fn) => fn());
    await vi.waitFor(() => expect(f.scope.isRemoteWorking).toBe(false));
    expect(f.methods.subscribeV2.mock.calls.at(-1)?.[0].afterSeq).toBe(2);
    expect(f.scope.events).toHaveLength(1);
    expect(completed).not.toHaveBeenCalled();
    f.repo.dispose();
  });

  it("switches draft effort choices with the model before first send", async () => {
    const f = fixture();
    const effort = (currentValue: string, extra: string) => ({
      id: "reasoning_effort",
      name: "Reasoning effort",
      category: "thought_level" as const,
      type: "select" as const,
      currentValue,
      options: [currentValue, extra].map((value) => ({ value, name: value })),
    });
    const luna = effort("medium", "low");
    const astra = effort("high", "ultra");
    vi.spyOn(f.repo.agents, "cachedConfigFor").mockReturnValue({
      agentServer: "codex",
      modes: null,
      availableCommands: [],
      promptCapabilities: null,
      agentInfo: null,
      cachedAt: "",
      configOptions: [
        {
          id: "model",
          name: "Model",
          type: "select",
          category: "model",
          currentValue: "luna",
          options: [
            { value: "luna", name: "Luna", _meta: { "camber/modelEffort": luna } },
            { value: "astra", name: "Astra", _meta: { "camber/modelEffort": astra } },
            { value: "none", name: "None", _meta: { "camber/modelEffort": null } },
          ],
        },
        luna,
      ],
    });
    vi.spyOn(f.repo.agents, "defaultConfigOptionsFor").mockReturnValue({
      model: "astra",
      reasoning_effort: "ultra",
    });
    vi.spyOn(f.repo.agents, "recordUserConfigSelection").mockImplementation(() => {});
    const s = f.repo.createSession("/repo", "codex", "a");
    const selected = () => s.configOptions.find((o) => o.id === "reasoning_effort");
    expect(selected()).toEqual({ ...astra, currentValue: "ultra" });
    await s.setConfigOption("reasoning_effort", "high");
    await s.setConfigOption("model", "luna");
    expect(selected()).toEqual(luna);
    await s.setConfigOption("model", "none");
    expect(selected()).toBeUndefined();
    await s.setConfigOption("model", "astra");
    expect(selected()).toEqual({ ...astra, currentValue: "ultra" });
    expect(f.methods.open).not.toHaveBeenCalled();
    f.repo.dispose();
  });

  it("carries explicit draft selections into first-send admission without creating a session on selection", async () => {
    const f = fixture();
    const s = f.repo.createSession("/repo", "codex", "a");
    await s.setMode("plan");
    expect(f.methods.open).not.toHaveBeenCalled();
    f.methods.sendBlocks.mockImplementationOnce(async (p) => {
      f.append("turnStarted", { turnId: "turn" });
      const seq = f.message(p.commandId, p.text);
      f.append("turnEnded", { turnId: "turn", status: "completed" });
      return { seq, commandId: p.commandId };
    });
    await f.scope.send("plan this", undefined);
    expect(f.methods.sendBlocks.mock.calls[0]![0].draftConfig).toEqual({
      modeId: "plan",
      selections: {},
    });
    f.repo.dispose();
  });

  it("keeps loaded debug records local even when their session ID matches a live record", async () => {
    const f = fixture();
    const live = await f.open();
    const local = await f.repo.loadDebugDump(
      [
        {
          _type: "notification",
          _direction: "incoming",
          method: "session/update",
          params: {
            sessionId: "session-a",
            update: {
              sessionUpdate: "agent_message_chunk",
              content: { type: "text", text: "imported" },
            },
          },
        },
      ],
      "codex",
    );
    f.select(local.conversationId);
    expect(f.scope.events).toHaveLength(1);
    expect(f.scope.isReadOnly).toBe(true);
    expect(f.repo.getSessionById("session-a", "codex")).toBe(live);
    expect(local.sessionInfo?.conversationId).toBe(local.conversationId);
    await f.scope.send("bad", undefined);
    expect(f.methods.sendBlocks).not.toHaveBeenCalled();
    expect(f.methods.open).toHaveBeenCalledTimes(1);
    f.repo.dispose();
  });
});

it("applies external payloads only after verifying every chunk and the digest", async () => {
  const { webcrypto, createHash } = await import("node:crypto");
  const { prepareContent, hydratePayload } = await import("./sessionTransport");
  vi.stubGlobal("crypto", webcrypto);
  try {
    const image = { type: "image" as const, mimeType: "image/png", data: "a".repeat(290_000) };
    const bytes = Buffer.from(JSON.stringify([image]));
    const digest = createHash("sha256").update(bytes).digest("hex");
    const beginUpload = vi.fn<typeof sessionMethods.beginUpload>().mockResolvedValue({});
    const writeUpload = vi.fn<typeof sessionMethods.writeUpload>().mockResolvedValue({});
    const readPayload = vi.fn<typeof sessionMethods.readPayload>(async (p) => ({
      bytes: bytes.subarray(p.offset, p.offset + p.length).toString("base64"),
      total: bytes.length,
      digest,
    }));
    const port: SessionTransport = {
      storeId: "store",
      onAppend: () => () => {},
      onReconnect: () => () => {},
      methods: {
        ...sessionMethods,
        beginUpload,
        writeUpload,
        finishUpload: vi.fn(async () => ({ handle: "uploaded" })),
        readPayload,
      },
    };
    expect(await prepareContent(port, "a", [image])).toEqual({
      content: [],
      uploadHandle: "uploaded",
    });
    expect(beginUpload.mock.calls[0]?.[0]).toMatchObject({
      conversationId: "a",
      size: bytes.length,
      digest,
    });
    expect(
      Buffer.concat(writeUpload.mock.calls.map(([p]) => Buffer.from(p.bytes, "base64"))),
    ).toEqual(bytes);
    expect(await hydratePayload(port, "a", 7, { size: bytes.length, digest })).toEqual([image]);
    expect(readPayload.mock.calls.map(([p]) => p.offset)).toEqual([0, 262144]);
    bytes[0] = 0;
    await expect(hydratePayload(port, "a", 7, { size: bytes.length, digest })).rejects.toThrow(
      "digest mismatch",
    );
  } finally {
    vi.unstubAllGlobals();
  }
});

it("atomically replaces a rebound leg's replay without appending a duplicate prefix", async () => {
  const f = fixture();
  f.append("sessionBound", f.binding);
  f.message("m", "previous");
  await f.open();
  f.append("sessionBound", f.binding);
  f.append("acp", {
    jsonrpc: "2.0",
    method: "session/update",
    params: {
      sessionId: f.binding.sessionId,
      update: {
        sessionUpdate: "user_message_chunk",
        messageId: "m2",
        content: { type: "text", text: "replacement" },
      },
    },
  });
  const s = f.repo.getSessionByConversationId("a")!;
  await vi.waitFor(() => expect(s.stream.cursor).toBe(4));
  expect(f.scope.events[0]).toMatchObject({ content: [{ text: "previous" }] });
  f.append("historyRebased", {
    activeLegId: "leg",
    previousRevision: 1,
    revision: 2,
    legacyLegs: [],
    stagedReplayRange: { firstSeq: 4, lastSeq: 4 },
  });
  await vi.waitFor(() =>
    expect(f.scope.events[0]).toMatchObject({ content: [{ text: "replacement" }] }),
  );
  expect(f.scope.events).toHaveLength(1);
  f.repo.dispose();
});

it("combines the pane's prioritize and interrupt pair into one checked dispatch", async () => {
  const f = fixture();
  await f.open();
  f.append("turnStarted", { turnId: "turn" });
  for (const [revision, id] of [
    [2, "first"],
    [3, "second"],
  ] as const) {
    f.append("queueChanged", { commandId: id, itemId: id, text: id, action: "added", revision });
  }
  await vi.waitFor(() => expect(f.scope.queuedPrompts).toHaveLength(2));
  const update = vi.spyOn(f.methods, "updateQueue").mockImplementation(async (p) => ({
    commandId: p.commandId,
    seq: f.append("queueChanged", {
      action: "moved",
      commandId: "second",
      itemId: "second",
      text: "second",
      beforeItemId: "first",
      revision: 4,
    }),
  }));
  f.scope.prioritizeQueuedPrompt("second");
  await f.scope.cancel({ sendQueuedPrompt: true });
  expect(update).toHaveBeenCalledTimes(1);
  expect(update.mock.calls[0]![0]).toMatchObject({
    action: "dispatch",
    itemId: "second",
    dispatchPolicy: "interrupt",
    expectedQueueRevision: 3,
  });
  expect(f.methods.cancelTurn).not.toHaveBeenCalled();
  expect(f.scope.queuedPrompt?.id).toBe("second");
  f.repo.dispose();
});

it("reconnects from a stream error when the user retries", async () => {
  const f = fixture();
  await f.open();
  const session = f.repo.getSessionByConversationId("a")!;
  session.stream.error = new Error("failed read");
  await session.retryAfterError();
  expect(f.methods.open).toHaveBeenCalledTimes(2);
  expect(session.stream.ready).toBe(true);
  f.repo.dispose();
});

it.each([false, true])(
  "recovers a replacement draft after a lost first open (persisted %s)",
  async (persisted) => {
    const f = fixture();
    const gate = deferred<void>();
    f.methods.open.mockImplementationOnce(async () => {
      await gate.promise;
      throw new Error("lost");
    });
    f.repo.createSession("/repo", "codex", "a").persistPendingConversation();
    await vi.waitFor(() => expect(f.methods.open).toHaveBeenCalledOnce());
    const replacement = f.repo.createSession("/repo", "local", "a");
    if (persisted)
      f.methods.open.mockRejectedValueOnce({ code: -32040, data: { reason: "ID_CONFLICT" } });
    gate.resolve();
    await replacement.open();
    expect(f.methods.open.mock.calls[1]?.[0]).toMatchObject({ agentServer: "local", cwd: "/repo" });
    if (persisted)
      expect(f.methods.open.mock.lastCall?.[0]).toMatchObject({
        expectedDraftAgentServer: "codex",
      });
    expect(replacement.stream.ready).toBe(true);
    f.repo.dispose();
  },
);

it("retries a temporarily unavailable payload at the same cursor", async () => {
  const { createHash, webcrypto } = await import("node:crypto");
  vi.stubGlobal("crypto", webcrypto);
  const f = fixture();
  try {
    const bytes = Buffer.from(
      JSON.stringify({
        turnId: "turn",
        messageId: "m",
        commandId: "cmd",
        dispatch: "start",
        text: "ok",
        content: [{ type: "text", text: "ok" }],
      }),
    );
    const digest = createHash("sha256").update(bytes).digest("hex");
    f.methods.readPayload = vi
      .fn()
      .mockRejectedValueOnce(new Error("busy"))
      .mockRejectedValueOnce(new Error("lost"))
      .mockResolvedValue({ bytes: bytes.toString("base64"), total: bytes.length, digest });
    f.append("userMessage", { payloadRef: { size: bytes.length, digest } });
    const opening = f.open();
    await vi.waitFor(() => expect(f.methods.readPayload).toHaveBeenCalledTimes(2));
    f.reconnect.forEach((fn) => fn());
    expect((await opening)?.stream.cursor).toBe(1);
  } finally {
    f.repo.dispose();
    vi.unstubAllGlobals();
  }
});

it.each(["uncertain", "rejected"])(
  "renews uploads for a %s send without duplicating delivery",
  async (kind) => {
    const { webcrypto } = await import("node:crypto");
    vi.stubGlobal("crypto", webcrypto);
    const f = fixture();
    try {
      await f.open();
      f.methods.beginUpload = vi.fn().mockResolvedValue({});
      f.methods.writeUpload = vi.fn().mockResolvedValue({});
      f.methods.finishUpload = vi
        .fn()
        .mockResolvedValueOnce({ handle: "old" })
        .mockResolvedValueOnce({ handle: "new" });
      if (kind === "uncertain") {
        f.methods.sendBlocks
          .mockRejectedValueOnce(new Error("lost"))
          .mockRejectedValueOnce({ code: -32040, data: { reason: "NOT_FOUND" } });
      } else {
        f.methods.sendBlocks.mockRejectedValueOnce({ code: -32603, message: "no rollout found" });
      }
      f.methods.sendBlocks.mockImplementationOnce(async (p) => {
        f.append("turnStarted", { turnId: "turn" });
        const seq = f.message(p.commandId, "confirmed");
        f.append("turnEnded", { turnId: "turn", status: "completed" });
        return { seq, commandId: p.commandId };
      });
      await f.scope.send("x".repeat(290000), undefined);
      await f.scope.retryLastPrompt();
      const sends = f.methods.sendBlocks.mock.calls.map(([args]) => args);
      expect(sends.map((p) => p.uploadHandle)).toEqual(
        kind === "uncertain" ? ["old", "old", "new"] : ["old", "new"],
      );
      if (kind === "uncertain") expect(sends[1]).toEqual(sends[0]);
      expect(sends.at(-1)?.commandId).not.toBe(sends[0]?.commandId);
      expect(f.scope.events).toHaveLength(1);
    } finally {
      f.repo.dispose();
      vi.unstubAllGlobals();
    }
  },
);

it("clears a previous history failure after a healthy reopen at the same head", async () => {
  const f = fixture();
  const session = (await f.open())!;
  session.model.historyFailure = new Error("history unavailable");
  await session.retryAfterError();
  expect(f.methods.subscribeV2).toHaveBeenCalledTimes(2);
  expect(session.model.historyFailure).toBeNull();
  f.repo.dispose();
});

it("trims idle persisted drafts but preserves an unsaved mode selection", async () => {
  const f = fixture();
  const selected = f.repo.createSession("/repo", "codex", "selected");
  await selected.open();
  await selected.setMode("plan");
  for (let i = 0; i < 5; i++) {
    const id = "draft-" + i;
    const release = f.repo.claimVisibleConversation(id);
    await f.repo.createSession("/repo", "codex", id).open();
    release();
  }
  expect(f.repo.getSessionByConversationId("selected")).toBe(selected);
  expect(f.repo.getSessionByConversationId("draft-0")).toBeFalsy();
  expect(f.methods.unsubscribe).toHaveBeenCalled();
  f.repo.dispose();
});

it("replays the entire unacknowledged batch if the subscription changes during hydration", async () => {
  const { createHash, webcrypto } = await import("node:crypto");
  vi.stubGlobal("crypto", webcrypto);
  const f = fixture();
  try {
    const subscribe = f.methods.subscribeV2.getMockImplementation()!;
    f.methods.subscribeV2.mockImplementation(async (p) => ({
      ...(await subscribe(p)),
      pagedHistory: true,
    }));
    const session = (await f.open())!;
    const [apply] = f.listeners;
    const { subscriptionId } = f.methods.subscribeV2.mock.calls[0]![0];
    const bytes = Buffer.from(
      JSON.stringify({ turnId: "t", commandId: "q", dispatch: "start", text: "once" }),
    );
    const digest = createHash("sha256").update(bytes).digest("hex");
    const payload = { bytes: bytes.toString("base64"), total: bytes.length, digest };
    const blocked = deferred<typeof payload>();
    f.methods.readPayload = vi.fn().mockReturnValueOnce(blocked.promise).mockResolvedValue(payload);
    // Keep the durable fixture log and deliver its rows together.
    f.listeners.delete(apply!);
    f.append("turnStarted", { turnId: "t" });
    f.append("userMessage", { payloadRef: { size: bytes.length, digest } });
    f.listeners.add(apply!);
    const page = await f.methods.subscribeV2.getMockImplementation()!({
      subscriptionId,
      conversationId: "a",
      storeId: "store",
      afterSeq: 0,
    });
    const old = apply!({ subscriptionId, events: page.events });
    await vi.waitFor(() => expect(f.methods.readPayload).toHaveBeenCalledOnce());
    expect(f.methods.readPayload).toHaveBeenCalledWith(expect.objectContaining({ subscriptionId }));
    expect(session.stream.cursor).toBe(0);
    await session.stream.connect();
    expect(f.methods.subscribeV2.mock.lastCall?.[0].afterSeq).toBe(0);
    blocked.resolve(payload);
    await expect(old).rejects.toThrow("retired");
    expect(session.stream.cursor).toBe(2);
    expect(session.events).toHaveLength(1);
  } finally {
    f.repo.dispose();
    vi.unstubAllGlobals();
  }
});
