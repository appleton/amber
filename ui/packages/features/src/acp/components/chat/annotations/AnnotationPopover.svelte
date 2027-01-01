<script lang="ts">
  import { computePosition, flip, offset, shift } from "@floating-ui/dom";
  import { untrack } from "svelte";
  import {
    AnnotationHighlights,
    findRow,
    readSelection,
    sameRange,
    type HighlightIcon,
  } from "./AnnotationHighlights";
  import type { ChatAnnotation } from "./AnnotationDraft.svelte";
  import type { Annotations } from "./createAnnotations.svelte";
  import { createDictation } from "../speech/createDictation.svelte";
  import DictationWaveform from "../speech/DictationWaveform.svelte";
  import SpeechButton from "../speech/SpeechButton.svelte";
  import { isAppleUser } from "@camber/components";
  import Icon from "@camber/components/icon";
  import { Form } from "@camber/components/prompt";
  import { CamberButton as AmberButton, Tooltip } from "@camber/components/assistant-ui";
  import Kbd from "@camber/components/kbd";
  interface Props {
    annotations: Annotations;
    root?: HTMLElement;
    /** Scrolls a transcript row, mounted or not, to an offset from the top of the viewport. */
    scrollToRow?: (key: string, offsetPx: number) => Promise<boolean>;
  }
  let { annotations, root, scrollToRow }: Props = $props();
  let previousRange: Range | undefined;
  $effect(() => {
    if (!annotations.enabled || !annotations.pane.shortcutsActive) annotations.reset();
  });

  const marks = new AnnotationHighlights();
  let layer = $state<HTMLElement>(),
    box = $state<HTMLElement>(),
    field = $state<HTMLTextAreaElement>();
  // Typing overrides this until another annotation opens.
  let comment = $derived(annotations.pending?.comment ?? "");
  const canCommit = $derived(
    !!comment.trim() && comment.trim() !== (annotations.pending?.comment ?? ""),
  );
  let icons = $state.raw<HighlightIcon[]>([]);
  let previous: HTMLElement | null = null;
  let x = $state(0),
    y = $state(0),
    anchored = $state(false),
    // The highlighted text is gone for good, so there is nothing to sit beside.
    lost = $state(false);
  const apple = isAppleUser();
  let lastAnchor: DOMRect | undefined;
  $effect(() => {
    if (!box) return;
    const resize = new ResizeObserver(() => place(lastAnchor));
    resize.observe(box);
    return () => resize.disconnect();
  });
  // Sit beside the visible part of the selection, and hide while it is scrolled away.
  // If its text is lost, sit at the bottom of the pane with a preview instead.
  function place(anchor?: DOMRect) {
    lastAnchor = anchor;
    anchored = !!anchor;
    if (anchor) lost = false;
    if (!layer || !box || (!anchor && !lost)) return;
    const target = box;
    const clip = { boundary: layer, padding: 6 };
    const { right, bottom } = layer.getBoundingClientRect();
    const rect = anchor ?? new DOMRect(right, bottom);
    // Leave room for the native selection handles on touch screens.
    const gap = window.matchMedia?.("(pointer: coarse)").matches ? 60 : 18;
    void computePosition({ getBoundingClientRect: () => rect, contextElement: layer }, target, {
      placement: "top",
      middleware: [offset(anchor ? gap : 0), flip(clip), shift({ ...clip, crossAxis: true })],
    }).then((position) => {
      if (target === box && anchor === lastAnchor) ({ x, y } = position);
    });
  }
  $effect(() => {
    const active = annotations.enabled ? annotations.pending : undefined;
    const items =
      active && !annotations.editing
        ? [...annotations.draft.items, active]
        : annotations.draft.items;
    marks.retain(items.map((item) => item.id));
    if (!layer || !annotations.pane.isVisible || !items.length) return;
    if (!root) {
      untrack(() => place());
      return;
    }
    const current = root,
      overlay = layer;
    void box;
    const stop = untrack(() =>
      marks.paint(current, overlay, items, active?.id, (anchor, ends) => {
        place(anchor);
        icons = ends;
      }),
    );
    return () => {
      stop();
      icons = [];
    };
  });
  $effect(() => {
    if (!root || !annotations.enabled || !annotations.pane.shortcutsActive) return;
    const current = root;
    let timer: ReturnType<typeof setTimeout>;
    let dragging = false;
    // Desktop panes focus their prompt on every pointerdown, before the press
    // focuses its own target. Ignore that detour when the press began in here.
    let pressing = false;
    function capture() {
      if (dragging || !annotations.enabled) return;
      const result = readSelection(current);
      if (!result) return;
      const range = result.range;
      if (previousRange && sameRange(previousRange, range)) return;
      previousRange = range.cloneRange();
      if (!annotations.pending)
        previous = document.activeElement instanceof HTMLElement ? document.activeElement : null;
      marks.remember(result.annotation.id, result.range);
      annotations.select(result.annotation);
      armed = result.annotation.id;
    }
    function change() {
      clearTimeout(timer);
      timer = setTimeout(capture, 120);
    }
    const abort = new AbortController();
    const options = { signal: abort.signal };
    current.addEventListener(
      "pointerdown",
      (e) => {
        dragging = e.pointerType === "mouse";
        previousRange = undefined;
      },
      options,
    );
    document.addEventListener("selectionchange", change, options);
    const captureOptions = { ...options, capture: true };
    let armed: string | undefined;
    const disarm = () => {
      armed = undefined;
    };
    for (const type of ["pointerup", "pointercancel"])
      document.addEventListener(
        type,
        () => {
          pressing = false;
          if (!dragging) return;
          dragging = false;
          if (type === "pointercancel") return;
          clearTimeout(timer);
          capture();
        },
        captureOptions,
      );
    document.addEventListener(
      "pointerdown",
      (event) => {
        disarm();
        clearTimeout(timer);
        pressing = event.target instanceof Element && !!box?.contains(event.target);
        if (!pressing) annotations.reset();
      },
      captureOptions,
    );
    document.addEventListener(
      "focusin",
      (event) => {
        disarm();
        if (
          !pressing &&
          event.target instanceof Element &&
          !(
            dictation.busy &&
            (event.target === document.body || event.target === document.documentElement)
          ) &&
          !box?.contains(event.target) &&
          !current.contains(event.target)
        ) {
          clearTimeout(timer);
          annotations.reset();
        }
      },
      captureOptions,
    );
    window.addEventListener(
      "blur",
      () => {
        clearTimeout(timer);
        disarm();
        // Native microphone permission sheets blur the window. Pointer and pane
        // changes still dismiss, even while the recorder is starting.
        if (!dictation.busy) annotations.reset();
      },
      options,
    );
    // Run before ProseMirror and the window's type-to-focus shortcut. Only
    // the original selection can lend focus, never a restored or hidden one.
    document.addEventListener(
      "keydown",
      (event) => {
        const target = field;
        if (event.key === "Escape" && annotations.pending && !event.isComposing) {
          event.preventDefault();
          event.stopPropagation();
          dismiss();
          return;
        }
        if (
          !armed ||
          armed !== annotations.pending?.id ||
          !target ||
          !annotations.enabled ||
          !annotations.pane.shortcutsActive ||
          event.defaultPrevented ||
          event.ctrlKey ||
          event.metaKey ||
          event.altKey
        )
          return;
        const selection = document.getSelection();
        if (
          !selection?.rangeCount ||
          selection.isCollapsed ||
          !marks.matches(armed, selection.getRangeAt(0))
        )
          return;
        const tab = event.key === "Tab" && !event.shiftKey;
        const composing = event.key === "Dead" || event.isComposing || event.keyCode === 229;
        if (!tab && !composing && Array.from(event.key).length !== 1) return;
        target.focus({ preventScroll: true });
        if (document.activeElement !== target) return;
        event.stopPropagation();
        // Let the browser compose dead keys and IME input. For ordinary input cancel the
        // original default so the character cannot land in both editors.
        if (composing) return;
        event.preventDefault();
        if (!tab) {
          target.setRangeText(event.key, target.value.length, target.value.length, "end");
          target.dispatchEvent(
            new InputEvent("input", { bubbles: true, data: event.key, inputType: "insertText" }),
          );
        }
      },
      captureOptions,
    );
    return () => {
      clearTimeout(timer);
      abort.abort();
    };
  });
  // Bring highlighted text that is out of view back beside its comment.
  let revealing: string | undefined;
  async function reveal() {
    const item = annotations.pending;
    // A second scroll would cancel the first, so let one finish while typing continues.
    if (!item || lastAnchor || lost || revealing === item.id) return;
    revealing = item.id;
    const found = await scrollToHighlight(item);
    if (revealing === item.id) revealing = undefined;
    if (found) return;
    if (annotations.pending?.id !== item.id || lastAnchor) return;
    lost = true;
    place();
  }
  async function scrollToHighlight(item: ChatAnnotation) {
    const { source } = item;
    if (!root || !source || !scrollToRow) return false;
    const current = root;
    let range = marks.find(current, item);
    // A long transcript unmounts distant rows. Mount this one first.
    if (!range && !(await scrollToRow(source.row, 0))) return false;
    for (let i = 0; !range && i < 30 && annotations.pending?.id === item.id; i++) {
      await new Promise(requestAnimationFrame);
      range = marks.find(current, item);
    }
    const row = findRow(current, source.row);
    if (!range || !row || !layer || annotations.pending?.id !== item.id) return false;
    const inset = row.getBoundingClientRect().top - range.getBoundingClientRect().top;
    return scrollToRow(source.row, inset + layer.clientHeight / 3);
  }
  // Opening an annotation is a deliberate edit, so unlike a selection it takes focus.
  $effect(() => {
    if (!field || !annotations.editing) return;
    previous = document.activeElement instanceof HTMLElement ? document.activeElement : null;
    field.focus({ preventScroll: true });
    field.setSelectionRange(field.value.length, field.value.length);
    untrack(() => {
      lost = false;
      void reveal();
    });
  });
  const dictation = createDictation({
    selectionId: () => annotations.pending?.id,
    focused: () => !!box?.contains(document.activeElement),
    insert(text) {
      if (!field || !annotations.enabled) return;
      if (text) {
        comment = [comment, text].filter(Boolean).join(" ");
        void reveal();
      } else field.placeholder = "No speech detected. Try again…";
    },
  });
  function clearSelection() {
    const selection = document.getSelection();
    if (root?.contains(selection?.anchorNode ?? null)) selection?.removeAllRanges();
  }
  function commit(send = false) {
    if (!canCommit) return;
    const returnFocus = annotations.editing && !send;
    clearSelection();
    void annotations.commit(comment, send);
    if (returnFocus) previous?.focus({ preventScroll: true });
  }
  function dismiss(remove = false) {
    clearSelection();
    if (remove) annotations.remove();
    else annotations.reset();
    previous?.focus({ preventScroll: true });
  }
  function keys(e: KeyboardEvent) {
    if (e.key !== "Enter" || e.shiftKey || e.isComposing || e.keyCode === 229) return;
    if (e.target !== field || !annotations.enabled || !annotations.pane.shortcutsActive) return;
    e.preventDefault();
    e.stopPropagation();
    if (!e.repeat) commit(!annotations.editing && (apple ? e.metaKey : e.ctrlKey));
  }
  // Pressing anything but the textarea would focus the pane behind the pill
  // (WebKit does this for buttons too), which dismisses the annotation.
  function press(e: MouseEvent) {
    if (e.button !== 0 || !(e.target instanceof Element) || e.target === field) return;
    e.preventDefault();
    if (!e.target.closest("button,[role=button]")) field?.focus({ preventScroll: true });
  }
</script>

<div
  bind:this={layer}
  aria-hidden="true"
  class="pointer-events-none absolute inset-0 z-30 overflow-hidden"
></div>
{#if annotations.composer?.writable}
  <div class="pointer-events-none absolute inset-0 z-30 overflow-hidden">
    {#each icons as { id, x, y } (id)}
      {#if id !== annotations.pending?.id}
        <!-- Keep focus in place on press, so the pane cannot dismiss the field it opens. -->
        <button
          type="button"
          class="highlight-icon bg-psx-panel border-psx-border text-psx-focus pointer-events-auto absolute grid size-7 cursor-pointer place-items-center rounded-full border shadow-sm"
          aria-label="Edit annotation"
          title="Edit annotation"
          style:left="min({x}px, 100% - 30px)"
          style:top="max({y - 20}px, 2px)"
          onmousedown={(e) => e.preventDefault()}
          onclick={() => annotations.edit(id)}
        >
          <Icon name="chats" size={16} />
        </button>
      {/if}
    {/each}
  </div>
{/if}
{#if annotations.enabled && annotations.pending && annotations.composer}
  <!-- svelte-ignore a11y_no_noninteractive_element_interactions -->
  <div
    role="group"
    data-annotation
    onkeydowncapture={keys}
    onmousedown={press}
    aria-label="Annotate selection"
    bind:this={box}
    style:left={x + "px"}
    style:top={y + "px"}
    class={[
      "border-psx-border bg-psx-panel text-psx-foreground-primary pill absolute z-40 w-[min(304px,calc(100%-12px))] rounded-3xl border p-1 text-sm shadow-lg",
      // Unlike visibility, opacity keeps the field focused, so typing can bring it back.
      !anchored && !lost && "pointer-events-none opacity-0",
    ]}
  >
    {#if lost}<div class="text-psx-foreground-secondary truncate px-3 py-1">
        {annotations.pending.highlightedText.slice(0, 120)}
      </div>{/if}
    {#key annotations.pending.id}
      <!-- The buttons take their own row once the text no longer fits beside them. -->
      <div class="flex flex-wrap items-center gap-y-1">
        <textarea
          hidden={dictation.phase === "recording"}
          bind:this={field}
          rows="1"
          class={[
            "max-h-40 min-w-0 max-w-full grow-[999] resize-none bg-transparent leading-5",
            comment.includes("\n") && "basis-full",
          ]}
          aria-label="Comment"
          placeholder="Add a comment…"
          bind:value={comment}
          oninput={() => void reveal()}
        ></textarea>
        {#if dictation.phase === "recording"}
          <div class="flex min-w-0 grow-[999] basis-0 pl-2.5">
            <DictationWaveform
              readLevel={dictation.readLevel}
              readStartedAt={dictation.readStartedAt}
            />
          </div>
        {/if}
        <div class="flex grow items-center justify-end gap-1">
          {#if annotations.editing}
            <Tooltip text="Delete annotation" openDelay={400}>
              <AmberButton
                iconOnly
                appearance="ghost"
                aria-label="Delete annotation"
                onclick={() => dismiss(true)}
              >
                <Icon name="trash" size={16} class="text-psx-error-foreground" />
              </AmberButton>
            </Tooltip>
          {/if}
          <SpeechButton {dictation} />
          <Tooltip openDelay={400}>
            {#snippet label()}
              <span class="grid grid-cols-[auto_auto] gap-x-3 gap-y-0.5 text-left">
                <span>{annotations.editing ? "Save" : "Add"}</span>
                <Kbd class="justify-self-end" label="↵" />
                {#if !annotations.editing && annotations.composer?.canSend}
                  <span>{annotations.composer.action}</span>
                  <Kbd class="justify-self-end" label={apple ? "⌘↵" : "Ctrl ↵"} />
                {/if}
              </span>
            {/snippet}
            {#if annotations.editing}
              <AmberButton
                iconOnly
                appearance="ghost"
                aria-label="Save comment"
                disabled={!canCommit}
                onclick={() => commit()}
              >
                <Icon name="checkmark" size={16} weight={1.5} />
              </AmberButton>
            {:else}
              <!-- The shortcut tooltip replaces the native title. -->
              <Form.SubmitButton
                icon="submit-solid"
                label="Add annotation"
                title=""
                disabled={!canCommit}
                onclick={() => commit()}
              />
            {/if}
          </Tooltip>
        </div>
      </div>
    {/key}
  </div>
{/if}

<style>
  :global(:root) {
    /* Mix against the editor surface so the accent stays visible on accent-colored bubbles. */
    --amber-annotation-background: color-mix(
      in srgb,
      var(--psx-focus) 32%,
      var(--psx-editor-background)
    );
  }
  :global(::highlight(amber-annotation)) {
    background-color: var(--amber-annotation-background);
    color: var(--psx-foreground-primary);
  }
  :global(.amber-annotation-fill) {
    /* The fallback overlay sits above the text, so keep its fill translucent. */
    background-color: color-mix(in srgb, var(--amber-annotation-background) 35%, transparent);
    box-shadow: inset 0 -2px var(--amber-annotation-background);
  }
  .pill textarea,
  .pill textarea:focus-visible {
    field-sizing: content;
    outline: none;
    border: 0;
    box-shadow: none;
    padding: 4px 10px;
  }
  .pill:has(textarea:focus-visible) {
    border-color: color-mix(in srgb, var(--psx-focus) 45%, var(--psx-border));
  }
  .pill :global(button) {
    width: 28px;
    height: 28px;
    min-height: 0;
    padding: 0;
    display: flex;
    align-items: center;
    justify-content: center;
    border-radius: 50%;
  }
  .pill :global([data-testid="prompt-submit-button"] svg) {
    transform: scale(1.3);
    transform-origin: center;
  }
  .pill :global(button:enabled) {
    cursor: pointer !important;
  }
  /* The hover colour is translucent, so keep the panel colour under it. */
  .highlight-icon:hover {
    background: linear-gradient(var(--psx-chrome-hover), var(--psx-chrome-hover)), var(--psx-panel);
  }
  @media (pointer: coarse) {
    .highlight-icon::after {
      content: "";
      position: absolute;
      inset: -8px;
    }
    .pill :global(button) {
      width: 36px;
      height: 36px;
    }
    .pill textarea {
      font-size: 16px;
    }
  }
</style>
