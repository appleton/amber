<script lang="ts">
  import { extractErrorMessage } from "../../errors";
  import { getHostView } from "../../hostScope";
  import {
    hostStatusLabel,
    LOCAL_WORKSPACE_HOST,
    type HostedWorkspace,
  } from "../hosts/federatedProjects";
  import ProjectSettingsView from "../ProjectSettingsView.svelte";
  import { secondaryPillButtonClass } from "./pillButtonStyles";

  let { checkout, onRemoved }: { checkout: HostedWorkspace; onRemoved: () => void } = $props();
  const HostView = getHostView();
  let error = $state("");
  let attempt = $state(0);
  let formView: ReturnType<typeof ProjectSettingsView> | undefined;

  export async function savePendingChanges(): Promise<boolean> {
    return (await formView?.savePendingChanges()) ?? true;
  }
</script>

{#snippet form()}
  <ProjectSettingsView
    bind:this={formView}
    projectPath={checkout.project.path}
    projectName={checkout.project.name}
    embeddedDesktopContent
    onProjectRemoved={onRemoved}
  />
{/snippet}

{#if checkout.host.id === LOCAL_WORKSPACE_HOST}
  {@render form()}
{:else if !HostView || !checkout.host.online}
  <p class="text-psx-foreground-secondary px-3 py-3 text-[13px]" role="status">
    {checkout.host.name} · {HostView ? hostStatusLabel(checkout.host) : "Unavailable"}
  </p>
{:else if error}
  <div class="flex flex-wrap items-center gap-2 px-3 py-3">
    <p class="text-psx-error-foreground text-[13px]" role="alert">{error}</p>
    <button
      type="button"
      class={secondaryPillButtonClass}
      onclick={() => {
        error = "";
        attempt++;
      }}>Retry</button
    >
  </div>
{:else}
  {#key attempt}
    <HostView
      hostId={checkout.host.id}
      onError={(cause) => (error = extractErrorMessage(cause, "Could not open project settings."))}
    >
      {@render form()}
    </HostView>
  {/key}
{/if}
