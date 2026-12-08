<script lang="ts">
  import Icon from "@camber/components/icon";
  import { camberGitStatus, type GitStatusOutput } from "@camber/helperapi";
  import { getACPGithubRepo } from "../../features/GithubRepository.svelte";
  import { appState } from "../../hostAdapter";
  import { shortenHomeDirectoryInText } from "../../shared/paths";
  import DiffLineCount from "../chat/DiffLineCount.svelte";
  import ProjectIcon from "../ui/ProjectIcon.svelte";

  /**
   * Hover card body for a project or worktree header in the desktop sidebar:
   * its name and working-tree diff stats, then the checked-out branch, then
   * the directory's path. The branch row is where host will go once
   * worktrees can live on remote machines.
   */
  interface Props {
    kind: "project" | "worktree";
    path: string;
    name: string;
    /** Custom project icon; projects without one get the folder icon. */
    iconDataUrl?: string;
  }

  let { kind, path, name, iconDataUrl }: Props = $props();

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
  const displayPath = $derived(shortenHomeDirectoryInText(path, $appState.homeDirectory));
  const clean = $derived(git?.isRepo === true && additions === 0 && deletions === 0);
</script>

<div class="text-psx-foreground-primary flex min-w-0 items-center gap-2">
  <span class="text-psx-foreground-secondary mr-1 inline-flex shrink-0" aria-hidden="true">
    {#if kind === "project"}
      <ProjectIcon dataUrl={iconDataUrl} />
    {:else}
      <Icon name="git-branch" size={14} />
    {/if}
  </span>
  <span class="min-w-0 truncate">{name}</span>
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

<div class="-mt-1 flex min-w-0 flex-col text-[12px]/[16px]">
  {#if branch}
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
