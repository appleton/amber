<script lang="ts">
  import type { Snippet } from "svelte";
  import { InteractiveLogo } from "@camber/components/interactive-logo";

  interface Props {
    headerControls?: Snippet;
    leadingControls?: Snippet;
    afterControls?: Snippet;
    showConversationControls?: boolean;
    showLeadingControls?: boolean;
    showHeader?: boolean;
    adjacentHeaderControls?: boolean;
    /** Use intrinsic heights so the parent can center the complete new-conversation stack. */
    centeredLayout?: boolean;
    title?: string;
    /** Phone-sized layout: smaller logo, tighter spacing. */
    compact?: boolean;
    hero?: boolean;
  }

  let {
    headerControls,
    leadingControls,
    afterControls,
    showLeadingControls = true,
    showHeader = true,
    adjacentHeaderControls = false,
    centeredLayout = false,
    title = "Starting a new conversation...",
    compact = false,
    hero = false,
  }: Props = $props();

  // On mobile, keep the composer focused (and the keyboard up) when a picker in
  // the empty state is tapped. preventDefault on the button's pointerdown blocks
  // the focus shift that would dismiss the keyboard, while the click still fires
  // to open the sheet — which is sized to sit above the keyboard.
  function keepComposerFocused(event: PointerEvent) {
    if (!compact) return;
    if ((event.target as HTMLElement | null)?.closest("button")) {
      event.preventDefault();
    }
  }

  const fillDesktopStage = $derived(hero && centeredLayout && !compact);
</script>

<div
  data-centered-layout={centeredLayout}
  class={[
    "@container relative flex w-full flex-col",
    centeredLayout && !fillDesktopStage ? "shrink-0" : "h-full",
  ]}
>
  <div
    data-empty-state-logo
    class={[
      "relative flex w-full items-center justify-center",
      compact
        ? centeredLayout
          ? "h-44 shrink-0"
          : "mt-4 h-44 shrink-0"
        : centeredLayout
          ? fillDesktopStage
            ? "mb-3 min-h-0 flex-1 translate-y-[min(2.125rem,7.5%)]"
            : "mb-8 h-[min(32dvh,18rem)] min-h-40 shrink-0"
          : "mt-11 h-2/5",
    ]}
  >
    <InteractiveLogo modelScale={hero ? 1.4 : 1} />
  </div>
  {#if showHeader}
    <div
      class={[
        "mx-auto flex w-full max-w-[48rem] items-start justify-center px-4",
        compact ? "pb-4 pt-2" : centeredLayout ? "pb-4" : "pb-8 pt-4",
      ]}
    >
      <!-- svelte-ignore a11y_no_static_element_interactions -->
      <div
        class="grid w-full auto-cols-fr items-start justify-center gap-4 overflow-visible"
        onpointerdown={keepComposerFocused}
      >
        <div
          class={[
            "mx-auto flex w-full items-start",
            adjacentHeaderControls ? "max-w-full justify-center" : "max-w-sm justify-start",
          ]}
        >
          <div
            class={[
              "flex min-w-0 flex-row",
              adjacentHeaderControls
                ? "w-fit max-w-full flex-wrap items-center justify-center gap-[3px]"
                : "w-full items-center justify-between gap-2",
            ]}
            data-testid="empty-state-container"
          >
            <span class="text-psx-foreground-secondary shrink-0 text-lg font-medium leading-tight">
              {title}
            </span>
            {@render headerControls?.()}
          </div>
        </div>

        <div class="flex w-full max-w-full flex-col items-center justify-center gap-3 text-center">
          <div class="relative flex w-full flex-col items-center gap-2">
            {#if showLeadingControls}
              <div
                class="border-psx-input-border/75 dark:border-psx-button-secondary-border/50 bg-psx-editor-background/25 flex w-full max-w-sm flex-col gap-2 overflow-hidden rounded-lg border p-2.5 text-left"
              >
                {@render leadingControls?.()}
              </div>
            {/if}
            <div class="w-full max-w-sm text-left">
              {@render afterControls?.()}
            </div>
          </div>
        </div>
      </div>
    </div>
  {/if}
</div>
