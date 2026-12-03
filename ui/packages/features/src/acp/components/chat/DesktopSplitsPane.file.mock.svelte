<script lang="ts">
  import { tick } from "svelte";
  import type { DesktopFileViewerPanelProps } from "./desktopFileViewerPanel";
  let { path, focusToken }: DesktopFileViewerPanelProps = $props();
  let viewer: HTMLDivElement;
  $effect(() => {
    if (focusToken) void tick().then(() => viewer.focus());
  });
</script>

<div bind:this={viewer} tabindex="-1">{path}</div>
