<script lang="ts">
  import { tick } from "svelte";
  import type { DesktopFileViewerPanelProps } from "./desktopFileViewerPanel";
  let { path, focusToken, editSession, onDirtyChange }: DesktopFileViewerPanelProps = $props();
  let viewer: HTMLDivElement;
  $effect(() => {
    if (focusToken) void tick().then(() => viewer.focus());
  });
</script>

<div bind:this={viewer} tabindex="-1">{path}</div>
<button
  onclick={() => {
    editSession.draft = { original: "original", contents: "edited" };
    editSession.confirmClose = async () => window.confirm("Close modified file?");
    onDirtyChange(true);
  }}>Modify file</button
>
