import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { OWNED_DELIVERY_METHOD } from "./ownedStream";
import { RemoteHost, type RemoteHostCallbacks } from "./remoteHost";
import { CONNECTION_LOST_MESSAGE } from "./wsRpc";

// Phase 2E supplies the shared webview command registration.
vi.mock("@camber/rpc/assistant", () => ({
  webviewCommandForHelperNotification: (method: string) =>
    method === "camber/conversation/didAppend" ? "conversationDidAppend" : undefined,
}));

const storeId = "87197113-4f71-4fc7-afbf-91452f9b397e";
const capability = { mode: "owned", protocolVersion: 2, storeId };
const subscribeMethod = "camber/conversation/subscribeV2";
const activateMethod = "camber/conversation/activateSubscription";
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
      return Response.json({ ticket: "single+use", conversationCapability: mode });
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

function legacyEvent(seq: number) {
  return {
    agentServer: "claude",
    sessionEpoch: "legacy",
    sessionSeq: seq,
    message: { method: "session/update", params: { sessionId: "s1", update: {} } },
  };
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
    const onConversationCapability = vi.fn();
    const host = bootstrap(capability, { onConversationCapability });
    const commands = webviewMessages(host);
    await host.handleHostRequest("ready", []);
    const socket = await socketAt(0);
    expect(new URL(socket.url).searchParams.get("conversationProtocol")).toBe("2");
    expect(new URL(socket.url).searchParams.get("ticket")).toBe("single+use");
    socket.open();
    expect(onConversationCapability).toHaveBeenCalledWith(capability);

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

  it("retires a closed socket and leaves resume cursor selection with the consumer", async () => {
    const onConversationCapability = vi.fn();
    const host = bootstrap(capability, { onConversationCapability });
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
    expect(onConversationCapability).toHaveBeenCalledTimes(2);
    await host.handleHostRequest("ready", []);
    first.receive({ method: OWNED_DELIVERY_METHOD, params: delivery(3) });
    expect(commands).toEqual([]);

    const resumed = host.handleHostRequest("jsonrpc", [subscribeMethod, params]);
    expect(second.sent[0]).toMatchObject({ method: subscribeMethod, params });
    second.receive({ id: second.sent[0]!.id, result: { events: [], subscriptionId, storeId } });
    await resumed;
  });

  it("keeps legacy startup requests, stamped deduplication and ticket URLs", async () => {
    const host = bootstrap(undefined);
    const commands = webviewMessages(host);
    await host.handleHostRequest("ready", []);
    const hello = host.handleHostRequest("jsonrpc", ["camber/hello", {}]);
    const socket = await socketAt(0);
    expect(new URL(socket.url).search).toBe("?ticket=single%2Buse");
    socket.open();
    expect(socket.sent).toEqual([{ id: 1, method: "camber/hello", params: {}, jsonrpc: "2.0" }]);
    socket.receive({ id: 1, result: {} });
    socket.receive({ method: "camber/jsonrpc/notify", params: legacyEvent(1) });
    socket.receive({ method: "camber/jsonrpc/notify", params: legacyEvent(1) });
    socket.receive({ method: OWNED_DELIVERY_METHOD, params: delivery(2) });
    await hello;
    expect(commands).toEqual([{ command: "jsonrpcNotify", payload: [legacyEvent(1)] }]);
  });

  it("reports incompatible owned bootstrap before opening a socket", async () => {
    const onConversationCompatibilityError = vi.fn();
    bootstrap({ ...capability, protocolVersion: 3 }, { onConversationCompatibilityError });
    await vi.advanceTimersByTimeAsync(0);
    expect(FakeSocket.sockets).toEqual([]);
    expect(onConversationCompatibilityError).toHaveBeenCalledWith(
      expect.objectContaining({ code: -32040, data: { reason: "UNSUPPORTED_VERSION" } }),
    );
  });
});
