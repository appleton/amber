import { describe, expect, it, vi } from "vitest";
import { DesktopTabFocus } from "./DesktopTabFocus.svelte";
import { DesktopTabs } from "./DesktopTabs.svelte";

describe("desktop tab transactions", () => {
  it("restores the outer creation request after a nested split fails", () => {
    const tabs = new DesktopTabs(vi.fn());
    const chat = { kind: "chat", conversationId: "first" } as const;
    tabs.creating(chat, () => {
      expect(() =>
        tabs.creating({ kind: "files", rootPath: "/workspace" }, () => {
          expect(tabs.pending?.kind).toBe("files");
          throw new Error("split failed");
        }),
      ).toThrow("split failed");
      expect(tabs.pending).toBe(chat);
    });
    expect(tabs.pending).toBeUndefined();
  });

  it("preserves focus through nested background operations", () => {
    let visible = false;
    const focus = new DesktopTabFocus((surface) => surface === "rightSidebar" && visible, vi.fn());
    focus.apply(false, () => {
      visible = true;
      focus.surface = "rightSidebar";
      focus.suppress(() => expect(focus.suppressed).toBe(true));
      expect(focus.suppressed).toBe(true);
    });
    expect(focus.suppressed).toBe(false);
    expect(focus.surface).toBe("main");
    expect(focus.revealedWithoutFocus.has("rightSidebar")).toBe(true);
  });
});
