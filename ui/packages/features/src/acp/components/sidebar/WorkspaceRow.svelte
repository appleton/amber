<script lang="ts">
  import type { ComponentProps } from "svelte";
  import Icon from "@camber/components/icon";
  import Kbd from "@camber/components/kbd";
  import { Spinner } from "@camber/components/spinner";
  import { worktreeBusyLabel, type ACPNavProject } from "../../navTypes";
  import { HOST_DEFAULT_ICON, hostIconSymbol } from "../hosts/remoteHosts";
  import SystemSymbol from "../ui/SystemSymbol.svelte";
  import type { WorkspaceHost } from "../hosts/federatedProjects";
  import { getACPGithubRepo } from "../../features/GithubRepository.svelte";
  import {
    githubDotColorClass,
    githubStatusCategory,
    githubStatusSummary,
  } from "../../github/githubStatus";
  import RenamableLabel from "./RenamableLabel.svelte";
  import SidebarEmptyState from "./SidebarEmptyState.svelte";
  import type { FederatedWorkspaces } from "../hosts/FederatedWorkspaces.svelte";
  import ConversationGroup from "./ConversationGroup.svelte";
  import ConversationStatus from "./ConversationStatus.svelte";
  import { remoteRowState } from "./remoteConversations";
  import { workspaceBlocked, workspaceHeading, workspaceTitle } from "./workspaceOrder";
  import { getWorkspaceActions } from "../hosts/workspaceActions.svelte";
  import { getAcpSidebarController } from "./SidebarController.svelte";
  import { suppressContextMenu } from "./contextMenuHelpers";

  interface Props {
    worktree: ACPNavProject;
    host?: WorkspaceHost;
    model?: FederatedWorkspaces;
    active: boolean;
    shortcutHint?: string;
    rowExitAnimating?: boolean;
    conversations: Omit<
      ComponentProps<typeof ConversationGroup>,
      | "workspace"
      | "workspacePath"
      | "desktop"
      | "indent"
      | "showEmpty"
      | "rowExitAnimating"
      | "collapsed"
    >;
    onOpenWorkspace: () => void;
    onNewConversation: (event: MouseEvent) => void;
    onRemoveWorktree: () => void;
    oncontextmenu: (event: MouseEvent) => void;
  }
  let {
    worktree,
    host,
    model,
    active,
    shortcutHint,
    conversations,
    rowExitAnimating = false,
    onOpenWorkspace,
    onNewConversation,
    onRemoveWorktree,
    oncontextmenu,
  }: Props = $props();
  const sidebar = getAcpSidebarController();
  const editingBranch = $derived(
    sidebar.renameTarget?.kind === "branch" &&
      sidebar.renameTarget.path === worktree.path &&
      sidebar.renameTarget.hostId === host?.id
      ? sidebar.renameTarget
      : undefined,
  );
  const offline = $derived(!!host && !host.online);
  const github = getACPGithubRepo();
  const branches = getWorkspaceActions();
  const branchChange = $derived(branches?.branchChange(worktree.path, host?.id));
  const githubStatus = $derived(
    branchChange
      ? undefined
      : host
        ? model?.statusFor(host.id, worktree.path)
        : github.worktreeStatusFor(worktree.path),
  );
  const githubDot = $derived(
    githubDotColorClass(githubStatusCategory(githubStatus?.status, github.colorMode)),
  );
  const workspaceLabel = $derived(branchChange?.name ?? workspaceTitle(worktree, githubStatus));
  const heading = $derived(workspaceHeading(workspaceLabel, host?.name));
  const sessions = $derived(conversations.sessions);
  const listId = $props.id();
  let collapsed = $state(false);
  const collapsedStatus = $derived.by(() => {
    if (!collapsed) return;
    const status = { waitingForUser: false, working: false, unread: false };
    for (const session of sessions) {
      const row = conversations.remote ? remoteRowState(session) : sidebar.rowState(session);
      status.waitingForUser ||= row.waitingForUser;
      status.working ||= row.working;
      status.unread ||= row.unread;
      if (status.waitingForUser) break;
    }
    return status.waitingForUser || status.working || status.unread ? status : undefined;
  });
  const worktreeBusy = $derived(worktree.busy);
  const worktreeBlocked = $derived(workspaceBlocked(worktree));
  const worktreeBusyTooltip = $derived.by(() => {
    switch (worktreeBusy) {
      case "creating":
        return "Creating workspace…";
      case "running_setup":
        return "Running setup…";
      case "tearing_down":
        return "Tearing down…";
    }
  });
  const worktreeBusyLabelText = $derived(
    worktreeBusy && !worktreeBusyTooltip ? worktreeBusyLabel(worktreeBusy) : "",
  );
  const canDelete = $derived(
    !offline &&
      !worktree.deleteRequested &&
      worktree.isWorktree &&
      (!worktreeBusy || worktreeBusy === "creating" || worktreeBusy === "running_setup"),
  );
</script>

<div
  class={[
    "desktop-sidebar-workspace group/wthead hover:bg-psx-menu-hover-background relative my-0.5 min-w-0 select-none rounded-[7px] px-2 py-0.5",
    active && "desktop-sidebar-row-selected",
    offline && "opacity-50",
    worktree.deleteRequested && "opacity-60",
  ]}
  role="presentation"
  oncontextmenu={(event) => {
    sidebar.closeConversationPreview();
    oncontextmenu(event);
  }}
>
  <div
    role="presentation"
    class="flex h-6 min-w-0 items-center"
    onpointerdown={() => sidebar.closeConversationPreview()}
  >
    {#snippet titleRow()}
      <span class="flex h-[18px] w-full min-w-0 items-center gap-2 text-[13px]/[16px] font-medium">
        <span class="relative inline-flex size-4 shrink-0 items-center justify-center">
          <Icon name={githubStatus?.isRepo === false ? "folder" : "git-branch"} size={14} />
          {#if githubDot}
            <span
              role="img"
              aria-label={githubStatusSummary(githubStatus?.status)}
              class={[
                "ring-psx-panel absolute -right-px bottom-0 size-1.5 rounded-full ring-[1.5px]",
                githubDot,
              ]}
            ></span>
          {/if}
        </span>
        {#if editingBranch}
          <span class="flex min-w-0 flex-1">
            <RenamableLabel
              value={editingBranch.branch}
              selectionStart={editingBranch.selectionStart}
              ariaLabel="Rename branch"
              onSubmit={(name) => sidebar.commitRename(name)}
              onCancel={() => sidebar.cancelRename()}
            />
          </span>
        {:else}
          <span class="truncate">{workspaceLabel}</span>
        {/if}
        {#if host}
          {@const icon = host.icon ?? HOST_DEFAULT_ICON}
          <span
            class="text-psx-foreground-secondary inline-flex max-w-[48%] shrink-0 items-center gap-1 text-[12px] font-normal"
          >
            on
            <SystemSymbol name={hostIconSymbol(icon)} fallback={icon} size={13} class="shrink-0" />
            <span class="truncate">{host.name}</span>
          </span>
        {/if}
        {#if worktreeBusyLabelText}
          <span class="text-psx-foreground-tertiary shrink-0">{worktreeBusyLabelText}</span>
        {/if}
      </span>
    {/snippet}
    {#if editingBranch}
      {@render titleRow()}
    {:else}
      <button
        type="button"
        data-reorderable-handle
        aria-label={heading}
        aria-current={active ? "true" : undefined}
        class={[
          "outline-hidden focus-visible:outline-psx-focus flex min-w-0 flex-col rounded-[6px] text-left after:absolute after:inset-0 after:content-[''] focus-visible:outline-2",
          offline || worktreeBlocked ? "cursor-default" : "cursor-grab active:cursor-grabbing",
          worktreeBlocked ? "text-psx-foreground-secondary" : "text-psx-foreground-primary",
        ]}
        disabled={offline || worktreeBlocked}
        onclick={onOpenWorkspace}
        title={worktreeBusyTooltip}
      >
        {@render titleRow()}
      </button>
      <button
        type="button"
        class="text-psx-foreground-tertiary outline-hidden focus-visible:outline-psx-focus relative ml-1 flex size-5 shrink-0 items-center justify-center rounded-[5px] focus-visible:outline-2"
        aria-label={collapsed ? `Expand ${heading}` : `Collapse ${heading}`}
        aria-expanded={!collapsed}
        aria-controls={listId}
        onclick={() => (collapsed = !collapsed)}
      >
        <span
          class={["inline-flex transition-transform", collapsed && "-rotate-90"]}
          aria-hidden="true"
        >
          <Icon name="chevron" size={12} />
        </span>
      </button>
      <div class="ml-auto flex shrink-0 items-center">
        {#if shortcutHint}
          <Kbd
            label={shortcutHint}
            class="text-psx-foreground-secondary shrink-0 text-[11px]/[16px] group-hover/wthead:hidden group-has-[:focus-visible]/wthead:hidden"
            aria-hidden="true"
          />
        {:else if worktreeBusy}
          <span class="text-psx-info-foreground flex size-4 shrink-0 items-center justify-center">
            <Spinner aria-hidden size={12} />
          </span>
        {:else if collapsedStatus && !worktree.deleteRequested}
          <span
            class="pointer-events-none shrink-0 group-hover/wthead:hidden group-has-[:focus-visible]/wthead:hidden"
          >
            <ConversationStatus {...collapsedStatus} workingLabel="Workspace responding" />
          </span>
        {/if}
        <button
          type="button"
          class="text-psx-icon outline-hidden hover:bg-psx-menu-hover-background focus-visible:outline-psx-focus relative hidden size-6 shrink-0 items-center justify-center rounded-[6px] last:-mr-1 focus-visible:flex focus-visible:outline-2 disabled:cursor-not-allowed disabled:opacity-50 group-hover/wthead:flex group-has-[:focus-visible]/wthead:flex"
          aria-label={`New conversation in ${heading}`}
          title="New Conversation"
          disabled={offline || (!host && sidebar.isLoading) || worktreeBlocked}
          onclick={onNewConversation}
          oncontextmenu={suppressContextMenu}
        >
          <Icon name="new" size={14} />
        </button>
        {#if worktree.isWorktree}
          <button
            type="button"
            class={[
              "text-psx-icon outline-hidden hover:bg-psx-menu-hover-background focus-visible:outline-psx-focus relative -mr-1 size-6 shrink-0 items-center justify-center rounded-[6px] focus-visible:flex focus-visible:outline-2 disabled:opacity-50",
              worktree.deleteRequested
                ? "flex"
                : "hidden group-hover/wthead:flex group-has-[:focus-visible]/wthead:flex",
            ]}
            aria-label={`Delete workspace ${heading}`}
            title="Delete workspace"
            disabled={!canDelete}
            onclick={() => onRemoveWorktree()}
            oncontextmenu={suppressContextMenu}
          >
            {#if worktree.deleteRequested}
              <Spinner aria-hidden size={12} />
            {:else}
              <Icon name="trash" size={14} />
            {/if}
          </button>
        {/if}
      </div>
    {/if}
  </div>

  <div
    id={listId}
    class={[
      "grid transition-[grid-template-rows] duration-200 ease-out motion-reduce:transition-none",
      collapsed ? "grid-rows-[0fr]" : "grid-rows-[1fr]",
    ]}
    inert={collapsed}
    aria-hidden={collapsed}
  >
    <div class="-mx-1 min-h-0 overflow-hidden px-1">
      <div
        class="text-psx-foreground-primary relative min-h-5 text-[12px]/[16px]"
        class:pointer-events-none={!sessions.length}
      >
        {#if sessions.length}
          <ConversationGroup
            {...conversations}
            {collapsed}
            workspacePath={worktree.path}
            desktop
            workspace
          />
        {:else if !conversations.searchQuery.trim() && !worktreeBusy && !worktree.deleteRequested}
          <SidebarEmptyState {rowExitAnimating}>
            <span class="text-psx-foreground-tertiary flex h-5 items-center pl-6"
              >No conversations</span
            >
          </SidebarEmptyState>
        {/if}
      </div>
    </div>
  </div>
</div>
