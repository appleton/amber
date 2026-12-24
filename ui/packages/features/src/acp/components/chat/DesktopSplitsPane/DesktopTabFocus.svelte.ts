import type { PaneID, TabID } from "@camber/splits";
import { tick } from "svelte";
import type { DesktopSplitSurface } from "./desktopSplitsCache";
import type { DesktopAuxiliarySurface } from "./desktopSurfaceFocusHistory";

export interface DesktopTabFocusRequest {
  surface: DesktopSplitSurface;
  paneId: PaneID;
  tabId: TabID;
  token: number;
}

export class DesktopTabFocus {
  surface = $state<DesktopSplitSurface>("main");
  request = $state<DesktopTabFocusRequest>();
  readonly revealedWithoutFocus = new Set<DesktopAuxiliarySurface>();
  suppressed = false;

  constructor(
    private readonly visible: (surface: DesktopAuxiliarySurface) => boolean,
    private readonly restore: (surface: DesktopSplitSurface) => void,
  ) {}

  tokenFor(surface: DesktopSplitSurface, paneId: PaneID, tabId: TabID) {
    const request = this.request;
    return request?.surface === surface && request.paneId === paneId && request.tabId === tabId
      ? request.token
      : 0;
  }

  suppress<T>(apply: () => T): T {
    const previous = this.suppressed;
    this.suppressed = true;
    try {
      return apply();
    } finally {
      this.suppressed = previous;
    }
  }

  apply<T>(takeFocus: boolean, apply: () => T): T {
    if (takeFocus) return apply();
    const previous = this.surface;
    const heldFocus = document.activeElement !== null && document.activeElement !== document.body;
    const hidden = (["rightSidebar", "bottomPanel"] as const).filter(
      (surface) => !this.visible(surface),
    );
    try {
      return this.suppress(apply);
    } finally {
      this.surface = previous;
      // Visibility effects run later, including when a layout was restored in the background.
      for (const surface of hidden) {
        if (this.visible(surface)) this.revealedWithoutFocus.add(surface);
      }
      // Hydration can unmount the focused element. Repair focus only if the user hasn't moved it.
      if (heldFocus)
        void tick().then(() => {
          if (!document.activeElement || document.activeElement === document.body)
            this.restore(previous);
        });
    }
  }
}
