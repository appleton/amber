<script lang="ts">
  import { getHostView } from "../../hostScope";
  const HostView = getHostView();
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

  function callbacks(id: string, attempt: number) {
    function finish(message?: string) {
      if (id !== hostId || attempt !== retry) return;
      if (message) error = message;
      else readyHost = id;
    }
    return {
      onError: (cause: Error) =>
        finish(extractErrorMessage(cause, "Could not open agents on this host.")),
      onHostLoaded: async (message?: string) => finish(message),
      onAgentsChanged: () => {
        void federation.agents.load(id, () => federation.api.listAgents(id));
        void federation.runtimes?.get(id)?.refreshAgents?.();
      },
    };
  }
  $effect(() => {
    hostId;
    readyHost = "";
    error = "";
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
        <button
          type="button"
          class={secondaryPillButtonClass}
          onclick={() => {
            error = "";
            retry++;
          }}>Retry</button
        >
      </div>
    {:else}
      {#if readyHost !== hostId}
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
      {/if}
      {#if HostView && online}
        {#key [hostId, retry].join(":")}
          {@const handlers = callbacks(hostId, retry)}
          <HostView {hostId} onError={handlers.onError}>
            <div class="settings-section-stack" hidden={readyHost !== hostId}>
              <AgentConfigurationSection
                remoteAgentSettings
                onHostLoaded={handlers.onHostLoaded}
                onAgentsChanged={handlers.onAgentsChanged}
              />
            </div>
          </HostView>
        {/key}
      {/if}
    {/if}
  {/snippet}
</DesktopSettingsPanelFrame>
