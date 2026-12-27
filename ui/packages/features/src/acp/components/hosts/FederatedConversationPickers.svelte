<script lang="ts">
  import Tooltip from "../ui/Tooltip.svelte";
  import { untrack, type Snippet } from "svelte";
  import { getHostScope } from "../../hostScope";
  import { flattenProjectsWithWorktrees } from "../../navTypes";
  import EmptyStateProjectSelector, {
    type ProjectPickerOption,
  } from "../chat/EmptyStateProjectSelector.svelte";
  import HostPicker from "./HostPicker.svelte";
  import {
    LOCAL_WORKSPACE_HOST,
    type FederatedConversationTarget,
    type FederatedProject,
    type HostedWorkspace,
  } from "./federatedProjects";
  import type { DraftWorkspaceSelection, FederatedWorkspaces } from "./FederatedWorkspaces.svelte";

  interface Props {
    federation: FederatedWorkspaces;
    onAddHost: () => void;
    draftId?: string;
    disabledReason?: string;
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
    draftId,
    disabledReason,
    cwd,
    isChat,
    initialTarget,
    onAddProject,
    onAddHost,
    onLocalProject,
    onLocalChat,
    onPendingTarget,
    onUnavailable,
  }: Props = $props();

  const LOCAL = LOCAL_WORKSPACE_HOST;
  const disabled = $derived(!!disabledReason);
  const scope = getHostScope();
  // Setup can move a mounted draft to the imported workspace. Follow that
  // selection without treating every published target as a picker change.
  let fallback = $state.raw<DraftWorkspaceSelection | undefined>(untrack(() => initialTarget));
  const selection = $derived(
    (draftId && federation.draftWorkspaceSelections.get(draftId)) || fallback,
  );
  function select(next: DraftWorkspaceSelection | undefined) {
    fallback = next;
    if (!draftId) return;
    if (federation.transferProgress.get(draftId)?.stage === "open")
      federation.transferProgress.delete(draftId);
    if (federation.workspacePushes.get(draftId)?.error) federation.workspacePushes.delete(draftId);
    if (next) federation.draftWorkspaceSelections.set(draftId, next);
    else federation.draftWorkspaceSelections.delete(draftId);
  }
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
    selected && (direct || !selected.project.isWorktree)
      ? group?.workspaces.find((workspace) => sameWorkspace(workspace, selected))
      : transferSource(group, hostId),
  );
  const canUseWorkspace = $derived(workspace !== undefined && available(workspace));
  const local = $derived(hostId === LOCAL && (chat || direct));
  const localReady = $derived(chat ? isChat : !isChat && workspace?.project.path === cwd);
  const target = $derived<FederatedConversationTarget | null>(
    chat && !local
      ? { hostId, chat: true }
      : selected && (!local || !canUseWorkspace)
        ? {
            ...(initialTarget?.workspace &&
            initialTarget.hostId === hostId &&
            sameWorkspace(initialTarget.workspace, workspace ?? selected)
              ? initialTarget
              : {}),
            hostId,
            workspace: workspace ?? selected,
          }
        : null,
  );
  const unavailable = $derived(
    !hostOnline || (!chat && !canUseWorkspace) || (local && !localReady),
  );

  let lastTargetKey: string | null | undefined;
  let lastUnavailable: boolean | undefined;
  let lastLocalRequest: DraftWorkspaceSelection | undefined;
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
            nextTarget.workspace?.key,
            nextTarget.workspace?.project.workspaceId,
            nextTarget.workspace?.project.projectId,
          ])
        : null;
      if (key !== lastTargetKey) {
        lastTargetKey = key;
        onPendingTarget(nextTarget);
      }
      if (!nextUnavailable && lastUnavailable !== false) onUnavailable(false);
      lastUnavailable = nextUnavailable;

      if (!localSelection || scope.hostId !== LOCAL) return;
      if (ready && !nextUnavailable) {
        select(undefined);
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
      if (destination) void model.refreshCatalogIfStale(destination);
      if (source) void model.refreshCatalogIfStale(source);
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
    // A linked project can contain multiple clones at different revisions.
    // Keep the chosen checkout (or its parent) even if another host is online.
    if (group && group === groupFor(selected) && selected && selected.host.id !== destination) {
      if (!selected.project.isWorktree) return selected;
      if (selected.project.parentPath) {
        return group.workspaces.find(
          (candidate) =>
            candidate.host.id === selected.host.id &&
            !candidate.project.isWorktree &&
            candidate.project.path === selected.project.parentPath,
        );
      }
    }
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
    if (disabled) return;
    if (chat) {
      select({ hostId: destination, chat: true });
      return;
    }
    const currentLocal = destination === LOCAL && group && groupFor(draftWorkspace) === group;
    const nextWorkspace = currentLocal
      ? draftWorkspace
      : ((group && mainChoice(group, destination)) ?? selected);
    select(
      destination === LOCAL && (!nextWorkspace || (!hostOnline && nextWorkspace.host.id !== LOCAL))
        ? undefined
        : {
            hostId: destination,
            workspace: nextWorkspace,
          },
    );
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
      for (const { project, depth } of flattenProjectsWithWorktrees(federation.localProjects())) {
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
      project,
      hostId: host.id === LOCAL ? undefined : host.id,
      unavailable: showUnavailable,
      canCreate: host.id === hostId && host.online,
      depth,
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
    if (disabled) return;
    const option = options.find((option) => option.id === id);
    if (option) select({ hostId, workspace: option.workspace });
  }

  function chooseChat() {
    if (!disabled) select({ hostId, chat: true });
  }
</script>

{#snippet control(children: Snippet)}
  {#if disabledReason}
    <Tooltip class="min-w-0 opacity-50" text={disabledReason} openDelay={300} gutter={6}>
      <span class="pointer-events-none flex min-w-0">{@render children()}</span>
    </Tooltip>
  {:else}
    {@render children()}
  {/if}
{/snippet}

{#if federation.catalogs.length > 0 || hostId !== LOCAL}
  <span class="text-psx-foreground-secondary shrink-0 text-xl leading-tight">on</span>
  {#snippet hostPicker()}
    <HostPicker
      catalogs={federation.catalogs}
      value={hostId}
      label="Host"
      missingLabel={`${selected?.host.id === hostId ? selected.host.name : "Host"} (unavailable)`}
      {disabled}
      {onAddHost}
      onchange={chooseHost}
    />
  {/snippet}
  {@render control(hostPicker)}
{/if}
<span class="text-psx-foreground-secondary shrink-0 text-xl leading-tight">in</span>
{#snippet projectPicker()}
  <div class="flex min-w-0">
    <EmptyStateProjectSelector
      {disabled}
      emptyStateDesktop
      onAddProject={hostId === LOCAL ? onAddProject : undefined}
      picker={{
        options: pickerOptions,
        selected: pickedProject,
        draftId,
        hostId,
        isChat: chat,
        onSelectProject: chooseProject,
        onSelectChat: chooseChat,
      }}
    />
  </div>
{/snippet}
{@render control(projectPicker)}
