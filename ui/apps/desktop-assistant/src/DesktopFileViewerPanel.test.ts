import type { DesktopEditorLineWrap, DesktopFileViewerPanelProps } from "@camber/features/acp";
import { flushSync, mount, tick, unmount } from "svelte";
import { writable } from "svelte/store";
import { afterEach, expect, it, vi } from "vitest";
import DesktopFileViewerPanel from "./DesktopFileViewerPanel.svelte";

const mocks = vi.hoisted(() => ({
  getHostScope: vi.fn(),
  getDesktopSettings: vi.fn(),
  readTextFile: vi.fn(),
  readFilePreview: vi.fn(),
  readPdfPage: vi.fn(),
  revealPathInFinder: vi.fn(),
  openPathWithOpener: vi.fn(),
  readVideoFile: vi.fn().mockResolvedValue(new ArrayBuffer(4)),
  writeTextFile: vi.fn(),
  getImageFileData: vi.fn(),
  showDesktopContextMenu: vi.fn(),
  ask: vi.fn(),
  promptSaveFile: vi.fn(),
  saveTextFile: vi.fn(),
  markdown: vi.fn(() => ({})),
  fileCodeView: vi.fn(
    (
      _anchor: Node,
      _props: {
        wrap: boolean;
        onContentChange?: (content: string) => void;
        externalEditor?: { onPaste(text: string): void };
      },
    ) => ({ focus: vi.fn() }),
  ),
}));

vi.mock("@camber/features/acp", () => ({
  getHostScope: mocks.getHostScope,
  acpHostRpc: { saveTextFile: mocks.saveTextFile },
  IN_APP_FILE_OPENER_ID: "amber",
  DESKTOP_OPEN_DIFF_TAB_EVENT: "camber:desktop-open-diff-tab",
  parseGitGutterDecorations: vi.fn(),
  DESKTOP_GIT_CHANGED_EVENT: "camber:desktop-git-changed",
  showDesktopContextMenu: mocks.showDesktopContextMenu,
}));
vi.mock("@tauri-apps/plugin-dialog", () => ({ ask: mocks.ask, message: vi.fn() }));
vi.mock("./rpc/host", () => ({
  getDesktopSettings: mocks.getDesktopSettings,
  promptSaveFile: mocks.promptSaveFile,
  readTextFile: mocks.readTextFile,
  readVideoFile: mocks.readVideoFile,
  readFilePreview: mocks.readFilePreview,
  readPdfPage: mocks.readPdfPage,
  writeTextFile: mocks.writeTextFile,
  getImageFileData: mocks.getImageFileData,
  openPathWithOpener: mocks.openPathWithOpener,
  revealPathInFinder: mocks.revealPathInFinder,
  writeImageDataToPasteboard: vi.fn(),
  writeImageToPasteboard: vi.fn(),
  writeToClipboard: vi.fn(),
  DESKTOP_SETTINGS_CHANGED_EVENT: "camber:desktop-settings-changed",
}));
vi.mock("@camber/components/assistant-ui", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@camber/components/assistant-ui")>()),
  Tooltip: (anchor: Node, props: { children: (anchor: Node) => void }) => {
    props.children(anchor);
    return {};
  },
}));
vi.mock("@camber/components/file-diff", () => ({ FileCodeView: mocks.fileCodeView }));
vi.mock("@camber/components/icon", () => ({ default: () => ({}) }));
vi.mock("@camber/components/markdown", () => ({
  defaultMarkdownHostState: { userSettings: {}, environment: {}, workspaces: [] },
  MarkdownBlock: mocks.markdown,
}));

afterEach(() => {
  vi.clearAllMocks();
  vi.unstubAllGlobals();
});

function mountViewer(
  file: string,
  useNeovim = false,
  editSession: DesktopFileViewerPanelProps["editSession"] = {},
  editorLineWrap?: DesktopEditorLineWrap,
) {
  const cwd = "/workspace";
  const path = `${cwd}/${file}`;
  const rpc = {
    getDesktopSettings: vi.fn().mockResolvedValue({ useNeovim, editorLineWrap, fileOpeners: [] }),
    getFileContents: vi.fn().mockResolvedValue({ content: "Remote file" }),
    getImageFileData: vi.fn().mockResolvedValue({ mimeType: "image/png", data: "AA==" }),
  };
  const state = {
    revision: 1,
    textVersion: 1,
    contents: "Remote file",
    cursor: { line: 1, byte: 0 },
    mode: "n",
    modified: false,
  };
  const api = {
    camberGitStatus: vi.fn().mockResolvedValue({ isRepo: true, unstaged: [{ path: file }] }),
    camberGitDiffFile: vi.fn().mockResolvedValue({ patch: "" }),
    camberWorkspaceFilesWrite: vi.fn().mockResolvedValue({}),
    camberEditorNeovimStatus: vi.fn().mockResolvedValue({ available: true }),
    camberEditorOpen: vi.fn().mockResolvedValue({ id: "remote-id", state }),
    camberEditorWatch: vi.fn(({ revision }: { revision: number }) =>
      revision ? new Promise(() => {}) : Promise.resolve({ state }),
    ),
    camberEditorAction: vi.fn().mockResolvedValue({}),
    camberEditorClose: vi.fn().mockResolvedValue({}),
  };
  const events = new EventTarget();
  const gitChanged = vi.fn();
  events.addEventListener("camber:desktop-git-changed", gitChanged);
  const release = vi.fn();
  const retainWorkspace = vi.fn(() => release);
  mocks.getHostScope.mockReturnValue({
    hostId: "ssh-host",
    appState: writable({ environment: { isRemote: false }, userSettings: {} }),
    api,
    rpc,
    events,
    retainWorkspace,
  });
  const target = document.createElement("div");
  document.body.append(target);
  const onFileContextChange = vi.fn();
  const onDirtyChange = vi.fn();
  const viewer = mount(DesktopFileViewerPanel, {
    target,
    props: {
      path,
      cwd,
      editSession,
      onFileContextChange,
      onDirtyChange,
      onNeovimExit: vi.fn(),
      focusToken: 0,
      openToken: 0,
    },
  });
  flushSync();
  let disposed = false;
  async function dispose() {
    if (disposed) return;
    disposed = true;
    await unmount(viewer);
    target.remove();
  }
  function save() {
    const event = new KeyboardEvent("keydown", {
      key: "s",
      metaKey: true,
      cancelable: true,
      bubbles: true,
    });
    target.querySelector(".desktop-file-viewer-editor")?.dispatchEvent(event);
    expect(event.defaultPrevented).toBe(true);
    return editSession.pendingSave;
  }
  return {
    cwd,
    path,
    rpc,
    api,
    target,
    editSession,
    onDirtyChange,
    onFileContextChange,
    gitChanged,
    retainWorkspace,
    release,
    dispose,
    save,
  };
}

async function editor() {
  await vi.waitFor(() => expect(mocks.fileCodeView).toHaveBeenCalled());
  return mocks.fileCodeView.mock.calls[0][1];
}

it.each([
  ["README.md", true],
  ["notes.MARKDOWN", true],
  ["main.ts", false],
  ["notes.txt", false],
] as const)("applies line wrapping changes to an open %s", async (file, markdown) => {
  const view = mountViewer(file);
  try {
    const props = await editor();
    expect(props.wrap).toBe(markdown);
    for (const [editorLineWrap, expected] of [
      ["always", true],
      ["never", false],
      ["markdown", markdown],
    ] as const) {
      window.dispatchEvent(
        new CustomEvent("camber:desktop-settings-changed", {
          detail: { editorLineWrap, fileOpeners: [] },
        }),
      );
      await tick();
      expect(props.wrap).toBe(expected);
    }
    expect(view.rpc.getFileContents).toHaveBeenCalledTimes(1);
  } finally {
    await view.dispose();
  }
});

it("applies saved wrapping to recovered drafts without reopening the remote file", async () => {
  const view = mountViewer(
    "notes.md",
    true,
    {
      expired: true,
      draft: { original: "original", contents: "unsaved" },
      neovimID: "expired-id",
    },
    "never",
  );
  try {
    const props = await editor();
    await vi.waitFor(() => expect(props).toMatchObject({ content: "unsaved", wrap: false }));
    expect(view.rpc.getFileContents).not.toHaveBeenCalled();
    expect(view.api.camberEditorWatch).not.toHaveBeenCalled();
    expect(view.api.camberEditorOpen).not.toHaveBeenCalled();
  } finally {
    await view.dispose();
  }
});

it("edits remote Markdown, previews the draft, and saves through the captured helper", async () => {
  const view = mountViewer("docs/notes.md");
  const { target, cwd, path, api, rpc, editSession } = view;
  try {
    const props = await editor();
    expect(view.retainWorkspace).toHaveBeenCalledExactlyOnceWith(cwd);
    expect(rpc.getFileContents).toHaveBeenCalledExactlyOnceWith(path, cwd);
    expect(view.onFileContextChange).toHaveBeenLastCalledWith({ path, content: "Remote file" });
    expect(props).toMatchObject({ content: "Remote file", editing: true });
    props.onContentChange?.("# New");
    expect(view.onDirtyChange).toHaveBeenCalledWith(true);
    target.querySelector<HTMLButtonElement>('[aria-label="Preview Markdown"]')?.click();
    flushSync();
    expect(mocks.markdown).toHaveBeenCalledWith(
      expect.anything(),
      expect.objectContaining({ content: "# New" }),
    );
    target.querySelector<HTMLButtonElement>('[aria-label="Edit Markdown"]')?.click();
    flushSync();
    expect(await view.save()).toBe(true);
    expect(api.camberWorkspaceFilesWrite).toHaveBeenCalledExactlyOnceWith({
      root: cwd,
      path: "docs/notes.md",
      content: "# New",
      expectedSha256: "a0ad590332e6556f099e60e89235fcf6c09912ed8664571ecc6814db5f25d495",
    });
    expect(view.onDirtyChange).toHaveBeenLastCalledWith(false);
    expect(view.gitChanged).toHaveBeenCalledTimes(1);
    expect(view.onFileContextChange).toHaveBeenLastCalledWith({ path, content: "# New" });
    expect(await editSession.confirmClose?.()).toBe(true);
    expect(mocks.getDesktopSettings).not.toHaveBeenCalled();
    expect(mocks.readTextFile).not.toHaveBeenCalled();
    expect(mocks.writeTextFile).not.toHaveBeenCalled();
    expect(target.querySelector('[aria-label="Open in external editor"]')).toBeNull();
  } finally {
    await view.dispose();
  }
  expect(view.release).toHaveBeenCalledTimes(1);
});

it("retains the draft on a failed save and keeps the writer bound after unmount", async () => {
  const view = mountViewer("notes.txt");
  try {
    (await editor()).onContentChange?.("changes");
    view.api.camberWorkspaceFilesWrite.mockRejectedValueOnce(new Error("changed on disk"));
    expect(await view.save()).toBe(false);
    expect(view.editSession.draft?.contents).toBe("changes");
    expect(view.target.querySelector('[role="alert"]')?.textContent).toContain("changed on disk");
    await view.dispose();
    mocks.getHostScope.mockReturnValue({ hostId: "local" });
    mocks.promptSaveFile.mockResolvedValueOnce("cancel").mockResolvedValueOnce("save");
    expect(await view.editSession.confirmClose?.()).toBe(false);
    expect(await view.editSession.confirmClose?.()).toBe(true);
    expect(view.api.camberWorkspaceFilesWrite).toHaveBeenCalledTimes(2);
    expect(view.gitChanged).toHaveBeenCalledTimes(1);
    expect(mocks.writeTextFile).not.toHaveBeenCalled();
  } finally {
    await view.dispose();
  }
});

function deferredWrite() {
  let resolve!: () => void;
  let reject!: (error: Error) => void;
  const promise = new Promise<void>((done, fail) => {
    resolve = done;
    reject = fail;
  });
  return { promise, resolve, reject };
}

it("keeps a newer draft when an inactive tab finishes saving an older edit", async () => {
  const view = mountViewer("notes.txt");
  (await editor()).onContentChange?.("first edit");
  await view.dispose();
  const session = view.editSession;
  const write = deferredWrite();
  view.api.camberWorkspaceFilesWrite.mockReturnValueOnce(write.promise);
  mocks.promptSaveFile.mockResolvedValueOnce("save");
  const closing = session.confirmClose?.();
  await vi.waitFor(() => expect(view.api.camberWorkspaceFilesWrite).toHaveBeenCalledOnce());
  expect(session.pendingSave).toBeDefined();
  session.draft = { original: "Remote file", contents: "second edit" };
  write.resolve();
  expect(await closing).toBe(false);
  expect(session.draft).toEqual({ original: "first edit", contents: "second edit" });
  expect(session.pendingSave).toBeUndefined();
  expect(view.onDirtyChange).toHaveBeenLastCalledWith(true);
});

it.each([true, false])(
  "keeps the remounted editor usable after an inactive save (success %s)",
  async (success) => {
    const view = mountViewer("notes.txt");
    (await editor()).onContentChange?.("saved");
    await view.dispose();
    const write = deferredWrite();
    view.api.camberWorkspaceFilesWrite.mockReturnValueOnce(write.promise);
    mocks.promptSaveFile.mockResolvedValueOnce("save");
    const closing = view.editSession.confirmClose?.();
    await vi.waitFor(() => expect(view.api.camberWorkspaceFilesWrite).toHaveBeenCalledOnce());
    const next = mountViewer("notes.txt", false, view.editSession);
    try {
      expect(next.rpc.getFileContents).not.toHaveBeenCalled();
      if (success) write.resolve();
      else write.reject(new Error("changed on disk"));
      expect(await closing).toBe(false);
      await vi.waitFor(() => expect(next.rpc.getFileContents).toHaveBeenCalledOnce());
      expect(next.editSession.draft?.contents).toBe(success ? undefined : "saved");
    } finally {
      await next.dispose();
    }
  },
);

it("opens the diff for the file on its own host", async () => {
  const view = mountViewer("src/main.ts");
  const listener = vi.fn();
  window.addEventListener("camber:desktop-open-diff-tab", listener);
  try {
    await editor();
    expect(view.api.camberGitDiffFile).toHaveBeenCalledWith({
      path: view.cwd,
      file: "src/main.ts",
      head: true,
      untracked: false,
    });
    view.target
      .querySelector<HTMLButtonElement>('[aria-label="Review diff for src/main.ts"]')
      ?.click();
    expect(listener).toHaveBeenCalledWith(
      expect.objectContaining({
        detail: { hostId: "ssh-host", worktreePath: view.cwd, relativePath: "src/main.ts" },
      }),
    );
  } finally {
    window.removeEventListener("camber:desktop-open-diff-tab", listener);
    await view.dispose();
  }
});

it("runs the Neovim session, input, save and close on the remote helper", async () => {
  const view = mountViewer("notes.md", true);
  const { api, editSession } = view;
  try {
    const props = await editor();
    expect(api.camberEditorOpen).toHaveBeenCalledWith({
      path: view.path,
      root: view.cwd,
      line: undefined,
    });
    props.externalEditor?.onPaste("change");
    expect(await view.save()).toBe(true);
    expect(api.camberEditorAction.mock.calls).toEqual([
      [{ id: "remote-id", action: "paste", text: "change" }],
      [{ id: "remote-id", action: "save" }],
    ]);
    expect(api.camberEditorWatch).toHaveBeenCalledWith({
      id: "remote-id",
      revision: 0,
      textVersion: 0,
    });
    await editSession.closeBackend?.();
    expect(api.camberEditorClose).toHaveBeenCalledWith({ id: "remote-id" });
    expect(api.camberWorkspaceFilesWrite).not.toHaveBeenCalled();
    expect(mocks.writeTextFile).not.toHaveBeenCalled();
  } finally {
    await view.dispose();
  }
});

it("does not approve closing Neovim if input arrives during the save", async () => {
  const view = mountViewer("notes.txt", true);
  try {
    const props = await editor();
    view.api.camberEditorWatch.mockResolvedValueOnce({
      state: {
        revision: 2,
        textVersion: 2,
        contents: "first edit",
        modified: true,
        mode: "i",
        cursor: { line: 1, byte: 10 },
      },
    });
    mocks.promptSaveFile.mockResolvedValueOnce("save");
    const write = deferredWrite();
    view.api.camberEditorAction.mockReturnValueOnce(write.promise);
    const closing = view.editSession.confirmClose?.();
    await vi.waitFor(() =>
      expect(view.api.camberEditorAction).toHaveBeenCalledWith({ id: "remote-id", action: "save" }),
    );
    props.externalEditor?.onPaste("second edit");
    write.resolve();
    expect(await closing).toBe(false);
    await view.editSession.pendingInput;
    expect(view.api.camberEditorAction).toHaveBeenLastCalledWith({
      id: "remote-id",
      action: "paste",
      text: "second edit",
    });
  } finally {
    await view.dispose();
  }
});

it("keeps Neovim open when a final status check finds new edits", async () => {
  const view = mountViewer("notes.txt", true);
  try {
    await editor();
    view.api.camberEditorWatch.mockResolvedValueOnce({
      state: {
        revision: 2,
        textVersion: 2,
        contents: "typed",
        modified: true,
        mode: "i",
        cursor: { line: 1, byte: 5 },
      },
    });
    view.target
      .querySelector<HTMLButtonElement>('[aria-label="Use Neovim for this file"]')
      ?.click();
    await vi.waitFor(() => expect(view.editSession.draft?.contents).toBe("typed"));
    expect(view.api.camberEditorClose).not.toHaveBeenCalled();
  } finally {
    await view.dispose();
  }
});

it("can enable remote Neovim when Vim mode is off on the desktop", async () => {
  const view = mountViewer("notes.txt");
  try {
    await editor();
    expect(view.api.camberEditorOpen).not.toHaveBeenCalled();
    const button = view.target.querySelector<HTMLButtonElement>(
      '[aria-label="Use Neovim for this file"]',
    );
    button?.click();
    await vi.waitFor(() => expect(button?.getAttribute("aria-pressed")).toBe("true"));
    expect(view.api.camberEditorOpen).toHaveBeenCalledTimes(1);
    button?.click();
    await vi.waitFor(() =>
      expect(view.api.camberEditorClose).toHaveBeenCalledWith({ id: "remote-id" }),
    );
  } finally {
    await view.dispose();
  }
});

it("keeps remote image reads and context menus isolated", async () => {
  const view = mountViewer("preview.png");
  try {
    expect(view.rpc.getImageFileData).toHaveBeenCalledExactlyOnceWith(view.path, view.cwd);
    await vi.waitFor(() => {
      const image = view.target.querySelector("img");
      expect(image?.getAttribute("src")).toBe("data:image/png;base64,AA==");
      image?.dispatchEvent(new MouseEvent("contextmenu", { bubbles: true }));
    });
    expect(mocks.getImageFileData).not.toHaveBeenCalled();
    expect(mocks.showDesktopContextMenu).not.toHaveBeenCalled();
    expect(mocks.getDesktopSettings).not.toHaveBeenCalled();
  } finally {
    await view.dispose();
  }
});

it("does not read remote video paths from the local filesystem", async () => {
  const view = mountViewer("clip.mp4");
  try {
    await vi.waitFor(() =>
      expect(view.target.textContent).toContain("Video preview is unavailable"),
    );
    expect(mocks.readVideoFile).not.toHaveBeenCalled();
  } finally {
    await view.dispose();
  }
});

it.each([
  ["review1440.MP4", "video/mp4"],
  ["clip.m4v", "video/mp4"],
  ["clip.mov", "video/quicktime"],
  ["clip.webm", "video/webm"],
])("opens %s with playback controls and releases the URL on close", async (file, type) => {
  const path = "/private/tmp/" + file;
  const { panel, video, create, revoke } = await openVideo(path);
  try {
    expect(mocks.readVideoFile).toHaveBeenCalledWith(path);
    expect(mocks.readTextFile).not.toHaveBeenCalled();
    expect(create).toHaveBeenCalledWith(expect.objectContaining({ type }));
    expect(video.controls).toBe(true);
    expect(video.autoplay).toBe(false);
    expect(video.getAttribute("src")).toBe("blob:clip");
  } finally {
    await unmount(panel);
  }
  expect(revoke).toHaveBeenCalledWith("blob:clip");
});

it("releases an unplayable video and suggests the default app", async () => {
  const { panel, target, video, revoke } = await openVideo("/tmp/broken.mp4");
  try {
    video.dispatchEvent(new Event("error"));
    await tick();
    expect(target.textContent).toContain("default app");
    expect(revoke).toHaveBeenCalledWith("blob:clip");
  } finally {
    await unmount(panel);
  }
  expect(revoke).toHaveBeenCalledOnce();
});

it("displays linked PDFs one page at a time", async () => {
  mocks.readPdfPage.mockResolvedValue({ pages: 2, data: "AAAA" });
  const { panel, target } = mountLocal("/tmp/demo.PDF");
  try {
    const next = await vi.waitUntil(() =>
      target.querySelector<HTMLButtonElement>('[aria-label="Next page"]'),
    );
    expect(mocks.readPdfPage).toHaveBeenCalledWith("/tmp/demo.PDF", 1);
    next.click();
    await vi.waitFor(() => expect(next.disabled).toBe(true));
    expect(mocks.readPdfPage).toHaveBeenLastCalledWith("/tmp/demo.PDF", 2);
    expect(target.querySelector("img")?.alt).toContain("page 2");
    expect(mocks.openPathWithOpener).not.toHaveBeenCalled();
  } finally {
    await unmount(panel);
  }
});

it("previews an application without launching it and reveals it only on request", async () => {
  const path = "/tmp/Test Build.app";
  mocks.readFilePreview.mockResolvedValueOnce(new ArrayBuffer(0));
  const { panel, target } = mountLocal(path);
  try {
    await vi.waitFor(() => expect(target.textContent).toContain("Reveal in Finder"));
    expect(mocks.readFilePreview).toHaveBeenCalledWith(path);
    expect(mocks.revealPathInFinder).not.toHaveBeenCalled();
    Array.from(target.querySelectorAll("button"))
      .find((b) => b.textContent?.includes("Reveal in Finder"))
      ?.click();
    expect(mocks.revealPathInFinder).toHaveBeenCalledExactlyOnceWith(path);
    expect(mocks.openPathWithOpener).not.toHaveBeenCalled();
    expect(mocks.readTextFile).not.toHaveBeenCalled();
  } finally {
    await unmount(panel);
  }
});

it("keeps linked HTML in nested sandboxed frames without exposing the parent", async () => {
  const source = '<h1>Gallery</h1></iframe><script>alert("test")</script>';
  mocks.readFilePreview.mockResolvedValueOnce(new TextEncoder().encode(source).buffer);
  const { panel, target } = mountLocal("/tmp/gallery.html", true);
  try {
    const frame = await vi.waitUntil(() => target.querySelector("iframe"));
    expect(frame.getAttribute("sandbox")).toBe("allow-scripts");
    const doc = new DOMParser().parseFromString(frame.srcdoc, "text/html");
    expect(doc.querySelector("script")).toBeNull();
    const inner = doc.querySelector("iframe");
    expect(inner?.getAttribute("sandbox")).toBe("allow-scripts");
    expect(inner?.srcdoc).toContain("default-src 'none'");
    expect(inner?.srcdoc).toContain(source);
    expect(mocks.readTextFile).not.toHaveBeenCalled();
  } finally {
    await unmount(panel);
  }
});

async function openVideo(path: string) {
  const view = mountLocal(path);
  const video = await vi.waitUntil(() => view.target.querySelector("video"));
  return { ...view, video };
}

function mountLocal(path: string, previewHtml = false) {
  const target = document.createElement("div");
  const create = vi.fn(() => "blob:clip");
  const revoke = vi.fn();
  vi.stubGlobal(
    "URL",
    class extends URL {
      static override createObjectURL = create;
      static override revokeObjectURL = revoke;
    },
  );
  mocks.getHostScope.mockReturnValue({
    hostId: "local",
    appState: writable({ environment: {}, userSettings: {} }),
    api: {},
    rpc: {},
    events: window,
  });
  mocks.getDesktopSettings.mockResolvedValue({ useNeovim: true, fileOpeners: [] });
  const panel = mount(DesktopFileViewerPanel, {
    target,
    props: {
      path,
      previewHtml,
      openToken: 1,
      focusToken: 1,
      editSession: {},
      onDirtyChange: vi.fn(),
      onNeovimExit: vi.fn(),
    },
  });
  return { panel, target, create, revoke };
}

it("recovers an inactive expired draft locally and preserves it if the save panel is cancelled", async () => {
  const view = mountViewer("src/notes.txt");
  (await editor()).onContentChange?.("offline changes");
  await view.dispose();
  view.editSession.expired = true;
  mocks.promptSaveFile.mockResolvedValue("save");
  mocks.saveTextFile.mockResolvedValueOnce(undefined).mockResolvedValueOnce("/chosen/notes.txt");
  expect(await view.editSession.confirmClose?.()).toBe(false);
  expect(view.editSession.draft?.contents).toBe("offline changes");
  expect(await view.editSession.confirmClose?.()).toBe(true);
  expect(mocks.saveTextFile).toHaveBeenCalledWith({
    title: "Save a local copy",
    defaultFileName: "notes.txt",
    contents: "offline changes",
  });
  expect(view.api.camberWorkspaceFilesWrite).not.toHaveBeenCalled();
  expect(view.editSession.draft).toBeUndefined();
});

it("does not query a retired Neovim backend to confirm close", async () => {
  const view = mountViewer("notes.txt", true);
  await editor();
  await view.dispose();
  view.editSession.expired = true;
  view.api.camberEditorWatch.mockClear();
  expect(await view.editSession.confirmClose?.()).toBe(true);
  expect(view.api.camberEditorWatch).not.toHaveBeenCalled();
});

it("reattaches a per-tab Neovim buffer before checking whether it is dirty", async () => {
  const view = mountViewer("notes.txt");
  await editor();
  view.target.querySelector<HTMLButtonElement>('[aria-label="Use Neovim for this file"]')?.click();
  await vi.waitFor(() => expect(view.editSession.neovimID).toBe("remote-id"));
  await view.dispose();
  expect(view.editSession.tabNeovim).toBe(true);
  const next = mountViewer("notes.txt", false, view.editSession);
  try {
    next.api.camberEditorWatch.mockResolvedValueOnce({
      state: {
        revision: 2,
        textVersion: 2,
        contents: "unmirrored",
        modified: true,
        mode: "i",
        cursor: { line: 1, byte: 0 },
      },
    });
    await vi.waitFor(() => expect(next.editSession.draft?.contents).toBe("unmirrored"));
    expect(view.api.camberEditorClose).not.toHaveBeenCalled();
    expect(next.api.camberEditorOpen).not.toHaveBeenCalled();
  } finally {
    await next.dispose();
  }
});

it.each([true, false])(
  "requires explicit confirmation for an offline editor (mounted %s)",
  async (mounted) => {
    const view = mountViewer("notes.txt", true);
    try {
      await editor();
      if (!mounted) await view.dispose();
      view.api.camberEditorWatch.mockRejectedValue(new Error("offline"));
      mocks.ask.mockResolvedValueOnce(false).mockResolvedValueOnce(true);
      expect(await view.editSession.confirmClose?.()).toBe(false);
      expect(await view.editSession.confirmClose?.()).toBe(true);
      view.editSession.draft = { original: "file", contents: "mirror" };
      mocks.promptSaveFile.mockResolvedValueOnce("save");
      mocks.saveTextFile.mockResolvedValueOnce("/chosen/notes.txt");
      expect(await view.editSession.confirmClose?.()).toBe(true);
      expect(mocks.saveTextFile).toHaveBeenCalledWith(
        expect.objectContaining({ contents: "mirror" }),
      );
      expect(view.api.camberEditorAction).not.toHaveBeenCalled();
      expect(view.editSession.draft?.contents).toBe("mirror");
    } finally {
      await view.dispose();
    }
  },
);

it("recovers a failed Neovim session’s final snapshot on close and remount", async () => {
  const view = mountViewer("notes.txt", true);
  await editor();
  await view.dispose();
  const final = {
    state: {
      revision: 3,
      textVersion: 2,
      contents: "last edit",
      modified: true,
      exited: true,
      error: "unexpected exit",
      mode: "i",
      cursor: { line: 1, byte: 0 },
    },
  };
  view.api.camberEditorWatch.mockResolvedValueOnce(final);
  mocks.promptSaveFile.mockResolvedValueOnce("cancel");
  expect(await view.editSession.confirmClose?.()).toBe(false);
  expect(view.editSession.draft).toEqual({ original: "Remote file", contents: "last edit" });
  const next = mountViewer("notes.txt", true, view.editSession);
  try {
    next.api.camberEditorWatch.mockResolvedValueOnce(final);
    await vi.waitFor(() => expect(next.editSession.neovimID).toBeUndefined());
    expect(next.editSession.draft?.contents).toBe("last edit");
    expect(next.api.camberEditorOpen).not.toHaveBeenCalled();
  } finally {
    await next.dispose();
  }
});

it("remounts the latest inactive draft after a cancelled quit and helper restart", async () => {
  const view = mountViewer("notes.txt", true);
  await editor();
  await view.dispose();
  view.api.camberEditorWatch.mockResolvedValueOnce({
    state: {
      revision: 2,
      textVersion: 2,
      contents: "latest edit",
      modified: true,
      mode: "i",
      cursor: { line: 1, byte: 0 },
    },
  });
  mocks.promptSaveFile.mockResolvedValueOnce("cancel");
  expect(await view.editSession.confirmClose?.()).toBe(false);
  expect(view.editSession.draft?.contents).toBe("latest edit");
  mocks.fileCodeView.mockClear();
  const next = mountViewer("notes.txt", true, view.editSession);
  try {
    next.api.camberEditorWatch.mockRejectedValueOnce(
      new Error("neovim editor session is no longer available"),
    );
    expect(await editor()).toMatchObject({ content: "latest edit" });
    expect(next.editSession.neovimID).toBeUndefined();
    expect(next.api.camberEditorOpen).not.toHaveBeenCalled();
  } finally {
    await next.dispose();
  }
});
