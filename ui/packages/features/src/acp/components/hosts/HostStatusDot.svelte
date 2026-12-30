<script lang="ts">
  import { hostStatusLabel, type WorkspaceHost } from "./federatedProjects";

  let {
    host,
    class: className = "size-2",
  }: {
    host?: Pick<WorkspaceHost, "online" | "status">;
    class?: string;
  } = $props();
  const status = $derived(hostStatusLabel(host));
</script>

<span
  role="img"
  aria-label={status}
  title={status}
  class={[
    "shrink-0 rounded-full",
    status === "Online"
      ? "bg-psx-diff-insert-foreground"
      : status === "Offline"
        ? "bg-psx-error-foreground"
        : "bg-psx-foreground-tertiary",
    className,
  ]}
></span>
