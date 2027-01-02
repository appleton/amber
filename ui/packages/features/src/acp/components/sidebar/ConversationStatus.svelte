<script lang="ts">
  import type { ACPConversationLiveStatus } from "../../navTypes";
  import ProgressRing from "../ui/ProgressRing.svelte";

  let {
    waitingForUser,
    working,
    unread,
    prominent = false,
    workingLabel = "Conversation responding",
  }: ACPConversationLiveStatus & { workingLabel?: string; prominent?: boolean } = $props();
</script>

{#if waitingForUser}
  <span
    class={["flex w-4 items-center justify-center", prominent && "h-4"]}
    role="img"
    aria-label="Waiting for your input"
  >
    <span
      class={["bg-psx-warning-foreground block rounded-full", prominent ? "size-2" : "size-[7px]"]}
    ></span>
  </span>
{:else if working}
  <span class="flex size-4 items-center justify-center">
    <ProgressRing label={workingLabel} />
  </span>
{:else if unread}
  <span
    class={["flex w-4 items-center justify-center", prominent && "h-4"]}
    role="img"
    aria-label="Unread conversation"
  >
    <span
      class={["block rounded-full", prominent ? "size-2 bg-[#008aff]" : "size-[7px] bg-[#3794ff]"]}
    ></span>
  </span>
{/if}
