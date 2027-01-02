<script lang="ts">
  import Icon from "@camber/components/icon";
  import {
    githubDotColorClass,
    githubStatusCategory,
    githubStatusSummary,
    type GitHubColorMode,
    type GitHubPRStatus,
  } from "../../github/githubStatus";

  let { status, colorMode }: { status?: GitHubPRStatus; colorMode?: GitHubColorMode } = $props();
  const dot = $derived(githubDotColorClass(githubStatusCategory(status, colorMode)));
</script>

<span class="relative inline-flex size-4 shrink-0 items-center justify-center">
  <Icon name="git-branch" size={14} />
  {#if dot}
    <span
      role="img"
      aria-label={githubStatusSummary(status)}
      class={["ring-psx-panel absolute -right-px bottom-0 size-1.5 rounded-full ring-[1.5px]", dot]}
    ></span>
  {/if}
</span>
