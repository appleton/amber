<script lang="ts">
  import type { ComponentProps } from "svelte";
  import { setACPGithubContext } from "../../features/GithubRepository.svelte";
  import { setWorkspaceActions } from "./workspaceActions.svelte";
  import { appState } from "../../hostAdapter";
  import { provideHostScope } from "../../hostScope";
  import type { HostMessageSender } from "../../hostRpc";
  import {
    _setACPProjectContextForTests,
    type ACPProjectRepository,
  } from "../../features/ProjectRepository.svelte";
  import type { ACPNavProject } from "../../navTypes";
  import FederatedConversationPickers from "./FederatedConversationPickers.svelte";

  type Props = ComponentProps<typeof FederatedConversationPickers> & {
    localProjects: ACPNavProject[];
    remoteSender?: HostMessageSender;
  };
  let { localProjects, remoteSender, ...pickerProps }: Props = $props();
  setACPGithubContext();
  setWorkspaceActions(() => pickerProps.federation, {
    refreshProjects: async () => {},
    createWorktree: async () => {
      throw new Error("Unexpected workspace creation");
    },
  });
  if (remoteSender) provideHostScope("remote", appState, remoteSender, new EventTarget());

  _setACPProjectContextForTests({
    get projects() {
      return localProjects;
    },
  } as ACPProjectRepository);
</script>

<FederatedConversationPickers {...pickerProps} />
