<script lang="ts">
  import Kbd from "@camber/components/kbd";
  import { MarkdownBlock } from "@camber/components/markdown";
  import type { Snippet } from "svelte";
  import { desktopUpdate } from "../../desktopUpdate";
  import Gauge from "../ui/Gauge.svelte";
  import Tooltip from "../ui/Tooltip.svelte";
  import SidebarIconButton from "./SidebarIconButton.svelte";

  interface Props {
    collapsed: boolean;
    width: number;
    minWidth: number;
    maxWidth: number;
    resizing?: boolean;
    showCollapsedActions?: boolean;
    collapseDisabled?: boolean;
    ariaLabel: string;
    toggleTitle: string;
    toggleShortcutHint?: string;
    onCollapsedChange: (collapsed: boolean) => void;
    onResizeStart?: (event: MouseEvent) => void;
    onResizeKeydown?: (event: KeyboardEvent) => void;
    children?: Snippet<[Snippet<[boolean]>]>;
  }

  let {
    collapsed,
    width,
    minWidth,
    maxWidth,
    resizing = false,
    showCollapsedActions = false,
    collapseDisabled = false,
    ariaLabel,
    toggleTitle,
    toggleShortcutHint,
    onCollapsedChange,
    onResizeStart,
    onResizeKeydown,
    children,
  }: Props = $props();

  let toggleDisabled = $derived(collapseDisabled && !collapsed);
  let toggleTooltip = $derived(
    toggleDisabled ? "Cannot hide sidebar while showing settings" : toggleTitle,
  );

  let updateTooltip = $derived.by(() => {
    if (!$desktopUpdate.available) return "";
    if (!$desktopUpdate.readyToRestart) return "Download the update";
    return $desktopUpdate.version
      ? `Restart to update Amber to ${$desktopUpdate.version}`
      : "Restart to finish updating Amber";
  });
  let updateNotes = $derived(
    $desktopUpdate.available && !$desktopUpdate.applying && !$desktopUpdate.waitingForIdle
      ? $desktopUpdate.notes
      : undefined,
  );
  let notesOpen = $state(false);
  let updateCluster = $state<HTMLDivElement>();
  let notesPanel = $state<HTMLDivElement>();

  let downloadPercent = $derived(
    !$desktopUpdate.available && $desktopUpdate.progress !== undefined
      ? Math.round(Math.min(1, Math.max(0, $desktopUpdate.progress)) * 100)
      : undefined,
  );

  $effect(() => {
    if (!updateNotes || !updateCluster) notesOpen = false;
  });

  function onChangelog() {
    if (!$desktopUpdate.available) return;
    if (updateNotes) {
      notesOpen = !notesOpen;
    } else {
      void $desktopUpdate.openChangelog().catch((error) => {
        console.error("failed to open desktop changelog", error);
      });
    }
  }

  function closeNotesOnOutsidePointerDown(event: PointerEvent) {
    if (!notesOpen || !updateCluster || updateCluster.contains(event.target as Node)) return;
    notesOpen = false;
  }

  function closeNotesOnEscape(event: KeyboardEvent) {
    if (event.key === "Escape") notesOpen = false;
  }
</script>

<svelte:window onpointerdown={closeNotesOnOutsidePointerDown} onkeydown={closeNotesOnEscape} />

<aside
  class={[
    "desktop-sidebar-panel text-psx-foreground-primary relative z-20 shrink-0 select-none",
    collapsed ? "" : "desktop-sidebar-panel--visible",
    resizing ? "desktop-sidebar-panel--resizing" : "",
  ]}
  style:--desktop-sidebar-width={`${width}px`}
  aria-label={ariaLabel}
>
  {#if !collapsed || showCollapsedActions}
    <div class="desktop-sidebar-toggle-button flex items-center gap-1">
      <SidebarIconButton
        icon={collapsed ? "sidebar-left-closed" : "sidebar-left-open"}
        label={collapsed ? "Show sidebar" : "Hide sidebar"}
        size={16}
        buttonSize="size-[22px]"
        dragRegion
        title={toggleTooltip}
        disabled={toggleDisabled}
        onclick={() => onCollapsedChange(!collapsed)}
      />
      {#if !collapsed && toggleShortcutHint}
        <Kbd label={toggleShortcutHint} class="shrink-0" aria-hidden="true" />
      {/if}
    </div>
  {/if}

  {#if collapsed}
    {@render updateControls(true)}
  {/if}

  <div
    role="slider"
    aria-label="Resize conversations sidebar"
    aria-orientation="vertical"
    aria-valuemin={minWidth}
    aria-valuemax={maxWidth}
    aria-valuenow={width}
    aria-hidden={collapsed ? "true" : undefined}
    tabindex={collapsed ? -1 : 0}
    data-tauri-drag-region="false"
    class={[
      "desktop-sidebar-resize-handle outline-hidden focus-visible:outline-psx-focus absolute inset-y-0 z-40 w-2 cursor-col-resize border-0 bg-transparent p-0 focus-visible:outline-2",
      "before:absolute before:left-1/2 before:-translate-x-1/2 before:rounded-full before:bg-transparent before:transition-colors",
      resizing ? "before:bg-psx-focus" : "",
    ]}
    onmousedown={(event) => onResizeStart?.(event)}
    onkeydown={(event) => onResizeKeydown?.(event)}
  ></div>

  <div class="desktop-sidebar-clip" aria-hidden={collapsed ? "true" : undefined} inert={collapsed}>
    <div class="desktop-sidebar-content">
      {@render children?.(updateControls)}
    </div>
  </div>
</aside>

{#snippet updateControls(inTitlebar: boolean)}
  {#if ($desktopUpdate.available || $desktopUpdate.downloading) && inTitlebar === collapsed}
    <div
      bind:this={updateCluster}
      class={[
        "relative z-50 flex shrink-0 items-center gap-1",
        inTitlebar ? "desktop-update-cluster--collapsed" : "pl-2",
      ]}
      data-tauri-drag-region="false"
    >
      {#if $desktopUpdate.available && !$desktopUpdate.applying}
        {#if $desktopUpdate.waitingForIdle}
          <Tooltip text="Waiting for conversations to settle" gutter={6}>
            <span
              class="text-psx-foreground-secondary inline-flex h-[22px] items-center whitespace-nowrap text-[11px]"
              role="status"
            >
              Restart Pending…
            </span>
          </Tooltip>
        {:else}
          <button
            type="button"
            class="bg-psx-vibrant/10 text-psx-vibrant hover:bg-psx-vibrant/20 focus-visible:outline-psx-focus outline-hidden inline-flex h-[22px] items-center whitespace-nowrap rounded-full px-1.5 text-[10px] font-medium leading-none transition-colors focus-visible:outline-2"
            title={updateTooltip}
            data-testid="app-update-action"
            aria-live="polite"
            onclick={$desktopUpdate.apply}
          >
            {$desktopUpdate.readyToRestart ? "Restart to Update…" : "Update available"}
          </button>
          <button
            type="button"
            class="text-psx-foreground-secondary hover:text-psx-foreground-primary focus-visible:outline-psx-focus outline-hidden inline-flex h-[22px] shrink-0 items-center rounded px-0.5 text-[10px] transition-colors hover:underline focus-visible:outline-2"
            aria-haspopup={updateNotes ? "dialog" : undefined}
            aria-expanded={updateNotes ? notesOpen : undefined}
            data-testid="app-update-notes-toggle"
            onclick={onChangelog}
          >
            Changelog
          </button>
          {#if notesOpen && updateNotes}
            <div
              bind:this={notesPanel}
              class="desktop-update-notes menu-surface text-psx-foreground-primary"
              role="dialog"
              aria-label={`What's new in ${$desktopUpdate.version}`}
              data-testid="app-update-notes"
            >
              <MarkdownBlock content={updateNotes} scrollElement={notesPanel} />
            </div>
          {/if}
        {/if}
      {:else}
        {@const restarting = $desktopUpdate.available}
        <div
          class="text-psx-foreground-secondary flex h-[22px] items-center gap-1.5 whitespace-nowrap text-[11px]"
          role="progressbar"
          aria-label={restarting ? "Restarting Amber" : "Downloading update"}
          aria-valuenow={downloadPercent}
        >
          <Tooltip text={downloadPercent === undefined ? null : `${downloadPercent}%`} gutter={6}>
            <span
              class={[
                "text-psx-vibrant shrink-0",
                downloadPercent === undefined && "motion-safe:animate-spin",
              ]}
              aria-hidden="true"
            >
              <Gauge size={12} usedTokens={downloadPercent ?? 25} totalTokens={100} />
            </span>
          </Tooltip>
          {restarting ? "Restarting…" : "Downloading…"}
        </div>
      {/if}
    </div>
  {/if}
{/snippet}

<style lang="postcss">
  .desktop-sidebar-panel {
    width: 0;
    margin: 0 0
      var(
        --desktop-sidebar-compensated-inset,
        calc(var(--desktop-main-panel-inset, 8px) - 0.375rem)
      )
      0;
    min-width: 0;
    align-self: stretch;
    overflow: visible;
    /* width/margin are layout properties, so will-change buys nothing here
       (they can never be composited) and only pins extra layer memory. */
    transition:
      width 140ms cubic-bezier(0.2, 0, 0, 1),
      margin-left 140ms cubic-bezier(0.2, 0, 0, 1);
  }

  .desktop-sidebar-panel--visible {
    width: var(--desktop-sidebar-width);
    margin-left: var(
      --desktop-sidebar-compensated-inset,
      calc(var(--desktop-main-panel-inset, 8px) - 0.375rem)
    );
  }

  .desktop-sidebar-panel--resizing {
    transition: none;
  }

  @media (prefers-reduced-motion: reduce) {
    .desktop-sidebar-panel {
      transition: none;
    }
  }

  .desktop-sidebar-toggle-button {
    position: fixed;
    top: var(--desktop-title-bar-control-top, 12px);
    left: calc(
      var(
          --desktop-sidebar-compensated-inset,
          calc(var(--desktop-main-panel-inset, 8px) - 0.375rem)
        ) +
        var(--desktop-window-controls-space, 88px)
    );
    z-index: 50;
    pointer-events: auto;
  }

  :global(body.desktop-window-fullscreen) .desktop-sidebar-toggle-button {
    left: calc(
      var(
          --desktop-sidebar-compensated-inset,
          calc(var(--desktop-main-panel-inset, 8px) - 0.375rem)
        ) +
        0.375rem + var(--desktop-fullscreen-sidebar-icon-offset, 5px)
    );
  }

  .desktop-update-cluster--collapsed {
    position: fixed;
    top: var(--desktop-title-bar-control-top, 12px);
    left: calc(
      var(
          --desktop-sidebar-compensated-inset,
          calc(var(--desktop-main-panel-inset, 8px) - 0.375rem)
        ) +
        var(--desktop-window-controls-space, 88px) + 34px
    );
  }

  .desktop-update-notes {
    position: absolute;
    bottom: calc(100% + 6px);
    left: 0;
    width: min(320px, calc(var(--desktop-sidebar-width) - 12px));
    max-height: min(420px, 60vh);
    overflow-y: auto;
    padding: 10px 14px;
    font-size: 12px;
    line-height: 1.5;
    user-select: text;
  }

  .desktop-update-cluster--collapsed .desktop-update-notes {
    top: calc(100% + 6px);
    bottom: auto;
  }

  .desktop-sidebar-clip {
    /* Wider than the panel: the conversation list scroller extends 4px into
       the sidebar→panel gap so the OS scrollbar paints beside the rows
       (DesktopSideBar's .desktop-sidebar-scroll), and the clip runs another
       4px past that so the thumb's anti-aliased edge isn't shaved at a flush
       clip boundary. The overhang band only ever contains the scrollbar, and
       while collapsed the clip's leftmost 8px show nothing but the list's
       leading padding, so the collapse animation is unaffected. */
    width: calc(100% + 8px);
    height: 100%;
    min-width: 0;
    min-height: 0;
    overflow: hidden;
    pointer-events: none;
  }

  .desktop-sidebar-panel--visible .desktop-sidebar-clip {
    pointer-events: auto;
  }

  .desktop-sidebar-content {
    position: relative;
    display: flex;
    flex-direction: column;
    width: var(--desktop-sidebar-width);
    min-width: var(--desktop-sidebar-width);
    height: 100%;
    min-height: 0;
    opacity: 1;
    transform: translateX(0);
    transition: none;
  }

  /* While collapsed, skip the sidebar's whole subtree in layout/paint. The
     panel animates to width 0 but the fixed-width content inside otherwise
     keeps relayouting on every frame of any panel/divider animation.
     content-visibility transitions as discrete: with allow-discrete the
     content stays rendered for the whole collapse slide and flips to hidden
     only at the end, so the animation is visually unchanged. */
  @supports (transition-behavior: allow-discrete) {
    .desktop-sidebar-panel:not(.desktop-sidebar-panel--visible) .desktop-sidebar-content {
      content-visibility: hidden;
    }

    .desktop-sidebar-content {
      transition: content-visibility 140ms allow-discrete;
    }
  }

  .desktop-sidebar-resize-handle {
    /* 4px further out than the gap's centre: the conversation list's OS
       scrollbar paints in the inner half of the gap, and the handle would
       otherwise sit on top of the thumb and steal its pointer events. The
       outer overhang lies over the main panel's inert padding. */
    right: calc(-0.5 * var(--desktop-main-panel-sidebar-gap, 8px) - 0.25rem - 4px);
    opacity: 0;
    pointer-events: none;
  }

  .desktop-sidebar-panel--visible .desktop-sidebar-resize-handle {
    opacity: 1;
    pointer-events: auto;
  }

  .desktop-sidebar-resize-handle::before {
    width: 1px;
    inset-block: 8px;
    mask-image: linear-gradient(
      to bottom,
      transparent,
      #000 40px,
      #000 calc(100% - 40px),
      transparent
    );
  }

  /* Only the top-left pane has the traffic-light spacer. When its first tab
     is inactive, the panel edge starts below the tab strip. Keep the full
     resize target and shorten just the highlight. */
  :global(
      .desktop-app-surface:has(
        .desktop-tab-bar-traffic-light-spacer
          ~ .splits-tabs-frame
          [data-splits-tab-index="0"][aria-selected="false"]
      )
    )
    .desktop-sidebar-resize-handle::before {
    inset-block-start: 40px; /* 6px top margin + 34px tab bar */
  }

  .desktop-sidebar-resize-handle:hover::before,
  .desktop-sidebar-resize-handle:focus-visible::before {
    background: var(--psx-focus);
  }

  /* Keep the desktop sidebar on the native arrow cursor, including drag,
     hover, active, and disabled states supplied by nested controls. */
  .desktop-sidebar-panel,
  .desktop-sidebar-panel :global(*) {
    cursor: default !important;
  }

  /* Except the resize handle — and while a drag is in flight, the whole
     panel — which must win over the arrow-cursor blanket above (both are
     !important, so specificity decides). */
  .desktop-sidebar-panel .desktop-sidebar-resize-handle,
  :global(body.desktop-sidebar-resizing) .desktop-sidebar-panel,
  :global(body.desktop-sidebar-resizing) .desktop-sidebar-panel :global(*) {
    cursor: col-resize !important;
  }
</style>
