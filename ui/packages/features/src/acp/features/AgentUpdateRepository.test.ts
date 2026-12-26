import {
  camberAcpNavCheckNativeProviders,
  camberAcpNavInstallNativeProvider,
} from "@camber/helperapi";
import type { ACPAgentServers } from "@camber/rpc";
import { get, writable } from "svelte/store";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { ACPRegistryAgent } from "../agentRegistry";
import { appState, type AppState, type AppStore } from "../hostAdapter";
import type { AcpAgentRegistryRepository } from "./AgentRegistryRepository.svelte";
import { ACPAgentUpdateRepository, remoteAgentSettingsCall } from "./AgentUpdateRepository.svelte";
import type { ACPSessionRepository } from "./SessionRepository.svelte";

vi.mock("@camber/helperapi", () => ({
  camberAcpNavCheckNativeProviders: vi.fn(async () => ({ offers: [] })),
  camberAcpNavInstallNativeProvider: vi.fn(async () => ({ installed: true })),
  camberAcpNavInstallAgentServer: vi.fn(async () => ({ installed: true })),
}));

vi.mock("../hostRpc", () => ({
  rpc: {
    setACPAgentServers: vi.fn(async () => undefined),
  },
}));

const { remoteScope } = vi.hoisted(() => ({
  remoteScope: { value: undefined as import("../hostScope").HostScope | undefined },
}));
vi.mock("../hostScope", async (original) => {
  const actual = await original<typeof import("../hostScope")>();
  return { ...actual, getHostScope: () => remoteScope.value ?? actual.getHostScope() };
});

type AppStateInput = Omit<Partial<AppState>, "environment" | "userSettings"> & {
  environment?: Partial<AppState["environment"]>;
  userSettings?: Partial<AppState["userSettings"]>;
};

function createAppStore(state: AppStateInput): AppStore {
  const initial = get(appState);
  return writable({
    ...initial,
    ...state,
    environment: {
      ...initial.environment,
      ...state.environment,
    },
    userSettings: {
      ...initial.userSettings,
      ...state.userSettings,
    },
  });
}

function createRepo(
  agentServers: ACPAgentServers,
  agents: ACPRegistryAgent[] = [camberAgent("1.0.5")],
) {
  const appStore = createAppStore({
    userSettings: { acpAgentServers: agentServers },
  });
  const registryRepo = {
    agents,
  } as AcpAgentRegistryRepository;
  const sessionRepo = {
    hasActiveConversationsForAgent: vi.fn(() => false),
    agents: {
      isConnectedTo: vi.fn(() => false),
      getInitializeResponse: vi.fn(() => null),
      restart: vi.fn(async () => undefined),
      refreshCachedConfig: vi.fn(async () => undefined),
    },
  } as unknown as ACPSessionRepository;

  return {
    appStore,
    registryRepo,
    sessionRepo,
    repo: new ACPAgentUpdateRepository({
      appState: appStore,
      registryRepo,
      sessionRepo,
    }),
  };
}

function camberAgent(version: string): ACPRegistryAgent {
  return {
    id: "poolside",
    name: "Poolside",
    version,
    description: "Poolside ACP agent",
    distribution: {
      binary: {
        "darwin-aarch64": {
          archive: `https://downloads.poolside.ai/pool/v${version}/pool-darwin-arm64.tar.gz`,
          cmd: "./pool-darwin-arm64",
          args: ["acp"],
        },
      },
    },
  };
}

function npxAgent(id: string, name: string, pkg: string): ACPRegistryAgent {
  return {
    id,
    name,
    version: "1.0.0",
    description: `${name} ACP agent`,
    distribution: {
      npx: {
        package: pkg,
      },
    },
  };
}

function camberConfig(version: string): ACPAgentServers {
  return {
    poolside: {
      type: "registry",
      command: "",
      args: [],
      env: {},
      binary: {
        "darwin-aarch64": {
          archive: `https://downloads.poolside.ai/pool/v${version}/pool-darwin-arm64.tar.gz`,
          cmd: "./pool-darwin-arm64",
          args: ["acp"],
        },
      },
      default_config_options: {
        mode: "always-allow",
      },
    },
  };
}

describe("ACPAgentUpdateRepository", () => {
  beforeEach(() => {
    vi.useFakeTimers();
  });

  afterEach(() => {
    remoteScope.value = undefined;
    vi.useRealTimers();
    vi.clearAllMocks();
  });

  function nativeRepo() {
    const ctx = createRepo({
      "codex-acp": { type: "native", command: "codex", native_preview_alias: true },
    });
    ctx.appStore.update((s) => ({
      ...s,
      environment: { ...s.environment, assistantHost: "desktop", isRemote: false },
    }));
    return ctx;
  }
  const offer = {
    provider: "codex",
    action: "update",
    agentServer: "codex-acp",
    currentVersion: "0.179.0",
    version: "0.180.0",
  };

  it("keeps migrated native updates out of the registry and sidebar", async () => {
    const { repo, sessionRepo } = nativeRepo();
    vi.mocked(camberAcpNavCheckNativeProviders).mockResolvedValueOnce({ offers: [offer] });
    await repo.checkNativeProviders();
    expect(repo.refresh()).toEqual([]);
    expect(repo.updates).toEqual([]);
    expect(repo.hasUpdate("codex-acp")).toBe(false);
    expect(repo.nativeFor("codex-native")?.offer).toEqual(offer);
    expect(camberAcpNavInstallNativeProvider).not.toHaveBeenCalled();
    await repo.applyNative(repo.nativeFor("codex-native")!.offer);
    expect(camberAcpNavInstallNativeProvider).toHaveBeenCalledExactlyOnceWith(offer);
    for (const id of ["codex-acp", "codex-native"]) {
      expect(sessionRepo.agents.restart).toHaveBeenCalledWith(id);
      expect(sessionRepo.agents.refreshCachedConfig).toHaveBeenCalledWith(id, "/", {
        fresh: true,
      });
    }
    expect(repo.nativeFor("codex-native")).toBeUndefined();
  });

  it("leaves an independently configured preview ID alone", async () => {
    const { repo, sessionRepo, appStore } = nativeRepo();
    appStore.update((s) => ({
      ...s,
      userSettings: {
        ...s.userSettings,
        acpAgentServers: {
          ...s.userSettings.acpAgentServers,
          "codex-native": { type: "native", command: "codex", env: { CODEX_PATH: "/other/codex" } },
        },
      },
    }));
    repo.nativeOffers = [offer];
    await repo.applyNative(offer);
    expect(sessionRepo.agents.restart).toHaveBeenCalledExactlyOnceWith("codex-acp");
    expect(sessionRepo.agents.refreshCachedConfig).toHaveBeenCalledExactlyOnceWith(
      "codex-acp",
      "/",
      { fresh: true },
    );
  });

  it("refuses busy updates and retries only the restart when work starts during download", async () => {
    const { repo, sessionRepo } = nativeRepo();
    repo.nativeOffers = [offer];
    const busy = vi.mocked(sessionRepo.hasActiveConversationsForAgent);
    busy.mockImplementation((id) => id === "codex-native");
    await expect(repo.applyNative(offer)).rejects.toThrow(/Wait/);
    expect(camberAcpNavInstallNativeProvider).not.toHaveBeenCalled();
    busy.mockReturnValue(false);
    vi.mocked(camberAcpNavInstallNativeProvider).mockImplementationOnce(async () => {
      busy.mockReturnValue(true);
      return { installed: true };
    });
    await repo.applyNative(offer);
    expect(sessionRepo.agents.restart).not.toHaveBeenCalled();
    await repo.checkNativeProviders();
    const restart = repo.nativeFor("codex-native")!;
    expect(restart.kind).toBe("restart");
    busy.mockReturnValue(false);
    await repo.applyNative(restart.offer);
    expect(sessionRepo.agents.restart).toHaveBeenCalledTimes(2);
    expect(sessionRepo.agents.restart).toHaveBeenCalledWith("codex-native");
    expect(camberAcpNavInstallNativeProvider).toHaveBeenCalledOnce();
  });

  it("defers a merged Claude restart if a preview turn starts during the first restart", async () => {
    const { repo, sessionRepo, appStore } = nativeRepo();
    appStore.update((s) => ({
      ...s,
      userSettings: {
        ...s.userSettings,
        acpAgentServers: {
          "claude-acp": { type: "native", command: "claude", native_preview_alias: true },
        },
      },
    }));
    const update = { ...offer, provider: "claude", agentServer: "claude-acp" };
    repo.nativeOffers = [update];
    const busy = vi.mocked(sessionRepo.hasActiveConversationsForAgent);
    vi.mocked(sessionRepo.agents.restart).mockImplementationOnce(async () => {
      busy.mockImplementation((id) => id === "claude-native");
    });
    await repo.applyNative(update);
    expect(sessionRepo.agents.restart).toHaveBeenCalledExactlyOnceWith("claude-acp");
    const retry = repo.nativeFor("claude-native")!;
    expect(retry.kind).toBe("restart");
    busy.mockReturnValue(false);
    await repo.applyNative(retry.offer);
    expect(sessionRepo.agents.restart).toHaveBeenCalledWith("claude-native");
    expect(camberAcpNavInstallNativeProvider).toHaveBeenCalledOnce();
    expect(repo.nativeFor("claude-acp")).toBeUndefined();
  });

  it("does not check or install on remote, rollback or mobile hosts", async () => {
    const { repo, appStore } = nativeRepo();
    repo.nativeOffers = [offer];
    for (const env of [
      { isRemote: true },
      { nativeProvidersEnabled: false },
      { assistantHost: "mobile" },
    ]) {
      appStore.update((s) => ({
        ...s,
        environment: { ...s.environment, isRemote: false, nativeProvidersEnabled: true, ...env },
      }));
      await repo.checkNativeProviders();
      await repo.applyNative(offer);
      expect(repo.nativeFor("codex-acp")).toBeUndefined();
    }
    expect(camberAcpNavCheckNativeProviders).not.toHaveBeenCalled();
    expect(camberAcpNavInstallNativeProvider).not.toHaveBeenCalled();
  });

  it("detects registry updates for the Poolside agent", () => {
    const { repo } = createRepo(camberConfig("1.0.4"));

    repo.refresh();

    expect(repo.updateFor("poolside")?.agent.version).toBe("1.0.5");
    expect(repo.hasUpdate("poolside")).toBe(true);
  });

  function runningAgent(version = "1.0.4") {
    const context = createRepo(camberConfig("1.0.5"));
    vi.mocked(context.sessionRepo.agents.isConnectedTo).mockReturnValue(true);
    vi.mocked(context.sessionRepo.agents.getInitializeResponse).mockReturnValue({
      protocolVersion: 1,
      agentInfo: { name: "poolside", version },
    });
    context.repo.refresh();
    return context;
  }

  it("offers restart when the installed release is newer than the connected agent", () => {
    const { repo } = runningAgent();
    expect(repo.updateFor("poolside")?.kind).toBe("restart");
  });

  it("detects an older Codex process even when another window installed a release ahead of the registry cache", () => {
    const { repo, sessionRepo } = createRepo(
      {
        "codex-acp": {
          type: "registry",
          command: "npx",
          args: ["-y", "@agentclientprotocol/codex-acp@1.13.1"],
        },
      },
      [npxAgent("codex-acp", "Codex", "@agentclientprotocol/codex-acp@1.12.0")],
    );
    vi.mocked(sessionRepo.agents.isConnectedTo).mockReturnValue(true);
    vi.mocked(sessionRepo.agents.getInitializeResponse).mockReturnValue({
      protocolVersion: 1,
      agentInfo: { name: "codex-acp", version: "1.12.0" },
    });
    repo.refresh();
    expect(repo.updateFor("codex-acp")).toMatchObject({
      kind: "restart",
      agent: { version: "1.13.1" },
    });
  });

  it.each(["1.0.5", "v1.0.5+build.2", "1.0.6", "dev", "1.0.5-beta.1"])(
    "does not request restart for an equal, newer, or unknown running version: %s",
    (version) => {
      expect(runningAgent(version).repo.hasUpdate("poolside")).toBe(false);
    },
  );

  it("ignores a disconnected agent's previous initialize response", () => {
    const { repo, sessionRepo } = runningAgent();
    vi.mocked(sessionRepo.agents.isConnectedTo).mockReturnValue(false);
    repo.refresh();
    expect(repo.hasUpdate("poolside")).toBe(false);
  });

  it("does not offer a downgrade from an older cached registry", () => {
    const { repo } = createRepo(camberConfig("1.0.6"));
    repo.refresh();
    expect(repo.hasUpdate("poolside")).toBe(false);
  });

  it("restarts an installed update without reinstalling and refreshes models afterwards", async () => {
    const { camberAcpNavInstallAgentServer } = await import("@camber/helperapi");
    const { repo, sessionRepo } = runningAgent();
    vi.mocked(sessionRepo.agents.refreshCachedConfig).mockImplementationOnce(async () => {
      expect(sessionRepo.agents.restart).toHaveBeenCalledWith("poolside");
      vi.mocked(sessionRepo.agents.getInitializeResponse).mockReturnValue({
        protocolVersion: 1,
        agentInfo: { name: "poolside", version: "1.0.5" },
      });
    });
    await repo.update("poolside");
    expect(camberAcpNavInstallAgentServer).not.toHaveBeenCalled();
    expect(sessionRepo.agents.refreshCachedConfig).toHaveBeenCalledWith("poolside", "/", {
      fresh: true,
    });
    expect(repo.hasUpdate("poolside")).toBe(false);
  });

  it("keeps a failed restart actionable after its old connection is cleared", async () => {
    const { repo, sessionRepo } = runningAgent();
    vi.mocked(sessionRepo.agents.restart).mockImplementationOnce(async () => {
      vi.mocked(sessionRepo.agents.isConnectedTo).mockReturnValue(false);
      vi.mocked(sessionRepo.agents.getInitializeResponse).mockReturnValue(null);
      throw new Error("agent failed to start");
    });
    await expect(repo.update("poolside")).rejects.toThrow("agent failed to start");
    repo.refresh();
    expect(repo.updateFor("poolside")?.kind).toBe("restart");
  });

  it("does not restart an agent with running conversations", async () => {
    const { repo, sessionRepo } = runningAgent();
    vi.mocked(sessionRepo.hasActiveConversationsForAgent).mockReturnValue(true);
    await expect(repo.update("poolside")).rejects.toThrow("running conversations");
    expect(sessionRepo.agents.restart).not.toHaveBeenCalled();
  });

  it("does not prompt install for the Poolside agent when nothing is configured", () => {
    const { repo } = createRepo({});

    repo.refresh();

    expect(repo.hasUpdate("poolside")).toBe(false);
  });

  it("does not prompt install for the Poolside agent when only default config options are set", () => {
    const { repo } = createRepo({
      poolside: {
        command: "",
        default_config_options: {
          mode: "always-allow",
        },
      },
    });

    repo.refresh();

    expect(repo.hasUpdate("poolside")).toBe(false);
  });

  it("detects registry agents that are enabled but not installed locally", () => {
    const { repo } = createRepo({
      poolside: {
        type: "registry",
        command: "",
      },
    });

    repo.refresh();

    expect(repo.updateFor("poolside")).toEqual(
      expect.objectContaining({
        kind: "install",
        agentServer: "poolside",
      }),
    );
  });

  it("does not flag installed binary registry agents when command is omitted", () => {
    const { repo } = createRepo({
      poolside: {
        type: "registry",
        binary: {
          "darwin-aarch64": {
            archive: "https://downloads.poolside.ai/pool/v1.0.5/pool-darwin-arm64.tar.gz",
            cmd: "./pool-darwin-arm64",
            args: ["acp"],
          },
        },
      },
    });

    repo.refresh();

    expect(repo.hasUpdate("poolside")).toBe(false);
  });

  it("detects non-default registry agents that are enabled but not installed locally", () => {
    const { repo } = createRepo(
      {
        "claude-acp": {
          type: "registry",
        },
        "codex-acp": {
          type: "registry",
        },
        cursor: {
          type: "registry",
        },
      },
      [
        npxAgent("claude-acp", "Claude", "@zed-industries/claude-code-acp@1.0.0"),
        npxAgent("codex-acp", "Codex", "@zed-industries/codex-acp@1.0.0"),
        npxAgent("cursor", "Cursor", "@zed-industries/cursor-agent@1.0.0"),
      ],
    );

    repo.refresh();

    expect(repo.updateFor("claude-acp")).toEqual(
      expect.objectContaining({
        kind: "install",
        agentServer: "claude-acp",
      }),
    );
    expect(repo.updateFor("codex-acp")).toEqual(
      expect.objectContaining({
        kind: "install",
        agentServer: "codex-acp",
      }),
    );
    expect(repo.updateFor("cursor")).toEqual(
      expect.objectContaining({
        kind: "install",
        agentServer: "cursor",
      }),
    );
  });

  it.each(["@zed-industries/codex-acp@0.15.3", "@agentclientprotocol/codex-acp@1.0.0"])(
    "offers a regular update for legacy Codex package %s",
    (packageReference) => {
      const { repo } = createRepo(
        {
          "codex-acp": {
            type: "custom",
            command: "npx",
            args: ["-y", packageReference],
            default_config_options: {
              mode: "full-access",
            },
          },
        },
        [npxAgent("codex-acp", "Codex", "@agentclientprotocol/codex-acp@1.1.4")],
      );

      repo.refresh();

      expect(repo.updateFor("codex-acp")).toEqual(
        expect.objectContaining({
          kind: "update",
          agentServer: "codex-acp",
          currentConfig: expect.objectContaining({
            args: ["-y", packageReference],
          }),
          nextConfig: expect.objectContaining({
            args: ["-y", "@agentclientprotocol/codex-acp@1.1.4"],
          }),
        }),
      );
    },
  );

  it("offers regular updates for other legacy registry-shaped npm agents", () => {
    const { repo } = createRepo(
      {
        "claude-acp": {
          type: "custom",
          command: "npx",
          args: ["-y", "@zed-industries/claude-code-acp@0.9.0"],
        },
      },
      [npxAgent("claude-acp", "Claude", "@zed-industries/claude-code-acp@1.0.0")],
    );

    repo.refresh();

    expect(repo.updateFor("claude-acp")).toEqual(
      expect.objectContaining({
        kind: "update",
        agentServer: "claude-acp",
      }),
    );
  });

  it.each([
    {
      name: "a different npm package",
      config: {
        type: "custom" as const,
        command: "npx",
        args: ["-y", "example-codex-wrapper@0.15.3"],
      },
    },
    {
      name: "custom package arguments",
      config: {
        type: "custom" as const,
        command: "npx",
        args: ["-y", "@zed-industries/codex-acp@0.15.3", "--custom-flag"],
      },
    },
    {
      name: "custom environment variables",
      config: {
        type: "custom" as const,
        command: "npx",
        args: ["-y", "@zed-industries/codex-acp@0.15.3"],
        env: { CUSTOM_SETTING: "true" },
      },
    },
    {
      name: "the current registry package",
      config: {
        type: "custom" as const,
        command: "npx",
        args: ["-y", "@agentclientprotocol/codex-acp@1.1.4"],
      },
    },
  ])("does not update $name for a custom Codex agent", ({ config }) => {
    const { repo } = createRepo({ "codex-acp": config }, [
      npxAgent("codex-acp", "Codex", "@agentclientprotocol/codex-acp@1.1.4"),
    ]);

    repo.refresh();

    expect(repo.hasUpdate("codex-acp")).toBe(false);
  });

  it("updates a legacy Codex agent to the current registry config", async () => {
    const { camberAcpNavInstallAgentServer } = await import("@camber/helperapi");
    const { rpc } = await import("../hostRpc");
    const { repo, appStore, sessionRepo } = createRepo(
      {
        "codex-acp": {
          type: "custom",
          command: "npx",
          args: ["-y", "@zed-industries/codex-acp@0.15.3"],
          default_config_options: {
            mode: "full-access",
          },
        },
      },
      [npxAgent("codex-acp", "Codex", "@agentclientprotocol/codex-acp@1.1.4")],
    );

    repo.refresh();
    const update = repo.update("codex-acp");
    await vi.advanceTimersByTimeAsync(500);
    await update;

    const expectedConfig = expect.objectContaining({
      type: "registry",
      command: "npx",
      args: ["-y", "@agentclientprotocol/codex-acp@1.1.4"],
      default_config_options: {
        mode: "full-access",
      },
    });
    expect(camberAcpNavInstallAgentServer).toHaveBeenCalledWith({
      agentServer: "codex-acp",
      config: expect.objectContaining({
        type: "registry",
        args: ["-y", "@agentclientprotocol/codex-acp@1.1.4"],
      }),
    });
    expect(rpc.setACPAgentServers).toHaveBeenCalledWith({
      "codex-acp": expectedConfig,
    });
    expect(get(appStore).userSettings.acpAgentServers?.["codex-acp"]).toEqual(expectedConfig);
    expect(sessionRepo.agents.refreshCachedConfig).toHaveBeenCalledWith("codex-acp");
    expect(repo.hasUpdate("codex-acp")).toBe(false);
  });

  it("updates through helper install and preserves local default config options", async () => {
    const { camberAcpNavInstallAgentServer } = await import("@camber/helperapi");
    const { rpc } = await import("../hostRpc");
    const { repo, appStore, sessionRepo } = createRepo(camberConfig("1.0.4"));

    repo.refresh();
    const update = repo.update("poolside");
    await vi.advanceTimersByTimeAsync(500);
    await update;

    expect(camberAcpNavInstallAgentServer).toHaveBeenCalledWith({
      agentServer: "poolside",
      config: expect.objectContaining({
        binary: expect.objectContaining({
          "darwin-aarch64": expect.objectContaining({
            archive: expect.stringContaining("/v1.0.5/"),
          }),
        }),
      }),
    });
    expect(rpc.setACPAgentServers).toHaveBeenCalledWith({
      poolside: expect.objectContaining({
        type: "registry",
        binary: expect.objectContaining({
          "darwin-aarch64": expect.objectContaining({
            archive: expect.stringContaining("/v1.0.5/"),
          }),
        }),
        default_config_options: {
          mode: "always-allow",
        },
      }),
    });
    expect(
      get(appStore).userSettings.acpAgentServers?.poolside?.binary?.["darwin-aarch64"]?.archive ??
        "",
    ).toContain("/v1.0.5/");
    expect(sessionRepo.agents.restart).not.toHaveBeenCalled();
    expect(sessionRepo.agents.refreshCachedConfig).toHaveBeenCalledWith("poolside");
    expect(repo.hasUpdate("poolside")).toBe(false);
  });

  it("updates a remote registry agent by ID and reads back its host's configuration", async () => {
    const { getHostScope } = await import("../hostScope");
    const scope = getHostScope();
    const current = camberConfig("1.0.4");
    const updated = camberConfig("1.0.5");
    const remoteStore = createAppStore({ userSettings: { acpAgentServers: current } });
    const jsonrpc = vi.fn(async () => ({}));
    const listAgentServers = vi.fn(async () => ({ agentServers: updated }));
    remoteScope.value = {
      ...scope,
      hostId: "remote-test",
      appState: remoteStore,
      rpc: { ...scope.rpc, jsonrpc } as typeof scope.rpc,
      api: { ...scope.api, camberAcpNavListAgentServers: listAgentServers },
    };
    const { repo, appStore, sessionRepo } = createRepo({});
    await repo.update("poolside");

    expect(jsonrpc).toHaveBeenCalledExactlyOnceWith("camber/app/updateAgentServer", {
      agentServer: "poolside",
    });
    expect(listAgentServers).toHaveBeenCalledOnce();
    expect(get(remoteStore).userSettings.acpAgentServers).toEqual(updated);
    expect(get(appStore).userSettings.acpAgentServers).toEqual({});
    expect(sessionRepo.agents.refreshCachedConfig).toHaveBeenCalledWith("poolside", "/", {
      fresh: true,
    });
    expect(repo.hasUpdate("poolside")).toBe(false);
  });

  it.each([
    "method not supported: camber/app/updateAgentServer",
    new Error("method not supported: camber/app/updateAgentServer"),
    { code: -32601, message: "Unknown RPC" },
  ])("explains how to update an older remote helper for %s", async (error) => {
    const { getHostScope } = await import("../hostScope");
    const scope = getHostScope();
    const current = camberConfig("1.0.4");
    const remoteStore = createAppStore({ userSettings: { acpAgentServers: current } });
    const jsonrpc = vi.fn().mockRejectedValue(error);
    remoteScope.value = {
      ...scope,
      hostId: "remote-test",
      appState: remoteStore,
      rpc: { ...scope.rpc, jsonrpc } as typeof scope.rpc,
    };
    const { repo, sessionRepo } = createRepo({});

    await expect(repo.update("poolside")).rejects.toThrow("Update Amber Helper on the remote host");
    expect(repo.error).toContain("Update Amber Helper on the remote host");
    expect(jsonrpc).toHaveBeenCalledOnce();
    expect(get(remoteStore).userSettings.acpAgentServers).toEqual(current);
    expect(sessionRepo.agents.refreshCachedConfig).not.toHaveBeenCalled();
    expect(repo.busyAgentServer).toBeNull();
  });

  it("distinguishes unsupported custom agent settings from other remote errors", async () => {
    const { getHostScope } = await import("../hostScope");
    const scope = getHostScope();
    const failure = new Error("Could not write agent configuration");
    const jsonrpc = vi
      .fn()
      .mockRejectedValueOnce({ message: "method not supported: camber/app/saveCustomAgentServer" })
      .mockRejectedValueOnce(failure);
    const rpc = { ...scope.rpc, jsonrpc } as typeof scope.rpc;
    await expect(remoteAgentSettingsCall(rpc, "saveCustomAgentServer", {})).rejects.toThrow(
      "Update Amber Helper on the remote host",
    );
    await expect(remoteAgentSettingsCall(rpc, "saveCustomAgentServer", {})).rejects.toBe(failure);
  });

  it("preserves diagnostic messages from serialized helper errors", async () => {
    const { camberAcpNavInstallAgentServer } = await import("@camber/helperapi");
    const message =
      "invalid request params: unexpected property config.binary.darwin-aarch64.sha256";
    vi.mocked(camberAcpNavInstallAgentServer).mockRejectedValueOnce({
      code: -32602,
      message,
    });
    const { repo } = createRepo(camberConfig("1.0.4"));

    repo.refresh();

    await expect(repo.update("poolside")).rejects.toMatchObject({ message });
    expect(repo.error).toBe(message);
  });
});
