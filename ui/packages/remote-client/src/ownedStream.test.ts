import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import {
  OWNED_DELIVERY_METHOD,
  negotiateSubscription,
  readOwnedConversationCapability,
} from "./ownedStream";
import { RemoteHost, type RemoteHostCallbacks } from "./remoteHost";
import { CONNECTION_LOST_MESSAGE } from "./wsRpc";

const storeId = "87197113-4f71-4fc7-afbf-91452f9b397e";
const capability = { mode: "owned", protocolVersion: 2, storeId };
const subscribeMethod = "amber/conversation/subscribeV2";
const activateMethod = "amber/conversation/activateSubscription";
const subscriptionId = "3354b522-3201-4fae-bf50-76a3e339a974";

class FakeSocket {
  static readonly OPEN = 1;
  static readonly CLOSED = 3;
  static sockets: FakeSocket[] = [];

  readyState = 0;
  onopen?: () => void;
  onclose?: () => void;
  onmessage?: (event: { data: string }) => void;
  sent: { id: number; method: string; params: unknown }[] = [];

  constructor(readonly url: string) {
    FakeSocket.sockets.push(this);
  }

  open() {
    this.readyState = FakeSocket.OPEN;
    this.onopen?.();
  }

  close() {
    this.readyState = FakeSocket.CLOSED;
    this.onclose?.();
  }

  receive(message: object) {
    this.onmessage?.({ data: JSON.stringify({ jsonrpc: "2.0", ...message }) });
  }

  send(frame: string) {
    this.sent.push(JSON.parse(frame));
  }
}

function bootstrap(mode: unknown, callbacks: RemoteHostCallbacks = {}) {
  vi.stubGlobal(
    "fetch",
    vi.fn(async (url: string) => {
      if (url === "/api/me") return Response.json({ deviceId: "device" });
      expect(url).toBe("/api/ws-ticket");
      return Response.json({
        ticket: "single+use",
        rpcNamespace: "amber",
        conversationCapability: mode,
      });
    }),
  );
  return new RemoteHost(callbacks);
}

async function socketAt(index: number) {
  await vi.advanceTimersByTimeAsync(0);
  const socket = FakeSocket.sockets[index];
  expect(socket).toBeDefined();
  return socket!;
}

function webviewMessages(host: RemoteHost) {
  const commands: { command: string; payload: unknown[] }[] = [];
  host.webviewRpcListener.addEventListener("message", (event) => {
    const { command, payload, requestId } = event.data;
    commands.push({ command, payload });
    host.webviewResponseHandler(command, { requestId });
  });
  return commands;
}

function event(seq: number) {
  return {
    conversationId: "conversation",
    seq,
    at: "2026-01-01T00:00:00Z",
    kind: "turnStarted",
    data: { turnId: "turn" },
  };
}

function delivery(seq: number) {
  return { subscriptionId, event: event(seq) };
}

describe("RemoteHost owned WebSocket transport", () => {
  beforeEach(() => {
    vi.useFakeTimers();
    vi.stubGlobal("WebSocket", FakeSocket);
    FakeSocket.sockets = [];
  });

  afterEach(() => {
    vi.clearAllTimers();
    vi.useRealTimers();
    vi.unstubAllGlobals();
  });

  it("negotiates v2, forwards delivery separately, and preserves structured errors", async () => {
    const host = bootstrap(capability);
    const commands = webviewMessages(host);
    await host.handleHostRequest("ready", []);
    const socket = await socketAt(0);
    expect(new URL(socket.url).searchParams.get("conversationProtocol")).toBe("2");
    expect(new URL(socket.url).searchParams.get("ticket")).toBe("single+use");
    socket.open();
    expect(await host.getConversationCapability()).toEqual(capability);

    const params = { conversationId: "conversation", subscriptionId, storeId, afterSeq: 0 };
    const subscribe = host.handleHostRequest("jsonrpc", [subscribeMethod, params]);
    expect(socket.sent).toEqual([{ id: 1, method: subscribeMethod, params, jsonrpc: "2.0" }]);
    const page = { subscriptionId, storeId, headSeq: 1, revision: 0, events: [event(1)] };
    socket.receive({ id: 1, result: page });
    expect(await subscribe).toEqual(page);
    expect(commands).toEqual([]);

    const activation = host.handleHostRequest("jsonrpc", [activateMethod, { subscriptionId }]);
    socket.receive({ id: 2, result: {} });
    socket.receive({ method: OWNED_DELIVERY_METHOD, params: delivery(2) });
    await activation;
    expect(commands).toEqual([{ command: "conversationDidAppend", payload: [delivery(2)] }]);

    const failed = host.handleHostRequest("jsonrpc", [activateMethod, { subscriptionId }]);
    const error = { code: -32040, message: "subscription expired", data: { reason: "NOT_FOUND" } };
    socket.receive({ id: 3, error });
    await expect(failed).rejects.toMatchObject(error);
  });

  it("acknowledges a whole delivery only after the webview applies it", async () => {
    const host = bootstrap({ ...capability, batchDelivery: true });
    const messages: MessageEvent["data"][] = [];
    host.webviewRpcListener.addEventListener("message", (e) => messages.push(e.data));
    await host.handleHostRequest("ready", []);
    const socket = await socketAt(0);
    socket.open();
    const params = { subscriptionId, events: [event(2), event(3)] };
    socket.receive({ id: 17, method: OWNED_DELIVERY_METHOD, params });
    await vi.advanceTimersByTimeAsync(0);
    expect(messages).toHaveLength(1);
    expect(messages[0]).toMatchObject({ command: "conversationDidAppend", payload: [params] });
    expect(socket.sent).toEqual([]);
    host.webviewResponseHandler(messages[0].command, {
      requestId: messages[0].requestId,
      response: { appliedSeq: 3 },
    });
    await vi.advanceTimersByTimeAsync(0);
    expect(socket.sent).toEqual([{ jsonrpc: "2.0", id: 17, result: { appliedSeq: 3 } }]);
  });

  it("retires a closed socket and leaves resume cursor selection with the consumer", async () => {
    const host = bootstrap(capability);
    const commands = webviewMessages(host);
    const first = await socketAt(0);
    first.open();

    const params = { conversationId: "conversation", subscriptionId, storeId, afterSeq: 1 };
    const pending = host.handleHostRequest("jsonrpc", [subscribeMethod, params]);
    first.receive({ method: OWNED_DELIVERY_METHOD, params: delivery(2) });
    first.close();
    await expect(pending).rejects.toThrow(CONNECTION_LOST_MESSAGE);
    await expect(
      host.handleHostRequest("jsonrpc", [activateMethod, { subscriptionId }]),
    ).rejects.toThrow(CONNECTION_LOST_MESSAGE);

    await vi.advanceTimersByTimeAsync(500);
    const second = await socketAt(1);
    second.open();
    expect(second.sent).toEqual([]);
    expect(await host.getConversationCapability()).toEqual(capability);
    await host.handleHostRequest("ready", []);
    first.receive({ method: OWNED_DELIVERY_METHOD, params: delivery(3) });
    expect(commands).toEqual([]);

    const resumed = host.handleHostRequest("jsonrpc", [subscribeMethod, params]);
    expect(second.sent[0]).toMatchObject({ method: subscribeMethod, params });
    second.receive({ id: second.sent[0]!.id, result: { events: [], subscriptionId, storeId } });
    await resumed;
  });

  it.each([undefined, { ...capability, protocolVersion: 3 }])(
    "reports incompatible ticket %j before opening a socket",
    async (ticket) => {
      const onConversationCompatibilityError = vi.fn();
      bootstrap(ticket, { onConversationCompatibilityError });
      await vi.advanceTimersByTimeAsync(0);
      expect(FakeSocket.sockets).toEqual([]);
      expect(onConversationCompatibilityError).toHaveBeenCalledWith(
        expect.objectContaining({ code: -32040, data: { reason: "UNSUPPORTED_VERSION" } }),
      );
    },
  );
});

it("intersects paging opt-ins with the connected helper's capabilities", () => {
  const request = { pagedHistory: true, deferSettledTools: true, tailTurns: 20 };
  expect(negotiateSubscription(request, readOwnedConversationCapability(capability))).toEqual({
    tailTurns: 20,
  });
  expect(
    negotiateSubscription(
      request,
      readOwnedConversationCapability({ ...capability, deferSettledTools: true }),
    ),
  ).toEqual({ tailTurns: 20, deferSettledTools: true });
  expect(
    negotiateSubscription(request, readOwnedConversationCapability({ ...capability, ...request })),
  ).toEqual(request);
});
