<script lang="ts">
  import Icon from "@camber/components/icon";
  import { type ACPConversationSummary, type ACPNavProject } from "../../navTypes";
  import WorkspaceRow from "./WorkspaceRow.svelte";
  import RenamableLabel from "./RenamableLabel.svelte";
  import { getAcpSidebarController } from "./SidebarController.svelte";
  import { getACPGithubRepo } from "../../features/GithubRepository.svelte";
  import { withShortcut } from "../../../keybindings";
  import WorkspaceList from "./WorkspaceList.svelte";
  import { suppressContextMenu } from "./contextMenuHelpers";
  import type { Snippet } from "svelte";
  import type { Attachment } from "svelte/attachments";
  import ProjectIcon from "../ui/ProjectIcon.svelte";

  import type { SidebarWorkspace } from "./workspaceOrder";
  import HostPicker from "../hosts/HostPicker.svelte";
  import {
    LOCAL_WORKSPACE_HOST,
    type HostedWorkspace,
    type RemoteWorkspaceCatalog,
    type WorkspaceHost,
  } from "../hosts/federatedProjects";

  interface Props {
    host?: WorkspaceHost;
    activeWorkspaceKey?: string;
    canCreateRemoteWorktree?: boolean;
    project: ACPNavProject;
    projectSessions: ACPConversationSummary[];
    workspaces: SidebarWorkspace[];
    searchQuery: string;
    sessionVisibleLimit: number;
    projectContentVisible: boolean;
    projectCollapsed: boolean;
    projectSessionsExpanded: boolean;
    checkoutVisible?: boolean;
    onToggleCheckout?: () => void;
    sessionsFor: (workspacePath: string) => ACPConversationSummary[];
    isSessionGroupExpanded: (workspacePath: string) => boolean;
    onToggleProjectCollapsed: (project: ACPNavProject) => void;
    onToggleSessionsExpanded: (workspacePath: string) => void;
    onNewConversation?: (path: string, event: MouseEvent) => void;
    isWorkspaceExiting?: (row: SidebarWorkspace) => boolean;
    remoteWorkspace?: Snippet<[HostedWorkspace]>;
    nestedCheckout?: boolean;
    worktreeHosts?: readonly RemoteWorkspaceCatalog[];
    onAddHost?: () => void;
    onAddWorktree: (project: ACPNavProject, hostId: string) => void | Promise<void>;
    onOpenWorkspace: (path: string) => void | Promise<void>;
    onRemoveWorktree: (path: string) => void | Promise<void>;
    onArchiveSession: (session: ACPConversationSummary, event: MouseEvent) => void | Promise<void>;
    onArchiveSessionNow: (
      session: ACPConversationSummary,
      event: MouseEvent,
    ) => void | Promise<void>;
    onProjectContextMenu: (project: ACPNavProject, event: MouseEvent) => void;
    onWorktreeContextMenu: (worktree: ACPNavProject, event: MouseEvent) => void;
    onSessionContextMenu: (session: ACPConversationSummary, event: MouseEvent) => void;
    isSessionExiting?: (session: ACPConversationSummary) => boolean;
    // True while a row is flying out, so empty-state copy holds back until the
    // animation finishes instead of showing under the leaving row.
    rowExitAnimating?: boolean;
    sessionShortcutHint?: (session: ACPConversationSummary) => string | undefined;
    descendantsFor?: (session: ACPConversationSummary) => readonly ACPConversationSummary[];
    isSubAgentsExpanded?: (session: ACPConversationSummary) => boolean;
    onToggleSubAgents?: (session: ACPConversationSummary) => void;
    onReorderWorktrees: (
      rows: SidebarWorkspace[],
      from: number,
      to: number,
    ) => void | Promise<void>;
    onWorktreeDragActiveChange: (active: boolean) => void;
  }

  let {
    project,
    host,
    activeWorkspaceKey,
    canCreateRemoteWorktree,
    projectSessions,
    workspaces,
    searchQuery,
    sessionVisibleLimit,
    projectContentVisible,
    projectCollapsed,
    projectSessionsExpanded,
    checkoutVisible = true,
    onToggleCheckout,

    sessionsFor,
    isSessionGroupExpanded,
    onToggleProjectCollapsed,
    onToggleSessionsExpanded,
    onNewConversation = (path, event) => void sidebar.newConversation(path, event),
    remoteWorkspace,
    isWorkspaceExiting,
    nestedCheckout = false,
    worktreeHosts,
    onAddHost,
    onAddWorktree,
    onOpenWorkspace,
    onRemoveWorktree,
    onArchiveSession,
    onArchiveSessionNow,
    onProjectContextMenu,
    onWorktreeContextMenu,
    onSessionContextMenu,
    isSessionExiting,
    rowExitAnimating = false,
    sessionShortcutHint,
    descendantsFor,
    isSubAgentsExpanded,
    onToggleSubAgents,
    onReorderWorktrees,
    onWorktreeDragActiveChange,
  }: Props = $props();

  const sidebar = getAcpSidebarController();
  const github = getACPGithubRepo();
  let projectName = $derived(project.nickname || project.name);

  // Worktrees only make sense in a git repo. Undefined (status not loaded
  // yet) keeps the button enabled so it doesn't flash disabled on startup.
  let projectIsGitRepo = $derived(
    host ? host.online && canCreateRemoteWorktree : github.isRepoFor(project.path) !== false,
  );
  let creatingWorktree = $state(false);
  const worktreeButtonClass =
    "text-psx-icon outline-hidden focus-visible:outline-psx-focus hover:bg-psx-menu-hover-background hidden size-6 shrink-0 items-center justify-center rounded-[6px] focus-visible:flex focus-visible:outline-2 disabled:cursor-not-allowed disabled:opacity-50 group-focus-within/project:flex group-hover/project:flex aria-expanded:flex";
  const worktreeLabel = $derived(`Add workspace for ${projectName}`);
  const worktreeTitle = $derived(
    projectIsGitRepo
      ? withShortcut("New workspace", "newWorktree")
      : "Workspaces require a git repository",
  );

  async function addWorktree(hostId: string) {
    if (creatingWorktree || !projectIsGitRepo) return;
    creatingWorktree = true;
    try {
      await onAddWorktree(project, hostId);
    } finally {
      creatingWorktree = false;
    }
  }

  const containsActiveWorkspace = $derived(
    workspaces.some((row) => row.key === activeWorkspaceKey),
  );

  function workspacePreviewKey(kind: "project" | "worktree", path: string): string {
    return host ? JSON.stringify([kind, host.id, path]) : `${kind}:${path}`;
  }

  // Closes the header's hover card as soon as the header leaves the DOM (a
  // removed project, a deleted worktree) instead of after its exit animation.
  function workspacePreviewAnchor(kind: "project" | "worktree", path: string): Attachment {
    return (element) => () =>
      sidebar.unmountConversationPreviewRow(
        workspacePreviewKey(kind, path),
        element as HTMLElement,
      );
  }
</script>

<section
  role="group"
  aria-label={nestedCheckout ? `${projectName} · ${project.path}` : projectName}
  class="group/project rounded-[8px]"
>
  <div
    data-sidebar-project-header={nestedCheckout ? undefined : ""}
    class={[
      "group/projhead flex items-center rounded-[8px] pl-2 pt-1",
      projectContentVisible ? "pb-0" : "hover:bg-psx-menu-hover-background pb-1",
    ]}
    role="presentation"
    onpointerenter={(event) =>
      sidebar.openConversationPreview(
        {
          kind: "project",
          host,
          key: workspacePreviewKey("project", project.path),
          anchor: event.currentTarget,
          path: project.path,
          name: projectName,
          iconDataUrl: project.icon?.dataUrl,
          desktop: true,
        },
        event,
      )}
    onpointerleave={() =>
      sidebar.leaveConversationPreview(workspacePreviewKey("project", project.path))}
    onpointerdown={() => sidebar.closeConversationPreview()}
    {@attach workspacePreviewAnchor("project", project.path)}
  >
    {#snippet projectIcon()}
      <span
        class={[
          "inline-flex size-4 shrink-0 items-center justify-center transition-colors duration-200",
          containsActiveWorkspace ? "text-(--psx-brand)" : "text-psx-foreground-secondary",
        ]}
        aria-hidden="true"
      >
        <ProjectIcon dataUrl={project.icon?.dataUrl} expanded={!projectCollapsed} />
      </span>
    {/snippet}
    {#if sidebar.isRenamingWorkspace("project", project.path, host?.id)}
      <!-- py compensates for the input's border box so the row keeps its height. -->
      <div class="flex min-w-0 flex-1 items-center gap-2 py-[3px] pl-0 pr-1 text-left">
        {@render projectIcon()}
        <RenamableLabel
          value={projectName}
          ariaLabel={`Rename ${projectName}`}
          class="text-[13px]/[16px]"
          onSubmit={(name) => sidebar.commitRename(name)}
          onCancel={() => sidebar.cancelRename()}
        />
      </div>
    {:else}
      <button
        type="button"
        data-reorderable-handle={nestedCheckout ? undefined : ""}
        class={[
          "text-psx-foreground-primary outline-hidden focus-visible:outline-psx-focus flex min-w-0 flex-1 items-center gap-2 rounded-[8px] px-0 py-1 text-left focus-visible:outline-2",
          nestedCheckout ? "cursor-default" : "cursor-grab active:cursor-grabbing",
        ]}
        aria-label={projectCollapsed ? `Expand ${projectName}` : `Collapse ${projectName}`}
        aria-expanded={projectContentVisible}
        onclick={() => onToggleProjectCollapsed(project)}
        oncontextmenu={(event) => {
          sidebar.closeConversationPreview();
          onProjectContextMenu(project, event);
        }}
      >
        {@render projectIcon()}
        {#if nestedCheckout}
          <span class="flex min-w-0 flex-col">
            <span class="truncate text-[13px]/[16px]">{projectName}</span>
            <span class="text-psx-foreground-secondary truncate text-xs" title={project.path}>
              {project.path}
            </span>
          </span>
        {:else}
          <span class="min-w-0 truncate text-[13px]/[16px]">{projectName}</span>
        {/if}
        <span
          class={[
            "text-psx-foreground-tertiary inline-flex size-3.5 shrink-0 items-center justify-center transition-transform",
            projectCollapsed ? "-rotate-90" : "",
          ]}
          aria-hidden="true"
        >
          <Icon name="chevron" size={12} />
        </span>
      </button>

      <button
        type="button"
        class={[
          "text-psx-icon outline-hidden focus-visible:outline-psx-focus size-6 shrink-0 items-center justify-center rounded-[6px] focus-visible:flex focus-visible:outline-2 disabled:cursor-not-allowed disabled:opacity-50",
          "hover:bg-psx-menu-hover-background hidden group-focus-within/project:flex group-hover/project:flex",
        ]}
        aria-label={`New conversation in ${projectName}`}
        title={withShortcut("New conversation", "newConversation")}
        disabled={host ? !host.online : sidebar.isLoading}
        onclick={(event) => onNewConversation(project.path, event)}
        oncontextmenu={suppressContextMenu}
      >
        <Icon name="new" size={14} />
      </button>

      {#if worktreeHosts?.length && onAddHost}
        <HostPicker
          catalogs={worktreeHosts}
          value={LOCAL_WORKSPACE_HOST}
          label={worktreeLabel}
          actionButton={{ icon: "git-branch", class: worktreeButtonClass, title: worktreeTitle }}
          disabled={!projectIsGitRepo || creatingWorktree}
          {onAddHost}
          onchange={addWorktree}
        />
      {:else}
        <button
          type="button"
          class={worktreeButtonClass}
          aria-label={worktreeLabel}
          title={worktreeTitle}
          disabled={!projectIsGitRepo || creatingWorktree}
          onclick={() => addWorktree(host?.id ?? LOCAL_WORKSPACE_HOST)}
          oncontextmenu={suppressContextMenu}
        >
          <Icon name="git-branch" size={14} />
        </button>
      {/if}

      <button
        type="button"
        class="text-psx-icon outline-hidden hover:bg-psx-menu-hover-background focus-visible:outline-psx-focus hidden size-6 shrink-0 items-center justify-center rounded-[6px] focus-visible:flex focus-visible:outline-2 group-focus-within/project:flex group-hover/project:flex"
        aria-label={`More actions for ${projectName}`}
        title={`More actions for ${projectName}`}
        aria-haspopup="menu"
        onclick={(event) => onProjectContextMenu(project, event)}
        oncontextmenu={suppressContextMenu}
      >
        <Icon name="more" size={14} aria-hidden="true" />
      </button>
    {/if}
  </div>

  <div
    class={[
      "grid transition-[grid-template-rows] duration-200 ease-out",
      projectContentVisible ? "grid-rows-[1fr]" : "grid-rows-[0fr]",
    ]}
    inert={!projectContentVisible}
    aria-hidden={!projectContentVisible}
  >
    <div class="min-h-0 overflow-hidden">
      <WorkspaceList
        isExiting={isWorkspaceExiting}
        {workspaces}
        {onReorderWorktrees}
        {onWorktreeDragActiveChange}
      >
        {#snippet children(row)}
          {@const worktree = row.project}
          {@const main = !worktree.isWorktree}
          {#if row.remote}
            {@render remoteWorkspace?.(row.remote)}
          {:else}
            {@const worktreeSessions = main ? projectSessions : sessionsFor(worktree.path)}
            <WorkspaceRow
              {worktree}
              visible={main
                ? projectContentVisible && checkoutVisible
                : searchQuery.trim() !== "" || !worktree.collapsed}
              active={row.key === activeWorkspaceKey}
              onToggle={() => (main ? onToggleCheckout?.() : onToggleProjectCollapsed(worktree))}
              onOpenWorkspace={() => onOpenWorkspace(worktree.path)}
              onNewConversation={(event) => onNewConversation(worktree.path, event)}
              onRemoveWorktree={() => onRemoveWorktree(worktree.path)}
              oncontextmenu={(event) => onWorktreeContextMenu(worktree, event)}
              {rowExitAnimating}
              conversations={{
                sessions: worktreeSessions,
                searchQuery,
                expanded: main
                  ? projectSessionsExpanded
                  : searchQuery.trim() !== "" || isSessionGroupExpanded(worktree.path),
                visibleLimit: sessionVisibleLimit,
                onToggleExpanded: onToggleSessionsExpanded,
                onArchiveSession,
                onArchiveSessionNow,
                onSessionContextMenu,
                isSessionExiting,
                sessionShortcutHint,
                descendantsFor,
                isSubAgentsExpanded,
                onToggleSubAgents,
              }}
            />
          {/if}
        {/snippet}
      </WorkspaceList>
    </div>
  </div>
</section>
