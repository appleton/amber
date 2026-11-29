import { beforeEach, expect, it, vi } from "vitest";

const { invoke } = vi.hoisted(() => ({ invoke: vi.fn() }));
vi.mock("@tauri-apps/api/core", async (original) => ({
  ...(await original<typeof import("@tauri-apps/api/core")>()),
  invoke,
  Channel: class {
    constructor(readonly onmessage: (value: unknown) => void) {}
  },
}));
vi.mock("@camber/features/acp", () => ({}));

const state = { userSettings: { uri: "" }, environment: {}, workspaces: [], keybindings: {} };
const ready = "helper_jsonrpc_notification_bridge_ready";
const subscribe = "camber/conversation/subscribeV2";
const activate = "camber/conversation/activateSubscription";

beforeEach(() => {
  vi.resetModules();
  invoke.mockReset();
});

it("keeps the off bridge handshake and RPC arguments unchanged", async () => {
  const { DesktopHost, markHelperNotificationBridgeReady } = await import("./host");
  const host = new DesktopHost(state, vi.fn());
  invoke.mockResolvedValue(null);
  await markHelperNotificationBridgeReady();
  expect(await host.getConversationCapability()).toBeNull();
  await host.jsonrpc("camber/acpNav/list", {});
  expect(invoke.mock.calls).toEqual([
    [ready],
    ["helper_jsonrpc", { method: "camber/acpNav/list", params: {} }],
  ]);
});

it("scopes activation and prefix acknowledgements to the document and preserves domain errors", async () => {
  const { DesktopHost, markHelperNotificationBridgeReady, createWebviewResponseSender } =
    await import("./host");
  const response = createWebviewResponseSender();
  const host = new DesktopHost(state, ({ command, requestId, payload }) => {
    expect(command).toBe("conversationDidAppend");
    const error = payload[0] === "bad" ? "invalid event" : undefined;
    response(command, { requestId, error });
  });
  const cap = {
    protocolVersion: 2,
    mode: "owned",
    storeId: "47c0846a-5311-4fd3-8d54-02273f57bf1d",
  };
  const endpoint = "41";
  const domainError = {
    code: -32040,
    message: "Stale revision",
    data: { reason: "STALE_REVISION" },
  };
  let deliver!: (message: unknown) => void;
  invoke.mockImplementation(async (command, args) => {
    if (command === ready) {
      if (args) deliver = args.channel.onmessage;
      return { capability: cap, endpoint };
    }
    if (args?.method === subscribe)
      return { events: [], headSeq: 0, storeId: cap.storeId, subscriptionId: "sub" };
    if (args?.method === "camber/conversation/sendBlocks") throw domainError;
    return {};
  });
  host.ready();
  await markHelperNotificationBridgeReady();
  expect(await host.getConversationCapability()).toEqual(cap);
  const page = await host.jsonrpc(subscribe, {
    subscriptionId: "sub",
    conversationId: "chat",
    storeId: cap.storeId,
    afterSeq: 0,
  });
  expect(page).toMatchObject({ events: [], headSeq: 0 });
  expect(invoke.mock.calls.some(([, args]) => args?.method === activate)).toBe(false);
  await host.jsonrpc(activate, { subscriptionId: "sub" });
  expect(invoke).toHaveBeenCalledWith("helper_jsonrpc", {
    endpoint,
    method: activate,
    params: { subscriptionId: "sub" },
  });
  deliver({
    id: 52,
    notifications: ["ok", "bad", "unreached"].map((params) => ({
      method: "camber/conversation/didAppend",
      params,
    })),
  });
  await vi.waitFor(() =>
    expect(invoke).toHaveBeenCalledWith("helper_jsonrpc_notification_batch_ack", {
      endpoint,
      id: 52,
      applied: 1,
    }),
  );
  await expect(host.jsonrpc("camber/conversation/sendBlocks", {})).rejects.toEqual(domainError);
  window.dispatchEvent(new Event("pagehide"));
  expect(invoke).toHaveBeenCalledWith("helper_jsonrpc", {
    endpoint,
    method: "camber/primary/detach",
    params: {},
  });
  deliver({ id: 53, notifications: [] });
  expect(invoke.mock.calls.some(([, args]) => args?.id === 53)).toBe(false);
});

it("reattaches a fresh subscription after helper restart without retrying an old command", async () => {
  const { DesktopHost, markHelperNotificationBridgeReady, createWebviewResponseSender } =
    await import("./host");
  const response = createWebviewResponseSender();
  const host = new DesktopHost(state, ({ command, requestId }) => response(command, { requestId }));
  let next = 0;
  let deliver!: (payload: unknown) => void;
  invoke.mockImplementation(async (command, args) => {
    if (command === ready) {
      if (args?.channel) deliver = args.channel.onmessage;
      else next += 1;
      return {
        endpoint: String(next),
        capability: {
          protocolVersion: 2,
          mode: "owned",
          storeId: "47c0846a-5311-4fd3-8d54-02273f57bf1d",
        },
      };
    }
    return {};
  });
  host.ready();
  await markHelperNotificationBridgeReady();
  const retired = deliver;
  retired({ closed: true });
  await expect(host.jsonrpc("camber/conversation/sendBlocks", {})).rejects.toMatchObject({
    message: "Conversation helper disconnected",
  });
  expect(
    invoke.mock.calls.some(([, args]) => args?.method === "camber/conversation/sendBlocks"),
  ).toBe(false);
  await host.jsonrpc(subscribe, { afterSeq: 8 });
  expect(invoke).toHaveBeenCalledWith("helper_jsonrpc", {
    method: subscribe,
    endpoint: "2",
    params: { afterSeq: 8 },
  });
  retired({ id: 17, notifications: [] });
  expect(invoke.mock.calls.some(([, args]) => args?.id === 17)).toBe(false);
  window.dispatchEvent(new Event("pagehide"));
});
