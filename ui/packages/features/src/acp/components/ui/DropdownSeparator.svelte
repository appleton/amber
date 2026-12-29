<script lang="ts">
  import { DropdownSeparator as SharedDropdownSeparator } from "@amber/components/assistant-ui";

  interface Props {
    label?: string;
    index: number;
  }

  let { label, index }: Props = $props();
</script>

<SharedDropdownSeparator {label} {index} />
