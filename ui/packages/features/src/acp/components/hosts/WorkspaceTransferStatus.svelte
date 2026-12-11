<script lang="ts">
  import Icon from "@camber/components/icon";
  import type { WorkspaceTransferProgress } from "./firstPromptRouter";

  let { progress }: { progress: WorkspaceTransferProgress } = $props();
  const transferLabels = {
    push: "Push project",
    pull: "Pull project",
    betweenHosts: "Transfer project",
  };
  const steps = $derived([
    { id: "check", label: "Check source" },
    { id: "transfer", label: transferLabels[progress.direction] },
    { id: "open", label: "Open chat" },
  ]);
  const current = $derived(steps.findIndex(({ id }) => id === progress.stage));
</script>

<div class="mx-auto max-w-full" role="status" aria-live="polite" aria-atomic="true">
  <span class="sr-only">Step {current + 1} of {steps.length}. {steps[current].label}.</span>
  <ol aria-hidden="true" class="flex flex-wrap items-center justify-center gap-x-2 gap-y-1 text-xs">
    {#each steps as step, i (step.id)}
      <li
        class={[
          "flex items-center gap-1.5",
          i === current ? "text-psx-foreground font-medium" : "text-psx-foreground-secondary",
        ]}
      >
        {#if i > 0}<span class="bg-psx-foreground-secondary/30 mr-0.5 h-px w-3"></span>{/if}
        {#if i < current}
          <Icon name="checkmark" size={12} />
        {:else if i === current}
          <span
            class="size-3 rounded-full border-[1.5px] border-current border-r-transparent motion-safe:animate-spin"
          ></span>
        {:else}
          <span class="size-3 rounded-full border border-current opacity-40"></span>
        {/if}
        {step.label}
      </li>
    {/each}
  </ol>
</div>
