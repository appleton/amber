<script lang="ts">
  import { untrack } from "svelte";
  import { getACPProjectRepo } from "../../features/ProjectRepository.svelte";
  import { flattenProjectsWithWorktrees } from "../../navTypes";
  import EmptyStateProjectSelector, {
    type ProjectPickerOption,
  } from "../chat/EmptyStateProjectSelector.svelte";
  import "../chat/desktopEmptyStateControl.css";
  import {
    hostStatusLabel,
    LOCAL_WORKSPACE_HOST,
    type FederatedConversationTarget,
    type FederatedProject,
    type HostedWorkspace,
  } from "./federatedProjects";
  import type { FederatedWorkspaces } from "./FederatedWorkspaces.svelte";

  interface Props {
    federation: FederatedWorkspaces;
    cwd: string;
    isChat: boolean;
    initialTarget?: FederatedConversationTarget;
    onAddProject: () => void;
    onLocalProject: (path: string) => void;
    onLocalChat: () => void;
    onPendingTarget: (target: FederatedConversationTarget | null) => void;
    onUnavailable: (unavailable: boolean) => void;
  }

  let {
    federation,
    cwd,
    isChat,
    initialTarget,
    onAddProject,
    onLocalProject,
    onLocalChat,
    onPendingTarget,
    onUnavailable,
  }: Props = $props();

  interface Selection {
    hostId: string;
    workspace?: HostedWorkspace;
    chat?: boolean;
  }

  const LOCAL = LOCAL_WORKSPACE_HOST;
  const projectsRepo = getACPProjectRepo();
  const controlClass =
    "desktop-empty-state-control focus:outline-psx-focus cursor-default truncate focus-visible:outline-2";

  // The parent keys this component by draft ID. A published target can flow back
  // through initialTarget without replacing the selection mid-interaction.
  let selection = $state.raw<Selection | undefined>(untrack(() => initialTarget));
  const hostId = $derived(selection?.hostId ?? LOCAL);
  const catalog = $derived(federation.catalogs.find(({ host }) => host.id === hostId));
  const hostOnline = $derived(hostId === LOCAL || catalog?.online === true);
  const projects = $derived(federation.projects);
  const workspaces = $derived(projects.flatMap(({ workspaces }) => workspaces));
  const draftWorkspace = $derived(
    isChat
      ? undefined
      : workspaces.find(({ host, project }) => host.id === LOCAL && project.path === cwd),
  );
  const chat = $derived(selection ? selection.chat === true : isChat);
  const selected = $derived(selection ? selection.workspace : draftWorkspace);
  const direct = $derived(selected?.host.id === hostId);
  const group = $derived(groupFor(selected));
  const workspace = $derived(
    selected && direct
      ? group?.workspaces.find((workspace) => sameWorkspace(workspace, selected))
      : transferSource(group, hostId),
  );
  const canUseWorkspace = $derived(workspace !== undefined && available(workspace));
  const local = $derived(hostId === LOCAL && (chat || direct));
  const localReady = $derived(chat ? isChat : !isChat && workspace?.project.path === cwd);
  const target = $derived(
    selected && (!local || !canUseWorkspace) ? { hostId, workspace: workspace ?? selected } : null,
  );
  const unavailable = $derived(
    !hostOnline || (!chat && !canUseWorkspace) || (local && !localReady),
  );

  let lastTargetKey: string | null | undefined;
  let lastUnavailable: boolean | undefined;
  let lastLocalRequest: Selection | undefined;
  $effect(() => {
    const nextTarget = target;
    const nextUnavailable = unavailable;
    const localSelection = local ? selection : undefined;
    const localPath = canUseWorkspace ? workspace?.project.path : undefined;
    const ready = localReady;
    untrack(() => {
      // Block first on failure, and unblock only after the parent has the target.
      if (nextUnavailable && lastUnavailable !== true) onUnavailable(true);
      const key = nextTarget
        ? JSON.stringify([
            nextTarget.hostId,
            nextTarget.workspace.key,
            nextTarget.workspace.project.workspaceId,
            nextTarget.workspace.project.projectId,
          ])
        : null;
      if (key !== lastTargetKey) {
        lastTargetKey = key;
        onPendingTarget(nextTarget);
      }
      if (!nextUnavailable && lastUnavailable !== false) onUnavailable(false);
      lastUnavailable = nextUnavailable;

      if (!localSelection) return;
      if (ready && !nextUnavailable) {
        selection = undefined;
        lastLocalRequest = undefined;
      } else if (localSelection !== lastLocalRequest && (localSelection.chat || localPath)) {
        lastLocalRequest = localSelection;
        if (localSelection.chat) onLocalChat();
        else if (localPath) onLocalProject(localPath);
      }
    });
  });

  const selectedSourceId = $derived(!direct ? selected?.host.id : undefined);
  const refreshSource = $derived(
    federation.catalogs.find(({ host }) => host.id === selectedSourceId)?.host.id,
  );
  const refreshDestination = $derived(catalog?.host.id);
  $effect(() => {
    const destination = refreshDestination;
    const source = refreshSource;
    const model = federation;
    untrack(() => {
      if (destination) void model.refreshCatalog(destination);
      if (source) void model.refreshCatalog(source);
    });
  });

  function sameWorkspace(left: HostedWorkspace, right: HostedWorkspace): boolean {
    return (
      left.key === right.key &&
      left.project.workspaceId === right.project.workspaceId &&
      left.project.projectId === right.project.projectId
    );
  }

  function groupFor(workspace: HostedWorkspace | undefined) {
    if (!workspace) return undefined;
    return (
      projects.find(({ workspaces }) =>
        workspaces.some((item) => sameWorkspace(item, workspace)),
      ) ??
      projects.find(({ workspaces }) =>
        workspaces.some(
          (item) =>
            workspace.project.projectId && item.project.projectId === workspace.project.projectId,
        ),
      )
    );
  }

  function available({ host, project }: HostedWorkspace): boolean {
    return host.online && !project.busy && !project.deleteRequested;
  }

  function compareWorkspaces(left: HostedWorkspace, right: HostedWorkspace): number {
    return (
      Number(!available(left)) - Number(!available(right)) ||
      Number(left.host.id !== LOCAL) - Number(right.host.id !== LOCAL) ||
      left.key.localeCompare(right.key)
    );
  }

  function transferSource(group: FederatedProject | undefined, destination: string) {
    return group?.workspaces
      .filter(
        ({ host, project }) =>
          host.id !== destination &&
          !project.isWorktree &&
          project.workspaceId &&
          project.projectId,
      )
      .sort(compareWorkspaces)
      .find(available);
  }

  function mainChoice(group: FederatedProject, destination: string): HostedWorkspace | undefined {
    const roots = group.workspaces
      .filter(({ project }) => !project.isWorktree)
      .sort(compareWorkspaces);
    return (
      roots.find(({ host }) => host.id === destination) ??
      transferSource(group, destination) ??
      roots[0] ??
      group.workspaces.find(({ host }) => host.id !== destination)
    );
  }

  function chooseHost(destination: string) {
    const currentLocal = destination === LOCAL && group && groupFor(draftWorkspace) === group;
    selection = {
      hostId: destination,
      workspace: currentLocal
        ? draftWorkspace
        : ((group && mainChoice(group, destination)) ?? selected),
    };
    if (destination === LOCAL && !selected) selection = undefined;
  }

  interface WorkspaceOption {
    id: string;
    workspace: HostedWorkspace;
    depth: number;
  }

  const options = $derived.by(() => {
    const rows: WorkspaceOption[] = [];
    const localRoots = new Set<string>();
    if (hostId === LOCAL) {
      const localByPath = new Map(
        workspaces
          .filter(({ host }) => host.id === LOCAL)
          .map((workspace) => [workspace.project.path, workspace]),
      );
      // Federation can group several local clones together. Keep the project
      // repository's ordering and parent paths for all local rows.
      for (const { project, depth } of flattenProjectsWithWorktrees(projectsRepo.projects)) {
        const workspace = localByPath.get(project.path);
        if (!workspace) continue;
        rows.push({ id: workspace.key, workspace, depth });
        if (depth === 0) localRoots.add(workspace.key);
      }
    }

    for (const project of projects) {
      if (project.workspaces.some(({ key }) => localRoots.has(key))) continue;
      const main = mainChoice(project, hostId);
      if (main) rows.push({ id: `project:${project.key}`, workspace: main, depth: 0 });
      if (hostId === LOCAL) continue;
      for (const workspace of project.workspaces) {
        if (workspace.host.id === hostId && workspace.project.isWorktree) {
          rows.push({ id: workspace.key, workspace, depth: 1 });
        }
      }
    }
    return rows;
  });

  const displayedWorkspace = $derived(workspace ?? selected);
  const selectedOption = $derived(
    displayedWorkspace &&
      options.find(({ workspace }) => sameWorkspace(workspace, displayedWorkspace)),
  );
  const projectUnavailable = $derived(!chat && !canUseWorkspace);

  function projectOption(
    { id, workspace: { host, project }, depth }: WorkspaceOption,
    showUnavailable = false,
  ): ProjectPickerOption {
    return {
      id,
      label: `${project.nickname ?? project.name}${showUnavailable ? " (unavailable)" : ""}`,
      depth,
      isWorktree: project.isWorktree,
      fileIconPath: host.id === LOCAL && !project.isWorktree ? project.path : undefined,
    };
  }

  const pickerOptions = $derived(
    options.map((option) =>
      projectOption(option, option === selectedOption && hostOnline && projectUnavailable),
    ),
  );
  const pickedProject = $derived(
    displayedWorkspace &&
      projectOption(
        selectedOption ?? { id: "", workspace: displayedWorkspace, depth: 0 },
        projectUnavailable && (hostOnline || !selectedOption),
      ),
  );

  function chooseProject(id: string) {
    const option = options.find((option) => option.id === id);
    if (option) selection = { hostId, workspace: option.workspace };
  }

  function chooseChat() {
    selection = { hostId: LOCAL, chat: true };
  }
</script>

<span class="text-psx-foreground-secondary shrink-0 text-xl leading-tight">on</span>
<span class="desktop-empty-state-control-wrap min-w-0 max-w-[200px]">
  <select
    aria-label="Host"
    class={controlClass}
    value={hostId}
    aria-invalid={!hostOnline}
    onchange={(event) => chooseHost(event.currentTarget.value)}
  >
    <option value={LOCAL}>This Mac</option>
    {#if hostId !== LOCAL && !catalog}
      <option value={hostId} disabled
        >{selected?.host.id === hostId ? selected.host.name : "Host"} (unavailable)</option
      >
    {/if}
    {#each federation.catalogs as catalog (catalog.host.id)}
      <option value={catalog.host.id}
        >{catalog.host.name}{catalog.online
          ? ""
          : ` (${hostStatusLabel(catalog).toLowerCase()})`}</option
      >
    {/each}
  </select>
</span>
<span class="text-psx-foreground-secondary shrink-0 text-xl leading-tight">in</span>
<div class="flex min-w-0 translate-y-px">
  <EmptyStateProjectSelector
    emptyStateDesktop
    onAddProject={hostId === LOCAL ? onAddProject : undefined}
    picker={{
      options: pickerOptions,
      selected: pickedProject,
      isChat: chat,
      onSelectProject: chooseProject,
      onSelectChat: hostId === LOCAL ? chooseChat : undefined,
    }}
  />
</div>
