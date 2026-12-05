<script lang="ts">
  import Icon from "@camber/components/icon";

  interface Props {
    dataUrl?: string;
    size?: number;
    expanded?: boolean;
  }

  let { dataUrl, size = 14, expanded = false }: Props = $props();
  let failedUrl = $state<string>();
</script>

{#if dataUrl && failedUrl !== dataUrl}
  <img
    src={dataUrl}
    alt=""
    width={size}
    height={size}
    class="pointer-events-none block shrink-0 object-contain"
    draggable="false"
    onerror={(event) => (failedUrl = event.currentTarget.getAttribute("src") ?? undefined)}
  />
{:else}
  <Icon name={expanded ? "folder-open" : "folder-closed"} {size} />
{/if}
