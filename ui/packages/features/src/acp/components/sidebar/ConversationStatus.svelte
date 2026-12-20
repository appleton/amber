<script lang="ts">
  import type { ACPConversationLiveStatus } from "../../navTypes";
  import StreamingSequenceLoader from "../ui/StreamingSequenceLoader.svelte";

  let {
    waitingForUser,
    working,
    unread,
    workingLabel = "Conversation responding",
  }: ACPConversationLiveStatus & { workingLabel?: string } = $props();
</script>

{#if waitingForUser}
  <span class="flex w-4 items-center justify-center" role="img" aria-label="Waiting for your input">
    <span class="bg-psx-warning-foreground block size-[7px] rounded-full"></span>
  </span>
{:else if working}
  <span class="text-psx-info-foreground flex size-4 items-center justify-center">
    <StreamingSequenceLoader size={16} ariaLabel={workingLabel} />
  </span>
{:else if unread}
  <span class="flex w-4 items-center justify-center" role="img" aria-label="Unread conversation">
    <span class="block size-[7px] rounded-full" style="background: #3794ff;"></span>
  </span>
{/if}
