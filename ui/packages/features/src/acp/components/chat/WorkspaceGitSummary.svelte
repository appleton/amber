<script lang="ts">
  import Icon from "@camber/components/icon";
  import type { GitStatusOutput } from "@camber/helperapi";
  import type { GitHubPRStatus } from "../../github/githubStatus";
  import WorkspacePullRequest from "./WorkspacePullRequest.svelte";
  import GitDiffStats from "./GitDiffStats.svelte";
  import type { LabelIconStyle } from "../ui/TwoLineLabel.svelte";

  let {
    path,
    git,
    pr,
    reviewDiff,
    iconStyle,
  }: {
    path: string;
    git?: GitStatusOutput;
    pr?: GitHubPRStatus;
    reviewDiff: () => void;
    iconStyle?: LabelIconStyle;
  } = $props();
  // The index and worktree can both contain changes to the same file.
  const files = $derived(
    git?.isRepo
      ? new Set([...git.staged, ...git.unstaged, ...git.untracked].map((file) => file.path)).size
      : 0,
  );
  const upstream = $derived(git?.isRepo && git.upstream && (git.ahead > 0 || git.behind > 0));
  const hasPR = $derived(pr && pr.state !== "none");
</script>

{#if hasPR || files || upstream}
  <div class="text-psx-foreground-secondary mt-5 flex flex-col gap-2 text-[13px]">
    {#if pr && hasPR}
      {#key JSON.stringify([path, pr.url, pr.number])}
        <WorkspacePullRequest {path} {pr} {iconStyle} />
      {/key}
    {/if}
    {#if git && (files || upstream)}
      <div class="flex flex-wrap items-center gap-x-5 gap-y-1">
        {#if files}
          <button
            type="button"
            class="hover:bg-psx-menu-hover-background -mx-2 flex cursor-default flex-wrap items-center gap-x-3 gap-y-1 rounded-md px-2 py-1"
            aria-label="Changes · Review Diff"
            title={`Review Diff · ${git.staged.length} staged · ${git.unstaged.length} unstaged · ${git.untracked.length} untracked`}
            onclick={reviewDiff}
          >
            <span class="text-psx-foreground-primary font-medium">Changes</span>
            <GitDiffStats
              {files}
              additions={git.additions}
              deletions={git.deletions}
              iconSize={16}
            />
          </button>
        {/if}
        {#if upstream}
          <span class="inline-flex items-center gap-2" title={git.upstream}>
            <Icon name="git-commit" size={16} aria-hidden="true" />
            {#if git.ahead}<span>{git.ahead} ahead</span>{/if}
            {#if git.behind}<span>{git.behind} behind</span>{/if}
          </span>
        {/if}
      </div>
    {/if}
  </div>
{/if}
