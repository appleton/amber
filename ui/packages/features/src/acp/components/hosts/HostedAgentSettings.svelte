<script lang="ts">
  import { untrack } from "svelte";
  import { Spinner } from "@camber/components/spinner";
  import { extractErrorMessage } from "../../errors";
  import AgentConfigurationSection from "../AgentConfigurationSection.svelte";
  import DesktopSettingsPanelFrame from "../settings/DesktopSettingsPanelFrame.svelte";
  import { secondaryPillButtonClass } from "../settings/pillButtonStyles";
  import type { FederatedWorkspaces } from "./FederatedWorkspaces.svelte";
  import HostPicker from "./HostPicker.svelte";
  import { LOCAL_WORKSPACE_HOST } from "./federatedProjects";

  interface Props {
    federation: FederatedWorkspaces;
    hostId: string;
    onHostChange: (id: string) => void;
    onReturnToDraft?: () => void;
  }

  let { federation, hostId, onHostChange, onReturnToDraft }: Props = $props();
  const catalog = $derived(federation.catalogs.find(({ host }) => host.id === hostId));
  const connecting = $derived(catalog?.status === "checking" || catalog?.status === "authorizing");
  const accessFailed = $derived(catalog?.status === "accessFailed");
  let error = $state("");
  let retry = $state(0);

  $effect(() => {
    const id = hostId;
    const api = federation.api;
    retry;
    if (id === LOCAL_WORKSPACE_HOST || connecting || accessFailed) return;
    let current = true;
    error = "";
    untrack(() => {
      void api.openAgentSettings(id).catch((cause) => {
        if (current) error = extractErrorMessage(cause, "Could not open agents on this host.");
      });
    });
    return () => {
      current = false;
    };
  });
</script>

<DesktopSettingsPanelFrame title="Agents" breadcrumbs={[{ label: "Agents", icon: "sparkles" }]}>
  {#snippet headerActions()}
    <HostPicker
      catalogs={federation.catalogs}
      value={hostId}
      label="Agent settings host"
      compact
      onchange={onHostChange}
    />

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
    {:else if connecting}
      <span role="status" class="flex items-center justify-center gap-2 p-6 text-sm"
        ><Spinner size={14} /> Connecting…</span
      >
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
        class="flex h-full items-center justify-center"
        role="region"
        aria-label="Remote agent settings"
      >
        <span class="text-psx-foreground-secondary flex items-center gap-2 text-sm" role="status"
          ><Spinner size={14} /> Opening agents…</span
        >
      </div>
    {/if}
  {/snippet}
</DesktopSettingsPanelFrame>
