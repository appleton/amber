<script lang="ts" module>
  import type { GitGutterDecorations as GitDecorations } from "./types.js";

  export interface FileEditorSelection {
    start: { line: number; character: number };
    end: { line: number; character: number };
    direction: "none" | "forward" | "backward";
  }

  export interface ExternalFileEditor {
    contents: string;
    cursorLine: number;
    cursorStyle?: string;
    number: boolean;
    relative: boolean;
    selections: FileEditorSelection[];
    onKeyDown: (event: KeyboardEvent) => void;
    onPaste: (text: string) => void;
    onPickCursor: (line: number, character: number) => void;
  }

  const ITEM_ID = "file";
  const EMPTY_GIT_DECORATIONS: GitDecorations = {
    added: [],
    modified: [],
    deletedAfter: [],
  };
  const GUTTER_MARKER_CSS = `
    [data-indicators="bars"] [data-column-number][data-line-type="change-addition"]::before {
      background-color: color-mix(in srgb, var(--diffs-addition-base) 70%, transparent);
    }
    [data-indicators="bars"] [data-column-number][data-line-type="change-deletion"]::before {
      background-color: color-mix(in srgb, var(--diffs-deletion-base) 62%, transparent);
      background-image: none;
    }
    [data-indicators="bars"] [data-column-number][data-git-modified]::before {
      background-color: color-mix(in srgb, var(--diffs-modified-base) 54%, transparent);
      background-image: repeating-linear-gradient(
        45deg,
        transparent 0 calc(var(--psx-code-view-hatch-period) * 0.75),
        rgb(255 255 255 / 70%) calc(var(--psx-code-view-hatch-period) * 0.75)
          var(--psx-code-view-hatch-period)
      );
    }
  `;
  const EDITOR_CSS = `
    [data-file] [data-code] {
      padding-top: 0;
    }
    [data-line][data-editor-active-line],
    [data-column-number][data-editor-active-line] {
      --diffs-line-bg: color-mix(in srgb, var(--diffs-bg) 96%, var(--diffs-mixer));
    }
    [data-line][data-editor-active-line] {
      --diffs-editor-line-highlight-border: transparent;
    }
    [data-column-number][data-editor-active-line] {
      --diffs-gap-style: 2px solid var(--diffs-line-bg);
    }
    [data-file][data-neovim-caret] [data-caret] {
      /* Pierre sets the default caret width outside its cascade layers. */
      width: var(--psx-file-caret-width, 2px) !important;
      clip-path: var(--psx-file-caret-clip, none);
    }
    [data-file][data-neovim-caret="block"] [data-caret] {
      /* Pierre positions its 2px caret one pixel left of the character. */
      translate: 1px;
      --diffs-bg-caret-override: white;
      mix-blend-mode: difference;
    }
    :host([data-static-caret]) [data-caret] {
      animation: none !important;
    }
  `;

  function lineIsInRanges(line: number, ranges: GitDecorations["added"]): boolean {
    return ranges.some((range) => line >= range.start && line <= range.end);
  }

  function updateRenderedLines(
    node: HTMLElement,
    startLine: number,
    decorations: GitDecorations,
    external?: ExternalFileEditor,
  ): void {
    const file = node.shadowRoot?.querySelector<HTMLElement>("[data-file]");
    file?.setAttribute("data-indicators", "bars");
    if (external?.cursorStyle) file?.setAttribute("data-neovim-caret", external.cursorStyle);
    else file?.removeAttribute("data-neovim-caret");
    const deletedLines = new Set(decorations.deletedAfter.map((after) => Math.max(1, after)));

    for (const gutter of node.shadowRoot?.querySelectorAll<HTMLElement>("[data-column-number]") ??
      []) {
      const lineIndex = Number.parseInt(gutter.dataset.lineIndex ?? "", 10);
      if (!Number.isFinite(lineIndex)) continue;
      const sourceLine = lineIndex + 1;
      const number = gutter.querySelector<HTMLElement>("[data-line-number-content]");
      if (number) {
        const distance = Math.abs(sourceLine - (external?.cursorLine ?? sourceLine));
        const label =
          external?.relative && (distance !== 0 || !external.number)
            ? distance
            : startLine + lineIndex;
        if (number.textContent !== String(label)) number.textContent = String(label);
      }

      const isModified = lineIsInRanges(sourceLine, decorations.modified);
      const isChanged = isModified || lineIsInRanges(sourceLine, decorations.added);
      const lineType = isChanged
        ? "change-addition"
        : deletedLines.has(sourceLine)
          ? "change-deletion"
          : "context";
      gutter.dataset.lineType = lineType;
      gutter.toggleAttribute("data-git-modified", isModified);
    }
  }
</script>

<script lang="ts">
  import { CodeView as PierreCodeView, type CodeViewOptions } from "@pierre/diffs";
  import type { Editor, TextDocument } from "@pierre/diffs/edit";
  import { untrack } from "svelte";
  import { preferredShikiHighlighter } from "../../utils/shikiEngine.js";
  import { createCacheNamespace } from "./cacheNamespace.js";
  import { getDiffWorkerPool } from "./diffWorkerPool.js";
  import { MixedLineEndings } from "./mixedLineEndings.js";
  import type { GitGutterDecorations } from "./types.js";
  import {
    detectPierreTheme,
    DIFF_SURFACE_BACKGROUND,
    PIERRE_APP_THEMES,
    type PierreTheme,
  } from "./pierreTheme.js";

  interface Props {
    content: string;
    filename?: string;
    startLine?: number;
    gitDecorations?: GitGutterDecorations;
    wrap?: boolean;
    theme?: PierreTheme;
    fontFamily?: string;
    fontSize?: number;
    cursorBlink?: boolean;
    editing?: boolean;
    externalEditor?: ExternalFileEditor;
    onInitialRender?: (error?: Error) => void;
    onContentChange?: (contents: string) => void;
    onEditorError?: (error: unknown) => void;
    class?: string;
  }

  let {
    content,
    filename = "file.txt",
    startLine = 1,
    gitDecorations = EMPTY_GIT_DECORATIONS,
    wrap = false,
    theme,
    fontFamily = "var(--psx-font-mono)",
    fontSize = 13,
    cursorBlink = true,
    editing = false,
    externalEditor,
    onInitialRender,
    onContentChange,
    onEditorError,
    class: className = "",
  }: Props = $props();

  let root = $state<HTMLDivElement>();
  let viewer = $state.raw<PierreCodeView>();
  let editorClass = $state.raw<typeof import("@pierre/diffs/edit").Editor>();
  let attachedEditor =
    $state.raw<
      Pick<Editor, "applyEdits" | "focus" | "getText" | "getViewState" | "setSelections">
    >();
  let detectedTheme = $state<PierreTheme>(detectPierreTheme());
  let workerPoolFallback = $state(0);
  let version = 0;
  let hasItems = false;
  let initialRenderReported = false;
  let pendingLine: number | undefined;
  let pendingFocus = false;
  let pendingEditableFocus = false;
  const lineEndingsByDocument = new WeakMap<TextDocument, MixedLineEndings | undefined>();

  // cacheKey ties into pierre's worker highlight cache (and line-split
  // cache), so option-only re-renders — theme flips, git decorations,
  // font changes — reuse the highlighted AST instead of re-tokenizing.
  // Pierre treats equal cache keys as equal content without validating the
  // payload, so the revision must advance on every content change and the
  // mount namespace keeps keys unique across the process-wide cache.
  const cacheNamespace = createCacheNamespace();
  let cacheKeyContent: string | undefined;
  let cacheKeyFilename: string | undefined;
  let cacheKeyRevision = 0;

  function fileCacheKey(name: string, contents: string): string {
    if (contents !== cacheKeyContent || name !== cacheKeyFilename) {
      cacheKeyContent = contents;
      cacheKeyFilename = name;
      ++cacheKeyRevision;
    }
    return `${cacheNamespace}:${name}#${cacheKeyRevision}`;
  }

  const appliedTheme = $derived(theme ?? detectedTheme);
  const resolvedFontFamily = $derived.by(() => {
    const configured = fontFamily.trim();
    const fallback = "var(--psx-font-mono, ui-monospace, monospace)";
    if (!configured) return fallback;
    if (configured.includes("--psx-font-mono")) return configured;
    return `${configured}, ${fallback}`;
  });
  const normalizedStartLine = $derived(Math.max(1, Math.round(startLine)));
  const caretShape = $derived(externalEditor?.cursorStyle?.match(/^(ver|hor)(\d+)$/));
  const caretFraction = $derived(caretShape ? Math.min(100, Number(caretShape[2])) / 100 : 1);
  const caretWidth = $derived(
    caretShape?.[1] === "ver"
      ? `max(1px, ${caretFraction}ch)`
      : externalEditor?.cursorStyle
        ? "1ch"
        : undefined,
  );
  const caretClip = $derived(
    caretShape?.[1] === "hor" ? `inset(${(1 - caretFraction) * 100}% 0 0)` : undefined,
  );
  const hideLineNumbers = $derived(
    externalEditor !== undefined && !externalEditor.number && !externalEditor.relative,
  );
  const externalCursorLine = $derived(externalEditor?.cursorLine);
  const normalizedFontSize = $derived(Math.min(24, Math.max(8, Math.round(fontSize))));
  const lineHeight = $derived(Math.round(normalizedFontSize * 1.6));
  const hatchPeriod = $derived.by(() => {
    const verticalPhase = lineHeight / Math.SQRT2;
    return verticalPhase / Math.max(1, Math.round(verticalPhase / 4));
  });

  $effect(() => {
    if (!editing || editorClass) return;
    let live = true;
    void import("@pierre/diffs/edit").then(
      ({ Editor }) => {
        if (live) editorClass = Editor;
      },
      (error) => {
        if (live) onEditorError?.(error);
      },
    );
    return () => {
      live = false;
    };
  });

  $effect(() => {
    const observer = new MutationObserver(() => {
      detectedTheme = detectPierreTheme();
    });
    observer.observe(document.documentElement, { attributes: true, attributeFilter: ["class"] });
    observer.observe(document.body, { attributes: true, attributeFilter: ["class"] });
    const media = window.matchMedia?.("(prefers-color-scheme: dark)");
    const onMediaChange = () => {
      detectedTheme = detectPierreTheme();
    };
    media?.addEventListener("change", onMediaChange);
    return () => {
      observer.disconnect();
      media?.removeEventListener("change", onMediaChange);
    };
  });

  $effect(() => {
    const element = root;
    if (!element) return;

    // With a worker pool, pierre paints the visible window as plain text
    // immediately and swaps in shiki tokens highlighted off the main
    // thread; without one (jsdom, worker asset unavailable) it tokenizes
    // the whole file synchronously on the main thread before first paint.
    const workerPool = getDiffWorkerPool();
    const instance = new PierreCodeView(undefined, workerPool);
    instance.setup(element);
    hasItems = false;
    viewer = instance;

    // Pierre re-renders when pool init succeeds but not when it fails (its
    // initialize().then(rerender) chain has no catch), which would leave
    // this view blank until the next external render trigger. Force one:
    // a failed pool reports isWorkingPool() false, so the re-render paints
    // synchronously on the main thread instead.
    if (workerPool && !workerPool.isInitialized()) {
      workerPool.initialize().catch(() => {
        workerPoolFallback += 1;
      });
    }

    return () => {
      instance.cleanUp();
      hasItems = false;
      if (viewer === instance) viewer = undefined;
    };
  });

  $effect(() => {
    const staticCaret = !cursorBlink;
    for (const node of root?.querySelectorAll("diffs-container") ?? []) {
      node.toggleAttribute("data-static-caret", staticCaret);
    }
  });

  $effect(() => {
    const instance = viewer;
    if (!instance) return;
    // Re-render (via the version bump below) after a failed pool init.
    void workerPoolFallback;

    const currentStartLine = normalizedStartLine;
    const currentDecorations = gitDecorations;
    const Editor = editorClass;
    const edit = editing && Editor !== undefined;

    const options: CodeViewOptions<undefined, undefined> = {
      theme: PIERRE_APP_THEMES[appliedTheme],
      themeType: appliedTheme,
      // Only reached when the worker pool is unavailable and highlighting
      // falls back to the main thread; keep that path on the wasm engine too.
      preferredHighlighter: preferredShikiHighlighter(),
      disableFileHeader: true,
      disableLineNumbers: hideLineNumbers,
      diffIndicators: "bars",
      overflow: wrap ? "wrap" : "scroll",
      unsafeCSS: edit ? GUTTER_MARKER_CSS + EDITOR_CSS : GUTTER_MARKER_CSS,
      layout: { paddingTop: 0, paddingBottom: 12, gap: 0 },
      itemMetrics: {
        lineHeight,
        spacing: 0,
        paddingTop: 0,
        paddingBottom: 0,
      },
      onPostRender(node, _file, phase) {
        if (phase !== "unmount") {
          node.toggleAttribute(
            "data-static-caret",
            untrack(() => !cursorBlink),
          );
          updateRenderedLines(
            node,
            currentStartLine,
            currentDecorations,
            untrack(() => externalEditor),
          );
          const onRender = untrack(() => onInitialRender);
          if (onRender && !initialRenderReported && node.shadowRoot) {
            const error = node.shadowRoot.querySelector("[data-error-message]");
            if (error) {
              untrack(() => onRender(new Error(error.textContent || "Unable to render file.")));
            } else if (node.shadowRoot.querySelector("[data-line]")) {
              initialRenderReported = true;
              untrack(() => onRender());
            }
          }
        }
      },
      createEditor: Editor
        ? (type, options, key) =>
            new Editor(
              type,
              {
                ...options,
                roundedSelection: false,
                onAttach(editor) {
                  attachedEditor = editor;
                },
              },
              key,
            )
        : undefined,
      onItemEditChange(event) {
        if (!onContentChange) return;
        const document = event.editor.getEditState()?.document;
        if (document && !lineEndingsByDocument.has(document)) {
          lineEndingsByDocument.set(
            document,
            MixedLineEndings.create(content, document.version - 1),
          );
        }
        const lineEndings = document && lineEndingsByDocument.get(document);
        onContentChange(
          lineEndings && document
            ? lineEndings.restore(event.file.contents, event.changes, document)
            : event.file.contents,
        );
      },
      onItemEditComplete() {
        attachedEditor = undefined;
        return "reject";
      },
    };

    instance.setOptions(options);
    instance.setItems([
      {
        id: ITEM_ID,
        type: "file",
        file: { name: filename, contents: content, cacheKey: fileCacheKey(filename, content) },
        version: ++version,
        edit,
      },
    ]);
    hasItems = true;
    scrollToPendingLine(instance);
    if (pendingFocus) untrack(focusView);
  });

  $effect(() => {
    const editor = attachedEditor;
    if (!editor || !pendingEditableFocus) return;
    pendingEditableFocus = false;
    if (root === document.activeElement) editor.focus({ preventScroll: true });
  });

  $effect(() => {
    const cursorLine = externalCursorLine;
    const instance = viewer;
    if (!instance || cursorLine === undefined || !hasItems) return;
    instance.scrollTo({
      type: "line",
      id: ITEM_ID,
      lineNumber: cursorLine,
      align: "nearest",
      behavior: "instant",
    });
  });

  $effect(() => {
    const external = externalEditor;
    const editor = attachedEditor;
    if (!external || !editor || !viewer) return;
    const current = editor.getText();
    if (current !== external.contents) {
      // Keep edits bounded to the changed lines so typing near the top of a
      // large file does not replace and retokenize the entire document.
      const before = current.match(/[^\r\n]*(?:\r\n|\r|\n|$)/g) ?? [""];
      const after = external.contents.match(/[^\r\n]*(?:\r\n|\r|\n|$)/g) ?? [""];
      before.pop();
      after.pop();
      let first = 0;
      let oldEnd = before.length;
      let newEnd = after.length;
      while (first < oldEnd && first < newEnd && before[first] === after[first]) first++;
      while (oldEnd > first && newEnd > first && before[oldEnd - 1] === after[newEnd - 1]) {
        oldEnd--;
        newEnd--;
      }
      const lines = current.split(/\r\n|\r|\n/);
      const position = (index: number) =>
        index < lines.length
          ? { line: index, character: 0 }
          : { line: lines.length - 1, character: lines[lines.length - 1].length };
      const start = position(first);
      const end = position(oldEnd);
      const replacement = after.slice(first, newEnd).join("");
      editor.applyEdits([{ range: { start, end }, newText: replacement }]);
    }
    editor.setSelections(external.selections);
    for (const node of root?.querySelectorAll<HTMLElement>("diffs-container") ?? []) {
      updateRenderedLines(node, normalizedStartLine, gitDecorations, external);
    }
  });

  $effect(() => {
    const element = root;
    if (!element) return;
    const isFileContent = (event: Event) =>
      event
        .composedPath()
        .some((target) => target instanceof HTMLElement && target.hasAttribute("data-content"));
    // Pierre's Find panel and file content have separate shadow roots. Only
    // forward input from the file or the scroller focused before editor attach.
    const editorForInput = (event: Event) =>
      externalEditor && (event.target === element || isFileContent(event))
        ? externalEditor
        : undefined;
    const keydown = (event: KeyboardEvent) => editorForInput(event)?.onKeyDown(event);
    const beforeinput = (event: InputEvent) => {
      const editor = editorForInput(event);
      if (!editor) return;
      event.preventDefault();
      event.stopImmediatePropagation();
      // Forward the composition's final text only from compositionend.
      if (
        event.data &&
        !event.isComposing &&
        event.inputType !== "insertCompositionText" &&
        event.inputType !== "insertFromComposition"
      ) {
        editor.onPaste(event.data);
      }
    };
    const paste = (event: ClipboardEvent) => {
      const editor = editorForInput(event);
      if (!editor) return;
      event.preventDefault();
      event.stopImmediatePropagation();
      const text = event.clipboardData?.getData("text/plain");
      if (text) editor.onPaste(text);
    };
    const cut = (event: ClipboardEvent) => {
      if (editorForInput(event)) {
        event.preventDefault();
        event.stopImmediatePropagation();
      }
    };
    const compositionend = (event: CompositionEvent) => {
      const editor = editorForInput(event);
      if (!editor) return;
      event.stopImmediatePropagation();
      if (event.data) editor.onPaste(event.data);
    };
    const pickCursor = (event: PointerEvent) => {
      const current = externalEditor;
      if (!current || event.button !== 0 || !isFileContent(event)) return;
      requestAnimationFrame(() => {
        if (externalEditor !== current) return;
        const selection = attachedEditor?.getViewState().selections?.at(-1);
        if (!selection) return;
        const caret = selection.direction === -1 ? selection.start : selection.end;
        current.onPickCursor(caret.line, caret.character);
      });
    };
    element.addEventListener("keydown", keydown, true);
    element.addEventListener("beforeinput", beforeinput, true);
    element.addEventListener("paste", paste, true);
    element.addEventListener("cut", cut, true);
    element.addEventListener("compositionend", compositionend, true);
    element.addEventListener("pointerup", pickCursor);
    return () => {
      element.removeEventListener("keydown", keydown, true);
      element.removeEventListener("beforeinput", beforeinput, true);
      element.removeEventListener("paste", paste, true);
      element.removeEventListener("cut", cut, true);
      element.removeEventListener("compositionend", compositionend, true);
      element.removeEventListener("pointerup", pickCursor);
    };
  });

  export function revealLine(lineNumber: number): void {
    pendingLine = lineNumber;
    if (viewer) scrollToPendingLine(viewer);
  }

  export function focus(): void {
    pendingFocus = true;
    focusView();
  }

  function scrollToPendingLine(instance: PierreCodeView): void {
    if (pendingLine == null || !hasItems) return;
    const lineNumber = Math.max(1, pendingLine - normalizedStartLine + 1);
    instance.scrollTo({
      type: "line",
      id: ITEM_ID,
      lineNumber,
      align: "center",
      behavior: "instant",
    });
    pendingLine = undefined;
  }

  function focusView(): void {
    if (!root) return;
    pendingFocus = false;
    if (document.activeElement !== root && root.contains(document.activeElement)) return;
    pendingEditableFocus = editing && !attachedEditor;
    if (editing && attachedEditor) {
      attachedEditor.focus({ preventScroll: true });
      return;
    }
    root.focus({ preventScroll: true });
  }
</script>

<div
  bind:this={root}
  class={`psx-file-code-view ${className}`}
  class:psx-file-code-view-editing={editing}
  style:--diffs-font-family={resolvedFontFamily}
  style:--diffs-font-size={`${normalizedFontSize}px`}
  style:--diffs-line-height={`${lineHeight}px`}
  style:--diffs-background={DIFF_SURFACE_BACKGROUND}
  style:--psx-code-view-hatch-period={`${hatchPeriod}px`}
  style:--psx-file-caret-width={caretWidth}
  style:--psx-file-caret-clip={caretClip}
></div>

<style>
  .psx-file-code-view {
    min-height: 0;
    min-width: 0;
    overflow: auto;
    background: var(--diffs-background);
    color: var(--psx-foreground-primary);
  }

  .psx-file-code-view-editing:focus {
    /* The scroller receives focus before Pierre can focus its editable content. */
    outline: none;
  }
</style>
