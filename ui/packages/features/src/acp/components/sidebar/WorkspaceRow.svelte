<script lang="ts">
  import type { ComponentProps } from "svelte";
  import Icon from "@camber/components/icon";
  import { Spinner } from "@camber/components/spinner";
  import { worktreeBlocksUI, worktreeBusyLabel, type ACPNavProject } from "../../navTypes";
  import type { WorkspaceHost } from "../hosts/federatedProjects";
  import { getACPGithubRepo } from "../../features/GithubRepository.svelte";
  import {
    githubDotColorClass,
    githubStatusCategory,
    githubStatusSummary,
    type GitHubPRStatus,
  } from "../../github/githubStatus";
  import type { FederatedWorkspaces } from "../hosts/FederatedWorkspaces.svelte";
  import ConversationGroup from "./ConversationGroup.svelte";
  import RenamableLabel from "./RenamableLabel.svelte";
  import { getAcpSidebarController, type SidebarPullRequest } from "./SidebarController.svelte";
  import { suppressContextMenu } from "./contextMenuHelpers";

  interface Props {
    worktree: ACPNavProject;
    host?: WorkspaceHost;
    model?: FederatedWorkspaces;
    visible: boolean;
    active: boolean;
    rowExitAnimating?: boolean;
    conversations: Omit<
      ComponentProps<typeof ConversationGroup>,
      "workspacePath" | "desktop" | "indent" | "showEmpty" | "rowExitAnimating"
    >;
    onToggle: () => void;
    onOpenWorkspace: () => void;
    onNewConversation: (event: MouseEvent) => void;
    onRemoveWorktree: () => void;
    oncontextmenu: (event: MouseEvent) => void;
  }
  let {
    worktree,
    host,
    model,
    visible,
    active,
    conversations,
    rowExitAnimating = false,
    onToggle,
    onOpenWorkspace,
    onNewConversation,
    onRemoveWorktree,
    oncontextmenu,
  }: Props = $props();
  const sidebar = getAcpSidebarController();
  const worktreeName = $derived(
    worktree.isWorktree
      ? worktree.nickname || worktree.name
      : sidebar.checkoutName(worktree.path, host?.id),
  );
  const offline = $derived(!!host && !host.online);
  const github = getACPGithubRepo();
  const githubStatus = $derived(
    host ? model?.statusFor(host.id, worktree.path) : github.worktreeStatusFor(worktree.path),
  );
  const githubDot = $derived(
    githubDotColorClass(githubStatusCategory(githubStatus?.status, github.colorMode)),
  );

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
  const worktreeBlocked = $derived(
    worktree.deleteRequested || (worktreeBusy !== undefined && worktreeBlocksUI(worktreeBusy)),
  );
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
  const renaming = $derived(sidebar.isRenamingWorkspace("worktree", worktree.path, host?.id));
  const canDelete = $derived(
    !offline &&
      !worktree.deleteRequested &&
      worktree.isWorktree &&
      (!worktreeBusy || worktreeBusy === "creating" || worktreeBusy === "running_setup"),
  );
</script>

<div class:opacity-50={offline}>
  <div
    class={[
      "desktop-sidebar-workspace group/wthead hover:bg-psx-menu-hover-background relative flex items-center gap-0.5 rounded-[6px] px-1",
      active && "desktop-sidebar-row-selected",
      worktree.deleteRequested && "opacity-60",
    ]}
    role="presentation"
    oncontextmenu={renaming
      ? undefined
      : (event) => {
          sidebar.closeConversationPreview();
          oncontextmenu(event);
        }}
    onpointerenter={(event) =>
      sidebar.openConversationPreview(
        {
          kind: "worktree",
          key,
          anchor: event.currentTarget,
          path: worktree.path,
          name: worktreeName,
          branch: githubStatus?.branch,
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
    {#if renaming}
      <!-- py compensates for the input's border box so the row keeps its height. -->
      <div class="flex min-w-0 flex-1 items-center gap-2 px-0 py-[5px] text-left">
        <span
          class={[
            "relative inline-flex size-4 shrink-0 items-center justify-center",
            active ? "text-(--psx-brand)" : "text-psx-foreground-secondary",
          ]}
          aria-hidden="true"
        >
          <Icon name="git-branch" size={13} />
        </span>
        <RenamableLabel
          value={worktreeName}
          ariaLabel={`Rename ${worktreeName}`}
          class="text-[13px]/[16px]"
          onSubmit={(name) => sidebar.commitRename(name)}
          onCancel={() => sidebar.cancelRename()}
        />
      </div>
    {:else}
      <!-- Stretch the hit area over the heading. The later positioned controls
           stay above it so disclosure and actions remain independent. -->
      <button
        type="button"
        data-reorderable-handle
        aria-current={active ? "true" : undefined}
        class={[
          "outline-hidden focus-visible:outline-psx-focus flex min-w-0 select-none items-center gap-2 rounded-[6px] px-0 py-1.5 text-left after:absolute after:inset-0 after:content-[''] focus-visible:outline-2 disabled:cursor-not-allowed",
          offline || worktreeBlocked ? "cursor-default" : "cursor-grab active:cursor-grabbing",
          worktreeBlocked ? "text-psx-foreground-secondary" : "text-psx-foreground-primary",
        ]}
        disabled={offline || worktreeBlocked}
        onclick={onOpenWorkspace}
        title={worktreeBusyTooltip}
      >
        <span
          class={[
            "relative inline-flex size-4 shrink-0 items-center justify-center transition-colors duration-200",
            active ? "text-(--psx-brand)" : "text-psx-foreground-secondary",
          ]}
        >
          {#if worktreeBusy !== undefined}
            <Spinner aria-hidden size={12} />
          {:else}
            <Icon name="git-branch" size={13} />
            {#if githubDot}
              <span
                class={[
                  "ring-psx-panel pointer-events-none absolute -bottom-px -right-0.5 size-1.5 rounded-full ring-[1.5px]",
                  githubDot,
                ]}
                aria-label={githubStatusSummary(githubStatus?.status)}
              ></span>
            {/if}
          {/if}
        </span>
        <span class="min-w-0">
          <span class={["flex min-w-0 items-baseline gap-1.5 text-[13px]/[16px]"]}>
            <span class="truncate text-[13px]/[16px]">{worktreeName}</span>
            {#if worktreeBusyLabelText}
              <span class="text-psx-foreground-tertiary shrink-0 text-[13px]/[16px]"
                >{worktreeBusyLabelText}</span
              >
            {/if}
          </span>
        </span>
      </button>
      <button
        type="button"
        class="text-psx-foreground-tertiary outline-hidden hover:text-psx-foreground-primary focus-visible:outline-psx-focus relative flex w-4 shrink-0 items-center justify-center self-stretch rounded-[4px] focus-visible:outline-2"
        aria-label={visible ? `Collapse ${worktreeName}` : `Expand ${worktreeName}`}
        aria-expanded={visible}
        onclick={onToggle}
      >
        <span
          class={["inline-flex transition-transform", visible ? "" : "-rotate-90"]}
          aria-hidden="true"
        >
          <Icon name="chevron" size={12} />
        </span>
      </button>
      <div class="min-w-0 flex-1"></div>

      <button
        type="button"
        class="text-psx-icon outline-hidden hover:bg-psx-menu-hover-background focus-visible:outline-psx-focus relative hidden size-6 shrink-0 items-center justify-center rounded-[6px] focus-visible:flex focus-visible:outline-2 disabled:cursor-not-allowed disabled:opacity-50 group-hover/wthead:flex"
        aria-label={`New conversation in ${worktreeName}${host ? " on " + host.name : ""}`}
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
          aria-label={`Delete workspace ${worktreeName}`}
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
    class={[
      "grid transition-[grid-template-rows] duration-200 ease-out",
      visible ? "grid-rows-[1fr]" : "grid-rows-[0fr]",
    ]}
    inert={!visible}
    aria-hidden={!visible}
  >
    <div class="min-h-0 overflow-hidden">
      <ConversationGroup
        {...conversations}
        {rowExitAnimating}
        showEmpty={visible &&
          conversations.searchQuery.trim() === "" &&
          !worktreeBusy &&
          !worktree.deleteRequested}
        workspacePath={worktree.path}
        indent
        desktop
      />
    </div>
  </div>
</div>
