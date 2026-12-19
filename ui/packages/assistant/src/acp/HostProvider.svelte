<script lang="ts">
  import type { HostViewProps } from "@camber/features/acp";
  import { onMount } from "svelte";
  import { getConnector, type HostConnection } from "./runtime/hostConnection";
  import HostRuntime from "./HostRuntime.svelte";

  // The keyed caller owns the connection lifetime, including late handshakes.
  let {
    hostId,
    children,
    onError,
    onConnect,
    reconnect = false,
  }: HostViewProps & {
    reconnect?: boolean;
    onConnect?: (connection: HostConnection) => void | (() => void);
  } = $props();
  const connect = getConnector();
  let connection = $state.raw<HostConnection>();
  onMount(() => {
    let current = true;
    let retry: ReturnType<typeof setTimeout> | undefined;
    let cleanup: void | (() => void);
    function attach() {
      void connect(hostId).then(
        (result) => {
          if (current) {
            connection = result;
            cleanup = onConnect?.(result);
          } else result.dispose();
        },
        (error) => {
          if (!current) return;
          onError(error instanceof Error ? error : new Error(String(error)));
          if (reconnect) retry = setTimeout(attach, 5000);
        },
      );
    }
    attach();
    return () => {
      current = false;
      clearTimeout(retry);
      cleanup?.();
      connection?.dispose();
    };
  });
</script>

{#if connection}
  <HostRuntime {hostId} {connection}>{@render children()}</HostRuntime>
{/if}
