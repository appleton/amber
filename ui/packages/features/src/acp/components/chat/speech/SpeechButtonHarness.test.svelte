<script lang="ts">
  import { DisplayProvider } from "@camber/components/providers";
  import SpeechButton from "./SpeechButton.svelte";
  import { createDictation } from "./createDictation.svelte";
  let { insert = () => {} }: { insert?: (text: string | null) => void } = $props();
  const dictation = createDictation({ insert: (text) => insert(text) });
</script>

<DisplayProvider customUI={false}>
  <SpeechButton {dictation} />
</DisplayProvider>
