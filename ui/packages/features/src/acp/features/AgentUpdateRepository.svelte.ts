import type { NativeProviderOffer } from "@camber/helperapi/schemas";
import type { ACPAgentServerConfig, ACPAgentServers, HostClient } from "@camber/rpc";
import { createContext } from "svelte";
import { get } from "svelte/store";
import {
  agentServerConfigFromRegistryAgent,
  sameAgentServerConfig,
  type ACPRegistryAgent,
} from "../agentRegistry";
import { normalizeAgentServerName, resolveAgentServers } from "../agentServers";
import { isOlderStableVersion, versionFromConfig } from "../agentVersions";
import { extractErrorMessage, isMethodNotFoundError } from "../errors";
import type { AppStore } from "../hostAdapter";
import { getHostScope, type HostScope } from "../hostScope";
import { agentConfigKey, nativeProviders } from "../nativeProviders";
import type { AcpAgentRegistryRepository } from "./AgentRegistryRepository.svelte";
import type { PublicSessionRepository } from "./session/public";

export type ACPAgentUpdateStage =
  | "downloading"
  | "unpacking"
  | "installing"
  | "enabling"
  | "restarting";
export type ACPAgentInstallMode = "binary" | "npm" | "uvx" | "command";

export interface ACPAgentUpdate {
  agentServer: string;
  agent: ACPRegistryAgent;
  kind: "install" | "update" | "restart";
  currentConfig: ACPAgentServerConfig | undefined;
  nextConfig: ACPAgentServerConfig;
}

export interface ACPAgentUpdateProgress {
  label: string;
  width: string;
}

export interface ACPAgentUpdateRepositoryOptions {
  appState?: AppStore;
  registryRepo: Pick<AcpAgentRegistryRepository, "agents">;
  sessionRepo: Pick<PublicSessionRepository, "agents" | "hasActiveConversationsForAgent">;
}

export class ACPAgentUpdateRepository {
  private readonly api: HostScope["api"];
  private readonly appState: AppStore;
  private readonly rpc: HostScope["rpc"];
  private readonly remote: boolean;
  updates = $state<ACPAgentUpdate[]>([]);
  busyAgentServer = $state<string | null>(null);
  stage = $state<ACPAgentUpdateStage | null>(null);
  error = $state<string | null>(null);
  // Registry updates drive the sidebar and Settings. Native CLI releases
  // belong only in the active chat, and never rewrite ACP configuration.
  nativeOffers = $state.raw<NativeProviderOffer[]>([]);
  private nativeGeneration = 0;
  private checkingNative = false;
  private restartRetries = new Map<string, ACPAgentUpdate>();

  constructor(private readonly options: ACPAgentUpdateRepositoryOptions) {
    const scope = getHostScope();
    this.api = scope.api;
    this.appState =
      scope.hostId === "local" ? (options.appState ?? scope.appState) : scope.appState;
    this.rpc = scope.rpc;
    this.remote = scope.hostId !== "local";
  }

  private get nativeEnabled() {
    const env = get(this.appState).environment;
    return (
      !this.remote &&
      !env.isRemote &&
      env.assistantHost === "desktop" &&
      env.nativeProvidersEnabled !== false
    );
  }

  async checkNativeProviders() {
    if (!this.nativeEnabled || this.busyAgentServer || this.checkingNative) return;
    this.checkingNative = true;
    const generation = ++this.nativeGeneration;
    try {
      const { offers } = await this.api.camberAcpNavCheckNativeProviders({});
      if (generation !== this.nativeGeneration || !offers) return;
      const restarts = this.nativeOffers.filter((o) => o.action === "restart");
      this.nativeOffers = [
        ...restarts,
        ...offers.filter((o) => !restarts.some((r) => r.agentServer === o.agentServer)),
      ];
    } catch {
      // Background checks are best-effort, including on older helpers.
    } finally {
      this.checkingNative = false;
    }
  }

  nativeFor(agentServer: string) {
    if (!this.nativeOffers.length || !this.nativeEnabled) return;
    const servers = get(this.appState).userSettings.acpAgentServers;
    const key = agentConfigKey(agentServer, servers);
    const config = servers?.[key];
    if (config?.type !== "native") return;
    const offer = this.nativeOffers.find(
      (o) => o.agentServer === key && o.provider === config.command && o.action !== "install",
    );
    const provider = nativeProviders.find((p) => p.command === offer?.provider);
    if (!offer || !provider) return;
    return {
      agentServer: key,
      agent: { name: provider.name, version: offer.version },
      kind: offer.action,
      offer,
    };
  }

  nativeBlocked(offer: NativeProviderOffer) {
    if (offer.action === "guide" || offer.action === "install") return false;
    const servers = get(this.appState).userSettings.acpAgentServers;
    return Object.entries(servers ?? {}).some(
      ([id, config]) =>
        config.type === "native" &&
        config.command === offer.provider &&
        (this.restartBlockedFor(id) ||
          (config.native_preview_alias && this.restartBlockedFor(offer.provider + "-native"))),
    );
  }

  async applyNative(offer: NativeProviderOffer) {
    if (!this.nativeEnabled || this.busyAgentServer || !this.nativeOffers.includes(offer)) return;
    const id = offer.agentServer;
    const provider = nativeProviders.find((p) => p.command === offer.provider);
    if (!provider) return;
    if (offer.action === "guide") {
      await this.rpc.openExternalURL(provider.guide);
      return;
    }
    if (this.nativeBlocked(offer))
      throw new Error("Wait for this agent’s running conversations to finish.");
    ++this.nativeGeneration;
    this.busyAgentServer = id;
    try {
      if (offer.action !== "restart") {
        this.stage = "downloading";
        const result = await this.api.camberAcpNavInstallNativeProvider(offer);
        if (!result.installed) throw new Error("The CLI installation did not complete.");
        if (offer.action === "install") {
          this.nativeOffers = this.nativeOffers.filter(
            (o) => o.provider !== offer.provider || o.action !== "install",
          );
          return;
        }
        // If work began during the download, retry only the restart.
        this.nativeOffers = this.nativeOffers.map((o) =>
          o === offer ? { ...offer, action: "restart" } : o,
        );
      }
      this.stage = "restarting";
      // A merged preview profile shares a CLI and settings, but the helper
      // still owns a separate process under each conversation's original ID.
      const { agents } = this.options.sessionRepo;
      const belongsToProfile = (processId: string) =>
        agentConfigKey(processId, get(this.appState).userSettings.acpAgentServers) === id;
      const restarted: string[] = [];
      for (const processId of new Set([id, provider.id])) {
        if (!belongsToProfile(processId)) continue;
        if (this.nativeBlocked(offer)) return;
        await agents.restart(processId);
        restarted.push(processId);
      }
      for (const processId of restarted) {
        if (belongsToProfile(processId))
          await agents.refreshCachedConfig(processId, "/", { fresh: true });
      }
      this.nativeOffers = this.nativeOffers.filter((o) => o.agentServer !== id);
    } finally {
      this.busyAgentServer = null;
      this.stage = null;
    }
  }

  refresh(): ACPAgentUpdate[] {
    const configured = get(this.appState).userSettings.acpAgentServers ?? {};
    const resolved = resolveAgentServers(configured);
    const nextUpdates = this.options.registryRepo.agents.flatMap((agent) =>
      this.updateForAgent(agent, resolved),
    );
    for (const retry of this.restartRetries.values()) {
      const runningVersion = this.runningVersionFor(retry.agentServer);
      if (
        !sameAgentServerConfig(resolved[retry.agentServer], retry.nextConfig) ||
        (runningVersion && !isOlderStableVersion(runningVersion, retry.agent.version))
      ) {
        this.restartRetries.delete(retry.agentServer);
      } else if (!nextUpdates.some((update) => update.agentServer === retry.agentServer)) {
        // A failed restart clears the old connection. Keep the action available
        // until a new connection confirms the installed release is running.
        nextUpdates.push(retry);
      }
    }
    this.updates = nextUpdates;
    return nextUpdates;
  }

  updateFor(agentServer: string): ACPAgentUpdate | undefined {
    const normalized = normalizeAgentServerName(agentServer);
    return this.updates.find((update) => update.agentServer === normalized);
  }

  hasUpdate(agentServer: string): boolean {
    return this.updateFor(agentServer) != null;
  }

  restartBlockedFor(agentServer: string): boolean {
    return this.options.sessionRepo.hasActiveConversationsForAgent(agentServer);
  }

  progressFor(agentServer: string): ACPAgentUpdateProgress | null {
    if (this.busyAgentServer !== normalizeAgentServerName(agentServer) || !this.stage) {
      return null;
    }

    const update = this.updateFor(agentServer);
    const agent = update?.agent;
    if (this.stage === "restarting") return { label: "Restarting agent", width: "92%" };
    if (this.stage === "downloading") return { label: "Downloading package", width: "34%" };
    if (this.stage === "unpacking") return { label: "Unpacking package", width: "68%" };
    if (this.stage === "installing") {
      const label = agent?.distribution.uvx ? "Installing uvx package" : "Installing npm package";
      return { label, width: "58%" };
    }
    return { label: "Enabling extension", width: "92%" };
  }

  busyLabel(agentServer: string): string {
    if (this.busyAgentServer !== normalizeAgentServerName(agentServer)) return "";
    if (this.stage === "downloading") return "Downloading";
    if (this.stage === "unpacking") return "Unpacking";
    if (this.stage === "installing") return "Installing";
    if (this.stage === "enabling") return "Installing";
    if (this.stage === "restarting") return "Restarting";
    return "Installing";
  }

  async update(agentServer: string): Promise<void> {
    const normalized = normalizeAgentServerName(agentServer);
    if (this.busyAgentServer) return;

    this.refresh();
    const update = this.updateFor(normalized);
    if (!update) return;

    this.busyAgentServer = normalized;
    this.stage = null;
    this.error = null;

    try {
      if (update.kind === "restart") {
        if (this.restartBlockedFor(normalized)) {
          throw new Error(
            "Wait for this agent’s running conversations to finish before restarting.",
          );
        }
        this.stage = "restarting";
        this.restartRetries.set(normalized, update);
        await this.options.sessionRepo.agents.restart(normalized);
        await this.options.sessionRepo.agents.refreshCachedConfig(normalized, "/", { fresh: true });
        const runningVersion = this.runningVersionFor(normalized);
        if (!runningVersion || isOlderStableVersion(runningVersion, update.agent.version)) {
          throw new Error("The updated agent has not connected yet. Try restarting it again.");
        }
        this.restartRetries.delete(normalized);
        this.refresh();
        return;
      }
      if (this.remote) {
        const mode = installMode(update.agent, update.nextConfig);
        this.stage = mode === "binary" ? "downloading" : "installing";
        await remoteAgentSettingsCall(this.rpc, "updateAgentServer", { agentServer: normalized });
        const state = await this.api.camberAcpNavListAgentServers({});
        this.applyAgentServers((state.agentServers ?? {}) as ACPAgentServers);
        await this.options.sessionRepo.agents.refreshCachedConfig(normalized, "/", { fresh: true });
        this.refresh();
        return;
      }
      await this.install(update.agent, update.nextConfig);
      this.stage = "enabling";
      const configured = get(this.appState).userSettings.acpAgentServers ?? {};
      const resolved = resolveAgentServers(configured);
      const nextAgentServers = {
        ...configured,
        [normalized]: {
          ...update.nextConfig,
          default_config_options: resolved[normalized]?.default_config_options,
          pinned_config_options: resolved[normalized]?.pinned_config_options,
        },
      };

      const snapshot = $state.snapshot(nextAgentServers) as ACPAgentServers;
      await this.rpc.setACPAgentServers(snapshot);
      this.applyAgentServers(snapshot);

      await this.options.sessionRepo.agents.refreshCachedConfig(normalized);
      this.refresh();
    } catch (error) {
      this.error = extractErrorMessage(
        error,
        `The ${update.agent.name} agent updater did not return error details`,
      );
      this.refresh();
      throw error;
    } finally {
      this.busyAgentServer = null;
      this.stage = null;
    }
  }

  private applyAgentServers(agentServers: ACPAgentServers): void {
    this.appState.update((state) => ({
      ...state,
      userSettings: { ...state.userSettings, acpAgentServers: agentServers },
    }));
    this.refresh();
  }

  private updateForAgent(agent: ACPRegistryAgent, resolved: ACPAgentServers): ACPAgentUpdate[] {
    const config = agentServerConfigFromRegistryAgent(agent);
    if (!config) return [];
    const nextConfig = this.remote ? remoteRegistryConfig(config) : config;

    const agentServer = normalizeAgentServerName(agent.id);
    const configuredConfig = resolved[agentServer];
    if (!configuredConfig) return [];
    if (configuredConfig.type !== "registry") {
      if (this.remote) return [];
      // Older Assistant releases stored registry-installed npm agents without
      // provenance. The assistant.json migration conservatively marks those
      // entries as custom, so recognize the unmodified command shape as a
      // regular agent update. Customized commands remain user-managed.
      if (!isLegacyRegistryNpxConfig(agent, configuredConfig)) return [];
      return [
        {
          agentServer,
          agent,
          kind: "update",
          currentConfig: configuredConfig,
          nextConfig,
        },
      ];
    }

    return this.updateForConfig(agent, agentServer, configuredConfig, nextConfig);
  }

  private updateForConfig(
    agent: ACPRegistryAgent,
    agentServer: string,
    currentConfig: ACPAgentServerConfig | undefined,
    nextConfig: ACPAgentServerConfig,
  ): ACPAgentUpdate[] {
    const installedVersion = versionFromConfig(currentConfig);
    // An offline registry cache can predate an install made in another window.
    const registryIsOlder = isOlderStableVersion(versionFromConfig(nextConfig), installedVersion);
    if (!sameAgentServerConfig(currentConfig, nextConfig) && !registryIsOlder) {
      return [
        {
          agentServer,
          agent,
          kind: hasRunnableAgentServerConfig(currentConfig) ? "update" : "install",
          currentConfig,
          nextConfig,
        },
      ];
    }

    const runningVersion = this.runningVersionFor(agentServer);
    if (
      currentConfig &&
      installedVersion &&
      isOlderStableVersion(runningVersion, installedVersion)
    ) {
      return [
        {
          agentServer,
          agent: { ...agent, version: installedVersion },
          kind: "restart",
          currentConfig,
          nextConfig: currentConfig,
        },
      ];
    }
    return [];
  }

  private runningVersionFor(agentServer: string): string | null {
    return this.options.sessionRepo.agents.isConnectedTo(agentServer)
      ? (this.options.sessionRepo.agents.getInitializeResponse(agentServer)?.agentInfo?.version ??
          null)
      : null;
  }

  private async install(agent: ACPRegistryAgent, config: ACPAgentServerConfig): Promise<void> {
    const mode = installMode(agent, config);
    if (mode === "command") {
      this.stage = "enabling";
      return;
    }

    this.stage = mode === "binary" ? "downloading" : "installing";
    const timers: ReturnType<typeof setTimeout>[] = [];
    if (mode === "binary") {
      timers.push(
        setTimeout(() => {
          if (
            this.busyAgentServer === normalizeAgentServerName(agent.id) &&
            this.stage === "downloading"
          ) {
            this.stage = "unpacking";
          }
        }, 1200),
      );
    }

    try {
      await Promise.all([
        this.api.camberAcpNavInstallAgentServer({
          agentServer: agent.id,
          config: $state.snapshot(config) as ACPAgentServerConfig,
        }),
        minimumInstallProgressDelay(mode),
      ]);
    } finally {
      timers.forEach((timer) => clearTimeout(timer));
    }
  }
}

export async function remoteAgentSettingsCall(
  rpc: HostScope["rpc"],
  action: "updateAgentServer" | "saveCustomAgentServer",
  params: object,
): Promise<object> {
  const method = `camber/app/${action}`;
  try {
    return await (rpc as HostClient).jsonrpc(method, params);
  } catch (error) {
    // Older helpers can return only the message across the desktop bridge.
    if (
      isMethodNotFoundError(error) ||
      extractErrorMessage(error, "") === `method not supported: ${method}`
    ) {
      throw new Error("Update Amber Helper on the remote host, then try again.", { cause: error });
    }
    throw error;
  }
}

function remoteRegistryConfig(config: ACPAgentServerConfig): ACPAgentServerConfig {
  return {
    ...config,
    env: undefined,
    binary:
      config.binary &&
      Object.fromEntries(
        Object.entries(config.binary).map(([target, distribution]) => [
          target,
          {
            ...distribution,
            archive: distribution.archive
              .replace(/^(https?:\/\/)[^/]*@/i, "$1")
              .split(/[?#]/, 1)[0],
            env: undefined,
          },
        ]),
      ),
  };
}

function hasRunnableAgentServerConfig(config: ACPAgentServerConfig | undefined): boolean {
  return !!config && (Boolean(config.command) || Object.keys(config.binary ?? {}).length > 0);
}

function isLegacyRegistryNpxConfig(agent: ACPRegistryAgent, config: ACPAgentServerConfig): boolean {
  if (config.type !== "custom" || config.command !== "npx" || config.binary) return false;

  const registryDistribution = agent.distribution.npx;
  if (!registryDistribution) return false;

  const [yesFlag, packageReference, ...packageArgs] = config.args ?? [];
  if (yesFlag !== "-y" || !packageReference) return false;
  if (packageReference === registryDistribution.package || packageArgs.length > 0) return false;
  if (Object.keys(config.env ?? {}).length > 0) return false;

  const configuredPackage = npmPackageName(packageReference);
  const registryPackage = npmPackageName(registryDistribution.package);
  if (configuredPackage === registryPackage) return true;

  // Scope moves (for example @zed-industries/foo -> @agentclientprotocol/foo)
  // are still the same registry agent when both package basenames match its
  // stable registry id.
  const agentServer = normalizeAgentServerName(agent.id);
  return (
    npmPackageBaseName(configuredPackage) === agentServer &&
    npmPackageBaseName(registryPackage) === agentServer
  );
}

function npmPackageName(reference: string): string {
  if (!reference.startsWith("@")) return reference.split("@", 1)[0];
  const versionSeparator = reference.indexOf("@", 1);
  return versionSeparator === -1 ? reference : reference.slice(0, versionSeparator);
}

function npmPackageBaseName(packageName: string): string {
  return packageName.split("/").at(-1) ?? packageName;
}

function installMode(agent: ACPRegistryAgent, config: ACPAgentServerConfig): ACPAgentInstallMode {
  if (Object.keys(config.binary ?? {}).length > 0) return "binary";
  if (agent.distribution.npx) return "npm";
  if (agent.distribution.uvx) return "uvx";
  return "command";
}

async function minimumInstallProgressDelay(mode: ACPAgentInstallMode): Promise<void> {
  if (mode === "command") return;
  await new Promise((resolve) => setTimeout(resolve, 500));
}

const [getACPAgentUpdateContext, setACPAgentUpdateRepositoryContext] =
  createContext<ACPAgentUpdateRepository>();

export { getACPAgentUpdateContext };

export function setACPAgentUpdateContext(
  options: ACPAgentUpdateRepositoryOptions,
): ACPAgentUpdateRepository {
  return setACPAgentUpdateRepositoryContext(new ACPAgentUpdateRepository(options));
}

export { setACPAgentUpdateRepositoryContext as _setACPAgentUpdateContextForTests };

export function getACPAgentUpdateRepo(): ACPAgentUpdateRepository {
  return getACPAgentUpdateContext();
}
