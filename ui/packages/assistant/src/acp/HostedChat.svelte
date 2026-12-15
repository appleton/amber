<script lang="ts">
  import { onDestroy, type Snippet } from "svelte";
  import { DesktopSplitsCache } from "@camber/features/acp";
  import { getHostRuntime } from "./runtime/hostConnection";
  import { DesktopRuntime, type DesktopWorkspaceTarget } from "./runtime/DesktopRuntime.svelte";
  let {
    target,
    children,
    ready,
    onActivity,
    shell,
  }: {
    target: DesktopWorkspaceTarget;
    children: Snippet<[DesktopRuntime, DesktopSplitsCache]>;
    shell: DesktopRuntime;
    ready: boolean;
    onActivity: (active: boolean) => void;
  } = $props();
  const core = getHostRuntime();
  const desktop = new DesktopRuntime(core, { takeInitialWorkspaceTarget: async () => target });
  desktop.initialize();
  // Controllers and file editors retain references to the helper that made them.
  const cache = new DesktopSplitsCache();
  onDestroy(() => cache.disposeAll());
  $effect(() => {
    if (!ready) return;
    shell.hostedWorkspace = desktop;
    return () => {
      shell.hostedWorkspace = undefined;
    };
  });
  $effect(() => onActivity(core.acpRepo.hasActiveConversations));
</script>

{#if ready}
  {@render children(desktop, cache)}
{/if}
