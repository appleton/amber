<script lang="ts">
  import type { Snippet } from "svelte";

  interface Props {
    view: "main" | "settings";
    main?: Snippet;
    settings?: Snippet;
  }

  let { view, main, settings }: Props = $props();
</script>

<div class="desktop-sidebar-view-slider">
  <!-- Keep the transform inline on the track. WKWebView can skip transitions
       when an attribute change only makes a stylesheet selector re-match. -->
  <div
    class="desktop-sidebar-view-track"
    data-view={view}
    style:transform={view === "settings" ? "translateX(-100%)" : "translateX(0)"}
  >
    <div
      class="desktop-sidebar-view"
      aria-hidden={view === "main" ? undefined : "true"}
      inert={view !== "main"}
    >
      {@render main?.()}
    </div>
    <div
      class="desktop-sidebar-view"
      aria-hidden={view === "settings" ? undefined : "true"}
      inert={view !== "settings"}
    >
      {@render settings?.()}
    </div>
  </div>
</div>

<style lang="postcss">
  .desktop-sidebar-view-slider {
    /* Slide the gutters with each view so a pinned header can't peek into Settings. */
    margin-left: calc(-1 * var(--sidebar-leading-inset));
    width: calc(100% + var(--sidebar-leading-inset) + var(--sidebar-trailing-inset));
    height: 100%;
    min-width: 0;
    min-height: 0;
    overflow: hidden;
  }

  .desktop-sidebar-view-track {
    display: flex;
    width: 100%;
    height: 100%;
    min-width: 0;
    min-height: 0;
    transition: transform 170ms cubic-bezier(0.2, 0, 0, 1);
    will-change: transform;
  }

  .desktop-sidebar-view {
    --sidebar-content-start: calc(var(--sidebar-leading-inset) + 1px);
    --sidebar-content-end: calc(var(--sidebar-trailing-inset) + 1px);
    display: flex;
    padding-inline: var(--sidebar-content-start) var(--sidebar-content-end);
    width: 100%;
    min-width: 0;
    min-height: 0;
    flex: 0 0 100%;
    flex-direction: column;
  }
</style>
