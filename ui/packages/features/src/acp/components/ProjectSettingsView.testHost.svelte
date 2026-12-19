<script lang="ts">
  import { getContext, untrack } from "svelte";
  import {
    _setACPProjectContextForTests,
    type ACPProjectRepository,
  } from "../features/ProjectRepository.svelte";
  import type { HostViewProps } from "../hostScope";

  let { hostId, children }: HostViewProps = $props();
  const repositories = getContext<Record<string, ACPProjectRepository>>("test project hosts");
  _setACPProjectContextForTests(untrack(() => repositories[hostId]!));
</script>

{@render children()}
