<script lang="ts">
  import type { ComponentProps } from "svelte";
  import {
    _setACPProjectContextForTests,
    type ACPProjectRepository,
  } from "../../features/ProjectRepository.svelte";
  import type { ACPNavProject } from "../../navTypes";
  import FederatedConversationPickers from "./FederatedConversationPickers.svelte";

  type Props = ComponentProps<typeof FederatedConversationPickers> & {
    localProjects: ACPNavProject[];
  };
  let { localProjects, ...pickerProps }: Props = $props();

  _setACPProjectContextForTests({
    get projects() {
      return localProjects;
    },
  } as ACPProjectRepository);
</script>

<FederatedConversationPickers {...pickerProps} />
