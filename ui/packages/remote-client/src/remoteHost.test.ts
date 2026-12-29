import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { DEVICE_TOKEN_STORAGE_KEY } from "./deviceSession";
import { RemoteHost } from "./remoteHost";
import { CONNECTION_LOST_MESSAGE } from "./wsRpc";

const capability = {
  protocolVersion: 2,
  mode: "owned",
  storeId: "b92732e4-c1af-43b3-9ac8-8eb84fe399ab",
};
const send = "amber/conversation/sendBlocks";

class Socket {
  static OPEN = 1;
  static instances: Socket[] = [];
  readyState = 0;
  sent: { method: string; id: number; params: unknown }[] = [];
  onmessage?: (event: { data: string }) => void;
  onopen?: () => void;
  onclose?: () => void;
  constructor() {
    Socket.instances.push(this);
  }
  send(frame: string) {
    this.sent.push(JSON.parse(frame));
  }
  receive(frame: object) {
    this.onmessage?.({ data: JSON.stringify(frame) });
  }
  open() {
    this.readyState = 1;
    this.onopen?.();
  }
  close() {
    this.readyState = 3;
    this.onclose?.();
  }
}

beforeEach(() => {
  vi.useFakeTimers();
  vi.stubGlobal("WebSocket", Socket);
  Socket.instances = [];
});
afterEach(() => {
  vi.clearAllTimers();
  vi.useRealTimers();
  vi.unstubAllGlobals();
  localStorage.clear();
});

it("renews an expired cookie after a lost send Ack, resumes conversations once and reattaches terminal bytes", async () => {
  let expired = false;
  localStorage.setItem(DEVICE_TOKEN_STORAGE_KEY, "paired");
  const fetch = vi.fn(async (url: string) => {
    if (url === "/api/session") {
      expired = false;
      return Response.json({ deviceId: "phone" });
    }
    if (expired) return new Response(null, { status: 401 });
    return Response.json(
      url === "/api/me"
        ? { deviceId: "phone" }
        : { ticket: "ticket", rpcNamespace: "amber", conversationCapability: capability },
    );
  });
  vi.stubGlobal("fetch", fetch);
  const onReconnected = vi.fn();
  const onAuthExpired = vi.fn();
  const host = new RemoteHost({ onReconnected, onAuthExpired });
  const commands: string[] = [];
  host.webviewRpcListener.addEventListener("message", ({ data }) => {
    commands.push(data.command);
    host.webviewResponseHandler(data.command, { requestId: data.requestId });
  });
  await vi.advanceTimersByTimeAsync(0);
  const first = Socket.instances[0]!;
  first.open();
  expect(await host.getConversationCapability()).toEqual(capability);
  await host.handleHostRequest("ready", []);
  const command = { conversationId: "c", commandId: "k", dispatch: "start" };
  const pending = host.handleHostRequest("jsonrpc", [send, command]);
  expect(first.sent).toEqual([{ id: 1, jsonrpc: "2.0", method: send, params: command }]);
  first.receive({
    method: "amber/remoteTerminal/didWrite",
    params: { terminalId: "term", seq: 6, data: "before" },
  });
  // Login progress is still delivered while wrapped session updates are ignored.
  first.receive({
    method: "amber/jsonrpc/notify",
    params: { message: { method: "session/update", params: {} } },
  });
  first.receive({
    method: "amber/jsonrpc/notify",
    params: {
      agentServer: "agent",
      sessionSeq: 5,
      sessionEpoch: "legacy",
      originDevice: "phone",
      message: { method: "authenticate/update", params: { sessionId: "s" } },
    },
  });
  await vi.advanceTimersByTimeAsync(0);
  expired = true;
  first.close();
  await expect(pending).rejects.toThrow(CONNECTION_LOST_MESSAGE);
  await expect(
    host.handleHostRequest("jsonrpcNotify", ["amber/acp/session/cancel", {}]),
  ).rejects.toThrow("v2 request");
  await expect(host.handleHostRequest("jsonrpc", [send, command])).rejects.toThrow(
    CONNECTION_LOST_MESSAGE,
  );
  await vi.advanceTimersByTimeAsync(500);
  const second = Socket.instances[1]!;
  second.open();
  await vi.advanceTimersByTimeAsync(0);
  expect(second.sent).toEqual([
    {
      jsonrpc: "2.0",
      id: 2,
      method: "amber/remoteTerminal/attach",
      params: { sessions: [{ terminalId: "term", sinceSeq: 6 }] },
    },
  ]);
  second.receive({
    id: 2,
    result: { sessions: [{ terminalId: "term", alive: true, seq: 10, data: "more" }] },
  });
  await vi.advanceTimersByTimeAsync(0);
  second.receive({
    method: "amber/remoteTerminal/didWrite",
    params: { terminalId: "term", seq: 10, data: "more" },
  });
  await expect(
    host.handleHostRequest("jsonrpc", ["amber/acp/session/prompt", {}]),
  ).rejects.toThrow();
  expect(commands).toEqual([
    "assistantTerminalDidWrite",
    "jsonrpcNotify",
    "conversationDisconnected",
    "conversationResyncRequired",
    "assistantTerminalDidWrite",
  ]);
  expect(fetch.mock.calls.filter(([url]) => url === "/api/session")).toHaveLength(1);
  expect(onReconnected).toHaveBeenCalledExactlyOnceWith();
  expect(onAuthExpired).not.toHaveBeenCalled();
  expect(second.sent).toHaveLength(1);
});

it("fences a reconnect to a different store before opening the socket", async () => {
  let ticketCapability = capability;
  const onConversationStoreChanged = vi.fn();
  vi.stubGlobal("fetch", async () =>
    Response.json({
      ticket: "ticket",
      rpcNamespace: "amber",
      conversationCapability: ticketCapability,
    }),
  );
  const host = new RemoteHost({ onConversationStoreChanged });
  await vi.advanceTimersByTimeAsync(0);
  const first = Socket.instances[0]!;
  first.open();
  expect(await host.getConversationCapability()).toEqual(capability);
  first.close();
  ticketCapability = { ...capability, storeId: "165bfb83-c96a-4b31-8ade-611e498985e5" };
  await vi.advanceTimersByTimeAsync(500);
  await expect(host.getConversationCapability()).rejects.toThrow("Conversation store changed");
  expect(onConversationStoreChanged).toHaveBeenCalledOnce();
  expect(Socket.instances).toEqual([first]);
});

it("retires only the scoped phone delivery when the helper resyncs it", async () => {
  vi.stubGlobal("fetch", async () =>
    Response.json({
      ticket: "fixture",
      rpcNamespace: "amber",
      conversationCapability: { ...capability, batchDelivery: true },
    }),
  );
  const host = new RemoteHost();
  await vi.advanceTimersByTimeAsync(0);
  const socket = Socket.instances[0]!;
  socket.open();
  await host.handleHostRequest("ready", []);
  for (const id of ["stalled", "other"])
    socket.receive({
      id,
      method: "amber/conversation/didAppend",
      params: { subscriptionId: id, events: [{ seq: 1 }] },
    });
  await vi.advanceTimersByTimeAsync(0);
  socket.receive({ method: "amber/primary/resync", params: { subscriptionId: "stalled" } });
  await vi.advanceTimersByTimeAsync(0);
  expect(socket.sent).toEqual([
    expect.objectContaining({ id: "stalled", error: expect.anything() }),
  ]);
});

it("opens only supported external URL schemes", async () => {
  vi.stubGlobal("fetch", async () =>
    Response.json({ ticket: "fixture", rpcNamespace: "amber", conversationCapability: capability }),
  );
  const host = new RemoteHost();
  const open = vi.spyOn(window, "open").mockImplementation(() => null);
  try {
    for (const url of ["data:text/plain,local", "https://example.invalid/"])
      await host.handleHostRequest("openExternalURL", [url]);
    expect(open).toHaveBeenCalledExactlyOnceWith("https://example.invalid/", "_blank", "noopener");
  } finally {
    open.mockRestore();
  }
});
