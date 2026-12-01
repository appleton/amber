import type { ConversationAgentStateResult, LocalInferenceState } from "@camber/helperapi/schemas";
import { get, writable } from "svelte/store";
import { expect, it, onTestFinished, vi } from "vitest";
import { agentServerConfigFromRegistryAgent } from "../agentRegistry";
import { ACPAgentRepository } from "../features/AgentRepository.svelte";
import { ACPAgentUpdateRepository } from "../features/AgentUpdateRepository.svelte";
import { AggregatedSessionListSource } from "../features/HistoryRepository.svelte";
import { LocalInferenceAgentSync } from "../features/LocalInferenceAgentSync";
import { LocalInferenceRepository } from "../features/LocalInferenceRepository.svelte";
import { ACPMCPSettingsRepositoryWriter } from "../features/MCPSettingsRepository.svelte";
import { appState } from "../hostAdapter";
import { ownedAgentServices, type OwnedAgentServices } from "./agentServices";

const { jsonrpc } = vi.hoisted(() => ({ jsonrpc: vi.fn() }));
vi.mock("../hostRpc", () => ({ rpc: { jsonrpc } }));

function snapshot(revision = 1, readiness: ConversationAgentStateResult["readiness"] = "ready") {
  return {
    agentServer: "poolside",
    revision,
    readiness,
    capabilities: {
      mcp: true,
      steer: true,
      rename: false,
      delete: false,
      goal: false,
      auth: { logout: {} },
      promptCapabilities: { image: true },
    },
    availableCommands: [{ name: "help", description: "Help" }],
    authMethods: [{ id: "login", name: "Login" }],
    info: { name: "Pool", version: "1.0.0" },
    modes: null,
    options: [],
  };
}

function port() {
  return {
    state: vi.fn<OwnedAgentServices["state"]>().mockResolvedValue(snapshot()),
    refreshConfig: vi.fn<OwnedAgentServices["refreshConfig"]>().mockResolvedValue(snapshot()),
    authenticate: vi.fn<OwnedAgentServices["authenticate"]>(),
    logout: vi.fn<OwnedAgentServices["logout"]>(),
    restart: vi.fn<OwnedAgentServices["restart"]>(),
    history: vi.fn<OwnedAgentServices["history"]>(),
    mcpSettings: vi.fn<OwnedAgentServices["mcpSettings"]>(),
    mcpChange: vi.fn<OwnedAgentServices["mcpChange"]>(),
  };
}

it("hydrates cached options and coalesces refreshes without opening an ACP connection", async () => {
  const service = port();
  service.state.mockResolvedValue(snapshot(0, "idle"));
  const agents = new ACPAgentRepository(service);
  await agents.loadOrInitCachedConfig("poolside", "/repo");
  expect(agents.promptCapabilitiesFor("poolside")).toEqual({ image: true });
  expect(agents.isConnectedTo("poolside")).toBe(false);
  await Promise.all([
    agents.ensureConfigProbe("poolside", "/repo"),
    agents.ensureConfigProbe("poolside", "/repo"),
  ]);
  expect(service.refreshConfig).toHaveBeenCalledExactlyOnceWith({
    agentServer: "poolside",
    cwd: "/repo",
  });
  expect(agents.isConnectedTo("poolside")).toBe(true);
  expect(agents.supportsSteering("poolside")).toBe(true);
  expect(agents.authMethodsForAgent("poolside")[0]?.id).toBe("login");
  expect(agents.installedVersionFor("poolside")).toBe("1.0.0");
});

it("ignores late snapshots across revisions and helper reconnects", async () => {
  const service = port();
  const agents = new ACPAgentRepository(service);
  let finish!: (state: ConversationAgentStateResult) => void;
  service.state.mockReturnValueOnce(
    new Promise((resolve) => {
      finish = resolve;
    }),
  );
  const old = agents.readOwnedAgentState("poolside");
  const replacement = { ...snapshot(4), availableCommands: [] };
  service.state.mockResolvedValueOnce(replacement);
  await agents.readOwnedAgentState("poolside", 4);
  finish(snapshot(2));
  await old;
  expect(agents.cachedAvailableCommands("poolside")).toEqual([]);
  const beforeReconnect = agents.readOwnedAgentState("poolside");
  agents.resetOwnedAgentState();
  await beforeReconnect;
  expect(agents.isConnectedTo("poolside")).toBe(false);
  await agents.readOwnedAgentState("poolside", 1);
  expect(agents.cachedAvailableCommands("poolside")).toHaveLength(1);
});

it("preserves auth progress, pending login, logout and uncertain results", async () => {
  const service = port();
  const agents = new ACPAgentRepository(service);
  service.refreshConfig.mockResolvedValue({
    ...snapshot(1, "authenticationRequired"),
    error: {
      code: -32000,
      message: "Run the LaunchAgent in the logged-in session",
      data: { serverLogin: true },
    },
  });
  await agents.refreshCachedConfig("poolside");
  expect(agents.authRequiredForAgent("poolside")).toBe(true);
  expect(agents.authHintFor.poolside).toContain("LaunchAgent");
  service.authenticate
    .mockImplementationOnce(async ({ requestId }) => ({
      requestId,
      outcome: "failed",
      error: { code: -32000, message: "Login required" },
    }))
    .mockImplementationOnce(async ({ requestId }) => ({ requestId, outcome: "succeeded" }));
  expect(await agents.probeAuthentication("login", "poolside")).toBe("pending");
  const login = agents.authenticate("login", "poolside");
  agents.handleAuthenticateUpdate({ _meta: { authUri: "https://example.test/login" } }, "poolside");
  expect(agents.authUriForAgent("poolside")).toBe("https://example.test/login");
  expect(agents.authInProgressForAgent("poolside")).toBe(true);
  await login;
  expect(agents.authUriForAgent("poolside")).toBeNull();
  expect(agents.authRequiredForAgent("poolside")).toBe(false);
  service.logout.mockImplementationOnce(async ({ requestId }) => ({
    requestId,
    outcome: "succeeded",
  }));
  await agents.logout("poolside");
  expect(agents.authRequiredForAgent("poolside")).toBe(true);
  service.restart.mockImplementationOnce(async ({ requestId }) => ({
    requestId,
    outcome: "deliveryUnknown",
  }));
  await expect(agents.restart("poolside")).rejects.toThrow("deliveryUnknown");
  expect(service.restart).toHaveBeenCalledTimes(1);
});

it("paginates past filtered probes and keeps unsupported, incomplete, and failed providers distinct", async () => {
  const service = port();
  service.history.mockImplementation(async ({ agentServer, cursor }) => {
    const page = { sessions: [], complete: false, revision: 1 };
    if (agentServer === "failed") return { ...page, error: { code: 401, message: "Denied" } };
    if (agentServer === "unsupported") return page;
    if (!cursor) return { ...page, nextCursor: "p2" };
    return {
      ...page,
      sessions: [{ sessionId: agentServer, cwd: "/repo" }],
      complete: agentServer === "complete",
    };
  });
  const history = new AggregatedSessionListSource(
    () => ["complete", "partial", "unsupported", "failed"],
    service,
  );
  const result = await history.list("/repo");
  expect(result.completeServers).toEqual(["complete"]);
  expect(result.listedServers).toEqual(["complete", "partial"]);
  expect(result.failures.map((f) => f.agentServer)).toEqual(["failed"]);
  expect(result.sessions.map((s) => s.cwd)).toEqual(["/repo", "/repo"]);
  expect(service.history).toHaveBeenCalledWith({
    agentServer: "partial",
    cwd: "/repo",
    cursor: "p2",
  });
});

it("bounds discovery even when all filtered pages have cursors", async () => {
  const service = port();
  service.history.mockResolvedValue({
    sessions: [],
    revision: 1,
    nextCursor: "again",
    complete: false,
  });
  const result = await new AggregatedSessionListSource(() => ["poolside"], service).list();
  expect(service.history).toHaveBeenCalledTimes(100);
  expect(result.completeServers).toEqual([]);
  expect(result.listedServers).toEqual(["poolside"]);
});

it.each([true, false])(
  "targets MCP settings and all four mutations with persisted draft = %s",
  async (persisted) => {
    jsonrpc.mockClear();
    const service = port();
    const agents = new ACPAgentRepository(service);
    await agents.readOwnedAgentState("poolside");
    const repo = new ACPMCPSettingsRepositoryWriter(
      { agents, getSessionById: () => null },
      {
        getActiveSession: () => ({
          agentServer: "poolside",
          sessionId: null,
          conversationId: persisted ? "draft" : undefined,
        }),
      },
    );
    service.mcpSettings.mockResolvedValue({
      mcpServers: [
        {
          serverID: "id",
          serverName: "mail",
          serverURL: "https://example.test",
          requiresOAuth: true,
          isAuthenticated: false,
          disabled: false,
          source: "agent",
        },
      ],
      hasLocalMCPServers: false,
      localMCPServerNames: [],
      allowCustomMCPServers: false,
    });
    service.mcpChange.mockImplementation(async ({ commandId }) => ({ commandId, seq: 1 }));
    await repo.fetchSettings();
    const server = repo.servers[0]!;
    expect(repo.getServerStatus(server)).toBe("needs_setup");
    expect(service.mcpSettings).toHaveBeenCalledExactlyOnceWith(
      persisted ? { conversationId: "draft" } : { agentServer: "poolside" },
    );
    await repo.setVariableValue(server, "account", "value");
    await repo.authenticate(server);
    expect(repo.getServerStatus(server)).toBe("ready");
    await repo.deleteSecrets(server);
    await repo.persistServerDisabled("mail", true);
    expect(repo.isServerDisabled(server)).toBe(true);
    const calls = service.mcpChange.mock.calls.map(([params]) => params);
    expect(calls.map((c) => c.operation.type)).toEqual([
      "setInputVariable",
      "authenticate",
      "deleteSecrets",
      "setServerDisabled",
    ]);
    expect(
      calls.every((c) =>
        persisted
          ? c.conversationId === "draft"
          : c.agentServer === "poolside" && !c.conversationId,
      ),
    ).toBe(true);
    expect(new Set(calls.map((c) => c.commandId)).size).toBe(4);
    expect(jsonrpc).toHaveBeenCalledExactlyOnceWith("camber/mcpServers/setPoolServerDisabled", {
      serverName: "mail",
      disabled: true,
    });
  },
);

it("refreshes the local draft catalog without issuing a second bound model change", async () => {
  const service = port();
  service.refreshConfig.mockResolvedValue({ ...snapshot(), agentServer: "local" });
  const agents = new ACPAgentRepository(service);
  const local = new LocalInferenceRepository();
  const sessions = {
    agents,
    applyCachedConfigToLocalSessionsForAgent: vi.fn(),
    applyLocalInferenceModelConfigToSessionsForAgent: vi.fn(),
  };
  const sync = new LocalInferenceAgentSync(local, sessions);
  const state: LocalInferenceState = {
    catalog: [
      { id: "model-a", name: "model-a", repoId: "a", provider: "fixture", downloaded: true },
    ],
    modelsDirectory: "/models",
    runtime: {
      agentServer: "local",
      supported: true,
      status: "running",
      defaultModelId: "model-a",
    },
  };
  local.applyDidChange({ state });
  await vi.waitFor(() =>
    expect(sessions.applyCachedConfigToLocalSessionsForAgent).toHaveBeenCalledTimes(2),
  );
  expect(agents.cachedConfigFor("local")?.configOptions[0]?.currentValue).toBe("model-a");
  expect(service.refreshConfig).toHaveBeenCalledExactlyOnceWith({ agentServer: "local", cwd: "/" });
  expect(sessions.applyLocalInferenceModelConfigToSessionsForAgent).not.toHaveBeenCalled();
  sync.dispose();
  local.applyDidChange({ state: { ...state, catalog: [] } });
  expect(sessions.applyCachedConfigToLocalSessionsForAgent).toHaveBeenCalledTimes(2);
});

it("keeps the restart update available until the helper reports the installed version", async () => {
  const service = port();
  const agents = new ACPAgentRepository(service);
  const agent = {
    id: "fixture",
    name: "Fixture",
    version: "2.0.0",
    description: "",
    distribution: { npx: { package: "fixture@2.0.0" } },
  };
  const config = agentServerConfigFromRegistryAgent(agent)!;
  const initial = get(appState);
  const store = writable({
    ...initial,
    userSettings: { ...initial.userSettings, acpAgentServers: { fixture: config } },
  });
  service.state.mockResolvedValue({ ...snapshot(), agentServer: "fixture" });
  await agents.readOwnedAgentState("fixture");
  const busy = vi.fn(() => true);
  const updates = new ACPAgentUpdateRepository({
    sessionRepo: { agents, hasActiveConversationsForAgent: busy },
    registryRepo: { agents: [agent] },
    appState: store,
  });
  expect(updates.refresh()[0]?.kind).toBe("restart");
  await expect(updates.update("fixture")).rejects.toThrow("running conversations");
  expect(service.restart).not.toHaveBeenCalled();
  busy.mockReturnValue(false);
  service.restart.mockImplementation(async ({ requestId }) => ({
    requestId,
    outcome: "succeeded",
  }));
  service.refreshConfig.mockResolvedValue({
    ...snapshot(2),
    agentServer: "fixture",
    info: { name: "Fixture", version: "2.0.0" },
  });
  await updates.update("fixture");
  expect(service.restart).toHaveBeenCalledTimes(1);
  expect(updates.hasUpdate("fixture")).toBe(false);
});

it("keeps a background auth probe quiet when its invalidation arrives before the reply", async () => {
  const service = port();
  const agents = new ACPAgentRepository(service);
  let finish!: (state: ConversationAgentStateResult) => void;
  service.refreshConfig.mockReturnValueOnce(
    new Promise((resolve) => {
      finish = resolve;
    }),
  );
  const refresh = agents.refreshCachedConfig("poolside", "/", { quiet: true });
  const invalidated = agents.readOwnedAgentState("poolside", 2);
  finish(snapshot(2, "authenticationRequired"));
  await Promise.all([refresh, invalidated]);
  expect(agents.authRequiredForAgent("poolside")).toBe(false);
  expect(agents.nonSessionErrorFor("poolside")).toBeNull();
  expect(service.state).not.toHaveBeenCalled();
});

it("preserves valid draft picks and adopts new defaults on untouched options", async () => {
  const service = port();
  const agents = new ACPAgentRepository(service);
  agents.recordUserConfigSelection("poolside", "format", "long", { persist: false });
  const option = {
    id: "format",
    name: "Format",
    type: "select" as const,
    currentValue: "short",
    options: [
      { name: "Short", value: "short" },
      { name: "Long", value: "long" },
    ],
  };
  service.refreshConfig.mockResolvedValue({
    ...snapshot(),
    options: [option, { ...option, id: "verbosity" }],
  });
  await agents.refreshCachedConfig("poolside");
  expect(agents.cachedConfigFor("poolside")?.configOptions.map((o) => o.currentValue)).toEqual([
    "long",
    "short",
  ]);
  service.refreshConfig.mockResolvedValue({
    ...snapshot(2),
    options: [
      { ...option, options: [option.options[0]!] },
      { ...option, id: "verbosity", currentValue: "long" },
    ],
  });
  await agents.refreshCachedConfig("poolside");
  expect(agents.cachedConfigFor("poolside")?.configOptions.map((o) => o.currentValue)).toEqual([
    "short",
    "long",
  ]);
});

it("uses the generated helper calls for a pinned default and an owned refresh", async () => {
  const initial = get(appState);
  onTestFinished(() => appState.set(initial));
  const agents = new ACPAgentRepository(ownedAgentServices);
  const jsonrpcCall = vi.fn(async (method: string, params: object) => {
    if (method === "camber/app/setAgentDefaultConfigOption") {
      return {
        applied: true,
        state: {
          agentServers: {
            poolside: {
              default_config_options: { model: "large" },
              pinned_config_options: ["model"],
            },
          },
        },
      };
    }
    if (method === "camber/conversation/agent/refreshConfig") {
      return {
        ...snapshot(),
        options: [
          {
            id: "model",
            name: "Model",
            type: "select",
            currentValue: "large",
            options: [{ name: "Large", value: "large" }],
          },
        ],
      };
    }
    throw new Error(`Unexpected method ${method} with keys ${Object.keys(params).join(",")}`);
  });
  agents.setHelperApiClient({ jsonrpcCall, jsonrpcNotify: vi.fn() });
  await agents.setPinnedDefaultConfigOption("poolside", "model", "large");
  await agents.refreshCachedConfig("poolside", "/project");
  expect(agents.pinnedConfigOptionsFor("poolside")).toEqual(["model"]);
  expect(agents.defaultConfigOptionsFor("poolside")).toEqual({ model: "large" });
  expect(agents.cachedConfigFor("poolside")?.configOptions[0]?.currentValue).toBe("large");
  expect(jsonrpcCall.mock.calls).toEqual([
    [
      "camber/app/setAgentDefaultConfigOption",
      { agentServer: "poolside", optionId: "model", value: "large", pinned: true },
    ],
    ["camber/conversation/agent/refreshConfig", { agentServer: "poolside", cwd: "/project" }],
  ]);
});

it("discards a slow settings read after the active conversation changes", async () => {
  const service = port();
  const agents = new ACPAgentRepository(service);
  await agents.readOwnedAgentState("poolside");
  let conversationId = "first";
  const repo = new ACPMCPSettingsRepositoryWriter(
    { agents, getSessionById: () => null },
    {
      getActiveSession: () => ({ agentServer: "poolside", sessionId: null, conversationId }),
    },
  );
  let finish!: (settings: Awaited<ReturnType<OwnedAgentServices["mcpSettings"]>>) => void;
  service.mcpSettings.mockReturnValueOnce(
    new Promise((resolve) => {
      finish = resolve;
    }),
  );
  const old = repo.fetchSettings();
  conversationId = "second";
  const settings = {
    allowCustomMCPServers: false,
    hasLocalMCPServers: false,
    localMCPServerNames: [],
    mcpServers: [],
  };
  service.mcpSettings.mockResolvedValueOnce(settings);
  await repo.fetchSettings();
  finish({ ...settings, allowCustomMCPServers: true });
  await old;
  expect(repo.allowCustomMCPServers).toBe(false);
  expect(repo.isLoading).toBe(false);
});

it("explains remote login and verification timeouts from the transport or provider", async () => {
  const initial = get(appState);
  onTestFinished(() => appState.set(initial));
  appState.set({ ...initial, environment: { ...initial.environment, isRemote: true } });
  const service = port();
  const agents = new ACPAgentRepository(service);
  service.authenticate.mockRejectedValue(new Error("context deadline exceeded"));
  await agents.authenticate("login", "poolside");
  expect(agents.nonSessionErrorFor("poolside")?.message).toContain("retry in this window");
  service.refreshConfig.mockResolvedValue({
    ...snapshot(2, "failed"),
    error: {
      code: -32603,
      message: "Internal error",
      data: { message: "context deadline exceeded" },
    },
  });
  await agents.refreshCachedConfig("poolside");
  expect(agents.nonSessionErrorFor("poolside")?.message).toContain("retry in this window");
});
