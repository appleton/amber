// Keep content coordinates from the last layout. Comparing those coordinates
// cancels layout displacement without subtracting any intervening wheel delta.
export function trackReadingRow(root: HTMLElement, host: HTMLElement, targetingRow: () => boolean) {
  type Bounds = { key: string; top: number; bottom: number };
  let previous: Bounds[] = [];
  const observed = new Set<Element>();

  function measure() {
    const top = host.scrollTop;
    const origin = host.getBoundingClientRect().top - top;
    const current: Bounds[] = [];
    for (const child of root.children) {
      if (!(child instanceof HTMLElement) || !child.dataset.vkey) continue;
      const rect = child.getBoundingClientRect();
      current.push({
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
        const delta = same.top - row.top;
        if (Math.abs(delta) >= 0.5) host.scrollTop += delta;
        break;
      }
    }
    previous = current;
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
  observeRows();
  const mutations = new MutationObserver(observeRows);
  mutations.observe(root, { childList: true });
  return () => {
    resize.disconnect();
    mutations.disconnect();
  };
}
