<script lang="ts">
  import { untrack } from "svelte";
  import "../chat/desktopEmptyStateControl.css";
  import {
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
  const CHAT = "chat";
  const ADD_PROJECT = "add-project";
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

  function label({ project }: HostedWorkspace) {
    return project.nickname || project.name;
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

  const options = $derived(
    projects.flatMap((project) => {
      const main = mainChoice(project, hostId);
      const worktrees = project.workspaces.filter(
        ({ host, project }) => host.id === hostId && project.isWorktree,
      );
      return [
        ...(main ? [{ value: `project:${project.key}`, label: label(main), workspace: main }] : []),
        ...worktrees.map((workspace) => ({
          value: `worktree:${workspace.key}`,
          label: `  ${label(workspace)}`,
          workspace,
        })),
      ];
    }),
  );
  const selectedOption = $derived(
    selected &&
      options.find(({ workspace: option }) => sameWorkspace(option, workspace ?? selected)),
  );
  const projectValue = $derived(chat ? CHAT : (selectedOption?.value ?? ""));

  function chooseProject(event: Event & { currentTarget: HTMLSelectElement }) {
    const value = event.currentTarget.value;
    if (value === ADD_PROJECT) {
      event.currentTarget.value = projectValue;
      onAddProject();
    } else if (value === CHAT) {
      selection = { hostId: LOCAL, chat: true };
    } else {
      const option = options.find((option) => option.value === value);
      if (option) selection = { hostId, workspace: option.workspace };
    }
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
    {#each federation.catalogs as { host, online } (host.id)}
      <option value={host.id}>{host.name}{online ? "" : " (offline)"}</option>
    {/each}
  </select>
</span>
<span class="text-psx-foreground-secondary shrink-0 text-xl leading-tight">in</span>
<span class="desktop-empty-state-control-wrap min-w-0 max-w-[260px]">
  <select
    aria-label="Project"
    class={controlClass}
    value={projectValue}
    aria-invalid={!chat && !canUseWorkspace}
    onchange={chooseProject}
  >
    {#if !projectValue}
      <option value="" disabled
        >{selected
          ? `${label(selected)}${canUseWorkspace ? "" : " (unavailable)"}`
          : "Select project"}</option
      >
    {/if}
    {#if hostId === LOCAL}
      <option value={CHAT}>Chat</option>
    {/if}
    {#each options as option (option.value)}
      <option value={option.value}>
        {option.label}{option.value === projectValue && hostOnline && !canUseWorkspace
          ? " (unavailable)"
          : ""}
      </option>
    {/each}
    {#if hostId === LOCAL}
      <option value={ADD_PROJECT}>Add Project…</option>
    {/if}
  </select>
</span>
