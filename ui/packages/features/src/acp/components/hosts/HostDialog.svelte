<script lang="ts">
  import { modalBackdrop, modalPanel } from "@camber/components";
  import Icon from "@camber/components/icon";
  import type { Snippet } from "svelte";
  import { onMount, tick } from "svelte";
  import type { Attachment } from "svelte/attachments";

  // A modal over the whole app window for editing or adding a host. Portaled
  // to <body> so it is not clipped by the settings pane; the delete
  // confirmation (z-[110]) can still open on top of it.
  interface Props {
    title: string;
    onClose: () => void;
    /**
     * Close when the dimmed background is clicked. Off for dialogs running
     * long work, where a stray click (e.g. trying to move the window) would
     * otherwise cancel it.
     */
    dismissOnBackdrop?: boolean;
    /** Drawn before the title, e.g. the host's app icon. */
    icon?: Snippet;
    children: Snippet;
  }

  let { title, onClose, dismissOnBackdrop = true, icon, children }: Props = $props();

  const titleId = $props.id();
  let dialog = $state<HTMLDivElement>();

  const portalToBody: Attachment = (element) => {
    document.body.appendChild(element);
    return () => element.remove();
  };

  // Only the topmost modal answers Escape, so dismissing the delete
  // confirmation does not also close this dialog.
  function isTopmost() {
    const modals = document.querySelectorAll('[aria-modal="true"]');
    return modals[modals.length - 1] === dialog;
  }

  onMount(() => {
    void tick().then(() => {
      const first =
        dialog?.querySelector<HTMLElement>("[data-initial-focus]") ??
        dialog?.querySelector<HTMLElement>("input, select, button:not([data-close])");
      (first ?? dialog)?.focus();
    });
  });
</script>

<svelte:window
  onkeydown={(event) => {
    if (event.key === "Escape" && isTopmost()) onClose();
  }}
/>

<div class="contents" {@attach portalToBody}>
  <div
    class="fixed inset-0 z-[100] flex items-center justify-center px-4"
    data-tauri-drag-region="false"
  >
    <div
      class="absolute inset-0 bg-black/40"
      role="presentation"
      transition:modalBackdrop|global
      onclick={() => {
        if (dismissOnBackdrop) onClose();
      }}
    ></div>
    <div
      bind:this={dialog}
      transition:modalPanel|global
      class="host-dialog border-psx-border bg-psx-editor-background text-psx-foreground-primary shadow-overlay dark:shadow-overlay-dark relative flex max-h-[85%] w-full min-w-0 max-w-[520px] flex-col overflow-hidden rounded-xl border"
      role="dialog"
      aria-modal="true"
      aria-labelledby={titleId}
      tabindex="-1"
    >
      <header
        class="border-psx-border bg-psx-panel flex h-11 shrink-0 items-center gap-3 border-b pl-4 pr-2"
      >
        {#if icon}
          <span class="-mr-1 flex shrink-0">{@render icon()}</span>
        {/if}
        <h2 id={titleId} class="min-w-0 flex-1 truncate text-sm font-medium">{title}</h2>
        <button
          type="button"
          class="text-psx-icon outline-hidden hover:bg-psx-menu-hover-background focus-visible:outline-psx-focus flex size-7 shrink-0 cursor-default items-center justify-center rounded-[6px] focus-visible:outline-2"
          aria-label="Close"
          data-close
          onclick={onClose}
        >
          <Icon name="cross" size={16} aria-hidden="true" />
        </button>
      </header>
      <div class="min-h-0 overflow-y-auto">
        {@render children()}
      </div>
    </div>
  </div>
</div>

<style>
  /* Arrow cursor on controls, as native macOS dialogs show (see ui/AGENTS.md). */
  :global(.host-dialog :is(button, [role="button"], summary, select, label):not(:disabled)) {
    cursor: default;
  }
</style>
