<script lang="ts">
  import * as Prompt from "@camber/components/prompt";
  import { DisplayProvider } from "@camber/components/providers";
  import PastedAttachments from "./PastedAttachments.svelte";

  let { enabled = true }: { enabled?: boolean } = $props();
  let dropTarget = $state<HTMLElement>();
  let attachments: PastedAttachments;
  export const blocks = () => attachments.contentBlocks();
  export const mediaSummary = () => attachments.mediaSummary();
</script>

<DisplayProvider>
  <Prompt.Root onSubmit={() => attachments.clear()}>
    <div data-chat-drop-zone="local">
      <div bind:this={dropTarget} data-attachment-prompt="local">
        <PastedAttachments {enabled} {dropTarget} bind:this={attachments} />
      </div>
    </div>
    <Prompt.Form.Field.Editor.Root plugins={[]} />
    <Prompt.Form.Submit />
  </Prompt.Root>
</DisplayProvider>
