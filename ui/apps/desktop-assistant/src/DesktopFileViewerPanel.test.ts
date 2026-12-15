import { mount, tick, unmount } from "svelte";
import { afterEach, expect, it, vi } from "vitest";
import DesktopFileViewerPanel from "./DesktopFileViewerPanel.svelte";
import { readTextFile, readVideoFile } from "./rpc/host";

vi.mock("@camber/features/acp", async () => {
  const { readable } = await import("svelte/store");
  return {
    appState: readable({ environment: { isRemote: false } }),
    DESKTOP_GIT_CHANGED_EVENT: "git-changed",
  };
});

vi.mock("./rpc/host", async (original) => ({
  ...(await original<typeof import("./rpc/host")>()),
  getDesktopSettings: vi.fn().mockResolvedValue({ useNeovim: true }),
  readVideoFile: vi.fn().mockResolvedValue(new ArrayBuffer(4)),
  readTextFile: vi.fn(),
}));

afterEach(() => {
  vi.unstubAllGlobals();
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
    expect(readVideoFile).toHaveBeenCalledWith(path);
    expect(readTextFile).not.toHaveBeenCalled();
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
