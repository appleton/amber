<script lang="ts">
  import type { HostViewProps } from "@camber/features/acp";
  import { onMount, tick } from "svelte";
  import { getConnector, type HostConnection } from "./runtime/hostConnection";
  import HostRuntime from "./HostRuntime.svelte";

  // The keyed caller owns the connection lifetime, including late handshakes.
  let {
    hostId,
    children,
    onError,
    onConnect,
    onStoreChanged,
    reconnect = false,
  }: HostViewProps & {
    reconnect?: boolean;
    onStoreChanged?: (retry: () => void) => Promise<boolean>;
    onConnect?: (connection: HostConnection) => void | (() => void);
  } = $props();
  const connect = getConnector();
  let connection = $state.raw<HostConnection>();
  onMount(() => {
    let current = true;
    let retry: ReturnType<typeof setTimeout> | undefined;
    let cleanup: void | (() => void);
    function detach() {
      connection?.storeChanged?.removeEventListener("abort", replace);
      cleanup?.();
      cleanup = undefined;
      connection?.dispose();
      connection = undefined;
    }
    // Expiration is final for this runtime. A transient disconnect is handled
    // inside the bridge and never comes through here.
    async function replace() {
      if (!current || !connection) return;
      if (onStoreChanged && !(await onStoreChanged(replace))) return;
      if (!current) return;
      detach();
      // Tear down the old contexts before a replacement publishes its stores.
      await tick();
      if (!current) return;
      if (reconnect) attach();
      else onError(new Error("The host’s conversation store changed. Reopen this view."));
    }
    function attach() {
      void connect(hostId).then(
        (result) => {
          if (current) {
            connection = result;
            cleanup = onConnect?.(result);
            if (result.storeChanged?.aborted) void replace();
            else result.storeChanged?.addEventListener("abort", replace, { once: true });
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
      detach();
    };
  });
</script>

{#if connection}
  <HostRuntime {hostId} {connection}>{@render children()}</HostRuntime>
{/if}
