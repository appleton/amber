<script lang="ts">
  import { untrack } from "svelte";
  import { AgentConfigurationSection } from "@camber/features/acp";
  const { provide }: { provide: () => void } = $props();
  untrack(() => provide());
</script>

<AgentConfigurationSection remoteAgentSettings />
