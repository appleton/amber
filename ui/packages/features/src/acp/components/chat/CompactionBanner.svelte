<script lang="ts">
  import { Spinner } from "@camber/components/spinner";
  import { slide } from "svelte/transition";
  import { getACPChatSessionScope } from "../../features/ChatSessionScope.svelte";

  const chatSession = getACPChatSessionScope();
</script>

{#if chatSession.compacting}
  <div
    class="text-psx-foreground-secondary flex min-h-6 items-center gap-1.5 text-sm"
    transition:slide={{ duration: 200 }}
  >
    <Spinner size={12} />
    <span>Compacting conversation…</span>
  </div>
{/if}
