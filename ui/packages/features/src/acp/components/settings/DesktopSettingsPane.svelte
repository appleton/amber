<script lang="ts">
  import type { Snippet } from "svelte";

  let { children }: { children?: Snippet } = $props();
  let hasPaneTopOverflow = $state(false);
  let hasPaneBottomOverflow = $state(false);

  function updatePaneOverflow(element: HTMLDivElement): void {
    const nextTopOverflow = element.scrollTop > 1;
    const nextBottomOverflow = element.scrollHeight - element.scrollTop - element.clientHeight > 1;
    if (hasPaneTopOverflow !== nextTopOverflow) hasPaneTopOverflow = nextTopOverflow;
    if (hasPaneBottomOverflow !== nextBottomOverflow) {
      hasPaneBottomOverflow = nextBottomOverflow;
    }
  }

  // Install observers as a node action so overflow-state DOM updates cannot
  // invalidate their own lifecycle and repeatedly recreate the observers.
  function observePaneOverflow(element: HTMLDivElement) {
    updatePaneOverflow(element);

    let animationFrame: number | undefined;
    const scheduleOverflowUpdate = () => {
      if (animationFrame !== undefined) return;
      animationFrame = requestAnimationFrame(() => {
        animationFrame = undefined;
        updatePaneOverflow(element);
      });
    };
    const resizeObserver = new ResizeObserver(scheduleOverflowUpdate);
    resizeObserver.observe(element);
    let observedContent = element.firstElementChild;
    if (observedContent) resizeObserver.observe(observedContent);

    const mutationObserver = new MutationObserver(() => {
      const nextContent = element.firstElementChild;
      if (nextContent !== observedContent) {
        if (observedContent) resizeObserver.unobserve(observedContent);
        observedContent = nextContent;
        if (observedContent) resizeObserver.observe(observedContent);
      }
      scheduleOverflowUpdate();
    });
    // Content and text changes can affect scroll height. Attribute changes are
    // deliberately excluded: this pane writes its own overflow data attributes,
    // and observing those writes creates a render-observer feedback cycle.
    mutationObserver.observe(element, { childList: true, subtree: true, characterData: true });

    return {
      destroy() {
        if (animationFrame !== undefined) cancelAnimationFrame(animationFrame);
        resizeObserver.disconnect();
        mutationObserver.disconnect();
      },
    };
  }
</script>

<div
  use:observePaneOverflow
  class="desktop-settings-pane"
  data-overflow-top={hasPaneTopOverflow}
  data-overflow-bottom={hasPaneBottomOverflow}
  onscroll={(event) => updatePaneOverflow(event.currentTarget)}
>
  {@render children?.()}
</div>

<style lang="postcss">
  :global(.vscode-dark) .desktop-settings-pane {
    --desktop-splits-pane-shadow: 0 4px 12px rgba(0, 0, 0, 0.1), 0 1px 6px rgba(0, 0, 0, 0.2);
  }

  .desktop-settings-pane {
    border-radius: var(--desktop-main-panel-radius, 10px);
    border-bottom-right-radius: var(
      --desktop-settings-bottom-right-radius,
      var(--desktop-main-panel-radius, 10px)
    );
    border-bottom-left-radius: var(
      --desktop-settings-bottom-left-radius,
      var(--desktop-main-panel-radius, 10px)
    );
    --settings-section-stack-inline-padding: 0px;
    /* Keep the settings card's soft, layered lift aligned with the chat pane. */
    --desktop-splits-pane-shadow:
      0 4px 12px rgba(0, 0, 0, 0.05), 0 1px 6px rgba(0, 0, 0, 0.025),
      0 0.5px 2px rgba(0, 0, 0, 0.05);
    --desktop-settings-overflow-fade-height: 28px;
    --desktop-settings-overflow-mask-top: #000;
    --desktop-settings-overflow-mask-bottom: #000;

    box-sizing: border-box;
    min-width: 0;
    min-height: 0;
    flex: 1 1 0;
    padding-inline: var(--desktop-splits-shadow-gutter, 6px);
    overflow-x: hidden;
    overflow-y: auto;
    -webkit-mask-image: linear-gradient(
      to bottom,
      var(--desktop-settings-overflow-mask-top) 0,
      #000 var(--desktop-settings-overflow-fade-height),
      #000 calc(100% - var(--desktop-settings-overflow-fade-height)),
      var(--desktop-settings-overflow-mask-bottom) 100%
    );
    mask-image: linear-gradient(
      to bottom,
      var(--desktop-settings-overflow-mask-top) 0,
      #000 var(--desktop-settings-overflow-fade-height),
      #000 calc(100% - var(--desktop-settings-overflow-fade-height)),
      var(--desktop-settings-overflow-mask-bottom) 100%
    );
    -webkit-mask-mode: alpha;
    mask-mode: alpha;
    scrollbar-gutter: stable;
  }

  .desktop-settings-pane[data-overflow-top="true"] {
    --desktop-settings-overflow-mask-top: transparent;
  }

  .desktop-settings-pane[data-overflow-bottom="true"] {
    --desktop-settings-overflow-mask-bottom: transparent;
  }

  /* The child webview supplies this same scrolling surface inside these bounds. */
  .desktop-settings-pane:has(> :global([data-remote-conversation-pane])) {
    padding-inline: 0;
    overflow: hidden;
    scrollbar-gutter: auto;
  }
</style>
