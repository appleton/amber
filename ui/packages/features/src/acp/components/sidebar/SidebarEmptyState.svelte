<script lang="ts">
  import type { Snippet } from "svelte";

  let { rowExitAnimating, children }: { rowExitAnimating: boolean; children: Snippet } = $props();

  // Wait for the last row to leave, then stay visible until this section
  // has content again. Exits in other sections must not collapse this one.
  let visible = $state(false);
  $effect.pre(() => {
    if (!visible && !rowExitAnimating) visible = true;
  });
</script>

{#if visible}
  {@render children()}
{/if}
