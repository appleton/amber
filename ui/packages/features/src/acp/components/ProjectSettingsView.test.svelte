<script lang="ts">
  import { setContext, untrack } from "svelte";
  import {
    _setACPProjectContextForTests,
    type ACPProjectRepository,
  } from "../features/ProjectRepository.svelte";
  import { _setACPConversationContextForTests } from "../features/ConversationRepository.svelte";
  import { _setACPWorktreeContextForTests } from "../features/WorktreeRepository";
  import { setHostView } from "../hostScope";
  import type { FederatedProject } from "./hosts/federatedProjects";
  import ProjectSettingsView from "./ProjectSettingsView.svelte";
  import TestHostView from "./ProjectSettingsView.testHost.svelte";
  import DesktopProjectSettingsView from "./settings/DesktopProjectSettingsView.svelte";

  interface Props {
    projects: ACPProjectRepository;
    projectPath?: string;
    projectName?: string;
    projectHostId?: string;
    remoteProjects?: Record<string, ACPProjectRepository>;
    federatedProjects?: FederatedProject[];
  }

  let {
    projects,
    projectPath = "/tmp/project",
    projectName = "Project",
    projectHostId,
    remoteProjects,
    federatedProjects,
  }: Props = $props();

  _setACPProjectContextForTests(untrack(() => projects));
  setContext(
    "test project hosts",
    untrack(() => remoteProjects),
  );
  setHostView(TestHostView);
  _setACPConversationContextForTests({
    refresh: async () => {},
  } as never);
  _setACPWorktreeContextForTests({
    closeProject: async () => {},
  } as never);
</script>

{#if federatedProjects}
  <DesktopProjectSettingsView {projectPath} {projectHostId} {federatedProjects} />
{:else}
  <ProjectSettingsView {projectPath} {projectName} />
{/if}
