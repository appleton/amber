<script lang="ts">
  import * as Prompt from "@camber/components/prompt";
  import { DisplayProvider } from "@camber/components/providers";
  import PastedAttachments from "./PastedAttachments.svelte";

  let attachments: PastedAttachments;
  export const blocks = () => attachments.contentBlocks();
  export const mediaSummary = () => attachments.mediaSummary();
</script>

<DisplayProvider>
  <Prompt.Root onSubmit={() => attachments.clear()}>
    <PastedAttachments bind:this={attachments} />
    <Prompt.Form.Field.Editor.Root plugins={[]} />
    <Prompt.Form.Submit />
  </Prompt.Root>
</DisplayProvider>
