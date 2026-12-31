<script lang="ts">
  import { SvelteSet } from "svelte/reactivity";
  import Icon from "@camber/components/icon";
  import { getHostScope } from "../../hostScope";
  import {
    githubChecksCountLabel,
    type GitHubPRDetail,
    type GitHubPRStatus,
  } from "../../github/githubStatus";
  import TwoLineLabel, { type LabelIconStyle } from "../ui/TwoLineLabel.svelte";
  import { checkGroups, checkTiming, openedLabel, runLink } from "./workspacePullRequest";

  let { path, pr, iconStyle }: { path: string; pr: GitHubPRStatus; iconStyle?: LabelIconStyle } =
    $props();
  const { api, rpc } = getHostScope();
  const stateLabels = {
    open: "Open",
    draft: "Draft",
    merged: "Merged",
    closed: "Closed",
    none: "",
  };
  let expanded = $state(false);
  const collapsed = new SvelteSet<string>();
  let loaded = $state.raw<{ source: GitHubPRStatus; data: GitHubPRDetail }>();
  const detail = $derived(loaded?.data);
  let failed = $state(false);
  let retry = $state(0);

  // Older helpers only include PR metadata and check counts in detail.
  const hasChecks = $derived(pr.checks.total > 0 || pr.checks.status !== "none");
  const needsCounts = $derived(pr.checks.status !== "none" && !pr.checks.total);
  const shouldLoad = $derived(pr.additions === undefined || needsCounts || (expanded && hasChecks));
  const head = $derived(pr.headRefName ?? detail?.headRefName);
  const base = $derived(pr.baseRefName ?? detail?.baseRefName);
  const author = $derived(pr.author ?? detail?.author);
  const avatar = $derived(
    pr.authorAvatarUrl ||
      detail?.authorAvatarUrl ||
      (author && pr.url.startsWith("https://github.com/")
        ? `https://github.com/${encodeURIComponent(author)}.png?size=40`
        : undefined),
  );
  let failedAvatar = $state<string>();
  const additions = $derived(pr.additions ?? detail?.additions);
  const deletions = $derived(pr.deletions ?? detail?.deletions);
  const summary = $derived(loaded?.source === pr ? loaded.data : pr);
  const checks = $derived(summary.checks);
  const groups = $derived(checkGroups(detail?.checkRuns ?? []));
  const opened = $derived(openedLabel(pr.createdAt || detail?.createdAt));

  $effect(() => {
    if (!shouldLoad || loaded?.source === pr) return;
    void retry;
    const current = pr;
    let cancelled = false;
    failed = false;
    void api
      .camberGithubPrDetail({ path })
      .then(({ detail: result }) => {
        if (cancelled) return;
        if (!result || result.number !== current.number || result.url !== current.url) {
          failed = true;
          return;
        }
        loaded = { source: current, data: result };
      })
      .catch(() => {
        if (!cancelled) failed = true;
      });
    return () => {
      cancelled = true;
    };
  });
</script>

{#snippet stateBadge()}
  <span
    class="inline-flex h-5 shrink-0 items-center gap-1 rounded-full px-2 text-[11px] font-semibold text-white"
    class:bg-green-700={pr.state === "open"}
    class:bg-gray-600={pr.state === "draft"}
    class:bg-red-700={pr.state === "closed"}
    class:bg-purple-700={pr.state === "merged"}
  >
    <svg
      aria-hidden="true"
      width="13"
      height="13"
      viewBox="0 0 16 16"
      fill="none"
      stroke="currentColor"
      stroke-width="1.6"
      stroke-linecap="round"
      stroke-linejoin="round"
    >
      <circle cx="3.5" cy="3" r="1.8" />
      <path d="M3.5 5v6" />
      <circle cx="3.5" cy="13" r="1.8" />
      {#if pr.state === "merged"}
        <path d="M3.5 5c0 5 7 1 9 6" />
      {:else if pr.state === "closed"}
        <path d="m10 2 5 5m0-5-5 5m2.5 2v2" />
      {:else if pr.state === "draft"}
        <path stroke-dasharray=".6 3" d="M12.5 3v8" />
      {:else}
        <path d="M12.5 11V6a3 3 0 0 0-3-3H8m2-2L8 3l2 2" />
      {/if}
      <circle cx="12.5" cy="13" r="1.8" />
    </svg>
    {stateLabels[pr.state]}
  </span>
{/snippet}

{#snippet indicator(status: string)}
  <span class="flex size-4 shrink-0 items-center justify-center" aria-hidden="true">
    {#if status === "success"}
      <Icon name="checkmark" size={14} weight={1.6} class="text-[#1a7f37] dark:text-[#3fb950]" />
    {:else if status === "failure"}
      <Icon name="cross" size={15} weight={1.8} class="text-psx-error-foreground" />
    {:else if status === "pending"}
      <svg width="12" height="12" viewBox="0 0 12 12" fill="none">
        <circle
          class="running-check"
          cx="6"
          cy="6"
          r="5"
          pathLength="4"
          stroke="#d99a00"
          stroke-width="2"
          stroke-dasharray="3 1"
        />
      </svg>
    {:else if status === "queued"}
      <Icon name="clock" size={13} />
    {:else}
      <svg
        width="14"
        height="14"
        viewBox="0 0 16 16"
        fill="none"
        stroke="currentColor"
        stroke-width="1.4"
      >
        <circle cx="8" cy="8" r="6" />
        <path d="M4 12 12 4" />
      </svg>
    {/if}
  </span>
{/snippet}

<div>
  <div class="flex py-1.5">
    <TwoLineLabel {iconStyle}>
      {#snippet icon(size)}
        <Icon name="github" {size} />
      {/snippet}
      {#snippet primary()}
        <span class="flex items-baseline gap-1.5">
          <span class="shrink-0 font-medium">#{pr.number}</span>
          <button
            type="button"
            class="text-psx-foreground-primary enabled:hover:text-psx-link focus-visible:text-psx-link enabled:cursor-pointer! min-w-0 truncate text-left font-semibold focus-visible:underline enabled:hover:underline"
            title={pr.title}
            aria-label={`Open pull request #${pr.number} ${pr.title}`}
            disabled={!pr.url}
            onclick={() => rpc.openExternalURL(pr.url)}>{pr.title}</button
          >
        </span>
      {/snippet}
      {#snippet secondary()}
        <span class="mt-1 flex flex-wrap items-center gap-x-2 gap-y-1">
          {@render stateBadge()}
          {#if author || opened}
            <span class="inline-flex max-w-full items-center gap-1 whitespace-nowrap">
              {#if author}
                {#if avatar && avatar !== failedAvatar}
                  <img
                    class="size-4 shrink-0 rounded-full"
                    src={avatar}
                    alt=""
                    referrerpolicy="no-referrer"
                    onerror={() => (failedAvatar = avatar)}
                  />
                {/if}
                <span class="max-w-[15ch] truncate font-semibold" title={author}>{author}</span>
              {/if}
              {#if opened}
                <time datetime={pr.createdAt || detail?.createdAt}>{opened}</time>
              {/if}
            </span>
          {/if}
          {#if head && base}
            <span
              class="inline-flex min-w-0 max-w-max flex-[1_1_115px] items-center gap-1"
              title={`${base} ← ${head}`}
            >
              <span class="branch max-w-[45%] shrink-0">{base}</span>
              ←
              <span class="branch">{head}</span>
            </span>
          {/if}
          {#if additions !== undefined && deletions !== undefined}
            <span
              class="inline-flex shrink-0 gap-1 font-semibold tabular-nums"
              title="Pull request changes"
            >
              <span class="text-[#1a7f37] dark:text-[#3fb950]"
                >+{additions.toLocaleString("en-US")}</span
              >
              <span class="text-[#cf222e] dark:text-[#f85149]"
                >−{deletions.toLocaleString("en-US")}</span
              >
            </span>
          {/if}
          {#if hasChecks}
            <button
              type="button"
              class="hover:text-psx-foreground-primary inline-flex cursor-default items-center gap-1 tabular-nums hover:underline"
              aria-expanded={expanded}
              aria-label={githubChecksCountLabel(summary)}
              onclick={() => (expanded = !expanded)}
            >
              {@render indicator(checks.status)}
              {checks.total ? `${checks.passed}/${checks.total}` : "Checks"}
              <Icon
                name="chevron"
                size={11}
                class={expanded ? "" : "-rotate-90"}
                aria-hidden="true"
              />
            </button>
          {/if}
        </span>
      {/snippet}
    </TwoLineLabel>
  </div>

  {#if expanded && hasChecks}
    <div
      class="checks mt-1 max-h-[300px] overflow-y-auto rounded-md border px-4 py-2"
      role="region"
      aria-label="Pull request checks"
    >
      {#if failed}
        <div class="flex items-center justify-between px-3 py-2">
          Couldn’t load checks
          <button type="button" class="cursor-default hover:underline" onclick={() => retry++}
            >Retry</button
          >
        </div>
      {:else if !detail}
        <p role="status" class="px-3 py-2">Loading checks…</p>
      {:else}
        {#each groups as group (group.status)}
          {@const hidden = collapsed.has(group.status)}
          <section>
            <h3>
              <button
                type="button"
                class="hover:text-psx-foreground-primary flex h-[30px] items-center gap-1 text-[12px] font-medium"
                aria-expanded={!hidden}
                onclick={() =>
                  hidden ? collapsed.delete(group.status) : collapsed.add(group.status)}
              >
                {group.title}
                <Icon
                  name="chevron"
                  size={12}
                  weight={2.4}
                  class={hidden ? "-rotate-90" : ""}
                  aria-hidden="true"
                />
              </button>
            </h3>
            {#if !hidden}
              <ul>
                {#each group.runs as run}
                  {@const workflow = run.workflow ? run.workflow + " / " : ""}
                  {@const event = run.event ? " (" + run.event + ")" : ""}
                  {@const label = workflow + run.name + event}
                  {@const timing = checkTiming(run, group.status)}
                  <li class="flex">
                    <div
                      class="hover:bg-psx-menu-hover-background -mx-1.5 flex h-9 min-w-0 flex-1 items-center gap-1.5 rounded-md px-3"
                    >
                      {@render indicator(group.status)}
                      {#if run.appSlug === "github-actions" || run.workflow}
                        <span
                          class="flex size-5 shrink-0 items-center justify-center rounded-[5px] bg-black text-white"
                          aria-hidden="true"
                        >
                          <Icon name="github" size={17} />
                        </span>
                      {/if}
                      <a
                        href={runLink(run, pr.url)}
                        title={`${label} · ${timing}`}
                        aria-label={`Open check ${label}`}
                        class="text-psx-foreground-primary hover:text-psx-link focus-visible:text-psx-link cursor-pointer! *:cursor-pointer! min-w-0 truncate text-[13px] font-normal hover:underline focus-visible:underline"
                      >
                        <span class="workflow">{workflow}</span>{run.name}<span class="event"
                          >{event}</span
                        >
                      </a>
                      <Icon
                        name="arrow-up-right"
                        size={15}
                        class="-ml-1 shrink-0"
                        aria-hidden="true"
                      />
                      <span class="timing shrink-0 text-[12px]">{timing}</span>
                    </div>
                  </li>
                {/each}
              </ul>
            {/if}
          </section>
        {:else}
          <p class="px-3 py-2">No checks reported</p>
        {/each}
      {/if}
    </div>
  {/if}
</div>

<style>
  .branch {
    font-family: var(--font-mono, monospace);
    font-size: 11px;
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
    padding: 1px 5px;
    border-radius: 4px;
    color: light-dark(#0969da, #79c0ff);
    background: light-dark(#ddf4ff, #388bfd26);
  }

  .checks {
    container-type: inline-size;
    --rule: color-mix(in srgb, var(--psx-border) 95%, var(--psx-foreground-secondary));
    border-color: var(--rule);
  }
  .checks li + li {
    border-top: 1px solid var(--rule);
  }
  .timing {
    color: color-mix(in srgb, var(--psx-foreground-secondary) 75%, var(--psx-panel));
  }
  @container (width < 565px) {
    .event {
      display: none;
    }
  }
  @container (width < 455px) {
    .workflow {
      display: none;
    }
  }
  @container (width < 370px) {
    .timing {
      display: none;
    }
  }

  /* WebKit can freeze sibling transform animations inside the scrolling checks list. */
  @media (prefers-reduced-motion: no-preference) {
    .running-check {
      animation: check-running 1s linear infinite;
    }
  }
  @keyframes check-running {
    to {
      stroke-dashoffset: -4;
    }
  }
</style>
