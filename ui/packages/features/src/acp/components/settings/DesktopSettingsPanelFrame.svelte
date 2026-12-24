<script lang="ts">
  import Icon, { type IconName } from "@camber/components/icon";
  import type { Snippet } from "svelte";
  import { desktopPanelCorners } from "../../desktopPanelCorners";
  import DesktopSettingsPane from "./DesktopSettingsPane.svelte";
  import { desktopUpdate } from "../../desktopUpdate";

  interface DesktopSettingsBreadcrumb {
    label: string;
    icon?: IconName;
    onClick?: () => void;
  }

  interface Props {
    title: string;
    subtitle?: string;
    // Leading label rendered before the breadcrumbs (defaults to "Settings").
    // Standalone panels such as Connectors pass their own root label.
    rootLabel?: string;
    breadcrumbs?: readonly DesktopSettingsBreadcrumb[];
    trailingBreadcrumb?: Snippet;
    // Only standalone panels (Connectors) can collapse the sidebar; settings
    // sections pin it open and leave this undefined. When defined, the header
    // reserves room for the macOS traffic lights while the sidebar is
    // collapsed, mirroring the chat tab bar's spacer.
    sidebarCollapsed?: boolean;
    headerActions?: Snippet;
    children?: Snippet;
  }

  let {
    title,
    rootLabel = "Settings",
    breadcrumbs,
    trailingBreadcrumb,
    sidebarCollapsed,
    headerActions,
    children,
  }: Props = $props();
  let headerBreadcrumbs = $derived(breadcrumbs ?? [{ label: title }]);
</script>

<section
  class="desktop-settings-panel text-psx-foreground-primary"
  style:--desktop-settings-bottom-right-radius={$desktopPanelCorners.bottomRight === undefined
    ? undefined
    : `${$desktopPanelCorners.bottomRight}px`}
  style:--desktop-settings-bottom-left-radius={sidebarCollapsed &&
  $desktopPanelCorners.bottomLeft !== undefined
    ? `${$desktopPanelCorners.bottomLeft}px`
    : undefined}
>
  <div class="desktop-settings-top-drag-region" data-tauri-drag-region="deep"></div>
  <div class="desktop-settings-frame">
    <div class="desktop-settings-header" data-tauri-drag-region="deep">
      {#if sidebarCollapsed !== undefined}
        <div
          class={[
            "desktop-settings-traffic-light-spacer",
            sidebarCollapsed ? "" : "desktop-settings-traffic-light-spacer--hidden",
            sidebarCollapsed && ($desktopUpdate.available || $desktopUpdate.downloading)
              ? "desktop-settings-traffic-light-spacer--with-update"
              : "",
          ]}
          data-tauri-drag-region="deep"
          aria-hidden="true"
        ></div>
      {/if}
      <div class="flex w-full min-w-0 items-center gap-2 text-sm/[20px]">
        <h1 class="text-psx-foreground-primary truncate px-0.5 font-medium">{rootLabel}</h1>
        {#each headerBreadcrumbs as crumb (crumb.label)}
          <span class="text-psx-foreground-tertiary" aria-hidden="true">→</span>
          {#if crumb.onClick}
            <button
              type="button"
              data-tauri-drag-region="false"
              class="text-psx-foreground-primary outline-hidden hover:bg-psx-menu-hover-background focus-visible:outline-psx-focus flex min-w-0 items-center gap-1 rounded-[5px] px-1 py-0.5 focus-visible:outline-2"
              onclick={crumb.onClick}
            >
              {#if crumb.icon}
                <Icon name={crumb.icon} size={14} class="shrink-0" aria-hidden="true" />
              {/if}
              <span class="min-w-0 truncate">{crumb.label}</span>
            </button>
          {:else}
            <span
              class="text-psx-foreground-secondary flex min-w-0 items-center gap-1 truncate rounded-[5px] px-0.5 py-0.5"
            >
              {#if crumb.icon}
                <Icon name={crumb.icon} size={14} class="shrink-0" aria-hidden="true" />
              {/if}
              <span class="min-w-0 truncate">{crumb.label}</span>
            </span>
          {/if}
        {/each}
        {#if trailingBreadcrumb}
          <span class="text-psx-foreground-tertiary" aria-hidden="true">→</span>
          <div class="flex min-w-0 items-center" data-tauri-drag-region="false">
            {@render trailingBreadcrumb()}
          </div>
        {/if}
        {#if headerActions}
          <div class="ml-auto flex min-w-0 items-center gap-2" data-tauri-drag-region="false">
            {@render headerActions()}
          </div>
        {/if}
      </div>
    </div>
    <DesktopSettingsPane>{@render children?.()}</DesktopSettingsPane>
  </div>
</section>

<style lang="postcss">
  .desktop-settings-panel {
    --desktop-splits-tab-top-margin: 6px;
    --desktop-splits-shadow-gutter: 6px;
    --desktop-splits-panel-top-inset: max(
      0px,
      calc(var(--desktop-splits-tab-top-margin) - var(--desktop-splits-shadow-gutter))
    );
    --desktop-splits-panel-inset: max(
      0px,
      calc(var(--desktop-main-panel-inset, 8px) - var(--desktop-splits-shadow-gutter))
    );
    --desktop-splits-panel-sidebar-gap: max(
      0px,
      calc(var(--desktop-main-panel-sidebar-gap, 8px) - var(--desktop-splits-shadow-gutter))
    );

    position: relative;
    z-index: 10;
    box-sizing: border-box;
    padding: var(--desktop-splits-panel-top-inset) var(--desktop-splits-panel-inset)
      var(--desktop-splits-panel-inset) var(--desktop-splits-panel-sidebar-gap);
    min-width: 0;
    height: 100%;
    min-height: 0;
    align-self: stretch;
    flex: 1 1 0;
    /* The sidebar scroll track sits under the transparent shadow gutter. */
    pointer-events: none;
  }

  .desktop-settings-top-drag-region,
  .desktop-settings-frame > :global(*) {
    pointer-events: auto;
  }

  .desktop-settings-top-drag-region {
    position: absolute;
    top: 0;
    right: 0;
    left: 0;
    z-index: 1;
    height: var(--desktop-splits-tab-top-margin);
  }

  .desktop-settings-frame {
    border-radius: var(--desktop-main-panel-radius, 10px);
    border-bottom-right-radius: var(
      --desktop-settings-bottom-right-radius,
      var(--desktop-main-panel-radius, 10px)
    );
    border-bottom-left-radius: var(
      --desktop-settings-bottom-left-radius,
      var(--desktop-main-panel-radius, 10px)
    );
  }

  .desktop-settings-frame {
    display: flex;
    box-sizing: border-box;
    width: 100%;
    height: 100%;
    min-width: 0;
    min-height: 0;
    flex-direction: column;
    overflow: visible;
    padding-block: var(--desktop-splits-shadow-gutter);
    background: var(--psx-panel);
  }

  .desktop-settings-header {
    display: flex;
    box-sizing: border-box;
    height: 34px;
    min-height: 34px;
    align-items: center;
    margin-inline: var(--desktop-splits-shadow-gutter);
    padding: 0 16px;
  }

  /* Mirrors .desktop-tab-bar-traffic-light-spacer in DesktopSplitsPane. */
  .desktop-settings-traffic-light-spacer {
    width: calc(var(--desktop-window-controls-space, 88px) + 24px);
    min-width: calc(var(--desktop-window-controls-space, 88px) + 24px);
    height: 100%;
    flex: 0 0 auto;
    transition:
      width 180ms cubic-bezier(0.2, 0, 0, 1),
      min-width 180ms cubic-bezier(0.2, 0, 0, 1);
  }

  .desktop-settings-traffic-light-spacer--hidden {
    width: 0;
    min-width: 0;
  }

  @media (prefers-reduced-motion: reduce) {
    .desktop-settings-traffic-light-spacer {
      transition: none;
    }
  }

  /* Keep the header clear of the collapsed sidebar update controls. */
  .desktop-settings-traffic-light-spacer--with-update {
    width: calc(var(--desktop-window-controls-space, 88px) + 24px + 200px);
    min-width: calc(var(--desktop-window-controls-space, 88px) + 24px + 200px);
  }

  :global(body.desktop-window-fullscreen) .desktop-settings-traffic-light-spacer {
    width: calc(var(--desktop-fullscreen-sidebar-icon-offset, 5px) + 22px + 4px);
    min-width: calc(var(--desktop-fullscreen-sidebar-icon-offset, 5px) + 22px + 4px);
  }

  :global(body.desktop-window-fullscreen) .desktop-settings-traffic-light-spacer--with-update {
    width: calc(var(--desktop-fullscreen-sidebar-icon-offset, 5px) + 22px + 4px + 200px);
    min-width: calc(var(--desktop-fullscreen-sidebar-icon-offset, 5px) + 22px + 4px + 200px);
  }

  :global(body.desktop-window-fullscreen) .desktop-settings-traffic-light-spacer--hidden {
    width: 0;
    min-width: 0;
  }
</style>
