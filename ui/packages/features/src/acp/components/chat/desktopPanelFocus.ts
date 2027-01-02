import { writable } from "svelte/store";

const STORAGE_KEY = "camber.desktop.panelFocus";
type PanelFocusStyle = "fade" | "outline";

const style = writable<PanelFocusStyle>("fade", (set) => {
  if (typeof window === "undefined") return;
  function load() {
    try {
      set(localStorage.getItem(STORAGE_KEY) === "outline" ? "outline" : "fade");
    } catch {
      // Keep the in-memory preference when storage is unavailable.
    }
  }
  load();
  function onStorage(event: StorageEvent) {
    if (event.key === STORAGE_KEY || event.key === null) load();
  }
  window.addEventListener("storage", onStorage);
  return () => window.removeEventListener("storage", onStorage);
});

export const desktopPanelFocus = {
  subscribe: style.subscribe,
  set(value: PanelFocusStyle) {
    style.set(value);
    try {
      localStorage.setItem(STORAGE_KEY, value);
    } catch {
      // The change still applies to this window.
    }
  },
};
