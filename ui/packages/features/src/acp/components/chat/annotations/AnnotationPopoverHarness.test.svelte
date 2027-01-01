<script lang="ts">
  import { DisplayProvider } from "@camber/components/providers";
  import type { ComponentProps } from "svelte";
  import AnnotationPopover from "./AnnotationPopover.svelte";
  let props: ComponentProps<typeof AnnotationPopover> = $props();
</script>

<DisplayProvider customUI={false}>
  <AnnotationPopover {...props} />
</DisplayProvider>
