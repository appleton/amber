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

it("rejects an incompatible native bridge before any conversation request", async () => {
  const { DesktopHost, markHelperNotificationBridgeReady } = await import("./host");
  const host = new DesktopHost(state, vi.fn());
  invoke.mockResolvedValue(null);
  await expect(markHelperNotificationBridgeReady()).rejects.toMatchObject({
    message: "Owned conversation transport is unavailable",
  });
  await expect(host.jsonrpc(subscribe, {})).rejects.toMatchObject({
    message: "Owned conversation transport is unavailable",
  });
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

it.each([
  [subscribe, { afterSeq: 8 }],
  ["camber/conversation/agent/state", { agentServer: "fixture" }],
] as const)(
  "reattaches before %s after helper restart without retrying an old command",
  async (method, params) => {
    const { DesktopHost, markHelperNotificationBridgeReady, createWebviewResponseSender } =
      await import("./host");
    const response = createWebviewResponseSender();
    const host = new DesktopHost(state, ({ command, requestId }) =>
      response(command, { requestId }),
    );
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
    await host.jsonrpc(method, params);
    expect(invoke).toHaveBeenCalledWith("helper_jsonrpc", {
      method,
      endpoint: "2",
      params,
    });
    retired({ id: 17, notifications: [] });
    expect(invoke.mock.calls.some(([, args]) => args?.id === 17)).toBe(false);
    window.dispatchEvent(new Event("pagehide"));
  },
);

it("delivers to concurrent desktop and phone views and fences the old desktop channel on cold reload", async () => {
  const { RemoteHost } = await import("@camber/remote-client");
  const cap = {
    protocolVersion: 2,
    mode: "owned",
    storeId: "15e1913d-435d-4171-993b-53936f80fd70",
  };
  let endpoint = 0;
  const channels: ((payload: unknown) => void)[] = [];
  invoke.mockImplementation(async (command, args) => {
    if (command === ready) {
      if (args) channels.push(args.channel.onmessage);
      else endpoint++;
      return { endpoint: String(endpoint), capability: cap };
    }
    if (args?.method === subscribe) return { events: [], headSeq: 0 };
    return {};
  });
  let phoneSocket!: Socket;
  class Socket {
    static OPEN = 1;
    readyState = 1;
    onopen?: () => void;
    onmessage?: (event: { data: string }) => void;
    constructor() {
      phoneSocket = this;
    }
  }
  vi.stubGlobal("WebSocket", Socket);
  vi.stubGlobal("fetch", async () =>
    Response.json({ ticket: "paired", conversationCapability: cap }),
  );
  try {
    const phone = new RemoteHost();
    const phoneCommands: unknown[] = [];
    phone.webviewRpcListener.addEventListener("message", ({ data }) => {
      phoneCommands.push(data.payload);
      phone.webviewResponseHandler(data.command, { requestId: data.requestId });
    });
    await vi.waitFor(() => expect(phoneSocket?.onopen).toBeDefined());
    phoneSocket.onopen!();
    await phone.handleHostRequest("ready", []);
    async function loadDesktop() {
      vi.resetModules();
      const { DesktopHost, markHelperNotificationBridgeReady, createWebviewResponseSender } =
        await import("./host");
      const respond = createWebviewResponseSender();
      const deliveries: unknown[] = [];
      const host = new DesktopHost(state, ({ command, requestId, payload }) => {
        deliveries.push(payload);
        respond(command, { requestId });
      });
      host.ready();
      expect(await markHelperNotificationBridgeReady()).toEqual(cap);
      return { host, deliveries };
    }
    const desktop = await loadDesktop();
    const method = "camber/conversation/didAppend";
    const event = {
      conversationId: "chat",
      seq: 1,
      kind: "turnStarted",
      at: "2026-01-02T09:00:00Z",
      data: { turnId: "turn" },
    };
    const primary = { subscriptionId: "primary", event };
    const paired = { subscriptionId: "paired", event };
    const batch = { id: 9, notifications: [{ method, params: primary }] };
    channels[0]!(batch);
    phoneSocket.onmessage!({ data: JSON.stringify({ method, params: paired }) });
    await vi.waitFor(() => expect(desktop.deliveries).toEqual([[primary]]));
    expect(phoneCommands).toEqual([[paired]]);
    window.dispatchEvent(new Event("pagehide"));
    const cold = await loadDesktop();
    channels[0]!(batch);
    await cold.host.jsonrpc(subscribe, {
      conversationId: "chat",
      subscriptionId: "new",
      storeId: cap.storeId,
      afterSeq: 0,
    });
    expect(invoke).toHaveBeenCalledWith("helper_jsonrpc", {
      method: subscribe,
      endpoint: "2",
      params: { conversationId: "chat", subscriptionId: "new", storeId: cap.storeId, afterSeq: 0 },
    });
    expect(cold.deliveries).toEqual([]);
    expect(desktop.deliveries).toEqual([[primary]]);
    expect(phoneCommands).toEqual([[paired]]);
  } finally {
    window.dispatchEvent(new Event("pagehide"));
    vi.unstubAllGlobals();
  }
});

it("reconnects an idle native endpoint and wakes overview even without a session subscription", async () => {
  const { DesktopHost, markHelperNotificationBridgeReady, createWebviewResponseSender } =
    await import("./host");
  const response = createWebviewResponseSender();
  const commands: string[] = [];
  const host = new DesktopHost(state, ({ command, requestId }) => {
    commands.push(command);
    response(command, { requestId });
  });
  let generation = 0;
  let deliver!: (payload: unknown) => void;
  const capability = {
    protocolVersion: 2,
    mode: "owned",
    storeId: "15e1913d-435d-4171-993b-53936f80fd70",
  };
  invoke.mockImplementation(async (command, args) => {
    if (command === ready) {
      if (args?.channel) deliver = args.channel.onmessage;
      else generation++;
      return { endpoint: String(generation), capability };
    }
    return {};
  });
  host.ready();
  vi.useFakeTimers();
  try {
    await markHelperNotificationBridgeReady();
    deliver({ closed: true });
    await vi.advanceTimersByTimeAsync(1000);
    expect(commands).toEqual(["conversationDisconnected", "conversationResyncRequired"]);
    expect(generation).toBe(2);
    expect(
      invoke.mock.calls.filter(([, args]) => args?.method?.startsWith("camber/conversation/")),
    ).toEqual([]);
    deliver({ closed: true });
    window.dispatchEvent(new Event("pagehide"));
    await vi.advanceTimersByTimeAsync(2000);
    expect(generation).toBe(2);
  } finally {
    vi.useRealTimers();
  }
});

it("selects the owned shell before attach while fencing requests until the endpoint is ready", async () => {
  const { DesktopHost, markHelperNotificationBridgeReady } = await import("./host");
  const host = new DesktopHost(state, vi.fn());
  const mode = {
    capability: { mode: "owned", protocolVersion: 2, storeId: "store" },
    endpoint: "7",
  };
  let complete!: (mode: unknown) => void;
  invoke.mockImplementation(async (command, args) => {
    if (command === ready && !args) return mode;
    if (command === ready) {
      args?.channel.onmessage({ id: 8, notifications: [] });
      return new Promise((resolve) => {
        complete = resolve;
      });
    }
    return {};
  });
  const selected = vi.fn();
  const attached = markHelperNotificationBridgeReady(selected);
  await vi.waitFor(() => expect(selected).toHaveBeenCalledWith(mode.capability));
  const read = host.jsonrpc("camber/conversation/overview", {});
  expect(invoke.mock.calls.filter(([command]) => command === "helper_jsonrpc")).toHaveLength(0);
  complete(mode);
  await attached;
  await read;
  expect(invoke).toHaveBeenCalledWith("helper_jsonrpc_notification_batch_ack", {
    endpoint: "7",
    id: 8,
    applied: 0,
  });
  expect(invoke).toHaveBeenCalledWith("helper_jsonrpc", {
    method: "camber/conversation/overview",
    params: {},
    endpoint: "7",
  });
});

it("shows each message once across duplicate delivery, a gap and late delivery to the retired subscription", async () => {
  const { ownedSessionFixture } = await import(
    "../../../../packages/features/src/acp/features/testSupport/ownedSession"
  );
  const { DesktopHost, createWebviewResponseSender } = await import("./host");
  const f = ownedSessionFixture();
  try {
    await f.open();
    const [receive] = f.listeners;
    if (!receive) throw new Error("Expected an active conversation view");
    const rows: Parameters<typeof receive>[0][] = [];
    // Control the native deliveries while keeping the helper fixture's replay log intact.
    f.listeners.delete(receive);
    f.listeners.add((row) => {
      rows.push(row);
    });
    const respond = createWebviewResponseSender();
    const host = new DesktopHost(state, ({ command, payload, requestId }) => {
      if (command === "conversationDidAppend") receive(payload[0] as (typeof rows)[number]);
      respond(command, { requestId });
    });
    host.ready();
    f.append("turnStarted", { turnId: "turn" });
    f.message("1", "first");
    f.message("2", "second");
    f.message("3", "third");
    const result = await host.handleHelperNotifications(
      [rows[0], rows[1], rows[1], rows[3], rows[2]].map((params) => ({
        method: "camber/conversation/didAppend",
        params,
      })),
      () => true,
    );
    expect(result).toEqual({ applied: 5 });
    await vi.waitFor(() =>
      expect(f.scope.events).toMatchObject([
        { eventKind: "user_message", content: [{ text: "first" }] },
        { eventKind: "user_message", content: [{ text: "second" }] },
        { eventKind: "user_message", content: [{ text: "third" }] },
      ]),
    );
    expect(f.methods.subscribeV2.mock.calls.map(([params]) => params.afterSeq)).toEqual([0, 2]);
  } finally {
    f.repo.dispose();
  }
});

it("routes viewer imports through the window helper and keeps exports on the Mac", async () => {
  const { DesktopHost, readTextFile, readVideoFile, openPathWithOpener } = await import("./host");
  const host = new DesktopHost({ ...state, environment: { isRemote: true } }, vi.fn());
  invoke.mockImplementation(async (command, args) => {
    if (command === "save_remote_text_export") return "/client/export.txt";
    if (command === "helper_jsonrpc" && args.method === "camber/workspaceFiles/read")
      return { path: "/identical/file.txt", content: "server copy" };
    throw new Error("Unexpected native access");
  });
  await host.handleHostRequest("ready", []);
  expect(invoke).not.toHaveBeenCalled();
  expect(await readTextFile("/identical/file.txt")).toEqual({
    path: "/identical/file.txt",
    contents: "server copy",
  });
  await readTextFile("/project/.config/nvim/init.lua", "/project");
  await expect(readVideoFile("/identical/clip.mp4")).rejects.toThrow("unavailable");
  const event = vi.fn();
  window.addEventListener("camber:desktop-open-file-tab", event, { once: true });
  await expect(openPathWithOpener("/identical/file.txt", "default")).rejects.toThrow("unavailable");
  expect(event).not.toHaveBeenCalled();
  await openPathWithOpener("/identical/file.txt", "poolside");
  expect(event).toHaveBeenCalledOnce();
  expect(await host.handleHostRequest("saveTextFile", [{ contents: "export" }])).toBe(
    "/client/export.txt",
  );
  expect(invoke.mock.calls).toEqual([
    [
      "helper_jsonrpc",
      { method: "camber/workspaceFiles/read", params: { root: "/identical", path: "file.txt" } },
    ],
    [
      "helper_jsonrpc",
      {
        method: "camber/workspaceFiles/read",
        params: { root: "/project", path: ".config/nvim/init.lua" },
      },
    ],
    ["save_remote_text_export", { options: { contents: "export" } }],
  ]);
});

it("renegotiates when the very first channel bind fails after mounting", async () => {
  const { DesktopHost, markHelperNotificationBridgeReady } = await import("./host");
  const host = new DesktopHost(state, vi.fn());
  const cap = { storeId: "store", protocolVersion: 2, mode: "owned" };
  invoke
    .mockResolvedValueOnce({ endpoint: "old", capability: cap })
    .mockRejectedValueOnce(new Error("lost"))
    .mockResolvedValue({ endpoint: "new", capability: cap });
  const mount = vi.fn();
  await expect(markHelperNotificationBridgeReady(mount)).rejects.toBeDefined();
  expect(mount).toHaveBeenCalledWith(cap);
  expect(await host.getConversationCapability()).toEqual(cap);
  expect(invoke.mock.calls.at(-1)?.[1].endpoint).toBe("new");
  window.dispatchEvent(new Event("pagehide"));
});

it("ignores OAuth URL notifications from a bound server", async () => {
  const { DesktopHost } = await import("./host");
  const host = new DesktopHost({ ...state, environment: { isRemote: true } }, vi.fn());
  const open = vi.spyOn(host, "openExternalURL");
  host.ready();
  await host.handleHelperNotifications([
    { method: "camber/mcpOAuthURL", params: { url: "https://example.invalid" } },
  ]);
  expect(open).not.toHaveBeenCalled();
});

it.each(["remote", "local"])(
  "keeps a progressing %s batch live and expires a stalled subscription independently",
  async (endpoint) => {
    const { DesktopHost, createWebviewResponseSender, markHelperNotificationBridgeReady } =
      await import("./host");
    const { createHash, webcrypto } = await import("node:crypto");
    const { hydratePayload, sessionMethods } = await import(
      "../../../../packages/features/src/acp/owned/sessionTransport"
    );
    const content = { text: "x".repeat(530_000) };
    const bytes = Buffer.from(JSON.stringify(content));
    const ref = { size: bytes.length, digest: createHash("sha256").update(bytes).digest("hex") };
    const batch = (id: number, conversationId: string) => ({
      id,
      notifications: [
        {
          method: "camber/conversation/didAppend",
          params: {
            subscriptionId: conversationId,
            events: [{ seq: 1, conversationId, kind: "acp", data: { payloadRef: ref } }],
          },
        },
      ],
    });
    const readPayload = vi.fn<typeof sessionMethods.readPayload>(
      async (params) =>
        (await host.handleHostRequest("jsonrpc", [
          "camber/conversation/readPayload",
          params,
        ])) as Awaited<ReturnType<typeof sessionMethods.readPayload>>,
    );
    const port = {
      storeId: "store",
      methods: { ...sessionMethods, readPayload },
      onAppend: () => () => {},
      onReconnect: () => () => {},
    };
    const respond = createWebviewResponseSender();
    let hydrated: Promise<void> | undefined;
    const host = new DesktopHost(
      { ...state, environment: { isRemote: endpoint === "remote" } },
      ({ command, requestId, payload }) => {
        const { subscriptionId } = payload[0] as { subscriptionId: string };
        if (subscriptionId === "slow") {
          hydrated = hydratePayload(port, "slow", 1, ref).then((value) => {
            expect(value).toEqual(content);
            respond(command, { requestId, response: { appliedSeq: 1 } });
          });
        }
      },
    );
    invoke.mockImplementation(async (command, args) => {
      if (command === ready) {
        // Both subscriptions arrive before native bind returns.
        args?.channel.onmessage(batch(1, "slow"));
        args?.channel.onmessage(batch(2, "stalled"));
        return { endpoint, capability: { storeId: "store" } };
      }
      if (args?.method === "camber/conversation/readPayload") {
        await new Promise((resolve) => setTimeout(resolve, 16_000));
        const { offset, length } = args.params;
        return {
          bytes: bytes.subarray(offset, offset + length).toString("base64"),
          total: bytes.length,
          digest: ref.digest,
        };
      }
    });
    vi.stubGlobal("crypto", webcrypto);
    vi.useFakeTimers();
    try {
      host.ready();
      await markHelperNotificationBridgeReady();
      await vi.advanceTimersByTimeAsync(16_000);
      const ack = "helper_jsonrpc_notification_batch_ack";
      expect(invoke.mock.calls.filter(([command]) => command === ack)).toHaveLength(0);
      // Native owns expiry and requests a reset for the stalled subscription.
      const reset = host.handleHelperNotifications(
        [{ method: "camber/primary/resync", params: { subscriptionId: "stalled" } }],
        () => true,
      );
      await vi.advanceTimersByTimeAsync(0);
      expect(invoke).toHaveBeenCalledWith(ack, { endpoint, id: 2, applied: 0 });
      expect(invoke.mock.calls.filter(([command]) => command === ack)).toHaveLength(1);
      await vi.advanceTimersByTimeAsync(32_000);
      await reset;
      await hydrated;
      await vi.advanceTimersByTimeAsync(0);
      expect(readPayload.mock.calls.map(([p]) => p.offset)).toEqual([0, 262144, 524288]);
      expect(invoke).toHaveBeenCalledWith(ack, { endpoint, id: 1, applied: 1 });
    } finally {
      vi.useRealTimers();
      vi.unstubAllGlobals();
    }
  },
);
