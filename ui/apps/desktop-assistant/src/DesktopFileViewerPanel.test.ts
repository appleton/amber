import { flushSync, mount, tick, unmount } from "svelte";
import { writable } from "svelte/store";
import { afterEach, expect, it, vi } from "vitest";
import DesktopFileViewerPanel from "./DesktopFileViewerPanel.svelte";

const mocks = vi.hoisted(() => ({
  getHostScope: vi.fn(),
  getDesktopSettings: vi.fn(),
  readTextFile: vi.fn(),
  readVideoFile: vi.fn().mockResolvedValue(new ArrayBuffer(4)),
  writeTextFile: vi.fn(),
  getImageFileData: vi.fn(),
  showDesktopContextMenu: vi.fn(),
  fileCodeView: vi.fn(() => ({})),
}));

vi.mock("@camber/features/acp", () => ({
  getHostScope: mocks.getHostScope,
  IN_APP_FILE_OPENER_ID: "amber",
  DESKTOP_GIT_CHANGED_EVENT: "camber:desktop-git-changed",
  showDesktopContextMenu: mocks.showDesktopContextMenu,
}));
vi.mock("./rpc/host", () => ({
  getDesktopSettings: mocks.getDesktopSettings,
  readTextFile: mocks.readTextFile,
  readVideoFile: mocks.readVideoFile,
  writeTextFile: mocks.writeTextFile,
  getImageFileData: mocks.getImageFileData,
  openPathWithOpener: vi.fn(),
  revealPathInFinder: vi.fn(),
  writeImageDataToPasteboard: vi.fn(),
  writeImageToPasteboard: vi.fn(),
  writeToClipboard: vi.fn(),
  DESKTOP_SETTINGS_CHANGED_EVENT: "camber:desktop-settings-changed",
}));
vi.mock("@camber/components/assistant-ui", () => ({
  isPreviewableImagePath: (path: string) => path.endsWith(".png"),
  Tooltip: () => ({}),
}));
vi.mock("@camber/components/file-diff", () => ({ FileCodeView: mocks.fileCodeView }));
vi.mock("@camber/components/icon", () => ({ default: () => ({}) }));
vi.mock("@camber/components/markdown", () => ({
  defaultMarkdownHostState: { userSettings: {}, environment: {}, workspaces: [] },
  MarkdownBlock: () => ({}),
}));

afterEach(() => {
  vi.clearAllMocks();
  vi.unstubAllGlobals();
});

it.each(["notes.txt", "preview.png"])(
  "keeps remote %s reads within the captured host",
  async (file) => {
    const cwd = "/workspace";
    const path = `${cwd}/${file}`;
    const getFileContents = vi.fn().mockResolvedValue({ content: "Remote file" });
    const getImageFileData = vi.fn().mockResolvedValue({ mimeType: "image/png", data: "AA==" });
    const camberGitStatus = vi.fn().mockResolvedValue({ isRepo: false });
    const release = vi.fn();
    const retainWorkspace = vi.fn(() => release);
    mocks.getHostScope.mockReturnValue({
      hostId: "ssh-host",
      appState: writable({ environment: { isRemote: false }, userSettings: {} }),
      api: { camberGitStatus },
      rpc: { getFileContents, getImageFileData },
      retainWorkspace,
    });
    const target = document.createElement("div");
    document.body.append(target);
    const editSession = {
      draft: { original: "Local original", contents: "Local draft" },
      neovimID: "editor-id",
      confirmClose: vi.fn(),
      closeBackend: vi.fn(),
    };
    const onFileContextChange = vi.fn();
    const viewer = mount(DesktopFileViewerPanel, {
      target,
      props: {
        path,
        cwd,
        editSession,
        onFileContextChange,
        onDirtyChange: vi.fn(),
        onNeovimExit: vi.fn(),
        focusToken: 0,
        openToken: 0,
      },
    });
    try {
      flushSync();
      expect(retainWorkspace).toHaveBeenCalledExactlyOnceWith(cwd);
      expect(camberGitStatus).toHaveBeenCalledWith({ path: cwd });
      if (file.endsWith(".png")) {
        expect(getImageFileData).toHaveBeenCalledExactlyOnceWith(path, cwd);
        await vi.waitFor(() => {
          const image = target.querySelector("img");
          expect(image?.getAttribute("src")).toBe("data:image/png;base64,AA==");
          image?.dispatchEvent(new MouseEvent("contextmenu", { bubbles: true }));
        });
      } else {
        await vi.waitFor(() => {
          expect(getFileContents).toHaveBeenCalledExactlyOnceWith(path, cwd);
          expect(onFileContextChange).toHaveBeenLastCalledWith({ path, content: "Remote file" });
          expect(mocks.fileCodeView).toHaveBeenCalledWith(
            expect.anything(),
            expect.objectContaining({
              content: "Remote file",
              editing: false,
              onContentChange: undefined,
            }),
          );
        });
        const saveShortcut = new KeyboardEvent("keydown", {
          key: "s",
          metaKey: true,
          cancelable: true,
          bubbles: true,
        });
        target.querySelector(".desktop-file-viewer-editor")?.dispatchEvent(saveShortcut);
        expect(saveShortcut.defaultPrevented).toBe(false);
      }
      expect(mocks.getDesktopSettings).not.toHaveBeenCalled();
      expect(mocks.getImageFileData).not.toHaveBeenCalled();
      expect(mocks.readTextFile).not.toHaveBeenCalled();
      expect(mocks.showDesktopContextMenu).not.toHaveBeenCalled();
      expect(await editSession.confirmClose()).toBe(true);
      expect(mocks.writeTextFile).not.toHaveBeenCalled();
      expect(editSession.closeBackend).not.toHaveBeenCalled();
    } finally {
      await unmount(viewer);
      target.remove();
    }
    expect(release).toHaveBeenCalledTimes(1);
  },
);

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

async function openVideo(path: string) {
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
      appState: writable({environment: {}, userSettings: {}}),
      api: {}, rpc: {}, events: window,
    });
    mocks.getDesktopSettings.mockResolvedValue({ useNeovim: true, fileOpeners: [] });
    const panel = mount(DesktopFileViewerPanel, {
    target,
    props: {
      path,
      openToken: 1,
      focusToken: 1,
      editSession: {},
      onDirtyChange: vi.fn(),
      onNeovimExit: vi.fn(),
    },
  });
  const video = await vi.waitUntil(() => target.querySelector("video"));
  return { panel, target, video, create, revoke };
}
