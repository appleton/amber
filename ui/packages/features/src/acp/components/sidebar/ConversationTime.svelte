<script lang="ts" module>
  import { createSubscriber } from "svelte/reactivity";
  import { formatRelativeTimeWithoutAgo } from "../../shared/time";

  const trackTime = createSubscriber((update) => {
    const timer = setInterval(update, 30_000);
    return () => clearInterval(timer);
  });
</script>

<script lang="ts">
  let { timestamp }: { timestamp: string } = $props();
  const relative = $derived.by(() => {
    trackTime();
    return formatRelativeTimeWithoutAgo(timestamp);
  });
</script>

<time
  datetime={timestamp}
  title={new Date(timestamp).toLocaleString()}
  class="text-psx-foreground-secondary shrink-0 text-[12px] tabular-nums"
>
  {relative}
</time>
