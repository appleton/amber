<script lang="ts">
  import { untrack } from "svelte";
  import DesktopSettingsPane from "../settings/DesktopSettingsPane.svelte";
  import { extractErrorMessage } from "../../errors";
  import AgentConfigurationSection from "../AgentConfigurationSection.svelte";
  import DesktopSettingsPanelFrame from "../settings/DesktopSettingsPanelFrame.svelte";
  import { secondaryPillButtonClass } from "../settings/pillButtonStyles";
  import type { FederatedWorkspaces } from "./FederatedWorkspaces.svelte";
  import HostPicker from "./HostPicker.svelte";
  import { LOCAL_WORKSPACE_HOST } from "./federatedProjects";

  interface Props {
    federation: FederatedWorkspaces;
    onAddHost: () => void;
    hostId: string;
    onHostChange: (id: string) => void;
    onReturnToDraft?: () => void;
  }

  let { federation, hostId, onHostChange, onAddHost, onReturnToDraft }: Props = $props();
  const catalog = $derived(federation.catalogs.find(({ host }) => host.id === hostId));
  const online = $derived(catalog?.online === true);
  const accessFailed = $derived(catalog?.status === "accessFailed");
  let readyHost = $state("");
  const inventory = $derived(federation.agents.listFor(hostId));
  let error = $state("");
  let retry = $state(0);

  $effect(() => {
    const id = hostId;
    const api = federation.api;
    retry;
    readyHost = "";
    if (id === LOCAL_WORKSPACE_HOST || !online) return;
    let current = true;
    error = "";
    untrack(() => {
      void api
        .openAgentSettings(id)
        .then(() => {
          if (current) readyHost = id;
        })
        .catch((cause) => {
          if (current) error = extractErrorMessage(cause, "Could not open agents on this host.");
        });
    });
    return () => {
      current = false;
    };
  });
</script>

<DesktopSettingsPanelFrame title="Agents" breadcrumbs={[{ label: "Agents", icon: "sparkles" }]}>
  {#snippet trailingBreadcrumb()}
    <HostPicker
      catalogs={federation.catalogs}
      value={hostId}
      label="Agent settings host"
      compact
      {onAddHost}
      onchange={onHostChange}
    />
  {/snippet}
  {#snippet headerActions()}
    {#if onReturnToDraft}
      <button
        type="button"
        data-tauri-drag-region="false"
        class={secondaryPillButtonClass}
        onclick={onReturnToDraft}>Back to draft</button
      >
    {/if}
  {/snippet}
  {#snippet children()}
    {#if hostId === LOCAL_WORKSPACE_HOST}
      <div class="settings-section-stack"><AgentConfigurationSection /></div>
    {:else if accessFailed}
      <div class="flex flex-wrap items-center justify-center gap-3 p-6">
        <p class="text-psx-foreground-secondary text-sm" role="status">
          {catalog?.error || "Could not connect to this host."}
        </p>
        <button
          type="button"
          class={secondaryPillButtonClass}
          onclick={() => void federation.refreshCatalog(hostId, { force: true })}
          >Retry connection</button
        >
      </div>
    {:else if error}
      <div class="flex items-center justify-center gap-3 p-6">
        <p class="text-psx-error-foreground text-sm" role="alert">{error}</p>
        <button type="button" class={secondaryPillButtonClass} onclick={() => retry++}>Retry</button
        >
      </div>
    {:else}
      <div
        data-remote-conversation-pane
        class="flex h-full flex-col"
        role="region"
        aria-label="Remote agent settings"
      >
        {#if readyHost !== hostId}
          <DesktopSettingsPane>
            <fieldset
              class="settings-section-stack m-0 border-0"
              disabled
              aria-label="Agent catalog"
              aria-busy="true"
            >
              <AgentConfigurationSection
                remoteAgentSettings
                pendingHostAgents={inventory.status === "loaded"
                  ? inventory.agents.map(({ id }) => id)
                  : []}
              />
            </fieldset>
          </DesktopSettingsPane>
        {/if}
      </div>
    {/if}
  {/snippet}
</DesktopSettingsPanelFrame>
