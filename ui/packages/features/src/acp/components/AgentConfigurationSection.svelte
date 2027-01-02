<script lang="ts">
  import { isFailure, isLoading, isSuccess } from "@camber/lib/async-state";
  import { type ACPAgentServerConfig, type ACPAgentServers } from "@camber/rpc";
  import { ASSISTANT_CONFIG_DISPLAY_PATH, openAssistantConfigFile } from "../assistantConfig";
  import { registryAgentRequirements, registryAgentRuntimeWarning } from "../agentRequirements";
  import { onMount, tick } from "svelte";
  import type { Attachment } from "svelte/attachments";
  import { getACPAgentRegistryRepo } from "../features/AgentRegistryRepository.svelte";
  import {
    getACPAgentUpdateRepo,
    remoteAgentSettingsCall,
  } from "../features/AgentUpdateRepository.svelte";
  import { getACPAgentServersRepo } from "../features/AgentServersRepository.svelte";
  import { getACPConversationRepo } from "../features/ConversationRepository.svelte";
  import { getACPSessionRepo } from "../features/SessionRepository.svelte";
  import {
    agentServerConfigFromRegistryAgent,
    registryAgentCategory,
    registryAgentDistributionLabel,
    registryAgentReleaseUrl,
    registryIconUrl,
    type ACPRegistryAgent,
  } from "../agentRegistry";
  import { nativeProviders } from "../nativeProviders";
  import { LEGACY_DEFAULT_AGENT_SERVER, resolveAgentServers } from "../agentServers";
  import { versionFromConfig } from "../agentVersions";
  import { agentPickerIconProps } from "./chat/menus/config/agentConfig";
  import RegistryAgentIcon from "./RegistryAgentIcon.svelte";
  import Icon from "@camber/components/icon";
  import { catalogCardClass } from "./settings/catalogCardStyles";
  import SearchField from "./sidebar/SearchField.svelte";
  import {
    primaryPillButtonClass,
    secondaryPillButtonClass,
    updatePillButtonClass,
  } from "./settings/pillButtonStyles";
  import SettingsSection from "./settings/SettingsSection.svelte";
  import ConfirmationDialog from "./ui/ConfirmationDialog.svelte";
  import CopyToClipboard from "./ui/CopyToClipboard.svelte";
  import Tooltip from "./ui/Tooltip.svelte";
  import { getHostScope } from "../hostScope";

  const { appState, rpc, api } = getHostScope();

  let {
    remoteAgentSettings = false,
    pendingHostAgents,
    onHostLoaded,
    onAgentsChanged,
  }: {
    remoteAgentSettings?: boolean;
    /** Cached installed IDs for the destination while its settings connection opens. */
    pendingHostAgents?: string[];
    onHostLoaded?: (error?: string) => Promise<void>;
    onAgentsChanged?: () => void;
  } = $props();

  const customInputClass =
    "border-psx-border bg-psx-panel focus-visible:outline-psx-focus rounded-md border px-2 py-1.5";
  const ACP_PROTOCOL_URL = "https://agentclientprotocol.com";
  const CUSTOM_AGENT_CONFIGURATION_URL =
    "https://github.com/appleton/amber/blob/main/docs/getting-started.md";

  const registry = getACPAgentRegistryRepo();
  const agentUpdates = getACPAgentUpdateRepo();
  const agentServers = getACPAgentServersRepo();
  const acp = getACPSessionRepo();
  const conversations = getACPConversationRepo();
  type InstallStage = "downloading" | "unpacking" | "installing" | "enabling";
  type InstallMode = "binary" | "npm" | "uvx" | "command";

  let busyAgentId = $state<string | null>(null);
  let installStage = $state<InstallStage | null>(null);
  let saveError = $state<string | null>(null);
  // null until the helper answers; failures leave it null so agents never
  // show a runtime warning the check could not back up.
  let npxAvailable = $state<boolean | null>(null);
  // Disabling archives the agent's conversations, so it goes through a
  // confirmation dialog first.
  let customDraft = $state<{
    originalName?: string;
    name: string;
    command: string;
    replaceArgs: boolean;
    args: string;
    environment: string;
  } | null>(null);
  let customForm: HTMLFormElement | undefined = $state();
  let savingCustom = $state(false);
  let customError = $state("");
  let disableCandidate = $state<ACPRegistryAgent | null>(null);

  // The settings pane masks and clips its content, so a dialog rendered in
  // place would only overlay the panel. Reparent it to <body> for an
  // app-level overlay.
  function portalToBody(): Attachment {
    return (element: Element) => {
      document.body.appendChild(element);
      return () => {
        element.remove();
      };
    };
  }

  const nativeEnabled = $derived(
    !remoteAgentSettings &&
      !pendingHostAgents &&
      $appState.environment.nativeProvidersEnabled !== false,
  );
  let configPath = $derived(
    $appState.environment.assistantHost === "desktop"
      ? nativeEnabled
        ? ASSISTANT_CONFIG_DISPLAY_PATH
        : "~/.config/amber/assistant.json"
      : "~/.config/camber/assistant.json",
  );
  let configName = $derived(configPath.split("/").at(-1));
  let configuredAgentServers = $derived(
    pendingHostAgents ? {} : ($appState.userSettings.acpAgentServers ?? {}),
  );
  let resolvedAgentServers = $derived(resolveAgentServers(configuredAgentServers));
  let configuredRegistryIds = $derived(
    new Set(
      pendingHostAgents ??
        Object.keys(resolvedAgentServers).filter(
          (name) => !remoteAgentSettings || resolvedAgentServers[name]?.type === "registry",
        ),
    ),
  );
  let customAgentServerNames = $derived(
    (pendingHostAgents ?? Object.keys(resolvedAgentServers))
      .filter((name) =>
        remoteAgentSettings && !pendingHostAgents
          ? resolvedAgentServers[name]?.type !== "registry"
          : !registry.getAgent(name) && resolvedAgentServers[name].type !== "native",
      )
      .sort((left, right) => left.localeCompare(right)),
  );
  let configurableRegistryAgents = $derived(
    registry.agents.filter(
      (agent) =>
        resolvedAgentServers[agent.id]?.type !== "native" &&
        agentServerConfigFromRegistryAgent(agent) != null,
    ),
  );
  let popularAgents = $derived(
    sortRegistrySectionAgents(
      configurableRegistryAgents.filter(
        (agent) =>
          registryAgentCategory(agent) === "popular" &&
          (!nativeEnabled || configuredRegistryIds.has(agent.id)),
      ),
    ),
  );
  let thirdPartyAgents = $derived(
    sortRegistrySectionAgents(
      configurableRegistryAgents.filter((agent) => registryAgentCategory(agent) === "third-party"),
    ),
  );
  let isBusy = $derived(
    !!pendingHostAgents ||
      savingCustom ||
      busyAgentId != null ||
      agentUpdates.busyAgentServer != null,
  );
  let visibleSaveError = $derived(pendingHostAgents ? null : (saveError ?? agentUpdates.error));

  let searchQuery = $state("");
  let normalizedQuery = $derived(searchQuery.trim().toLowerCase());
  let filteredThirdPartyAgents = $derived(
    thirdPartyAgents.filter((agent) => matchesSearch(agent.name, agent.description, agent.id)),
  );
  // Collapsed, the third-party grid shows 4 agents (two rows) plus a clipped,
  // faded peek of the third row. Searching always shows every match.
  let showAllThirdParty = $state(false);
  let collapseThirdParty = $derived(
    !showAllThirdParty && normalizedQuery === "" && filteredThirdPartyAgents.length > 4,
  );
  let visibleThirdPartyAgents = $derived(
    collapseThirdParty ? filteredThirdPartyAgents.slice(0, 6) : filteredThirdPartyAgents,
  );

  function matchesSearch(...values: (string | undefined)[]): boolean {
    if (!normalizedQuery) return true;
    return values.some((value) => value?.toLowerCase().includes(normalizedQuery));
  }

  function sortRegistrySectionAgents(agents: ACPRegistryAgent[]): ACPRegistryAgent[] {
    return [...agents].sort((left, right) => {
      const leftInstalled = configuredRegistryIds.has(left.id);
      const rightInstalled = configuredRegistryIds.has(right.id);
      if (leftInstalled !== rightInstalled) return leftInstalled ? -1 : 1;
      return left.name.localeCompare(right.name);
    });
  }

  // Surfaces the underlying message for Error, DOMException, and the
  // {message,code,data} objects the VS Code host RPC produces when it flattens
  // a cross-process rejection, instead of falling back to a generic string.
  function errorMessage(error: unknown, fallback: string): string {
    if (error instanceof Error) return error.message;
    if (typeof error === "string" && error.trim()) return error;
    if (
      error &&
      typeof error === "object" &&
      "message" in error &&
      typeof (error as { message: unknown }).message === "string" &&
      (error as { message: string }).message.trim()
    ) {
      return (error as { message: string }).message;
    }
    return fallback;
  }

  onMount(() => {
    if (pendingHostAgents) {
      void registry.load();
      return;
    }
    const recheck = () => {
      void agentServers.handleDidChange();
      if (nativeEnabled) void agentUpdates.checkNativeProviders();
    };
    if (!remoteAgentSettings) window.addEventListener("focus", recheck);
    void loadAgentRuntimes();
    void Promise.allSettled([registry.load(), agentServers.refresh()]).then(() => {
      if (onHostLoaded) {
        const error = isFailure(agentServers.state) ? agentServers.state.error.message : undefined;
        void (error ? onHostLoaded(error) : onHostLoaded()).catch(console.error);
      }
      agentUpdates.refresh();
      if (nativeEnabled && !agentUpdates.nativeOffers.length)
        void agentUpdates.checkNativeProviders();
      // So installed versions show for agents that are not currently connected.
      for (const name of Object.keys(resolvedAgentServers)) {
        if (remoteAgentSettings) void acp.agents.readOwnedAgentState(name).catch(() => {});
        else if (resolvedAgentServers[name].type === "native")
          void acp.agents.refreshCachedConfig(name);
        else void acp.agents.loadCachedConfigFromStore(name);
      }
    });
    return () => window.removeEventListener("focus", recheck);
  });

  $effect(() => {
    if (remoteAgentSettings && !pendingHostAgents && configuredAgentServers) agentUpdates.refresh();
  });

  async function loadAgentRuntimes(): Promise<void> {
    try {
      const runtimes = await api.camberAcpNavCheckAgentRuntimes({});
      npxAvailable = runtimes.npx.available;
    } catch {
      // Leave availability unknown; the install path reports its own errors.
    }
  }

  // A runtime can be installed in another terminal while this panel is open.
  $effect(() => {
    if (npxAvailable !== false) return;
    let pending = false;
    const recheck = async () => {
      if (pending || document.hidden) return;
      pending = true;
      try {
        await loadAgentRuntimes();
      } finally {
        pending = false;
      }
    };
    const timer = window.setInterval(recheck, 5000);
    window.addEventListener("focus", recheck);
    return () => {
      window.clearInterval(timer);
      window.removeEventListener("focus", recheck);
    };
  });

  // Mirrors the map the helper's shared install/remove operation actually
  // wrote (not the panel's snapshot) into app state.
  function applySavedAgentServers(nextAgentServers: ACPAgentServers): void {
    appState.update((state) => ({
      ...state,
      userSettings: {
        ...state.userSettings,
        acpAgentServers: nextAgentServers,
      },
    }));
    agentUpdates.refresh();
    onAgentsChanged?.();
  }

  // Disabling runs the helper's camber/app/removeAgentServer (the camber
  // CLI's agents remove runs the same code): it drops the agent under the
  // helper's agent-server lock, so it cannot race the repository's
  // last-used-default writers, then archives the agent's conversations.
  async function removeAgentServer(name: string): Promise<void> {
    const removed = await conversations.archiveAgentServer(name, () =>
      acp.agents.removeAgentServer(name),
    );
    applySavedAgentServers((removed.state.agentServers ?? {}) as ACPAgentServers);
  }

  async function installNative(provider: string) {
    const offer = agentUpdates.nativeOffers.find(
      (o) => o.provider === provider && o.action === "install",
    );
    if (!offer || isBusy) return;
    saveError = null;
    busyAgentId = offer.agentServer;
    try {
      await agentUpdates.applyNative(offer);
      await agentServers.handleDidChange();
      onAgentsChanged?.();
    } catch (error) {
      saveError = errorMessage(error, "Couldn’t install the CLI.");
    } finally {
      busyAgentId = null;
    }
  }

  async function disableAgent(agent: ACPRegistryAgent): Promise<void> {
    if (busyAgentId) throw new Error("Another agent change is in progress. Wait, then retry.");
    busyAgentId = agent.id;
    saveError = null;
    try {
      await removeAgentServer(agent.id);
    } finally {
      busyAgentId = null;
    }
  }

  async function toggleAgent(agent: ACPRegistryAgent): Promise<void> {
    if (busyAgentId) {
      return;
    }

    // The save below refreshes the store configuredRegistryIds derives from,
    // so re-reading the set after it answers "is it configured now", not
    // "was this an install" — capture that up front.
    const wasConfigured = configuredRegistryIds.has(agent.id);
    busyAgentId = agent.id;
    installStage = null;
    saveError = null;

    try {
      if (wasConfigured) {
        await removeAgentServer(agent.id);
      } else {
        const config = agentServerConfigFromRegistryAgent(agent);
        if (!config) {
          throw new Error(`${agent.name} needs manual binary installation before it can be added`);
        }
        const nextAgentServers = await installAgent(agent, config);
        installStage = "enabling";
        applySavedAgentServers(nextAgentServers);
      }
      if (!wasConfigured) {
        // Pre-warm the just-installed agent in the background: the probe
        // downloads/starts it, caches its config options, and learns whether
        // it needs login — so first switch in chat is instant instead of a
        // 10+ second blank dropdown.
        void acp.agents.refreshCachedConfig(agent.id);
      }
    } catch (error) {
      saveError = errorMessage(error, "Failed to update ACP agents");
    } finally {
      busyAgentId = null;
      installStage = null;
    }
  }

  function agentNeedsUpdate(agent: ACPRegistryAgent): boolean {
    return !pendingHostAgents && agentUpdates.hasUpdate(agent.id);
  }

  function agentCurrentVersionLabel(agent: ACPRegistryAgent): string {
    if (pendingHostAgents) return formatAgentVersion(agent.version);
    const update = agentUpdates.updateFor(agent.id);
    if (update?.kind === "install") return "Not installed";
    // Prefer the version the agent itself reported (cached from its last
    // initialize) over parsing it out of the configured package reference.
    const currentVersion =
      acp.agents.installedVersionFor(agent.id) ?? versionFromConfig(update?.currentConfig);
    if (update && !currentVersion) return "Installed";
    return formatAgentVersion(currentVersion ?? agent.version);
  }

  function agentNextVersionLabel(agent: ACPRegistryAgent): string | null {
    if (pendingHostAgents) return null;
    const update = agentUpdates.updateFor(agent.id);
    if (!update) return null;
    return formatAgentVersion(update.agent.version);
  }

  function formatAgentVersion(version: string): string {
    return version.startsWith("v") ? version : `v${version}`;
  }

  function agentUpdateLabel(agentId: string): string {
    if (agentUpdates.busyAgentServer === agentId) {
      return agentUpdates.busyLabel(agentId);
    }
    const update = agentUpdates.updateFor(agentId);
    if (update?.kind === "restart") {
      return agentUpdates.restartBlockedFor(agentId) ? "Restart when idle" : "Restart agent";
    }
    return update?.kind === "install" ? "Install" : "Update";
  }

  async function updateAgent(agent: ACPRegistryAgent): Promise<void> {
    if (busyAgentId || agentUpdates.busyAgentServer) {
      return;
    }
    saveError = null;
    try {
      await agentUpdates.update(agent.id);
      onAgentsChanged?.();
    } catch (error) {
      saveError = errorMessage(error, "Failed to update ACP agents");
    }
  }

  function editCustomAgent(name?: string): void {
    if (!remoteAgentSettings) {
      void openAssistantConfig();
      return;
    }
    customError = "";
    customDraft = {
      originalName: name,
      name: name ?? "",
      command: "",
      replaceArgs: !name,
      args: "",
      environment: "",
    };
    void tick().then(() =>
      customForm?.querySelector<HTMLInputElement>("input:not([readonly])")?.focus(),
    );
  }

  async function saveCustomAgent(): Promise<void> {
    if (!customDraft || isBusy) return;
    customError = "";
    const { originalName, name, command, replaceArgs, args, environment } = customDraft;
    const id = name.trim();
    if (
      !originalName &&
      (!/^[A-Za-z0-9][A-Za-z0-9._-]*$/.test(id) ||
        id === LEGACY_DEFAULT_AGENT_SERVER ||
        registry.getAgent(id))
    ) {
      customError = "Enter a unique agent ID using letters, numbers, dots, hyphens or underscores.";
      return;
    }
    const entries = environment.split(/\r?\n/).filter((line) => line.trim());
    if (entries.some((line) => !/^[A-Za-z_][A-Za-z0-9_]*=/.test(line))) {
      customError = "Enter environment variables as NAME=value, one per line.";
      return;
    }
    const env = Object.fromEntries(
      entries.map((line) => {
        const equals = line.indexOf("=");
        return [line.slice(0, equals), line.slice(equals + 1)];
      }),
    );
    savingCustom = true;
    try {
      await remoteAgentSettingsCall(rpc, "saveCustomAgentServer", {
        agentServer: id,
        create: !originalName,
        ...(command.trim() && { command: command.trim() }),
        ...(replaceArgs && { args: args ? args.split(/\r?\n/) : [] }),
        ...(entries.length && { env }),
      });
    } catch (error) {
      customError = errorMessage(error, "Failed to save the custom agent");
      return;
    } finally {
      savingCustom = false;
    }
    customDraft = null;
    await agentServers.refresh({ background: true });
    onAgentsChanged?.();
  }

  async function openAssistantConfig(): Promise<void> {
    if (remoteAgentSettings) return;
    saveError = null;
    try {
      await openAssistantConfigFile({ appState, rpc });
    } catch (error) {
      saveError = errorMessage(error, "Failed to open agent configuration");
    }
  }

  // Runs the helper's camber/app/installAgentServer (the camber CLI's agents
  // install runs the same code): download and record the agent, then add it
  // to the stored map under the helper's agent-server lock. Returns the map
  // that landed.
  async function installAgent(
    agent: ACPRegistryAgent,
    config: ACPAgentServerConfig,
  ): Promise<ACPAgentServers> {
    const mode = installMode(agent, config);
    installStage =
      mode === "binary" ? "downloading" : mode === "command" ? "enabling" : "installing";
    const timers: number[] = [];
    if (mode === "binary") {
      timers.push(
        window.setTimeout(() => {
          if (busyAgentId === agent.id && installStage === "downloading") {
            installStage = "unpacking";
          }
        }, 1200),
      );
    }
    try {
      const [nextAgentServers] = await Promise.all([
        // Registry-derived configs are Svelte $state proxies. In VS Code the
        // RPC crosses a postMessage boundary, which cannot structured-clone a
        // proxy (DataCloneError). Snapshot to a plain object before sending.
        acp.agents.installAgentServer(
          agent.id,
          remoteAgentSettings ? undefined : ($state.snapshot(config) as ACPAgentServerConfig),
        ),
        minimumInstallProgressDelay(mode),
      ]);
      return nextAgentServers;
    } finally {
      timers.forEach((timer) => window.clearTimeout(timer));
    }
  }

  function installMode(agent: ACPRegistryAgent, config: ACPAgentServerConfig): InstallMode {
    if (hasBinaryDistribution(config)) return "binary";
    if (agent.distribution.npx) return "npm";
    if (agent.distribution.uvx) return "uvx";
    return "command";
  }

  async function minimumInstallProgressDelay(mode: InstallMode): Promise<void> {
    if (mode === "command") return;
    await new Promise((resolve) => window.setTimeout(resolve, 500));
  }

  function hasBinaryDistribution(config: ACPAgentServerConfig): boolean {
    return Object.keys(config.binary ?? {}).length > 0;
  }

  function busyAgentLabel(agentId: string): string {
    if (busyAgentId !== agentId) return "";
    if (installStage === "downloading") return "Downloading";
    if (installStage === "unpacking") return "Unpacking";
    if (installStage === "installing") return "Installing";
    if (installStage === "enabling") return "Installing";
    return "Installing";
  }

  function installProgress(
    agent: ACPRegistryAgent | undefined,
  ): { label: string; width: string } | null {
    if (!agent) return null;
    const agentId = agent.id;
    if (busyAgentId !== agentId || !installStage) return null;
    if (installStage === "downloading") return { label: "Downloading package", width: "34%" };
    if (installStage === "unpacking") return { label: "Unpacking package", width: "68%" };
    if (installStage === "installing") {
      const label = agent.distribution.uvx ? "Installing uvx package" : "Installing npm package";
      return { label, width: "58%" };
    }
    return { label: "Enabling extension", width: "92%" };
  }

  function customCommandLabel(name: string): string {
    if (remoteAgentSettings) return "";
    const config = resolvedAgentServers[name];
    if (!config) return "";
    return [config.command, ...(config.args ?? [])].join(" ");
  }

  function openReleaseUrl(agent: ACPRegistryAgent): void {
    const url = registryAgentReleaseUrl(agent);
    if (url) {
      rpc.openExternalURL(url);
    }
  }
</script>

{#if visibleSaveError}
  <div
    class="border-psx-error-foreground/30 bg-psx-error-foreground/10 text-psx-error-foreground rounded-lg border px-3 py-2 text-[13px]/[18px]"
  >
    {visibleSaveError}
  </div>
{/if}

{#snippet acpTerm()}
  <Tooltip placement="bottom" gutter={4} openDelay={200} interactive>
    {#snippet label()}
      <span class="block max-w-64 text-left">
        The Agent Client Protocol (ACP) is an open standard for communication between code
        editors/IDEs and coding tools.
        <button
          type="button"
          title={ACP_PROTOCOL_URL}
          class="outline-hidden focus-visible:outline-psx-focus inline-flex items-baseline gap-0.5 underline underline-offset-2 focus-visible:rounded-sm focus-visible:outline-2"
          onclick={() => rpc.openExternalURL(ACP_PROTOCOL_URL)}
        >
          Learn more
          <Icon name="arrow-up-right" size={9} class="shrink-0 self-center" aria-hidden="true" />
        </button>
      </span>
    {/snippet}
    <span class="cursor-help underline decoration-dotted underline-offset-2">ACP</span>
  </Tooltip>
{/snippet}

{#snippet likelyRequirements(requirements: string[])}
  <p class="text-psx-foreground-secondary mt-2 text-[12px]/[16px]">
    <span class="text-psx-foreground-primary font-medium">Requires:</span>
    {requirements.join(" · ")}
  </p>
{/snippet}

{#if nativeEnabled}
  <SettingsSection title="Local agents" subtitle="Use your existing CLI sign-in and settings.">
    <div class="agent-catalog px-3 pb-4 pt-3">
      <div class="agent-catalog-grid">
        {#each nativeProviders as provider (provider.id)}
          {@const agentId = Object.keys(resolvedAgentServers).find((name) => {
            const config = resolvedAgentServers[name];
            return config.type === "native" && config.command === provider.command;
          })}
          {@const conflict = !agentId && resolvedAgentServers[provider.id]}
          {@const legacy = registry.getAgent(provider.registryId)}
          <article
            class={`${catalogCardClass} agent-card flex min-w-0 cursor-default flex-col rounded-xl p-4`}
          >
            <div class="agent-card-header flex min-w-0 items-center gap-2">
              <div class="agent-card-identity flex min-w-0 items-center gap-2">
                <span
                  class="border-psx-border bg-psx-panel inline-grid size-8 shrink-0 place-items-center rounded-[9px] border dark:border-black/10 dark:bg-white"
                >
                  <RegistryAgentIcon
                    iconUrl={legacy && registryIconUrl(legacy)}
                    size={20}
                    class={agentPickerIconProps(registry, provider.id).class ||
                      "text-psx-icon dark:text-neutral-500"}
                  />
                </span>
                <h3 class="text-psx-foreground-primary text-[13px]/[18px] font-medium">
                  {provider.name}
                </h3>
              </div>
              {#if !agentId && !conflict && isSuccess(agentServers.state)}
                <button
                  type="button"
                  class="text-psx-foreground-secondary ml-auto text-xs underline-offset-2 hover:underline"
                  onclick={() => rpc.openExternalURL(provider.guide)}>Setup guide</button
                >
                {@const install = agentUpdates.nativeOffers.find(
                  (o) => o.provider === provider.command && o.action === "install",
                )}
                {#if install}
                  <button
                    type="button"
                    class={primaryPillButtonClass}
                    disabled={isBusy}
                    onclick={() => installNative(provider.command)}
                  >
                    {agentUpdates.busyAgentServer === install.agentServer
                      ? "Installing…"
                      : "Install"}
                  </button>
                {/if}
              {/if}
            </div>
            <p class="text-psx-foreground-secondary mt-1.5 text-sm">
              {#if isFailure(agentServers.state)}
                Couldn’t check CLI availability.
              {:else if !isSuccess(agentServers.state)}
                Checking CLI…
              {:else if agentId}
                {#if acp.agents.authRequiredForAgent(agentId)}
                  Sign in from a new chat.
                {:else if acp.agents.nonSessionErrorFor(agentId)}
                  Couldn’t connect. Check the CLI and your profile.
                  <button
                    type="button"
                    class="underline"
                    onclick={() => acp.agents.refreshCachedConfig(agentId)}>Retry</button
                  >
                {:else if acp.agents.isConnectedTo(agentId)}
                  Connected
                {:else if acp.agents.isConfigCacheLoadingFor(agentId)}
                  Checking CLI…
                {:else}
                  Enabled
                {/if}
              {:else if conflict}
                This name is already used by a custom agent.
              {:else}
                CLI not found. Amber will detect it after installation.
              {/if}
            </p>
          </article>
        {/each}
      </div>
    </div>
  </SettingsSection>
{/if}

{#if isLoading(registry.state)}
  <SettingsSection title="ACP Agents" subtitle="Registry agents made by other publishers.">
    <div class="text-psx-foreground-secondary px-3 py-10 text-center text-[13px]/[18px]">
      Loading registry agents...
    </div>
  </SettingsSection>
{:else if isFailure(registry.state)}
  <SettingsSection title="ACP Agents" subtitle="Registry agents made by other publishers.">
    <div class="text-psx-foreground-secondary px-3 py-10 text-center text-[13px]/[18px]">
      {registry.state.error.message}
    </div>
  </SettingsSection>
{:else}
  {#if popularAgents.length > 0}
    <SettingsSection
      title={nativeEnabled ? "Existing ACP adapters" : "Most popular"}
      subtitle={nativeEnabled ? "Keep these enabled to continue older chats." : undefined}
    >
      <div class="agent-catalog px-3 pb-4 pt-3">
        <div class="agent-catalog-grid">
          {#each popularAgents as agent (agent.id)}
            {@render registryAgentCard(agent)}
          {/each}
        </div>
      </div>
    </SettingsSection>
  {/if}

  {#snippet acpSubtitle()}
    Community and vendor {@render acpTerm()} agents from the public registry.
  {/snippet}
  <SettingsSection title="More agents" subtitle={acpSubtitle}>
    <div class="agent-catalog flex flex-col gap-3 px-3 pb-4 pt-3">
      <div class="agent-catalog-controls">
        <SearchField
          bind:value={searchQuery}
          placeholder="Search third-party agents"
          class="w-full"
        />
        <p class="text-psx-foreground-secondary min-w-0 text-center text-[12px]/[16px]">
          {#if remoteAgentSettings}
            Installing third-party agents runs publisher code on the selected host. Only install
            agents you trust.
          {:else}
            Installing third party agents runs local code from its publisher. Only install agents
            you trust.
          {/if}
        </p>
      </div>

      {#if filteredThirdPartyAgents.length > 0}
        <div class={["agent-catalog-grid", collapseThirdParty && "agent-catalog-grid-collapsed"]}>
          {#each visibleThirdPartyAgents as agent (agent.id)}
            {@render registryAgentCard(agent)}
          {/each}
        </div>
        {#if normalizedQuery === "" && filteredThirdPartyAgents.length > 4}
          <button
            type="button"
            class="border-psx-button-secondary-border bg-psx-button-secondary-background text-psx-button-secondary-foreground hover:bg-psx-button-secondary-hover-background outline-hidden focus-visible:outline-psx-focus self-center rounded-full border px-3 py-1 text-xs transition-colors duration-200 ease-out focus-visible:outline-2"
            onclick={() => (showAllThirdParty = !showAllThirdParty)}
          >
            {showAllThirdParty ? "Show less" : "Show more"}
          </button>
        {/if}
      {:else}
        <div
          class="border-psx-border bg-psx-panel text-psx-foreground-secondary rounded-lg border px-3 py-6 text-center text-[13px]/[18px]"
        >
          {#if normalizedQuery}
            No agents match “{searchQuery.trim()}”.
          {:else}
            No third-party agents available.
          {/if}
        </div>
      {/if}
    </div>
  </SettingsSection>
{/if}

{#snippet registryAgentCard(agent: ACPRegistryAgent)}
  {@const enabled = configuredRegistryIds.has(agent.id)}
  {@const customOverride = remoteAgentSettings && !enabled && !!configuredAgentServers[agent.id]}
  {@const needsUpdate = agentNeedsUpdate(agent)}
  {@const progress = pendingHostAgents
    ? null
    : (agentUpdates.progressFor(agent.id) ?? installProgress(agent))}
  {@const releaseUrl = registryAgentReleaseUrl(agent)}
  {@const iconBrandClass = agentPickerIconProps(registry, agent.id).class}
  {@const requirements = registryAgentRequirements(agent)}
  {@const runtimeWarning = registryAgentRuntimeWarning(agent, npxAvailable)}
  <article
    class={`${catalogCardClass} agent-card flex min-w-0 cursor-default flex-col rounded-xl p-4`}
  >
    <div class="agent-card-header flex min-w-0 items-center gap-2">
      <div class="agent-card-identity flex min-w-0 items-center gap-2">
        <span
          class="border-psx-border bg-psx-panel inline-grid size-8 shrink-0 place-items-center rounded-[9px] border dark:border-black/10 dark:bg-white"
          aria-hidden="true"
        >
          <RegistryAgentIcon
            iconUrl={registryIconUrl(agent)}
            size={20}
            class={`shrink-0 ${iconBrandClass || "text-psx-icon dark:text-neutral-500"}`}
          />
        </span>
        <h3 class="text-psx-foreground-primary truncate text-[13px]/[18px] font-medium">
          {agent.name}
        </h3>
      </div>
      <div class="agent-card-metadata flex min-w-0 flex-1 items-center gap-2">
        {#if releaseUrl}
          <button
            type="button"
            class="bg-psx-chrome text-psx-foreground-secondary hover:text-psx-foreground-primary outline-hidden focus-visible:outline-psx-focus shrink-0 cursor-pointer rounded-full px-1.5 py-0.5 text-xs underline-offset-2 hover:underline focus-visible:outline-2"
            aria-label="View {agent.name} releases"
            onclick={() => openReleaseUrl(agent)}
          >
            {agentCurrentVersionLabel(agent)}
          </button>
        {:else}
          <span
            class="bg-psx-chrome text-psx-foreground-secondary shrink-0 rounded-full px-1.5 py-0.5 text-xs"
          >
            {agentCurrentVersionLabel(agent)}
          </span>
        {/if}
        {#if agentNextVersionLabel(agent)}
          <span class="text-psx-foreground-secondary shrink-0 text-xs">→</span>
          <span class="text-psx-vibrant shrink-0 text-sm">
            {agentNextVersionLabel(agent)}
          </span>
        {/if}
        <span
          class="bg-psx-chrome text-psx-foreground-secondary shrink-0 rounded-full px-1.5 py-0.5 text-xs"
        >
          {registryAgentDistributionLabel(agent)}
        </span>
        <div class="agent-card-actions ml-auto flex shrink-0 items-center gap-2">
          {#if enabled && needsUpdate}
            <button
              type="button"
              disabled={isBusy ||
                (agentUpdates.updateFor(agent.id)?.kind === "restart" &&
                  agentUpdates.restartBlockedFor(agent.id))}
              onclick={() => updateAgent(agent)}
              class={updatePillButtonClass}
            >
              {agentUpdateLabel(agent.id)}
            </button>
          {/if}
          <button
            type="button"
            disabled={isBusy || customOverride}
            aria-pressed={enabled}
            onclick={() => (enabled ? (disableCandidate = agent) : void toggleAgent(agent))}
            class={enabled
              ? "border-psx-error-foreground/40 text-psx-error-foreground hover:bg-psx-error-foreground/10 outline-hidden focus-visible:outline-psx-focus shrink-0 rounded-full border px-2.5 py-1 text-xs transition-colors duration-200 ease-out focus-visible:outline-2 disabled:cursor-not-allowed disabled:opacity-50"
              : primaryPillButtonClass}
          >
            {#if busyAgentId === agent.id}
              {enabled ? "Disabling" : busyAgentLabel(agent.id)}
            {:else if enabled}
              Disable
            {:else if customOverride}
              Custom agent configured
            {:else}
              Install
            {/if}
          </button>
        </div>
      </div>
    </div>
    <!-- The description stays in the layout (invisible) while the single-line
         progress row overlays it, so the card height never changes during an
         install regardless of how many lines the description wraps to. -->
    <div class="relative mt-1.5">
      <p
        class={[
          "text-psx-foreground-secondary leading-4.5 line-clamp-2 text-sm",
          progress && "invisible",
        ]}
      >
        {agent.description}
      </p>
      {#if progress}
        <div class="absolute inset-x-0 top-0 flex h-[18px] items-center gap-2">
          <span class="text-psx-foreground-secondary shrink-0 text-[11px]">
            {progress.label}
          </span>
          <div class="bg-psx-chrome h-1.5 min-w-0 flex-1 overflow-hidden rounded-full">
            <div
              class="bg-psx-menu-active-background h-full rounded-full transition-[width] duration-300"
              style:width={progress.width}
            ></div>
          </div>
        </div>
      {/if}
    </div>
    {@render likelyRequirements(requirements)}
    {#if runtimeWarning}
      <p class="text-psx-warning-foreground mt-1 flex items-start gap-1 text-[12px]/[16px]">
        <Icon name="alert" size={12} class="mt-0.5 shrink-0" aria-hidden="true" />
        {runtimeWarning}
      </p>
    {/if}
  </article>
{/snippet}

{#snippet customSubtitle()}
  {#if remoteAgentSettings}
    Run a custom {@render acpTerm()} command on the selected host.
  {:else}
    Custom {@render acpTerm()} agents are managed in
    <Tooltip text={configPath} placement="bottom" gutter={4} openDelay={200}>
      <code class="cursor-help">{configName}</code>
    </Tooltip>.
  {/if}
  <button
    type="button"
    title={CUSTOM_AGENT_CONFIGURATION_URL}
    class="outline-hidden focus-visible:outline-psx-focus inline-flex items-baseline gap-0.5 underline underline-offset-2 focus-visible:rounded-sm focus-visible:outline-2"
    onclick={() => rpc.openExternalURL(CUSTOM_AGENT_CONFIGURATION_URL)}
  >
    Configuration reference
    <Icon name="arrow-up-right" size={9} class="shrink-0 self-center" aria-hidden="true" />
  </button>
{/snippet}
<SettingsSection title="Custom" subtitle={customSubtitle}>
  <div class="agent-catalog flex flex-col gap-3 px-3 pb-4 pt-3">
    {#if customDraft}
      <form
        bind:this={customForm}
        aria-label={customDraft.originalName ? "Edit custom agent" : "Add custom agent"}
        class="border-psx-border flex flex-col gap-3 rounded-xl border p-4"
        onsubmit={(event) => {
          event.preventDefault();
          void saveCustomAgent();
        }}
      >
        <label class="flex flex-col gap-1 text-sm">
          Agent ID
          <input
            class={customInputClass}
            bind:value={customDraft.name}
            required
            readonly={!!customDraft.originalName}
          />
        </label>
        <label class="flex flex-col gap-1 text-sm">
          Command
          <input
            class={customInputClass}
            bind:value={customDraft.command}
            required={!customDraft.originalName}
            placeholder={customDraft.originalName
              ? "Leave blank to keep the existing command"
              : undefined}
          />
        </label>
        {#if customDraft.originalName}
          <label class="flex items-center gap-2 text-sm">
            <input type="checkbox" bind:checked={customDraft.replaceArgs} />
            Replace arguments
          </label>
        {/if}
        {#if customDraft.replaceArgs}
          <label class="flex flex-col gap-1 text-sm">
            Arguments (one per line)
            <textarea class={customInputClass} bind:value={customDraft.args} rows={3}></textarea>
          </label>
        {/if}
        <label class="flex flex-col gap-1 text-sm">
          Set environment variables (NAME=value, one per line)
          <textarea
            class={customInputClass}
            bind:value={customDraft.environment}
            rows={2}
            autocomplete="off"
            spellcheck="false"
          ></textarea>
        </label>
        {#if customError}
          <p class="text-psx-error-foreground text-sm" role="alert">{customError}</p>
        {/if}
        <div class="flex justify-end gap-2">
          <button
            type="button"
            class={secondaryPillButtonClass}
            disabled={savingCustom}
            onclick={() => (customDraft = null)}>Cancel</button
          >
          <button
            type="submit"
            class={primaryPillButtonClass}
            disabled={isBusy ||
              (!!customDraft.originalName &&
                !customDraft.command.trim() &&
                !customDraft.replaceArgs &&
                !customDraft.environment.trim())}
          >
            {savingCustom ? "Saving" : "Save agent"}
          </button>
        </div>
      </form>
    {/if}
    <div class="agent-catalog-grid agent-catalog-grid-fill">
      {#each customAgentServerNames as name (name)}
        {@const command = customCommandLabel(name)}
        {@const installedVersion = pendingHostAgents
          ? undefined
          : acp.agents.installedVersionFor(name)}
        <article
          class={`${catalogCardClass} agent-card flex min-w-0 cursor-default flex-col rounded-xl p-4`}
        >
          <div class="agent-card-header flex min-w-0 items-center gap-2">
            <div class="agent-card-identity flex min-w-0 items-center gap-2">
              <span
                class="border-psx-border bg-psx-panel inline-grid size-8 shrink-0 place-items-center rounded-[9px] border dark:border-black/10 dark:bg-white"
                aria-hidden="true"
              >
                <RegistryAgentIcon
                  fallback="sparkles"
                  size={20}
                  class="text-psx-icon shrink-0 dark:text-neutral-500"
                />
              </span>
              <h3 class="text-psx-foreground-primary truncate text-[13px]/[18px] font-medium">
                {name}
              </h3>
            </div>
            <div class="agent-card-metadata flex min-w-0 flex-1 items-center gap-2">
              {#if installedVersion}
                <span
                  class="bg-psx-chrome text-psx-foreground-secondary shrink-0 rounded-full px-1.5 py-0.5 text-xs"
                >
                  v{installedVersion}
                </span>
              {/if}
              <span
                class="bg-psx-chrome text-psx-foreground-secondary shrink-0 rounded-full px-1.5 py-0.5 text-xs"
              >
                custom
              </span>
              {#if !pendingHostAgents}
                <div class="agent-card-actions ml-auto flex shrink-0 items-center gap-2">
                  <button
                    type="button"
                    class="border-psx-button-secondary-border bg-psx-button-secondary-background text-psx-button-secondary-foreground hover:bg-psx-button-secondary-hover-background outline-hidden focus-visible:outline-psx-focus shrink-0 rounded-full border px-2.5 py-1 text-xs transition-colors duration-200 ease-out focus-visible:outline-2"
                    disabled={isBusy}
                    onclick={() => editCustomAgent(name)}
                  >
                    Edit...
                  </button>
                </div>
              {/if}
            </div>
          </div>
          {#if command}
            <div class="mt-1.5 flex min-w-0 items-center gap-1">
              <span
                class="text-psx-foreground-secondary min-w-0 flex-1 truncate font-mono text-[11px]"
              >
                {command}
              </span>
              <CopyToClipboard text={command} />
            </div>
          {/if}
          {@render likelyRequirements(["configured command and any credentials it needs"])}
        </article>
      {/each}
      {#if !pendingHostAgents}
        <article class={`${catalogCardClass} flex min-w-0 cursor-default flex-col rounded-xl p-4`}>
          <div class="flex min-w-0 items-center gap-2">
            <span
              class="border-psx-border bg-psx-panel inline-grid size-8 shrink-0 place-items-center rounded-[9px] border dark:border-black/10 dark:bg-white"
              aria-hidden="true"
            >
              <Icon name="plus" size={20} class="text-psx-icon shrink-0 dark:text-neutral-500" />
            </span>
            <h3 class="text-psx-foreground-primary truncate text-[13px]/[18px] font-medium">
              New Custom Agent
            </h3>
            <button
              type="button"
              class={`${primaryPillButtonClass} ml-auto`}
              disabled={isBusy}
              onclick={() => editCustomAgent()}
            >
              Add...
            </button>
          </div>
          <p class="text-psx-foreground-secondary leading-4.5 mt-1.5 text-sm">
            {#if remoteAgentSettings}
              Choose the command and arguments to run on this host.
            {:else}
              Run your own ACP agent by adding an entry to <code>{configName}</code>.
            {/if}
          </p>
          {@render likelyRequirements(["ACP-compatible command and any credentials it needs"])}
        </article>
      {/if}
    </div>
  </div>
</SettingsSection>

{#if disableCandidate}
  {@const agent = disableCandidate}
  <div {@attach portalToBody()}>
    <ConfirmationDialog
      destructive
      title="Disable {agent.name}?"
      description="This removes {agent.name} from your agents and archives its conversations."
      confirmLabel="Disable"
      onCancel={() => (disableCandidate = null)}
      onConfirm={async () => {
        try {
          await disableAgent(agent);
        } catch (error) {
          saveError = errorMessage(error, "Failed to disable agent");
        } finally {
          disableCandidate = null;
        }
      }}
    />
  </div>
{/if}

<style lang="postcss">
  .agent-catalog {
    width: 100%;
    max-width: 72rem;
    container-type: inline-size;
  }

  .agent-catalog-controls {
    display: flex;
    width: 75%;
    margin-inline: auto;
    flex-direction: column;
    align-items: center;
    gap: 8px;
  }

  .agent-catalog-controls > * {
    width: 100%;
  }

  .agent-card {
    container-type: inline-size;
  }

  .agent-card-identity {
    display: contents;
  }

  @container (max-width: 24rem) {
    .agent-card-header {
      align-items: stretch;
      flex-direction: column;
      gap: 8px;
    }

    .agent-card-identity {
      display: flex;
    }

    .agent-card-metadata {
      flex: none;
      flex-wrap: wrap;
    }

    .agent-card-actions {
      margin-top: 4px;
      width: 100%;
      justify-content: flex-start;
    }
  }

  @container (max-width: 40rem) {
    .agent-catalog-controls {
      width: 100%;
    }
  }

  .agent-catalog-grid {
    display: grid;
    grid-template-columns: repeat(auto-fit, minmax(min(100%, 27rem), 1fr));
    gap: 8px;
  }

  /* auto-fill keeps the empty second column reserved, so a lone card stays the
     same width as cards in the fuller grids above instead of stretching. */
  .agent-catalog-grid-fill {
    grid-template-columns: repeat(auto-fill, minmax(min(100%, 27rem), 1fr));
  }

  /* Two full rows, a 3.5rem clipped peek of the third, and any further rows
     collapsed to zero height. The mask fades the peek out at the bottom. */
  .agent-catalog-grid-collapsed {
    overflow: hidden;
    grid-template-rows: auto auto 3.5rem;
    grid-auto-rows: 0;
    -webkit-mask-image: linear-gradient(
      to bottom,
      #000 0,
      #000 calc(100% - 5rem),
      transparent 100%
    );
    mask-image: linear-gradient(to bottom, #000 0, #000 calc(100% - 5rem), transparent 100%);
  }
</style>
