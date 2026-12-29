<script lang="ts">
  import {
    AmberButton as SharedAmberButton,
    type ButtonProps,
  } from "@amber/components/assistant-ui";
  import { trackClick } from "../telemetry/interactions";

  let { children, prefix, suffix, trackClick: _trackClick, ...rest }: ButtonProps = $props();
</script>

<SharedAmberButton {...rest} {prefix} {suffix} {trackClick}>
  {@render children?.()}
</SharedAmberButton>
