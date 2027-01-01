<script lang="ts" module>
  import { createSubscriber } from "svelte/reactivity";
  import { appState } from "../../hostAdapter";
  import { rpc, type RPCClient } from "../../hostRpc";
  import {
    batchConversationTimes,
    formatConversationTime,
    type ConversationTimeHost,
    type ConversationTimeLabel,
  } from "../../shared/time";

  const nativeTime = batchConversationTimes(rpc as RPCClient & ConversationTimeHost);

  const trackTime = createSubscriber((update) => {
    const timer = setInterval(update, 30_000);
    window.addEventListener("focus", update);
    return () => {
      clearInterval(timer);
      window.removeEventListener("focus", update);
    };
  });
</script>

<script lang="ts">
  let {
    timestamp,
    class: className = "text-psx-foreground-secondary text-[13px] tabular-nums",
  }: { timestamp: string; class?: string } = $props();
  const desktop = $derived($appState.environment.assistantHost === "desktop");
  let formatted = $state<{ timestamp: string; value: ConversationTimeLabel }>();
  $effect(() => {
    trackTime();
    const current = timestamp;
    const ms = Date.parse(current);
    if (!desktop || !Number.isFinite(ms)) return;
    let cancelled = false;
    void nativeTime(ms).then((value) => {
      if (!cancelled) formatted = value ? { timestamp: current, value } : undefined;
    });
    return () => {
      cancelled = true;
    };
  });
  const display = $derived(formatted?.timestamp === timestamp ? formatted.value : undefined);
  const label = $derived.by(() => {
    trackTime();
    return display?.label ?? formatConversationTime(timestamp);
  });
</script>

<time
  datetime={timestamp}
  title={display?.title ?? new Date(timestamp).toLocaleString()}
  class={["shrink-0", className]}
>
  {label}
</time>
