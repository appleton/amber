<script lang="ts">
  import Icon from "@camber/components/icon";
  import Button from "../lib/ui/AmberButton.svelte";
  import {
    extractErrorMessage,
    getACPAgentUpdateRepo,
    getACPChatSessionScope,
    normalizeAgentServerName,
  } from "@camber/features/acp";

  const updates = getACPAgentUpdateRepo();
  const chatSession = getACPChatSessionScope();

  let dismissedUpdate = $state<string | null>(null);
  let activeAgentServer = $derived(chatSession.activeAgentServer);
  let native = $derived(updates.nativeFor(normalizeAgentServerName(activeAgentServer)));
  let normalizedAgentServer = $derived(
    native?.agentServer ?? normalizeAgentServerName(activeAgentServer),
  );
  let activeUpdate = $derived(native ?? updates.updateFor(normalizedAgentServer));
  let activeAgentName = $derived(
    activeUpdate?.agent.name.trim().replace(/\s+agent$/i, "") ?? "ACP",
  );
  let progress = $derived(updates.progressFor(normalizedAgentServer));
  let isUpdating = $derived(updates.busyAgentServer === normalizedAgentServer);
  let anotherAgentUpdating = $derived(updates.busyAgentServer != null && !isUpdating);
  let isInstall = $derived(activeUpdate?.kind === "install");
  let isRestart = $derived(activeUpdate?.kind === "restart");
  let restartBlocked = $derived(
    native
      ? updates.nativeBlocked(native.offer)
      : isRestart && updates.restartBlockedFor(normalizedAgentServer),
  );
  let updateKey = $derived(
    `${normalizedAgentServer}:${activeUpdate?.kind}:${activeUpdate?.agent.version}`,
  );
  let shouldShow = $derived(activeUpdate != null && (isUpdating || dismissedUpdate !== updateKey));
  let updateFailure = $state<{ agentServer: string; message: string } | null>(null);
  let updateError = $derived(
    updateFailure?.agentServer === normalizedAgentServer ? updateFailure.message : null,
  );

  async function handleUpdate() {
    const agentServer = normalizedAgentServer;
    const agentName = activeAgentName;
    const local = native;
    dismissedUpdate = null;
    updateFailure = null;
    try {
      if (local) await updates.applyNative(local.offer);
      else await updates.update(agentServer);
    } catch (error) {
      updateFailure = {
        agentServer,
        message:
          (local ? null : updates.error) ??
          extractErrorMessage(error, `The ${agentName} agent updater did not return error details`),
      };
    }
  }

  function handleDismiss() {
    updateFailure = null;
    dismissedUpdate = updateKey;
  }
</script>

{#if shouldShow && activeUpdate}
  <div
    class="mb-2 grid w-full grid-cols-[minmax(0,1fr)_auto] items-center gap-x-2 gap-y-0.5 rounded-[10px] border border-psx-border bg-psx-chrome px-2 py-1.5"
  >
    <div class={progress ? "contents" : "min-w-0"}>
      <div class="flex min-w-0 items-center gap-1.5">
        <Icon name="package" size={16} class="shrink-0 text-amber-600 dark:text-amber-400/80" />
        <span class="truncate text-[13px]/tight text-psx-foreground-secondary">
          {#if anotherAgentUpdating}
            Agent is updating
          {:else if isInstall}
            {activeAgentName} agent is configured but not installed on this host
          {:else if isRestart}
            Restart required for the {activeAgentName} agent
          {:else}
            Update available for the {activeAgentName} agent
          {/if}
        </span>
      </div>
      {#if !progress}
        <div class="mt-0.5 text-[12px]/[16px] text-psx-foreground-tertiary">
          {#if isInstall}
            Install the agent package to use it for chats on this host.
          {:else if isRestart}
            Version {activeUpdate.agent.version} is installed. {restartBlocked
              ? "Wait for this agent’s running conversations to finish, then restart to use it."
              : "Restart the agent to use it and refresh available models."}
          {:else if native}
            {native.offer.currentVersion} → {native.offer.version} ·
            {#if native.kind === "guide"}Update through your existing installation.
            {:else if restartBlocked}Wait for this agent’s running conversations to finish.
            {:else}This will update the CLI and restart the agent.{/if}
          {:else}
            This updates the agent used for chats on this host to version {activeUpdate.agent
              .version}.
          {/if}
        </div>
      {:else}
        <div
          class="col-start-1 flex items-center justify-between text-[11px] text-psx-foreground-tertiary"
        >
          <span>{progress.label}</span>
          <span>{progress.width}</span>
        </div>
        <div class="col-start-1">
          <div class="mb-1 text-[12px]/[16px] text-psx-foreground-tertiary">
            {#if isInstall}
              Installing the agent package on this host.
            {:else if isRestart}
              Restarting the agent and refreshing available models.
            {:else}
              Updating the agent on this host to version {activeUpdate.agent.version}.
            {/if}
          </div>
          <div class="h-1.5 overflow-hidden rounded-full bg-psx-chrome-hover">
            <div
              class="h-full rounded-full bg-psx-vibrant transition-[width] duration-300"
              style:width={progress.width}
            ></div>
          </div>
        </div>
      {/if}

      {#if updateError}
        <div
          role="alert"
          class="mt-1.5 min-w-0 text-left text-[12px]/[16px] text-psx-error-foreground"
          title={updateError}
        >
          <div class="flex items-start gap-1">
            <Icon name="alert" size={14} class="mt-px shrink-0" />
            <div class="min-w-0">
              Couldn’t {isRestart ? "restart" : "update"} the {activeAgentName} agent{isRestart
                ? "."
                : ` to version ${activeUpdate.agent.version}.`}
            </div>
          </div>
          <div class="line-clamp-2 break-words text-psx-foreground-tertiary">
            {updateError}
          </div>
        </div>
      {/if}
    </div>

    <div class="col-start-2 flex items-center gap-1" class:row-start-2={!!progress}>
      {#if !isUpdating}
        <Button appearance="ghost" size="small" onclick={handleDismiss}>Dismiss</Button>
      {/if}
      <Button
        appearance="secondary"
        size="small"
        onclick={handleUpdate}
        disabled={updates.busyAgentServer != null || restartBlocked}
        class="-mr-0.5"
      >
        {isUpdating
          ? updates.busyLabel(normalizedAgentServer)
          : updateError
            ? "Retry"
            : isInstall
              ? "Install agent"
              : isRestart
                ? "Restart agent"
                : native?.kind === "guide"
                  ? "Update guide"
                  : "Update agent"}
      </Button>
    </div>
  </div>
{/if}
