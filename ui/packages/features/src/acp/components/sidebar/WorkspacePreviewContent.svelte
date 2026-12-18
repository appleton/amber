<script lang="ts">
  import Icon from "@camber/components/icon";
  import { camberGitStatus, type GitStatusOutput } from "@camber/helperapi";
  import { getACPGithubRepo } from "../../features/GithubRepository.svelte";
  import {
    githubChecksCountLabel,
    githubCommentsCountLabel,
    githubReviewDecisionLabel,
    type GitHubPRStatus,
  } from "../../github/githubStatus";
  import { appState } from "../../hostAdapter";
  import { shortenHomeDirectoryInText } from "../../shared/paths";
  import DiffLineCount from "../chat/DiffLineCount.svelte";
  import ProjectIcon from "../ui/ProjectIcon.svelte";
  import HostAppIcon from "../hosts/HostAppIcon.svelte";
  import type { WorkspaceHost } from "../hosts/federatedProjects";
  import type { SidebarPullRequest } from "./SidebarController.svelte";

  interface Props {
    kind: "project" | "worktree";
    host?: WorkspaceHost;
    cachedBranch?: string;
    remoteGitStatus?: typeof camberGitStatus;
    pullRequest?: SidebarPullRequest;
    path: string;
    name: string;
    /** Custom project icon; projects without one get the folder icon. */
    iconDataUrl?: string;
  }

  let { kind, path, name, host, cachedBranch, remoteGitStatus, pullRequest, iconDataUrl }: Props =
    $props();

  const github = getACPGithubRepo();

  // Fetched once per card opening rather than kept live: the card is short
  // lived, and the sidebar must not poll git for every worktree.
  let git = $state<GitStatusOutput | null>(null);

  $effect(() => {
    const currentPath = path;
    let cancelled = false;
    git = null;
    const getStatus = host ? host.online && remoteGitStatus : camberGitStatus;
    if (!getStatus) return;
    getStatus({ path: currentPath })
      .then((status) => {
        if (!cancelled) git = status;
      })
      .catch(() => {
        // Keep the branch from the sidebar's GitHub cache; stats stay hidden.
      });
    return () => {
      cancelled = true;
    };
  });

  const branch = $derived.by(() => {
    if (git && !git.isRepo) return;
    if (git?.isRepo) return git.detached ? "(detached)" : git.branch;
    return host ? cachedBranch : github.branchFor(path);
  });
  const workspaceBranch = $derived(kind === "worktree" && branch);
  const additions = $derived(git?.isRepo ? (git.additions ?? 0) : 0);
  const deletions = $derived(git?.isRepo ? (git.deletions ?? 0) : 0);
  const displayPath = $derived(
    host ? path : shortenHomeDirectoryInText(path, $appState.homeDirectory),
  );
  const clean = $derived(git?.isRepo === true && additions === 0 && deletions === 0);
</script>

{#snippet diffStats()}
  {#if git?.isRepo}
    <span class="ml-auto flex shrink-0 items-center gap-1">
      <DiffLineCount count={additions} type="addition" size="xs" />
      <DiffLineCount count={deletions} type="deletion" size="xs" />
      {#if clean}
        <span class="text-psx-foreground-tertiary text-[12px]/[16px]">No changes</span>
      {/if}
    </span>
  {/if}
{/snippet}

{#if kind === "worktree" || host}
  <div class="text-psx-foreground-primary flex min-w-0 items-center gap-2">
    <HostAppIcon icon={host ? host.icon : "laptop"} color={host?.color} size={16} />
    <span class="truncate"
      >{host?.name ?? "This Mac"}{host && !host.online ? " (offline)" : ""}</span
    >
    {#if kind === "worktree" && !clean}{@render diffStats()}{/if}
  </div>
{/if}

<div class="text-psx-foreground-primary flex min-w-0 items-center gap-2">
  <span class="text-psx-foreground-secondary mr-1 inline-flex shrink-0" aria-hidden="true">
    {#if workspaceBranch}
      <Icon name="git-branch" size={14} />
    {:else}
      <ProjectIcon dataUrl={iconDataUrl} />
    {/if}
  </span>
  <span
    class={["min-w-0", workspaceBranch ? "[overflow-wrap:anywhere]" : "truncate"]}
    title={workspaceBranch || undefined}
  >
    {workspaceBranch || name}
  </span>
  {#if kind === "project"}{@render diffStats()}{/if}
</div>

<div class="-mt-1 flex min-w-0 flex-col text-[12px]/[16px]">
  {#if kind === "project" && branch}
    <span class="text-psx-foreground-secondary min-w-0 truncate font-mono" title={branch}>
      {branch}
    </span>
  {/if}
  <!-- Truncated from the left so the directory's own name stays visible.
       The rtl direction moves the ellipsis to the start; the left-to-right
       marks keep the path's leading "~/" and slashes in their normal order.
       (Wrapping it in <bdi> instead makes WebKit clip without an ellipsis.) -->
  <span
    class="text-psx-foreground-tertiary min-w-0 truncate text-left [direction:rtl]"
    title={displayPath}
  >
    {`\u200e${displayPath}\u200e`}
  </span>
</div>

{#if pullRequest}
  <div class="bleed-x my-1 border-t border-black/10 dark:border-white/10"></div>
  {#await pullRequest.loadDetail?.()}
    {@render prDetails(pullRequest.status)}
  {:then detail}
    {@render prDetails(detail ?? pullRequest.status)}
  {/await}
{/if}

{#snippet prDetails(pr: GitHubPRStatus)}
  <div class="text-psx-foreground-primary flex items-center gap-2">
    <Icon name="github" size={14} class="text-psx-foreground-secondary mr-1 shrink-0" />
    <span>PR #{pr.number}</span>
    <span class="text-psx-foreground-tertiary ml-auto text-[12px]/[16px] capitalize"
      >{pr.state}</span
    >
  </div>
  <div class="text-psx-foreground-secondary -mt-1 flex min-w-0 flex-col text-[12px]/[16px]">
    <span class="line-clamp-2 break-words">{pr.title}</span>
    <span class="mt-1">{githubChecksCountLabel(pr)}</span>
    <div class="flex items-baseline justify-between gap-2">
      <span>{githubReviewDecisionLabel(pr)}</span>
      <span class="text-psx-foreground-tertiary shrink-0">{githubCommentsCountLabel(pr)}</span>
    </div>
  </div>
{/snippet}
