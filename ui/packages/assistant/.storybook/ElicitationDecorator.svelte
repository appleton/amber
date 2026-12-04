<script lang="ts">
  import { setElicitationContext } from "@camber/features/elicitation";
  import type { Snippet } from "svelte";

  interface Props {
    children: Snippet;
    pendingElicitationIds?: string[];
  }

  let { children, pendingElicitationIds = [] }: Props = $props();

  const elicitation = setElicitationContext();
  for (const id of pendingElicitationIds) {
    void elicitation.register({ elicitationId: id, mode: "form", message: "" });
  }
</script>

{@render children()}
