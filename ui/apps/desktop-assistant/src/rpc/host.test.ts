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

it("routes viewer imports and drops to the selected helper and keeps exports on the Mac", async () => {
  const { DesktopHost, connectRemoteHost } = await import("./host");
  const local = new DesktopHost(state, vi.fn());
  const open = vi.spyOn(local, "openExternalURL");
  let channel!: (message: unknown) => void;
  invoke.mockImplementation(async (command, args) => {
    if (command === "open_remote_session") return "/home/remote";
    if (command === "close_remote_session" || command === "helper_jsonrpc_notification_batch_ack")
      return;
    if (command === ready) {
      if (args.channel) channel = args.channel.onmessage;
      return { endpoint: "1", capability: { storeId: "remote" } };
    }
    if (command === "take_dropped_file_contents")
      return [{ name: "test.txt", mimeType: "text/plain", data: "aGk=" }];
    if (command === "save_remote_text_export") return "/client/export.txt";
    if (command === "helper_jsonrpc" && args.method === "camber/workspaceFiles/read")
      return { path: "/identical/file.txt", content: "server copy" };
    throw new Error("Unexpected native access");
  });
  const remote = await connectRemoteHost(local, "build");
  try {
    const remoteSession = invoke.mock.calls[0][1];
    const call = remote.rpcHostRequestHandler;
    await call("ready", []);
    expect(await call("getFileContents", ["/identical/file.txt"])).toMatchObject({
      content: "server copy",
    });
    await call("getFileContents", ["/project/.config/nvim/init.lua", "/project"]);
    expect(invoke).toHaveBeenCalledWith("helper_jsonrpc", {
      method: "camber/workspaceFiles/read",
      params: { root: "/project", path: ".config/nvim/init.lua" },
      remoteSession,
    });
    const event = vi.fn();
    remote.webviewRpcListener.addEventListener("camber:desktop-open-file-tab", event);
    await expect(call("openPathWithOpener", ["/identical/file.txt", "default"])).rejects.toThrow(
      "unavailable",
    );
    expect(event).not.toHaveBeenCalled();
    await call("openPathWithOpener", ["/identical/file.txt", "poolside"]);
    expect(event).toHaveBeenCalledOnce();
    expect(await call("saveTextFile", [{ contents: "export" }])).toBe("/client/export.txt");
    expect(invoke).toHaveBeenCalledWith("save_remote_text_export", {
      options: { contents: "export" },
      remoteSession,
    });
    const dropped = vi.fn((event: Event) => event.preventDefault());
    remote.webviewRpcListener.addEventListener("camber:desktop-client-files", dropped);
    remote.dropFiles();
    await vi.waitFor(() => expect(dropped).toHaveBeenCalledOnce());
    expect(invoke).toHaveBeenCalledWith("take_dropped_file_contents", { remoteSession });
    channel({
      id: 1,
      notifications: [{ method: "camber/mcpOAuthURL", params: { url: "https://example.invalid" } }],
    });
    await vi.waitFor(() =>
      expect(invoke).toHaveBeenCalledWith(
        "helper_jsonrpc_notification_batch_ack",
        expect.objectContaining({ applied: 1, remoteSession }),
      ),
    );
    expect(open).not.toHaveBeenCalled();
  } finally {
    remote.dispose();
  }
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

it.each(["remote", "local"])(
  "keeps a progressing %s batch live and expires a stalled subscription independently",
  async (endpoint) => {
    const { HelperBridge, createWebviewResponseSender } = await import("./helperBridge");
    const remoteSession = endpoint === "remote" ? { id: "remote", paneId: "one" } : undefined;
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
        (await host.request("camber/conversation/readPayload", params)) as Awaited<
          ReturnType<typeof sessionMethods.readPayload>
        >,
    );
    const port = {
      storeId: "store",
      methods: { ...sessionMethods, readPayload },
      onAppend: () => () => {},
      onReconnect: () => () => {},
    };
    const respond = createWebviewResponseSender();
    let hydrated: Promise<void> | undefined;
    const host = new HelperBridge(
      ({ command, requestId, payload }) => {
        const { subscriptionId } = payload[0] as { subscriptionId: string };
        if (subscriptionId === "slow") {
          hydrated = hydratePayload(port, "slow", 1, ref).then((value) => {
            expect(value).toEqual(content);
            respond(command, { requestId, response: { appliedSeq: 1 } });
          });
        }
      },
      { remoteSession },
    );
    invoke.mockImplementation(async (command, args) => {
      if (command === ready) {
        // Both subscriptions arrive before native bind returns.
        args?.channel?.onmessage(batch(1, "slow"));
        args?.channel?.onmessage(batch(2, "stalled"));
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
      await host.attach();
      await vi.advanceTimersByTimeAsync(16_000);
      const ack = "helper_jsonrpc_notification_batch_ack";
      expect(invoke.mock.calls.filter(([command]) => command === ack)).toHaveLength(0);
      // Native owns expiry and requests a reset for the stalled subscription.
      const reset = host.applyNotifications(
        [{ method: "camber/primary/resync", params: { subscriptionId: "stalled" } }],
        () => true,
      );
      await vi.advanceTimersByTimeAsync(0);
      expect(invoke).toHaveBeenCalledWith(ack, {
        endpoint,
        ...(remoteSession && { remoteSession }),
        id: 2,
        applied: 0,
      });
      expect(invoke.mock.calls.filter(([command]) => command === ack)).toHaveLength(1);
      await vi.advanceTimersByTimeAsync(32_000);
      await reset;
      await hydrated;
      await vi.advanceTimersByTimeAsync(0);
      expect(readPayload.mock.calls.map(([p]) => p.offset)).toEqual([0, 262144, 524288]);
      expect(invoke).toHaveBeenCalledWith(ack, {
        endpoint,
        ...(remoteSession && { remoteSession }),
        id: 1,
        applied: 1,
      });
    } finally {
      host.dispose();
      vi.useRealTimers();
      vi.unstubAllGlobals();
    }
  },
);

it("isolates local and remote helpers, including two sessions for the same remote host", async () => {
  const {
    DesktopHost,
    connectRemoteHost,
    createWebviewResponseSender,
    markHelperNotificationBridgeReady,
  } = await import("./host");
  const respond = createWebviewResponseSender();
  const localMessages = vi.fn(({ command, requestId }) => respond(command, { requestId }));
  const local = new DesktopHost(state, localMessages);
  const sessions: { id: string; paneId: string }[] = [];
  const channels = new Map<string, (payload: unknown) => void>();
  const generations = new Map<string, number>();
  invoke.mockImplementation(async (command, args) => {
    if (command === "open_remote_session") {
      sessions.push(args);
      return "/remote/home";
    }
    const key = args?.remoteSession?.paneId ?? "local";
    if (command === ready) {
      if (args?.channel) channels.set(key, args.channel.onmessage);
      else generations.set(key, (generations.get(key) ?? 0) + 1);
      return {
        // Both remotes and the local helper can use the same endpoint ID.
        endpoint: String(generations.get(key)),
        capability: { storeId: key, protocolVersion: 2, mode: "owned" },
      };
    }
    if (args?.method === "camber/workspaceFiles/watch") return { partial: false };
    return {};
  });
  vi.useFakeTimers();
  try {
    local.ready();
    await markHelperNotificationBridgeReady();
    const first = await connectRemoteHost(local, "server");
    const second = await connectRemoteHost(local, "server");
    const [firstSession, secondSession] = sessions;
    expect(firstSession.id).toBe(secondSession.id);
    expect(firstSession.paneId).not.toBe(secondSession.paneId);
    expect(first.homeDirectory).toBe("/remote/home");
    expect(first.conversationCapability).toMatchObject({ storeId: firstSession.paneId });
    expect(await local.getConversationCapability()).toMatchObject({ storeId: "local" });

    const firstMessages: string[] = [];
    const secondMessages: string[] = [];
    for (const [connection, messages] of [
      [first, firstMessages],
      [second, secondMessages],
    ] as const) {
      connection.webviewRpcListener.addEventListener("message", (event) => {
        const { command, requestId } = (event as MessageEvent).data;
        messages.push(command);
        connection.rpcWebViewResponseHandler(command, { requestId });
      });
      await connection.rpcHostRequestHandler("ready", []);
    }
    const firstChannel = channels.get(firstSession.paneId)!;
    const secondChannel = channels.get(secondSession.paneId)!;
    const localChannel = channels.get("local")!;
    const batch = (id: number) => ({
      id,
      notifications: [
        { method: "camber/conversation/didAppend", params: { subscriptionId: "shared" } },
      ],
    });

    firstChannel(batch(1));
    await vi.advanceTimersByTimeAsync(0);
    expect(firstMessages).toEqual(["conversationDidAppend"]);
    expect(secondMessages).toEqual([]);
    expect(localMessages).not.toHaveBeenCalled();
    expect(invoke).toHaveBeenCalledWith("helper_jsonrpc_notification_batch_ack", {
      id: 1,
      applied: 1,
      endpoint: "1",
      remoteSession: firstSession,
    });

    await first.rpcHostRequestHandler("jsonrpcNotify", ["camber/fixture", { value: 1 }]);
    expect(invoke).toHaveBeenCalledWith("helper_jsonrpc_notify", {
      method: "camber/fixture",
      params: { value: 1 },
      remoteSession: firstSession,
    });
    await first.rpcHostRequestHandler("setWebviewFocus", [true]);
    expect(firstMessages).toContain("setEditorFocused");
    expect(localMessages).not.toHaveBeenCalled();

    const firstFileEvents = vi.fn();
    first.webviewRpcListener.addEventListener("camber:desktop-file-tree-changed", firstFileEvents);
    const secondFileEvents = vi.fn();
    second.webviewRpcListener.addEventListener(
      "camber:desktop-file-tree-changed",
      secondFileEvents,
    );
    const localFileEvents = vi.fn();
    window.addEventListener("camber:desktop-file-tree-changed", localFileEvents, { once: true });
    const release = first.composite.retain("/remote/home/project");
    await vi.advanceTimersByTimeAsync(0);

    firstChannel({ closed: true });
    await expect(
      first.rpcHostRequestHandler("jsonrpc", ["camber/conversation/sendBlocks", {}]),
    ).rejects.toMatchObject({ message: "Conversation helper disconnected" });
    await first.rpcHostRequestHandler("jsonrpc", [subscribe, {}]);
    await second.rpcHostRequestHandler("jsonrpc", [subscribe, {}]);
    await local.jsonrpc(subscribe, {});
    await vi.advanceTimersByTimeAsync(1000);
    expect(invoke.mock.calls.filter(([, args]) => args?.method === subscribe)).toEqual([
      [
        "helper_jsonrpc",
        { method: subscribe, params: {}, endpoint: "2", remoteSession: firstSession },
      ],
      [
        "helper_jsonrpc",
        { method: subscribe, params: {}, endpoint: "1", remoteSession: secondSession },
      ],
      ["helper_jsonrpc", { method: subscribe, params: {}, endpoint: "1" }],
    ]);
    expect(firstMessages).toEqual([
      "conversationDidAppend",
      "setEditorFocused",
      "conversationDisconnected",
      "conversationResyncRequired",
    ]);
    expect(firstFileEvents).toHaveBeenCalledOnce();
    expect(
      invoke.mock.calls.filter(([, args]) => args?.method === "camber/workspaceFiles/watch"),
    ).toEqual(
      Array.from({ length: 2 }, () => [
        "helper_jsonrpc",
        {
          method: "camber/workspaceFiles/watch",
          params: { root: "/remote/home/project" },
          remoteSession: firstSession,
        },
      ]),
    );
    expect(secondFileEvents).not.toHaveBeenCalled();
    expect(localFileEvents).not.toHaveBeenCalled();
    window.removeEventListener("camber:desktop-file-tree-changed", localFileEvents);
    expect(secondMessages).toEqual([]);
    expect(localMessages).not.toHaveBeenCalled();

    firstChannel(batch(2));
    secondChannel(batch(3));
    localChannel(batch(4));
    await vi.advanceTimersByTimeAsync(0);
    expect(
      invoke.mock.calls.filter(([command]) => command === "helper_jsonrpc_notification_batch_ack"),
    ).toEqual([
      [
        "helper_jsonrpc_notification_batch_ack",
        { id: 1, applied: 1, endpoint: "1", remoteSession: firstSession },
      ],
      [
        "helper_jsonrpc_notification_batch_ack",
        { id: 3, applied: 1, endpoint: "1", remoteSession: secondSession },
      ],
      ["helper_jsonrpc_notification_batch_ack", { id: 4, applied: 1, endpoint: "1" }],
    ]);

    const currentFirstChannel = channels.get(firstSession.paneId)!;
    currentFirstChannel({ closed: true });
    first.dispose();
    first.dispose();
    release();
    currentFirstChannel(batch(5));
    await vi.advanceTimersByTimeAsync(5000);
    expect(generations.get(firstSession.paneId)).toBe(2);
    expect(invoke.mock.calls.filter(([command]) => command === "close_remote_session")).toEqual([
      ["close_remote_session", firstSession],
    ]);
    await expect(
      first.rpcHostRequestHandler("jsonrpc", ["camber/acpNav/list", {}]),
    ).rejects.toThrow("Conversation window has expired");
    await expect(
      second.rpcHostRequestHandler("jsonrpc", ["camber/acpNav/list", {}]),
    ).resolves.toEqual({});
  } finally {
    window.dispatchEvent(new Event("pagehide"));
    vi.useRealTimers();
  }
});

it("closes a remote session if its channel cannot bind", async () => {
  const { DesktopHost, connectRemoteHost } = await import("./host");
  const local = new DesktopHost(state, vi.fn());
  invoke
    .mockResolvedValueOnce("/remote")
    .mockResolvedValueOnce({ endpoint: "1", capability: { storeId: "store" } })
    .mockRejectedValueOnce(new Error("Bind failed"))
    .mockResolvedValueOnce(undefined);

  await expect(connectRemoteHost(local, "server")).rejects.toMatchObject({
    message: "Bind failed",
  });
  const remoteSession = invoke.mock.calls[0][1];
  expect(invoke.mock.calls).toEqual([
    ["open_remote_session", { id: "server", paneId: expect.any(String) }],
    [ready, { remoteSession }],
    [ready, { endpoint: "1", channel: expect.anything(), remoteSession }],
    ["close_remote_session", remoteSession],
  ]);
});

it("expires only the remote session when its conversation store changes", async () => {
  const { DesktopHost, connectRemoteHost, markHelperNotificationBridgeReady } = await import(
    "./host"
  );
  const local = new DesktopHost(state, vi.fn());
  let remoteChannel!: (payload: unknown) => void;
  let storeId = "original";
  invoke.mockImplementation(async (command, args) => {
    if (command === "open_remote_session") return "/remote";
    if (command === ready) {
      if (args?.remoteSession && args.channel) remoteChannel = args.channel.onmessage;
      return { endpoint: "1", capability: { storeId: args?.remoteSession ? storeId : "local" } };
    }
  });

  await markHelperNotificationBridgeReady();
  const remote = await connectRemoteHost(local, "server");
  try {
    remoteChannel({ closed: true });
    storeId = "replacement";
    await expect(
      remote.rpcHostRequestHandler("getConversationCapability", []),
    ).rejects.toMatchObject({
      message: "Conversation store changed",
    });
    expect(remote.storeChanged.aborted).toBe(true);
    expect(invoke).toHaveBeenCalledWith(
      "close_remote_session",
      invoke.mock.calls.find(([command]) => command === "open_remote_session")?.[1],
    );
    expect(await local.getConversationCapability()).toEqual({ storeId: "local" });
  } finally {
    window.dispatchEvent(new Event("pagehide"));
  }
});
