<script lang="ts">
  import Icon, { type IconName } from "@camber/components/icon";
  import { systemSymbolDataUri } from "./systemSymbolDataUri";
  import { getHostScope } from "../../hostScope";

  const { appState, rpc } = getHostScope();

  // An SF Symbol drawn by macOS, tinted with the current text colour (the
  // host's PNG is used only as an alpha mask). Shows the `fallback` product
  // icon until the symbol arrives, and for good where the host cannot render
  // one (non-macOS, tests, remote windows).
  interface Props {
    /** SF Symbol name, e.g. "globe" or "server.rack". */
    name: string;
    fallback: IconName;
    size?: number;
    class?: string;
  }

  let { name, fallback, size = 16, class: className = "" }: Props = $props();

  let resolved = $state<{ name: string; uri: string | undefined }>();
  $effect(() => {
    const requested = name;
    void systemSymbolDataUri(requested, { appState, rpc }).then((uri) => {
      if (requested === name) resolved = { name: requested, uri };
    });
  });
  const uri = $derived(resolved?.name === name ? resolved.uri : undefined);
</script>

{#if uri}
  <span
    class={["system-symbol", className]}
    style:width="{size}px"
    style:height="{size}px"
    style:--symbol-uri="url({uri})"
    data-symbol={name}
    aria-hidden="true"
  ></span>
{:else}
  <Icon name={fallback} {size} class={className} aria-hidden="true" />
{/if}

<style>
  .system-symbol {
    display: inline-block;
    flex-shrink: 0;
    background-color: currentColor;
    -webkit-mask: var(--symbol-uri) center / contain no-repeat;
    mask: var(--symbol-uri) center / contain no-repeat;
  }
</style>
