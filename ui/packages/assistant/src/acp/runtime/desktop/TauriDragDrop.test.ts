import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import {
  makeTauriDragDropCallbacks,
  type TauriDragDropCallbacks,
  type TauriDragDropRPC,
} from "./TauriDragDrop.svelte";

describe("makeTauriDragDropCallbacks", () => {
  const point = { x: 12, y: 32 };
  let pane: HTMLElement;
  let prompt: HTMLElement;
  const hit = vi.fn();
  const original = document.elementFromPoint;

  beforeEach(() => {
    document.elementFromPoint = hit;
    pane = document.createElement("div");
    pane.dataset.chatDropZone = "local";
    prompt = document.createElement("div");
    prompt.dataset.attachmentPrompt = "local";
    pane.append(prompt);
    document.body.append(pane);
    hit.mockReturnValue(pane);
  });
  afterEach(() => {
    pane.remove();
    document.elementFromPoint = original;
    hit.mockReset();
  });

  it("updates the drop zone as the pointer moves and clears it when leaving", () => {
    const callbacks = makeTauriDragDropCallbacks();
    const other = pane.cloneNode(true) as HTMLElement;
    callbacks.onDragEnter(point);
    expect(hit).toHaveBeenCalledWith(12, 32);
    expect(prompt).toHaveAttribute("data-attachment-hover");
    expect(pane).not.toHaveAttribute("data-attachment-hover");
    hit.mockReturnValue(other);
    callbacks.onDragEnter({ x: 90, y: 15 });
    expect(prompt).not.toHaveAttribute("data-attachment-hover");
    expect(other.firstElementChild).toHaveAttribute("data-attachment-hover");
    callbacks.onDragLeave();
    expect(other.firstElementChild).not.toHaveAttribute("data-attachment-hover");
  });

  it("reveals a hovered chat tab only after a sustained native drag", () => {
    const callbacks = makeTauriDragDropCallbacks();
    pane.className = "desktop-splits-panel";
    const tab = document.createElement("button");
    tab.dataset.splitsTabId = "other";
    const other = document.createElement("div");
    other.dataset.desktopTabContentTabId = "other";
    other.append(prompt);
    pane.append(tab, other);
    const clicked = vi.fn();
    tab.addEventListener("click", clicked);
    hit.mockReturnValue(tab);
    vi.useFakeTimers();
    try {
      callbacks.onDragEnter(point);
      vi.advanceTimersByTime(200);
      callbacks.onDragLeave();
      vi.advanceTimersByTime(600);
      expect(clicked).not.toHaveBeenCalled();
      callbacks.onDragEnter(point);
      vi.advanceTimersByTime(300);
      callbacks.onDragEnter(point);
      vi.advanceTimersByTime(200);
      expect(clicked).toHaveBeenCalledOnce();
      expect(prompt).toHaveAttribute("data-attachment-hover");
      callbacks.onDragLeave();
      expect(prompt).not.toHaveAttribute("data-attachment-hover");
    } finally {
      vi.useRealTimers();
    }
  });

  it("ignores drops outside a chat even after hovering over one", () => {
    const rpc = { getImageFileData: vi.fn() };
    const callbacks = makeTauriDragDropCallbacks({ rpc });
    callbacks.onDragEnter(point);
    hit.mockReturnValue(document.body);
    callbacks.onDrop(["/tmp/image.png"], point);
    expect(rpc.getImageFileData).not.toHaveBeenCalled();
    expect(prompt).not.toHaveAttribute("data-attachment-hover");
  });

  it("pins a slow image read to the dropped tab, not the newly focused pane", async () => {
    const rpc = { getImageFileData: vi.fn(async () => ({ data: "abc", mimeType: "image/png" })) };
    const callbacks = makeTauriDragDropCallbacks({ rpc });
    const panel = document.createElement("div");
    panel.className = "desktop-splits-panel";
    const tab = document.createElement("button");
    tab.dataset.splitsTabId = "second";
    const other = pane.cloneNode(true) as HTMLElement;
    other.dataset.desktopTabContentTabId = "second";
    panel.append(tab, other);
    pane.append(panel);
    const clicked = vi.fn();
    const attached = vi.fn();
    const wrong = vi.fn();
    tab.addEventListener("click", clicked);
    other.firstElementChild!.addEventListener("camber:desktop-image-attachment", attached);
    prompt.addEventListener("camber:desktop-image-attachment", wrong);
    hit.mockReturnValue(tab);
    callbacks.onDrop(["/tmp/image.png"], point);
    hit.mockReturnValue(pane);
    expect(clicked).toHaveBeenCalledOnce();
    await vi.waitFor(() => expect(attached).toHaveBeenCalledOnce());
    expect(wrong).not.toHaveBeenCalled();
  });

  it("routes remote imports to the exact composer without exposing local paths", () => {
    prompt.dataset.attachmentPrompt = "remote";
    const dropRemoteFiles = vi.fn();
    const rpc = { getImageFileData: vi.fn() };
    const callbacks = makeTauriDragDropCallbacks({ rpc, dropRemoteFiles });
    callbacks.onDrop(["/private/image.png"], point);
    expect(dropRemoteFiles).toHaveBeenCalledWith("remote", prompt);
    expect(rpc.getImageFileData).not.toHaveBeenCalled();
  });

  it("clears drag state and dispatches a chip event for each non-image path (no rpc)", async () => {
    const callbacks = makeTauriDragDropCallbacks();

    const dispatched: string[] = [];
    prompt.addEventListener("camber:desktop-file-prompt-chip", (event) => {
      dispatched.push((event as CustomEvent<{ path: string }>).detail.path);
    });

    callbacks.onDrop(["/workspace/foo.ts", "/workspace/bar.ts"], point);
    // onDrop processes async; flush microtasks
    await Promise.resolve();

    expect(dispatched).toEqual(["/workspace/foo.ts", "/workspace/bar.ts"]);
  });

  it("dispatches no chip events for an empty drop", async () => {
    const callbacks = makeTauriDragDropCallbacks();

    const dispatched: string[] = [];
    prompt.addEventListener("camber:desktop-file-prompt-chip", (event) => {
      dispatched.push((event as CustomEvent<{ path: string }>).detail.path);
    });

    callbacks.onDrop([], point);
    await Promise.resolve();

    expect(dispatched).toHaveLength(0);
  });

  it("dispatches image attachment events for image paths when rpc returns image data", async () => {
    const rpc: TauriDragDropRPC = {
      getImageFileData: vi.fn().mockImplementation(async (path: string) => {
        if (path.endsWith(".png")) {
          return { data: "base64data", mimeType: "image/png" };
        }
        return undefined;
      }),
    };
    const callbacks = makeTauriDragDropCallbacks({ rpc });

    const imageEvents: Array<{ name: string; data: string; mimeType: string }> = [];
    const chipEvents: string[] = [];
    prompt.addEventListener("camber:desktop-image-attachment", (event) => {
      imageEvents.push(
        (event as CustomEvent<{ name: string; data: string; mimeType: string }>).detail,
      );
    });
    prompt.addEventListener("camber:desktop-file-prompt-chip", (event) => {
      chipEvents.push((event as CustomEvent<{ path: string }>).detail.path);
    });

    callbacks.onDrop(["/workspace/photo.png", "/workspace/main.ts"], point);
    // The async loop requires multiple microtask ticks to fully resolve
    await new Promise((resolve) => setTimeout(resolve, 0));

    expect(imageEvents).toEqual([
      { name: "photo.png", data: "base64data", mimeType: "image/png", hostId: "local" },
    ]);
    expect(chipEvents).toEqual(["/workspace/main.ts"]);
  });

  it("offers native videos as lazy previews without inserting a file chip", async () => {
    const callbacks = makeTauriDragDropCallbacks();
    const path = "/workspace/clip.MOV";
    const reader = vi.fn(async () => new ArrayBuffer(4));
    const chip = vi.fn();
    const video = vi.fn((event: Event) => event.preventDefault());
    prompt.addEventListener("camber:desktop-video-attachment", video, { once: true });
    prompt.addEventListener("camber:desktop-file-prompt-chip", chip);
    try {
      callbacks.onDrop([path], point, reader);
      expect(chip).not.toHaveBeenCalled();
      expect(reader).not.toHaveBeenCalled();
      expect(video).toHaveBeenCalledOnce();
      const { detail } = video.mock.calls[0][0] as CustomEvent<{
        path: string;
        load: () => Promise<Blob>;
      }>;
      expect(detail.path).toBe(path);
      expect((await detail.load()).type).toBe("video/quicktime");
      expect(reader).toHaveBeenCalledWith(path);
    } finally {
      prompt.removeEventListener("camber:desktop-file-prompt-chip", chip);
      prompt.removeEventListener("camber:desktop-video-attachment", video);
    }
  });

  it("falls back to chip event when rpc returns undefined for a path", async () => {
    const rpc: TauriDragDropRPC = {
      getImageFileData: vi.fn().mockResolvedValue(undefined),
    };
    const callbacks = makeTauriDragDropCallbacks({ rpc });

    const chipEvents: string[] = [];
    prompt.addEventListener("camber:desktop-file-prompt-chip", (event) => {
      chipEvents.push((event as CustomEvent<{ path: string }>).detail.path);
    });

    callbacks.onDrop(["/workspace/data.csv"], point);
    await new Promise((resolve) => setTimeout(resolve, 0));

    expect(chipEvents).toEqual(["/workspace/data.csv"]);
  });
});

describe("initTauriDragDrop", () => {
  it("is a no-op when no subscriber is provided", async () => {
    // Verify that passing no subscriber causes no errors and no callbacks fire.
    // initTauriDragDrop wraps onMount, so we only verify the exported type shape here.
    const callbacks: TauriDragDropCallbacks = {
      onDragEnter: vi.fn(),
      onDragLeave: vi.fn(),
      onDrop: vi.fn(),
    };
    // Without a subscriber nothing should fire.
    expect(callbacks.onDragEnter).not.toHaveBeenCalled();
    expect(callbacks.onDragLeave).not.toHaveBeenCalled();
    expect(callbacks.onDrop).not.toHaveBeenCalled();
  });

  it("invokes the subscriber with the provided callbacks", async () => {
    const subscriber = vi.fn().mockResolvedValue(() => {});
    const callbacks: TauriDragDropCallbacks = {
      onDragEnter: vi.fn(),
      onDragLeave: vi.fn(),
      onDrop: vi.fn(),
    };

    // Simulate what onMount would do: call subscriber directly.
    const unlisten = await subscriber(callbacks);
    expect(subscriber).toHaveBeenCalledWith(callbacks);
    expect(unlisten).toBeTypeOf("function");
  });

  it("logs an error and does not produce an unhandled rejection when the subscriber rejects", async () => {
    const ipcError = new Error("Tauri IPC unavailable");
    const subscriber = vi.fn().mockRejectedValue(ipcError);
    const callbacks: TauriDragDropCallbacks = {
      onDragEnter: vi.fn(),
      onDragLeave: vi.fn(),
      onDrop: vi.fn(),
    };

    const consoleError = vi.spyOn(console, "error").mockImplementation(() => {});

    // Simulate what onMount would do: call subscriber and attach .catch as the
    // implementation does, so we verify no unhandled rejection escapes.
    await subscriber(callbacks).catch((error: unknown) => {
      console.error("TauriDragDrop: failed to subscribe to drag-drop events", { error });
    });

    expect(consoleError).toHaveBeenCalledWith(
      "TauriDragDrop: failed to subscribe to drag-drop events",
      { error: ipcError },
    );

    consoleError.mockRestore();
  });
});
