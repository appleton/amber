<script lang="ts">
  import { createAnnotations } from "./createAnnotations.svelte";
  let { draftKey }: { draftKey: string } = $props();
  export const annotations = createAnnotations({ draftKey: () => draftKey });
</script>
