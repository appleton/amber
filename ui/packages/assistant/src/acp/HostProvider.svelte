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
  }: HostViewProps & { onConnect?: (connection: HostConnection) => void } = $props();
  const connect = getConnector();
  let connection = $state.raw<HostConnection>();
  onMount(() => {
    let current = true;
    void connect(hostId).then(
      (result) => {
        if (current) {
          connection = result;
          onConnect?.(result);
        } else result.dispose();
      },
      (error) => {
        if (current) onError(error instanceof Error ? error : new Error(String(error)));
      },
    );
    return () => {
      current = false;
      connection?.dispose();
    };
  });
</script>

{#if connection}
  <HostRuntime {hostId} {connection}>{@render children()}</HostRuntime>
{/if}
