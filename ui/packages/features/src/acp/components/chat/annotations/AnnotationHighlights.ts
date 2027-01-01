import { generateId } from "@camber/lib/string";
import type { ChatAnnotation } from "./AnnotationDraft.svelte";

const name = "amber-annotation";

/** Where highlighted text sits in the transcript, to find it again after its message remounts. */
export interface HighlightSource {
  /** Key of the transcript row. */
  row: string;
  /** Offset into the row's text. */
  start: number;
  text: string;
}

export function sameRange(a: Range, b: Range) {
  return (
    a.startContainer === b.startContainer &&
    a.startOffset === b.startOffset &&
    a.endContainer === b.endContainer &&
    a.endOffset === b.endOffset
  );
}

export function findRow(root: HTMLElement, key: string) {
  return root.querySelector<HTMLElement>(`[data-vkey="${CSS.escape(key)}"]`);
}

// Rebuild a range from its saved offsets, but only if the text still matches.
function locate(root: HTMLElement, { row: key, start, text }: HighlightSource) {
  const row = findRow(root, key);
  if (!row) return;
  const range = document.createRange();
  const walker = document.createTreeWalker(row, NodeFilter.SHOW_TEXT);
  const end = start + text.length;
  let offset = 0;
  while (walker.nextNode()) {
    const node = walker.currentNode as Text;
    const next = offset + node.length;
    if (start >= offset && start < next) range.setStart(node, start - offset);
    if (end > offset && end <= next) {
      range.setEnd(node, end - offset);
      return range.toString() === text ? range : undefined;
    }
    offset = next;
  }
}

export interface HighlightIcon {
  id: string;
  x: number;
  y: number;
}

export class AnnotationHighlights {
  private ranges = new Map<string, { range: Range; original: string }>();
  remember(id: string, range: Range) {
    this.ranges.set(id, { range, original: range.toString() });
  }
  matches(id: string, range: Range) {
    const previous = this.ranges.get(id)?.range;
    return !!previous && sameRange(previous, range);
  }
  retain(ids: string[]) {
    for (const id of this.ranges.keys()) if (!ids.includes(id)) this.ranges.delete(id);
  }
  find(root: HTMLElement, { id, source }: ChatAnnotation) {
    const known = this.ranges.get(id);
    if (
      known &&
      root.contains(known.range.commonAncestorContainer) &&
      !known.range.collapsed &&
      known.range.toString() === known.original
    )
      return known.range;
    this.ranges.delete(id);
    const range = source && locate(root, source);
    if (range) this.remember(id, range);
    return range;
  }
  // Report where the pending highlight is, and where each highlight ends.
  paint(
    root: HTMLElement,
    layer: HTMLElement,
    items: readonly ChatAnnotation[],
    pending: string | undefined,
    position: (rect: DOMRect | undefined, icons: HighlightIcon[]) => void,
  ) {
    const registry = globalThis.CSS?.highlights;
    const highlight =
      registry && typeof Highlight !== "undefined"
        ? (registry.get(name) ?? new Highlight())
        : undefined;
    const painted = new Set<Range>();
    function clear() {
      layer.replaceChildren();
      for (const range of painted) highlight?.delete(range);
      painted.clear();
      if (highlight?.size === 0 && registry.get(name) === highlight) registry.delete(name);
    }
    const scroller = root.closest("[data-chat-transcript-scroller]") ?? root;
    const draw = () => {
      clear();
      const origin = layer.getBoundingClientRect();
      const bounds = scroller.getBoundingClientRect();
      let anchor: DOMRect | undefined;
      const icons: HighlightIcon[] = [];
      items.forEach((item) => {
        const range = this.find(root, item);
        if (!range) return;
        const { visible, anchor: selection } = visibleSelection(range, bounds);
        const last = visible.at(-1);
        if (!selection || !last) return;
        if (item.id === pending) anchor = selection;
        icons.push({ id: item.id, x: last.right - origin.left, y: last.top - origin.top });
        if (highlight) {
          highlight.add(range);
          painted.add(range);
          registry.set(name, highlight);
        } else
          for (const rect of visible) {
            const fill = document.createElement("span");
            fill.style.cssText = `position:absolute;background:color-mix(in srgb, var(--psx-focus) 32%, transparent);left:${rect.left - origin.left}px;top:${rect.top - origin.top}px;width:${rect.width}px;height:${rect.height}px`;
            layer.append(fill);
          }
      });
      position(anchor, icons);
    };
    let frame = 0;
    const schedule = () => {
      cancelAnimationFrame(frame);
      frame = requestAnimationFrame(draw);
    };
    const observer = new ResizeObserver(schedule);
    observer.observe(scroller);
    observer.observe(root);
    observer.observe(layer);
    const mutations = new MutationObserver(schedule);
    mutations.observe(root, { childList: true, subtree: true, characterData: true });
    const abort = new AbortController();
    for (const target of [window, window.visualViewport]) {
      for (const type of ["scroll", "resize"])
        target?.addEventListener(type, schedule, { capture: true, signal: abort.signal });
    }
    draw();
    return () => {
      abort.abort();
      cancelAnimationFrame(frame);
      observer.disconnect();
      mutations.disconnect();
      clear();
    };
  }
}

// Range.getClientRects also includes entire list items and other selected blocks.
// Measure the text runs individually so only visible glyph lines affect placement.
export function visibleSelection(range: Range, bounds: DOMRect) {
  const viewport = window.visualViewport;
  const x = viewport?.offsetLeft ?? 0,
    y = viewport?.offsetTop ?? 0;
  const left = Math.max(bounds.left, x),
    top = Math.max(bounds.top, y);
  const right = Math.min(bounds.right, x + (viewport?.width ?? innerWidth));
  const bottom = Math.min(bounds.bottom, y + (viewport?.height ?? innerHeight));
  const visible: DOMRect[] = [];
  const root = range.commonAncestorContainer;
  const walker = document.createTreeWalker(root, NodeFilter.SHOW_TEXT);
  const run = document.createRange();
  for (
    let n: Node | null = root.nodeType === Node.TEXT_NODE ? root : walker.nextNode();
    n;
    n = walker.nextNode()
  ) {
    if (!range.intersectsNode(n)) continue;
    run.selectNodeContents(n);
    if (n === range.startContainer) run.setStart(n, range.startOffset);
    if (n === range.endContainer) run.setEnd(n, range.endOffset);
    if (run.collapsed) continue;
    for (const rect of Array.from(run.getClientRects?.() ?? [])) {
      if (!rect.width || !rect.height) continue;
      const l = Math.max(left, rect.left),
        t = Math.max(top, rect.top);
      const r = Math.min(right, rect.right),
        b = Math.min(bottom, rect.bottom);
      if (r <= l || b <= t) continue;
      visible.push(new DOMRect(l, t, r - l, b - t));
    }
  }
  const l = Math.min(...visible.map((rect) => rect.left)),
    t = Math.min(...visible.map((rect) => rect.top));
  const r = Math.max(...visible.map((rect) => rect.right)),
    b = Math.max(...visible.map((rect) => rect.bottom));
  const anchor = visible.length ? new DOMRect(l, t, r - l, b - t) : undefined;
  return { visible, anchor };
}

// Accept only visible text within one message, and keep a copy of its range.
const excluded =
  "button,textarea,input,select,[role=button],[hidden],[aria-hidden=true],img,iframe,video,svg,[inert],[contenteditable=true]";
function element(node: Node) {
  return node instanceof Element ? node : node.parentElement;
}
export function readSelection(
  root: HTMLElement,
  selection = document.getSelection(),
): { annotation: ChatAnnotation; range: Range } | undefined {
  if (!selection || selection.rangeCount !== 1 || selection.isCollapsed) return;
  const range = selection.getRangeAt(0);
  if (!root.contains(range.commonAncestorContainer)) return;
  const start = element(range.startContainer);
  const end = element(range.endContainer);
  const message = start?.closest<HTMLElement>("[data-agent-message],[data-user-message]");
  if (
    !message ||
    !end ||
    !message.contains(end) ||
    !start?.closest("[data-annotatable]") ||
    !end.closest("[data-annotatable]")
  )
    return;
  if (
    start.closest(excluded) ||
    end.closest(excluded) ||
    range.cloneContents().querySelector(excluded)
  )
    return;
  const walker = document.createTreeWalker(range.commonAncestorContainer, NodeFilter.SHOW_TEXT);
  for (let node: Node | null = walker.currentNode; node; node = walker.nextNode()) {
    if (!(node instanceof Text) || !node.data.trim() || !range.intersectsNode(node)) continue;
    const parent = node.parentElement;
    // checkVisibility is missing in jsdom.
    const visible =
      parent?.checkVisibility?.({ opacityProperty: true, visibilityProperty: true }) ?? true;
    if (!visible || !parent?.closest("[data-annotatable]")) return;
  }
  const highlightedText = selection.toString();
  if (!highlightedText.trim()) return;
  const row = message.closest<HTMLElement>("[data-vkey]");
  const before = document.createRange();
  if (row) {
    before.setStart(row, 0);
    before.setEnd(range.startContainer, range.startOffset);
  }
  return {
    range: range.cloneRange(),
    annotation: {
      id: generateId<string>(),
      highlightedText,
      ...(row && {
        source: {
          row: row.dataset["vkey"]!,
          start: before.toString().length,
          text: range.toString(),
        },
      }),
    },
  };
}
