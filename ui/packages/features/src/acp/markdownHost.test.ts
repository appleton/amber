import { get } from "svelte/store";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { appState } from "./hostAdapter";
import { markdownHost } from "./markdownHost";

const rpc = vi.hoisted(() => ({
  openFile: vi.fn(),
  getImageFileData: vi.fn(),
  openPathWithOpener: vi.fn(),
  showDesktopFileTreeContextMenu: vi.fn(),
  revealPathInFinder: vi.fn(),
  getDesktopSettings: vi.fn(async () => ({ fileOpenerId: "app:code" })),
}));

vi.mock("./hostRpc", () => ({ rpc }));

describe("Markdown host file opening", () => {
  const initialState = get(appState);

  beforeEach(() => {
    appState.update((state) => ({
      ...state,
      environment: { ...state.environment, assistantHost: "desktop", operatingSystem: "darwin" },
    }));
  });

  afterEach(() => {
    appState.set(initialState);
    vi.clearAllMocks();
    vi.restoreAllMocks();
  });

  it.each(["/tmp/Option Agreement.pdf", "/tmp/REPORT.PDF"])(
    "opens PDF documents in an Amber tab on macOS: %s",
    async (path) => {
      const dispatch = vi.spyOn(window, "dispatchEvent");
      await markdownHost.openFile?.(path);
      expect(rpc.openPathWithOpener).not.toHaveBeenCalled();
      expect(dispatch).toHaveBeenCalledWith(
        expect.objectContaining({
          type: "camber:desktop-open-file-tab",
          detail: expect.objectContaining({ path }),
        }),
      );
    },
  );

  it("reveals the chip target in Finder only for its own menu selection", async () => {
    const path = "/Users/example/Desktop/Amber Tabs Test.app";
    const position = { x: 20, y: 40 };
    await markdownHost.showFileContextMenu?.({ path, position });
    const [{ requestId }] = rpc.showDesktopFileTreeContextMenu.mock.calls[0];
    const reveal = (id: string) =>
      window.dispatchEvent(
        new CustomEvent("camber:desktop-file-tree-context-menu-action", {
          detail: { requestId: id, action: "revealInFinder" },
        }),
      );
    reveal("unrelated");
    expect(rpc.revealPathInFinder).not.toHaveBeenCalled();
    reveal(requestId);
    expect(rpc.revealPathInFinder).toHaveBeenCalledExactlyOnceWith(path);
  });

  it("requests a bounded read for automatic inline previews only", async () => {
    await markdownHost.getImageFileData?.("/tmp/chart.png", true);
    expect(rpc.getImageFileData).toHaveBeenCalledWith("/tmp/chart.png", undefined, true);
    await markdownHost.getImageFileData?.("/tmp/chart.png");
    expect(rpc.getImageFileData).toHaveBeenLastCalledWith("/tmp/chart.png");
  });

  it("previews local HTML links but opens line references as source", async () => {
    const dispatch = vi.spyOn(window, "dispatchEvent");
    const path = "/tmp/Screenshot Gallery.html";
    await markdownHost.openFile?.(path);
    expect(dispatch).toHaveBeenLastCalledWith(
      expect.objectContaining({ detail: expect.objectContaining({ path, previewHtml: true }) }),
    );
    await markdownHost.openFile?.(path, 8);
    expect(dispatch).toHaveBeenLastCalledWith(
      expect.objectContaining({ detail: { path, line: 8, column: undefined } }),
    );
  });

  it("keeps text files in the desktop viewer", async () => {
    const dispatch = vi.spyOn(window, "dispatchEvent");
    await markdownHost.openFile?.("/tmp/notes.md", 12);
    expect(dispatch).toHaveBeenCalledWith(
      expect.objectContaining({
        type: "camber:desktop-open-file-tab",
        detail: { path: "/tmp/notes.md", line: 12, column: undefined },
      }),
    );
    expect(rpc.openPathWithOpener).not.toHaveBeenCalled();
  });

  it("preserves explicit preferred-editor clicks for PDFs", async () => {
    await markdownHost.openFile?.("/tmp/terms.pdf", undefined, undefined, {
      preferredEditor: true,
    });
    expect(rpc.openPathWithOpener).toHaveBeenCalledWith(
      "/tmp/terms.pdf",
      "app:code",
      undefined,
      undefined,
    );
  });

  it("delegates PDF opening to IDE hosts", async () => {
    appState.update((state) => ({
      ...state,
      environment: { ...state.environment, assistantHost: "vscode" },
    }));
    await markdownHost.openFile?.("/tmp/terms.pdf");
    expect(rpc.openFile).toHaveBeenCalledWith("/tmp/terms.pdf", undefined, undefined);
    expect(rpc.openPathWithOpener).not.toHaveBeenCalled();
  });
});
