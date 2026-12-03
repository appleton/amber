// Keep content coordinates from the last layout. Comparing those coordinates
// cancels layout displacement without subtracting any intervening wheel delta.
export function trackReadingRow(root: HTMLElement, host: HTMLElement, targetingRow: () => boolean) {
  type Bounds = { element: HTMLElement; key: string; top: number; bottom: number };
  let previous: Bounds[] = [];
  const observed = new Set<Element>();

  // A long answer can occupy the whole viewport. Its row top cannot tell us
  // that an image above the paragraph being read acquired its intrinsic size.
  let detail: { node: Node; target: Element | Range; top: number; bottom: number } | undefined;

  function captureDetail() {
    const top = host.scrollTop;
    const row = previous.find(
      (item) => item.top < top && item.bottom > top && item.bottom - item.top > host.clientHeight,
    );
    if (!row) {
      detail = undefined;
      return;
    }
    const viewport = host.getBoundingClientRect();
    const origin = viewport.top - top;
    // A scroll event can arrive between reflow and ResizeObserver delivery.
    // Keep the pre-resize coordinates until measure() compensates that change.
    const bounds = row.element.getBoundingClientRect();
    if (
      Math.abs(bounds.top - origin - row.top) >= 0.5 ||
      Math.abs(bounds.bottom - origin - row.bottom) >= 0.5
    )
      return;
    detail = undefined;
    const x = viewport.left + viewport.width / 2;
    const y = viewport.top + 1;
    const el = document.elementFromPoint?.(x, y);
    if (!el || !row.element.contains(el)) return;
    const caret = document.caretRangeFromPoint?.(x, y);
    const caretRect = caret?.getBoundingClientRect();
    const target =
      caret &&
      caretRect &&
      caretRect.top <= y &&
      caretRect.bottom > y &&
      row.element.contains(caret.startContainer)
        ? caret
        : el;
    if (target === row.element) return;
    const rect = target.getBoundingClientRect();
    detail = {
      node: target instanceof Range ? target.startContainer : target,
      target,
      top: rect.top - origin,
      bottom: rect.bottom - origin,
    };
  }

  function measure() {
    const top = host.scrollTop;
    const origin = host.getBoundingClientRect().top - top;
    const current: Bounds[] = [];
    for (const child of root.children) {
      if (!(child instanceof HTMLElement) || !child.dataset.vkey) continue;
      const rect = child.getBoundingClientRect();
      current.push({
        element: child,
        key: child.dataset.vkey,
        top: rect.top - origin,
        bottom: rect.bottom - origin,
      });
    }
    if (!targetingRow()) {
      for (const row of previous) {
        if (row.bottom <= top) continue;
        if (row.top >= top + host.clientHeight) break;
        const same = current.find((next) => next.key === row.key);
        if (!same) continue;
        let delta = same.top - row.top;
        if (
          detail &&
          same.element.contains(detail.node) &&
          detail.top < top + host.clientHeight &&
          detail.bottom > top
        ) {
          delta = detail.target.getBoundingClientRect().top - origin - detail.top;
        }
        if (Math.abs(delta) >= 0.5) host.scrollTop += delta;
        break;
      }
    }
    previous = current;
    captureDetail();
  }

  const resize = new ResizeObserver(measure);
  function observeRows() {
    for (const child of observed) {
      if (child.parentElement === root) continue;
      resize.unobserve(child);
      observed.delete(child);
    }
    for (const child of root.children) {
      if (observed.has(child)) continue;
      resize.observe(child, { box: "border-box" });
      observed.add(child);
    }
    measure();
  }
  host.addEventListener("scroll", captureDetail, { passive: true });
  observeRows();
  const mutations = new MutationObserver(observeRows);
  mutations.observe(root, { childList: true });
  return () => {
    host.removeEventListener("scroll", captureDetail);
    resize.disconnect();
    mutations.disconnect();
  };
}
