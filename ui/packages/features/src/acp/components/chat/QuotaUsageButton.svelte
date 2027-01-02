<script lang="ts">
  import { createPopover, melt } from "@melt-ui/svelte";
  import Icon from "@camber/components/icon";
  import { onDestroy, tick, untrack } from "svelte";
  import { get } from "svelte/store";
  import { nativeProvider } from "../../nativeProviders";
  import { getAccountQuota } from "../../accountQuota";
  import { getOptionalACPConnectionPoolContext } from "../../connectionPoolContext";
  import { getPaneContext } from "./PaneProvider.svelte";
  import Gauge from "../ui/Gauge.svelte";
  import { supportsNativeMenus } from "./desktopContextMenu";
  import {
    closeDesktopQuotaPopover,
    showDesktopQuotaPopover,
    updateDesktopQuotaPopover,
    type DesktopQuotaPopoverContent,
  } from "./desktopQuotaPopover";
  import { getHostScope } from "../../hostScope";

  const { appState, rpc, api } = getHostScope();

  interface Props {
    agentServer: string;
    hasSession: boolean;
    turnActive: boolean;
  }

  let { agentServer, hasSession, turnActive }: Props = $props();
  const pane = getPaneContext();
  const connectionPool = getOptionalACPConnectionPoolContext();
  const gutter = 8;
  const buttonClass =
    "text-psx-foreground-secondary hover:bg-psx-chrome-hover focus-visible:outline-psx-focus flex size-[22px] shrink-0 items-center justify-center rounded-full focus-visible:outline-2";
  const usagePages: Partial<Record<string, string>> = {
    "claude-acp": "https://claude.ai/settings/usage",
    "codex-acp": "https://chatgpt.com/settings/usage?tab=overview",
  };
  const usagePage = $derived(usagePages[nativeProvider(agentServer)?.registryId ?? agentServer]);
  const quota = $derived(getAccountQuota(agentServer, connectionPool, api.camberAcpQuotaRead));

  const {
    elements: { trigger, content },
    states: { open },
  } = createPopover({
    positioning: { placement: "top-end", strategy: "fixed", gutter },
    openFocus: () => popover ?? null,
    closeFocus: () => button ?? null,
    onOpenChange: ({ next }) => {
      if (!next) htmlFallback = false;
      return next;
    },
  });

  let button = $state<HTMLButtonElement>();
  let popover = $state<HTMLDivElement>();
  const buckets = $derived($quota.buckets ?? []);
  const buttonTitle = $derived(
    !buckets.length && $quota.unavailable ? "Usage unavailable" : "Account usage",
  );
  type QuotaSnapshot = typeof $quota;
  const usageLinkLabel = $derived(formatUsageLinkLabel($quota.availableResets));
  const usageMessage = $derived(formatUsageMessage($quota));
  let htmlFallback = $state(false);
  let nativeOpen = $state.raw<{
    id: string;
    source: typeof quota;
    initial: QuotaSnapshot;
    page: string | undefined;
  }>();
  const useNative = $derived(supportsNativeMenus($appState.environment) && !htmlFallback);
  const isOpen = $derived(useNative ? Boolean(nativeOpen) : $open);
  let destroyed = false;
  onDestroy(() => {
    destroyed = true;
    if (nativeOpen) void closeDesktopQuotaPopover(nativeOpen.id, rpc).catch(() => {});
  });
  let wasTurnActive = false;
  const lowestRemaining = $derived(
    buckets.length ? remainingPercent(Math.max(...buckets.map((bucket) => bucket.usedPercent))) : 0,
  );
  const resetTimeFormat = new Intl.DateTimeFormat(undefined, {
    weekday: "short",
    hour: "numeric",
    minute: "2-digit",
  });
  const percentFormat = new Intl.NumberFormat(undefined, {
    style: "percent",
    maximumFractionDigits: 1,
  });

  $effect(() => {
    const turnEnded = wasTurnActive && !turnActive;
    wasTurnActive = turnActive;
    const accountQuota = quota;
    if (turnEnded && hasSession) untrack(() => accountQuota.refresh());
  });

  function refreshVisible(): void {
    if (pane.promptTarget && document.visibilityState === "visible") quota.refresh();
  }

  $effect(() => {
    quota;
    pane.promptTarget;
    untrack(refreshVisible);
  });

  $effect(() => {
    if ($open) untrack(() => quota.refresh());
  });

  $effect(() => {
    $quota;
    if (!$open) return;
    void tick().then(() => {
      // In WebKit the portal can retain its original position as the rows load.
      if (button && popover?.dataset.side === "top") {
        const top = button.getBoundingClientRect().top - popover.offsetHeight - gutter;
        popover.style.top = `${Math.max(gutter, top)}px`;
      }
    });
  });

  $effect(() => {
    const pending = nativeOpen;
    if (!pending || pending.source !== quota || $quota === pending.initial || $quota.loading)
      return;
    const content = nativeContent($quota, pending.page);
    void updateDesktopQuotaPopover(pending.id, content, rpc).catch(() => {
      // Presentation errors are handled by the open request.
    });
  });

  function htmlTrigger(node: HTMLButtonElement) {
    return trigger(node).destroy;
  }

  async function openNativePopover(): Promise<void> {
    const anchor = button;
    if (nativeOpen || !anchor?.isConnected) return;
    const source = quota;
    const page = usagePage;
    source.refresh();
    const initial = get(source);
    const id = crypto.randomUUID();
    nativeOpen = { id, source, initial, page };
    try {
      const { x, y, width, height } = anchor.getBoundingClientRect();
      const selected = await showDesktopQuotaPopover(
        {
          id,
          anchor: { x, y, width, height },
          content: nativeContent(initial, page),
        },
        rpc,
      );
      if (selected && page && !destroyed) void rpc.openExternalURL(page);
    } catch {
      if (destroyed || !anchor.isConnected) return;
      htmlFallback = true;
      await tick();
      if (!destroyed) open.set(true);
    } finally {
      nativeOpen = undefined;
    }
  }

  function nativeContent(
    snapshot: QuotaSnapshot,
    page: string | undefined,
  ): DesktopQuotaPopoverContent {
    return {
      buckets: (snapshot.buckets ?? []).map((bucket) => {
        const reset = formatReset(bucket.resetsAt);
        const remaining = remainingPercent(bucket.usedPercent);
        return {
          label: bucket.label,
          remainingPercent: remaining,
          valueLabel: `${percentFormat.format(remaining / 100)} remaining`,
          resetLabel: reset ? `Resets ${reset}` : undefined,
        };
      }),
      message: formatUsageMessage(snapshot),
      usageLinkLabel: page ? formatUsageLinkLabel(snapshot.availableResets) : undefined,
    };
  }

  function formatUsageLinkLabel(availableResets = 0): string {
    return availableResets > 0
      ? `${availableResets.toLocaleString()} ${availableResets === 1 ? "reset" : "resets"} available`
      : "Manage usage";
  }

  function formatUsageMessage(snapshot: QuotaSnapshot): string | undefined {
    if (!snapshot.buckets?.length) {
      return snapshot.loading ? "Loading usage…" : "Account usage is unavailable.";
    }
    return snapshot.unavailable
      ? `Couldn’t refresh usage.${snapshot.updatedAt !== undefined ? ` Updated ${new Date(snapshot.updatedAt).toLocaleString()}.` : ""}`
      : undefined;
  }

  function remainingPercent(usedPercent: number): number {
    return 100 - Math.max(0, Math.min(100, usedPercent));
  }

  function formatReset(reset: string | undefined): string | null {
    if (!reset) return null;
    const date = new Date(reset);
    return Number.isFinite(date.getTime()) ? resetTimeFormat.format(date) : null;
  }

  function openUsagePage(): void {
    if (!usagePage) return;
    open.set(false);
    void rpc.openExternalURL(usagePage);
  }
</script>

<svelte:window onfocus={refreshVisible} />
<svelte:document onvisibilitychange={refreshVisible} />

<button
  {...useNative
    ? { "aria-haspopup": "dialog", "aria-expanded": isOpen, onclick: openNativePopover }
    : $trigger}
  {@attach useNative ? undefined : htmlTrigger}
  bind:this={button}
  type="button"
  aria-label="Account usage"
  title={buttonTitle}
  data-testid="prompt-usage-button"
  class={buttonClass}
  class:bg-psx-chrome-hover={isOpen}
>
  <Gauge
    size={12}
    loading={$quota.loading && !buckets.length}
    usedTokens={lowestRemaining}
    totalTokens={100}
  />
</button>

{#if $open}
  <div
    use:melt={$content}
    bind:this={popover}
    role="dialog"
    aria-label="Account usage"
    class="menu-surface prompt-menu-surface outline-hidden z-50 flex max-h-[50vh] w-64 max-w-[calc(100vw-1rem)] cursor-default flex-col gap-3 overflow-y-auto p-3"
  >
    <h2 class="text-psx-foreground-primary text-xs font-medium">Account usage</h2>
    {#each buckets as bucket}
      {@const reset = formatReset(bucket.resetsAt)}
      {@const remaining = remainingPercent(bucket.usedPercent)}
      <div class="flex flex-col gap-1.5">
        <div class="flex items-baseline justify-between gap-2 text-xs">
          <span class="text-psx-foreground-primary">{bucket.label}</span>
          <span class="text-psx-foreground-secondary shrink-0 tabular-nums">
            {percentFormat.format(remaining / 100)} remaining
          </span>
        </div>
        <div
          role="progressbar"
          aria-label={bucket.label}
          aria-valuenow={remaining}
          aria-valuetext={`${percentFormat.format(remaining / 100)} remaining`}
          class="bg-psx-foreground-secondary/15 h-1 overflow-hidden rounded-full"
        >
          <div
            class="h-full rounded-full bg-[var(--psx-accent,#007aff)]"
            style:width={`${remaining}%`}
          ></div>
        </div>
        {#if reset}
          <span class="text-psx-foreground-secondary text-[11px]">Resets {reset}</span>
        {/if}
      </div>
    {:else}
      <p role="status" class="text-psx-foreground-secondary text-xs">
        {usageMessage}
      </p>
    {/each}
    {#if usageMessage && buckets.length > 0}
      <p role="status" class="text-psx-foreground-secondary text-xs">{usageMessage}</p>
    {/if}
    {#if usagePage}
      <div class="-mx-2 -mb-2">
        <div role="separator" class="menu-separator"></div>
        <button
          type="button"
          class="text-psx-foreground-primary hover:bg-psx-menu-hover-background focus-visible:bg-psx-menu-hover-background outline-hidden flex w-full items-center justify-between gap-2 rounded-md px-2 py-1.5 text-left"
          onclick={openUsagePage}
        >
          <span>{usageLinkLabel}</span>
          <Icon name="arrow-up-right" size={14} class="text-psx-icon shrink-0" aria-hidden="true" />
        </button>
      </div>
    {/if}
  </div>
{/if}
