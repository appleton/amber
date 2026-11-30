import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { DEVICE_TOKEN_STORAGE_KEY } from "./deviceSession";
import { RemoteHost } from "./remoteHost";
import { CONNECTION_LOST_MESSAGE } from "./wsRpc";

const conversation = "camber/conversation/";
const terminal = "camber/remoteTerminal/";
const capability = {
  mode: "owned",
  protocolVersion: 2,
  storeId: "465bfb83-c96a-4b31-8ade-611e498985e5",
};
const conversationId = "fixture-conversation";
const terminalId = "fixture-pty";

class Socket {
  static readonly OPEN = 1;
  static readonly CLOSED = 3;
  static sockets: Socket[] = [];

  readyState = 0;
  sent: { method: string; id: number; params: unknown }[] = [];
  onopen?: () => void;
  onclose?: () => void;
  onmessage?: (event: { data: string }) => void;

  constructor(readonly url: string) {
    Socket.sockets.push(this);
  }

  send(data: string) {
    this.sent.push(JSON.parse(data));
  }

  receive(frame: object) {
    this.onmessage?.({ data: JSON.stringify({ jsonrpc: "2.0", ...frame }) });
  }

  open() {
    this.readyState = Socket.OPEN;
    this.onopen?.();
  }

  close() {
    this.readyState = Socket.CLOSED;
    this.onclose?.();
  }

  take(method: string) {
    const [call] = this.sent.splice(0, 1);
    expect(call?.method).toBe(method);
    return call!;
  }
}

describe("phone parity over independent paired endpoints", () => {
  beforeEach(() => {
    vi.useFakeTimers();
    vi.stubGlobal("WebSocket", Socket);
    Socket.sockets = [];
    localStorage.setItem(DEVICE_TOKEN_STORAGE_KEY, "fixture-device-token");
  });

  afterEach(() => {
    vi.clearAllTimers();
    vi.useRealTimers();
    vi.unstubAllGlobals();
    localStorage.clear();
  });

  it.each(["legacy", "owned"])(
    "%s reconnect renews auth and reattaches terminal bytes without reconnecting the peer",
    async (mode) => {
      const owned = mode === "owned";
      let cookieValid = true;
      let ticket = 0;
      const fetch = vi.fn(async (path: string, init?: RequestInit) => {
        if (path === "/api/session") {
          expect(init).toMatchObject({ method: "POST", credentials: "same-origin" });
          expect(JSON.parse(String(init?.body))).toEqual({ deviceToken: "fixture-device-token" });
          cookieValid = true;
          return Response.json({ deviceId: "same-device" });
        }
        if (!cookieValid) return new Response(null, { status: 401 });
        if (path === "/api/me") return Response.json({ deviceId: "same-device" });
        expect(path).toBe("/api/ws-ticket");
        return Response.json({
          ticket: `single-use-${++ticket}`,
          conversationCapability: owned ? capability : undefined,
        });
      });
      vi.stubGlobal("fetch", fetch);

      const primary = mountPhone();
      const peer = mountPhone();
      await vi.advanceTimersByTimeAsync(0);
      const [first, keeper] = Socket.sockets;
      expect(Socket.sockets).toHaveLength(2);
      first!.open();
      keeper!.open();
      const expectedCapability = owned ? capability : undefined;
      expect(await primary.capability).toEqual(expectedCapability);
      expect(await peer.capability).toEqual(expectedCapability);
      expect(protocol(first!)).toBe(owned ? "2" : null);

      const firstId = "first-subscription";
      const peerId = "peer-subscription";
      if (owned) {
        await subscribe(primary.host, first!, firstId, 0, 1);
        await subscribe(peer.host, keeper!, peerId, 0, 1);
        append(first!, firstId, 2);
        append(keeper!, peerId, 2);
      } else {
        notifyLegacy(first!, 2);
        notifyLegacy(keeper!, 2);
      }
      write(first!, 6, "before");
      await vi.advanceTimersByTimeAsync(0);

      cookieValid = false;
      first!.close();
      if (owned) {
        await expect(
          primary.host.handleHostRequest("jsonrpc", [
            conversation + "activateSubscription",
            { subscriptionId: firstId },
          ]),
        ).rejects.toThrow(CONNECTION_LOST_MESSAGE);
        append(first!, firstId, 99);
        append(keeper!, peerId, 3);
      } else {
        notifyLegacy(keeper!, 3);
      }
      await vi.advanceTimersByTimeAsync(500);
      expect(Socket.sockets).toHaveLength(3);
      const recovered = Socket.sockets[2]!;
      recovered.open();
      expect(new URL(recovered.url).searchParams.get("ticket")).toBe("single-use-3");
      expect(protocol(recovered)).toBe(protocol(first!));

      if (owned) {
        const resumedId = "resumed-subscription";
        await subscribe(primary.host, recovered, resumedId, 2, 3);
        append(recovered, resumedId, 4);
        append(keeper!, peerId, 4);
      }
      await vi.advanceTimersByTimeAsync(0);
      if (!owned) {
        const resume = recovered.take("camber/remote/resume");
        expect(resume.params).toEqual({
          sessions: [
            { agentServer: "fixture-agent", sessionId: "fixture-session", epoch: "epoch", seq: 2 },
          ],
        });
        notifyLegacy(recovered, 3);
        notifyLegacy(recovered, 3);
        recovered.receive({
          id: resume.id,
          result: {
            sessions: [
              { agentServer: "fixture-agent", sessionId: "fixture-session", resumed: true },
            ],
          },
        });
        await vi.advanceTimersByTimeAsync(0);
      }
      const attach = recovered.take(terminal + "attach");
      expect(attach.params).toEqual({ sessions: [{ terminalId, sinceSeq: 6 }] });
      recovered.receive({
        id: attach.id,
        result: { sessions: [{ terminalId, alive: true, seq: 12, data: "missed" }] },
      });
      await vi.advanceTimersByTimeAsync(0);

      write(recovered, 12, "missed");
      write(recovered, 17, "after");
      await vi.advanceTimersByTimeAsync(0);

      expect(primary.terminalWrites).toEqual([
        { terminalId, data: "before" },
        { terminalId, data: "missed", historical: false },
        { terminalId, data: "after" },
      ]);
      expect(peer.terminalWrites).toEqual([]);
      expect(primary.appends).toEqual(owned ? [2, 4] : []);
      expect(peer.appends).toEqual(owned ? [2, 3, 4] : []);
      expect(primary.legacyUpdates).toEqual(owned ? [] : [2, 3]);
      expect(peer.legacyUpdates).toEqual(owned ? [] : [2, 3]);
      expect(primary.connectionEvents).toEqual(
        owned ? ["conversationDisconnected", "conversationResyncRequired"] : [],
      );
      expect(peer.connectionEvents).toEqual([]);
      expect(keeper!.readyState).toBe(Socket.OPEN);
      expect(keeper!.sent).toEqual([]);
      expect(recovered.sent).toEqual([]);
      expect(primary.onReconnected).toHaveBeenCalledExactlyOnceWith([]);
      expect(peer.onReconnected).not.toHaveBeenCalled();
      expect(primary.onAuthExpired).not.toHaveBeenCalled();
      expect(fetch.mock.calls.filter(([path]) => path === "/api/session")).toHaveLength(1);
    },
  );
});

function mountPhone() {
  const onReconnected = vi.fn();
  const onAuthExpired = vi.fn();
  const host = new RemoteHost({ onReconnected, onAuthExpired });
  const capability = host.getConversationCapability();
  const appends: number[] = [];
  const legacyUpdates: number[] = [];
  const connectionEvents: string[] = [];
  const terminalWrites: unknown[] = [];
  host.webviewRpcListener.addEventListener("message", ({ data }) => {
    const { command, payload, requestId } = data;
    if (command === "conversationDidAppend") {
      const [entry] = payload as [{ event: { seq: number } }];
      appends.push(entry.event.seq);
    }
    if (command === "jsonrpcNotify") {
      const [entry] = payload as [{ sessionSeq: number }];
      legacyUpdates.push(entry.sessionSeq);
    }
    if (command === "conversationDisconnected" || command === "conversationResyncRequired") {
      connectionEvents.push(command);
    }
    if (command === "assistantTerminalDidWrite") terminalWrites.push(payload[0]);
    host.webviewResponseHandler(command, { requestId });
  });
  void host.handleHostRequest("ready", []);
  return {
    host,
    capability,
    appends,
    legacyUpdates,
    connectionEvents,
    terminalWrites,
    onReconnected,
    onAuthExpired,
  };
}

async function subscribe(
  host: RemoteHost,
  socket: Socket,
  subscriptionId: string,
  afterSeq: number,
  headSeq: number,
) {
  const params = { conversationId, subscriptionId, storeId: capability.storeId, afterSeq };
  const subscription = host.handleHostRequest("jsonrpc", [conversation + "subscribeV2", params]);
  const request = socket.take(conversation + "subscribeV2");
  expect(request.params).toEqual(params);
  const result = {
    subscriptionId,
    storeId: capability.storeId,
    headSeq,
    events: Array.from({ length: headSeq - afterSeq }, (_, index) => event(afterSeq + index + 1)),
  };
  socket.receive({ id: request.id, result });
  expect(await subscription).toEqual(result);
  const activation = host.handleHostRequest("jsonrpc", [
    conversation + "activateSubscription",
    { subscriptionId },
  ]);
  const activate = socket.take(conversation + "activateSubscription");
  expect(activate.params).toEqual({ subscriptionId });
  socket.receive({ id: activate.id, result: {} });
  await activation;
}

function protocol(socket: Socket) {
  return new URL(socket.url).searchParams.get("conversationProtocol");
}

function event(seq: number) {
  return {
    conversationId,
    seq,
    at: "2026-01-01T00:00:00Z",
    kind: "acp",
    data: { method: "session/update", params: { sessionId: "fixture", update: {} } },
  };
}

function append(socket: Socket, subscriptionId: string, seq: number) {
  socket.receive({
    method: conversation + "didAppend",
    params: { subscriptionId, event: event(seq) },
  });
}

function write(socket: Socket, seq: number, data: string) {
  socket.receive({ method: terminal + "didWrite", params: { terminalId, data, seq } });
}

function notifyLegacy(socket: Socket, sessionSeq: number) {
  socket.receive({
    method: "camber/jsonrpc/notify",
    params: {
      agentServer: "fixture-agent",
      sessionSeq,
      sessionEpoch: "epoch",
      message: { method: "session/update", params: { sessionId: "fixture-session", update: {} } },
    },
  });
}
