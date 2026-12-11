<script lang="ts">
  import { onDestroy, onMount } from "svelte";
  import { getCurrentAssistantTerminalRepo } from "../../features/AssistantTerminalRepository.svelte";
  import { getACPSessionRepo } from "../../features/SessionRepository.svelte";
  import { appState } from "../../hostAdapter";
  import { extractErrorMessage, isMethodNotFoundError } from "../../errors";
  import { getACPAgentRegistryRepo } from "../../features/AgentRegistryRepository.svelte";
  import { agentPickerIconProps } from "../chat/menus/config/agentConfig";
  import AuthRequiredPanel from "../AuthRequiredPanel.svelte";
  import AssistantTerminalView from "../AssistantTerminalView.svelte";
  import { secondaryPillButtonClass } from "./pillButtonStyles";

  let {
    agentServer,
    onSignedIn,
    reportSize,
  }: {
    agentServer: string;
    reportSize?: (height: number, expanded: boolean) => Promise<void>;
    onSignedIn: () => Promise<void>;
  } = $props();
  const registry = getACPAgentRegistryRepo();
  const { agents } = getACPSessionRepo();
  const terminals = getCurrentAssistantTerminalRepo();
  let terminalId = $state<string | null>(null);
  let busy = $state(false);
  let initialCheckComplete = $state(false);
  let destroyed = false;
  let error = $state<string | null>(null);
  let loginTerminalUnavailable = $state(false);
  const buttonClass = `${secondaryPillButtonClass} cursor-default`;

  const authRequired = $derived(agents.authRequiredForAgent(agentServer));
  let attemptedMethod = $state<string | null>(null);
  const methods = $derived(
    loginTerminalUnavailable
      ? []
      : agents.authMethodsForAgent(agentServer).filter(({ id }) => {
          if (id === "camber-claude-account" || id === "camber-codex-device") return true;
          const identity = agents.getInitializeResponse(agentServer)?.agentInfo?.name;
          const codex =
            identity === "@agentclientprotocol/codex-acp" || agentServer === "codex-acp";
          return codex && (id === "chat-gpt" || id === "chat-gpt-device-code");
        }),
  );

  async function run(action: () => Promise<void>, fallback: string) {
    if (busy) return;
    busy = true;
    error = null;
    try {
      await action();
    } catch (cause) {
      error = extractErrorMessage(cause, fallback);
    } finally {
      busy = false;
    }
  }

  async function openLoginTerminal() {
    const home = $appState.homeDirectory;
    if (!home) throw new Error("The remote helper did not report its home directory.");
    // The helper chooses the provider command and credential environment.
    // The viewing device sends the configured agent name to the private login PTY.
    const tab = await terminals
      .createTab(home, agentServer, undefined, "agentLogin")
      .catch((cause) => {
        if (isMethodNotFoundError(cause)) {
          loginTerminalUnavailable = true;
          return undefined;
        }
        throw cause;
      });
    if (loginTerminalUnavailable) return;
    if (!tab) throw new Error("The host did not open a login terminal.");
    if (destroyed) {
      await terminals.deleteTab(tab.id);
      return;
    }
    terminalId = tab.id;
  }

  async function closeLoginTerminal() {
    if (!terminalId) return;
    await terminals.deleteTab(terminalId);
    terminalId = null;
  }

  async function checkSignIn() {
    await agents.refreshCachedConfig(agentServer, $appState.homeDirectory, { fresh: true });
    const probeError = agents.nonSessionErrorFor(agentServer);
    if (destroyed) return;
    if (probeError) throw new Error(probeError.message);
    if (agents.isAgentConfigFresh(agentServer) && !agents.authRequiredForAgent(agentServer)) {
      await closeLoginTerminal();
      attemptedMethod = null;
      await onSignedIn();
    }
  }

  function startLogin(id: string) {
    void run(async () => {
      await openLoginTerminal();
      if (terminalId) attemptedMethod = id;
    }, "Could not open the login terminal.");
  }

  function retryLogin() {
    void run(async () => {
      await closeLoginTerminal();
      attemptedMethod = null;
    }, "Could not close the login terminal.");
  }

  onMount(() => {
    void registry.load();
    void run(checkSignIn, "Could not check sign-in.").finally(() => {
      initialCheckComplete = true;
    });
  });

  onDestroy(() => {
    destroyed = true;
    if (terminalId) void closeLoginTerminal().catch(() => {});
  });
  let contentHeight = $state(0);
  const expanded = $derived(!!(terminalId || error || (authRequired && !methods.length)));
  $effect(() => {
    if (contentHeight > 0)
      void reportSize?.(Math.ceil(contentHeight), expanded).catch(console.error);
  });
</script>

<div class="flow-root" bind:clientHeight={contentHeight}>
  {#if initialCheckComplete && (authRequired || expanded)}
    <AuthRequiredPanel
      layout={expanded ? "header" : "actions"}
      {agentServer}
      agent={registry.getAgent(agentServer) ?? null}
      iconClass={agentPickerIconProps(registry, agentServer).class || "text-psx-icon"}
      methods={authRequired && methods.length ? methods : undefined}
      inProgress={busy}
      pendingTerminalAuthMethodId={attemptedMethod}
      attemptedMethodId={attemptedMethod}
      confirmInProgress={busy}
      onAuthenticate={startLogin}
      onRetry={startLogin}
      onTryAgain={retryLogin}
      onConfirmLoggedIn={() => void run(checkSignIn, "Could not verify sign-in.")}
    />
  {/if}

  {#if terminalId}
    <div class="mt-2 h-48 min-w-0 overflow-hidden">
      <AssistantTerminalView
        {terminalId}
        readOnly={attemptedMethod !== "camber-claude-account"}
        focusToken={attemptedMethod === "camber-claude-account" ? 1 : 0}
      />
    </div>
  {:else if authRequired && initialCheckComplete && !methods.length}
    <p class="text-psx-foreground-secondary mt-2 text-xs">
      Complete this provider’s sign-in on the host as the helper user, then check sign-in again.
    </p>
  {/if}
  {#if initialCheckComplete && (!authRequired || !methods.length) && !busy}
    <button
      type="button"
      class={buttonClass}
      onclick={() => void run(checkSignIn, "Could not verify sign-in.")}>Check sign-in</button
    >
  {/if}
  {#if error}
    <p role="alert" class="text-psx-error-foreground mt-2 text-xs">{error}</p>
  {/if}
</div>
