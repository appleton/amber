<script lang="ts">
  import { onMount } from "svelte";
  import type { MarkdownHostAdapter } from "./host.js";
  import FileChip from "./FileChip.svelte";

  let {
    path,
    alt,
    host,
    linked,
  }: {
    path: string;
    alt: string;
    host: MarkdownHostAdapter;
    linked: boolean;
  } = $props();

  const label = $derived(alt || path.split("/").at(-1) || "Image");
  let src = $state<string | null>();
  onMount(() => {
    let active = true;
    async function load() {
      try {
        const image = await host.getImageFileData?.(path, true);
        if (!active) return;
        src =
          image?.mimeType.startsWith("image/") && image.data
            ? `data:${image.mimeType};base64,${image.data}`
            : null;
      } catch {
        if (active) src = null;
      }
    }
    void load();
    return () => {
      active = false;
    };
  });
</script>

{#snippet preview(url: string)}
  <img
    class="block max-h-96 max-w-full rounded-md object-contain"
    src={url}
    alt={label}
    data-camber-image-path={path}
    onerror={() => (src = null)}
  />
{/snippet}

{#if src}
  {#if linked}
    {@render preview(src)}
  {:else}
    <button
      type="button"
      class="inline-block max-w-full rounded-md align-middle focus-visible:outline-2 focus-visible:outline-psx-focus"
      aria-label={`Open image file ${label}`}
      title={path}
      onclick={() => host.openFile?.(path)}
    >
      {@render preview(src)}
    </button>
  {/if}
{:else if src === null && !linked}
  <FileChip absolutePath={path} displayPath={label} {host} />
{:else}
  <span class="text-psx-foreground-secondary">{label}</span>
{/if}
