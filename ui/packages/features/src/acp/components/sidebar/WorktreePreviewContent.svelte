<script lang="ts">
  import Icon from "@camber/components/icon";
  import { camberGitStatus, type GitStatusOutput } from "@camber/helperapi";
  import { getACPGithubRepo } from "../../features/GithubRepository.svelte";
  import DiffLineCount from "../chat/DiffLineCount.svelte";

  /**
   * Hover card body for a worktree header in the desktop sidebar: the
   * worktree's name, then the checked-out branch and its working-tree diff
   * stats, all on one line. That line is where host will go once worktrees can live on
   * remote machines.
   */
  interface Props {
    path: string;
    name: string;
  }

  let { path, name }: Props = $props();

  const github = getACPGithubRepo();

  // Fetched once per card opening rather than kept live: the card is short
  // lived, and the sidebar must not poll git for every worktree.
  let git = $state<GitStatusOutput | null>(null);

  $effect(() => {
    const currentPath = path;
    let cancelled = false;
    git = null;
    camberGitStatus({ path: currentPath })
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
    if (git?.isRepo) return git.detached ? "(detached)" : git.branch;
    return github.branchFor(path);
  });
  const additions = $derived(git?.isRepo ? (git.additions ?? 0) : 0);
  const deletions = $derived(git?.isRepo ? (git.deletions ?? 0) : 0);
  const clean = $derived(git?.isRepo === true && additions === 0 && deletions === 0);
</script>

<!-- One line: worktree, branch, then diff stats. Host joins this row later. -->
<div class="text-psx-foreground-primary flex min-w-0 items-center gap-2">
  <Icon name="git-branch" size={14} class="text-psx-foreground-secondary mr-1 shrink-0" />
  <span class="max-w-[50%] shrink-0 truncate">{name}</span>
  {#if branch}
    <span
      class="text-psx-foreground-secondary relative top-px min-w-0 truncate font-mono text-[12px]/[16px]"
      title={branch}
    >
      {branch}
    </span>
  {/if}
  {#if git?.isRepo}
    <span class="ml-auto flex shrink-0 items-center gap-1">
      <DiffLineCount count={additions} type="addition" size="xs" />
      <DiffLineCount count={deletions} type="deletion" size="xs" />
      {#if clean}
        <span class="text-psx-foreground-tertiary text-[12px]/[16px]">No changes</span>
      {/if}
    </span>
  {/if}
</div>
