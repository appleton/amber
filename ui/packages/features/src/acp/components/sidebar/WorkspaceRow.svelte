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
    type GitHubPRStatus,
  } from "../../github/githubStatus";
  import RenamableLabel from "./RenamableLabel.svelte";
  import SidebarEmptyState from "./SidebarEmptyState.svelte";
  import type { FederatedWorkspaces } from "../hosts/FederatedWorkspaces.svelte";
  import ConversationGroup from "./ConversationGroup.svelte";
  import { workspaceBlocked, workspaceHeading, workspaceTitle } from "./workspaceOrder";
  import { getAcpSidebarController, type SidebarPullRequest } from "./SidebarController.svelte";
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
      "workspace" | "workspacePath" | "desktop" | "indent" | "showEmpty" | "rowExitAnimating"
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
      ? sidebar.renameTarget.branch
      : undefined,
  );
  const offline = $derived(!!host && !host.online);
  const github = getACPGithubRepo();
  const branchChange = $derived(sidebar.branchChange(worktree.path, host?.id));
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
  const key = $derived(
    host ? JSON.stringify(["worktree", host.id, worktree.path]) : `worktree:${worktree.path}`,
  );
  const worktreeBusy = $derived(worktree.busy);
  const pullRequest = $derived.by((): SidebarPullRequest | undefined => {
    const status = githubStatus?.status;
    if (worktreeBusy || !status || status.state === "none") return;
    if (offline) return { status };

    // Share a request across hovers until this row's GitHub status changes.
    const { path } = worktree;
    const remote = host;
    let request: Promise<GitHubPRStatus | undefined> | undefined;
    const fetchDetail = async () => {
      try {
        const result = remote
          ? await model?.api.prDetail?.(remote.id, path)
          : await github.prDetail(path);
        if (result?.detail?.number === status.number) return result.detail;
      } catch {
        // Keep the summary and retry next time the preview opens.
      }
      request = undefined;
    };
    return {
      status,
      loadDetail: () => (request ??= fetchDetail()),
    };
  });
  const worktreeBlocked = $derived(workspaceBlocked(worktree));
  const worktreeBusyTooltip = $derived(
    worktreeBusy === "running_setup"
      ? "Running setup…"
      : worktreeBusy === "tearing_down"
        ? "Tearing down…"
        : undefined,
  );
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
    "desktop-sidebar-workspace group/wthead hover:bg-psx-menu-hover-background relative my-0.5 min-w-0 select-none rounded-[7px] px-2 py-1.5",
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
    onpointerenter={(event) =>
      sidebar.openConversationPreview(
        {
          kind: "worktree",
          key,
          anchor: event.currentTarget,
          path: worktree.path,
          name: workspaceLabel,
          branch: branchChange?.name ?? githubStatus?.branch ?? worktree.branch,
          remoteGitStatus: host?.online
            ? model?.runtimes.get(host.id)?.host.api.camberGitStatus
            : undefined,
          pullRequest,
          host,
          desktop: true,
        },
        event,
      )}
    onpointerleave={() => sidebar.leaveConversationPreview(key)}
    onpointerdown={() => sidebar.closeConversationPreview()}
    {@attach (element) => {
      const mountedKey = key;
      return () => sidebar.unmountConversationPreviewRow(mountedKey, element as HTMLElement);
    }}
  >
    {#snippet titleRow()}
      <span class="flex h-[18px] w-full items-center gap-1.5 text-[13px]/[16px] font-medium">
        <span class="relative inline-flex shrink-0">
          <Icon name={githubStatus?.isRepo === false ? "folder" : "git-branch"} size={13} />
          {#if githubDot}
            <span
              role="img"
              aria-label={githubStatusSummary(githubStatus?.status)}
              class={[
                "ring-psx-panel absolute -bottom-px -right-0.5 size-1.5 rounded-full ring-[1.5px]",
                githubDot,
              ]}
            ></span>
          {/if}
        </span>
        {#if editingBranch}
          <span class="flex min-w-0 flex-1 font-mono text-[12px]">
            <RenamableLabel
              value={editingBranch}
              ariaLabel="Rename branch"
              onSubmit={(name) => sidebar.commitRename(name)}
              onCancel={() => sidebar.cancelRename()}
            />
          </span>
        {:else}
          <span class="truncate font-mono text-[12px]">{workspaceLabel}</span>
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
        {#if shortcutHint && !editingBranch}
          <Kbd
            label={shortcutHint}
            class="text-psx-foreground-secondary ml-auto shrink-0 text-[11px]/[16px] group-focus-within/wthead:hidden group-hover/wthead:hidden"
            aria-hidden="true"
          />
        {:else if worktreeBusy}
          <span
            class="text-psx-info-foreground ml-auto flex size-4 shrink-0 items-center justify-center"
          >
            <Spinner aria-hidden size={12} />
          </span>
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
          "outline-hidden focus-visible:outline-psx-focus flex min-w-0 flex-1 flex-col rounded-[6px] text-left after:absolute after:inset-0 after:content-[''] focus-visible:outline-2",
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
        class="text-psx-icon outline-hidden hover:bg-psx-menu-hover-background focus-visible:outline-psx-focus relative hidden size-6 shrink-0 items-center justify-center rounded-[6px] focus-visible:flex focus-visible:outline-2 disabled:cursor-not-allowed disabled:opacity-50 group-hover/wthead:flex"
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
            "text-psx-icon outline-hidden hover:bg-psx-menu-hover-background focus-visible:outline-psx-focus relative size-6 shrink-0 items-center justify-center rounded-[6px] focus-visible:flex focus-visible:outline-2 disabled:opacity-50",
            worktree.deleteRequested ? "flex" : "hidden group-hover/wthead:flex",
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
    {/if}
  </div>

  <div
    class="text-psx-foreground-primary relative min-h-5 text-[12px]/[16px]"
    class:pointer-events-none={!sessions.length}
  >
    {#if sessions.length}
      <ConversationGroup {...conversations} workspacePath={worktree.path} desktop workspace />
    {:else if !conversations.searchQuery.trim() && !worktreeBusy && !worktree.deleteRequested}
      <SidebarEmptyState {rowExitAnimating}>
        <span class="text-psx-foreground-tertiary flex h-5 items-center">No conversations</span>
      </SidebarEmptyState>
    {/if}
  </div>
</div>
