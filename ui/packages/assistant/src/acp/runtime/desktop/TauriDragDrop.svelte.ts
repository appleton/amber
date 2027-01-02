import { videoMimeType } from "@camber/components/assistant-ui";
import {
  attachmentDropIndicator,
  attachmentTargetAt,
  type DropPoint,
  requestDesktopFilePromptChip,
  requestDesktopImageAttachment,
  requestDesktopVideoAttachment,
} from "@camber/features/acp";
import { onMount } from "svelte";

export interface TauriDragDropCallbacks {
  // Called on entry and on each move through the window.
  onDragEnter(position: DropPoint): void;
  // Called when the drag leaves the window or is cancelled.
  onDragLeave(): void;
  // Called with the dropped file paths when the user releases.
  onDrop(
    paths: string[],
    position: DropPoint,
    readVideoFile?: (path: string) => Promise<ArrayBuffer>,
  ): void;
}

// A function that subscribes to native drag-drop events and forwards them to
// the provided callbacks. Returns a cleanup/unlisten function. This type is
// intentionally loose so that the `assistant` package does not depend on
// `@tauri-apps/api` directly — the `desktop-assistant` app injects the real
// implementation; tests and non-Tauri hosts supply a no-op.
export type TauriDragDropSubscriber = (callbacks: TauriDragDropCallbacks) => Promise<() => void>;

// Svelte integration: wire drag-drop events during component init.
// Pass a `subscriber` that wraps `getCurrentWebview().onDragDropEvent(…)` from
// the desktop app. When no subscriber is provided (non-Tauri hosts, tests),
// the function is a safe no-op.
export function initTauriDragDrop(
  callbacks: TauriDragDropCallbacks,
  subscriber?: TauriDragDropSubscriber,
): void {
  if (!subscriber) return;

  onMount(() => {
    let cleanup: (() => void) | undefined;
    let disposed = false;

    void subscriber(callbacks)
      .then((unlisten) => {
        if (disposed) {
          unlisten();
          return;
        }
        cleanup = unlisten;
      })
      .catch((error: unknown) => {
        console.error("TauriDragDrop: failed to subscribe to drag-drop events", { error });
      });

    return () => {
      disposed = true;
      callbacks.onDragLeave();
      cleanup?.();
    };
  });
}

// Minimal RPC surface needed for image-file detection on drop.
export interface TauriDragDropRPC {
  getImageFileData(path: string): Promise<{ data: string; mimeType: string } | undefined>;
}

// Send images as inline data and videos as paths with a lazy preview.
// Ordinary files keep the inline file chip.
export function makeTauriDragDropCallbacks({
  rpc,
  dropRemoteFiles,
}: {
  rpc?: TauriDragDropRPC;
  dropRemoteFiles?: (hostId: string, target: EventTarget) => void;
} = {}): TauriDragDropCallbacks {
  const highlight = attachmentDropIndicator();
  return {
    onDragEnter(position) {
      highlight(attachmentTargetAt(position));
    },
    onDragLeave() {
      highlight();
    },
    onDrop(paths, position, readVideoFile) {
      highlight();
      const target = attachmentTargetAt(position);
      if (!target || !paths.length) return;
      const { prompt, hostId } = target;
      target.reveal();
      if (hostId !== "local") {
        dropRemoteFiles?.(hostId, prompt);
        return;
      }
      // Process asynchronously so the drag-state reset is not blocked, but
      // sequential to preserve drop order.
      void (async () => {
        for (const path of paths) {
          const mimeType = videoMimeType(path);
          if (mimeType && readVideoFile) {
            // Keep the path as the attachment. Only the receiving prompt loads a preview.
            if (
              requestDesktopVideoAttachment(
                {
                  path,
                  load: async () => new Blob([await readVideoFile(path)], { type: mimeType }),
                },
                prompt,
              )
            )
              continue;
          }
          if (rpc) {
            const image = await rpc.getImageFileData(path);
            if (image) {
              const name = path.split("/").pop() ?? path;
              requestDesktopImageAttachment(
                { name, data: image.data, mimeType: image.mimeType },
                hostId,
                prompt,
              );
              continue;
            }
          }
          requestDesktopFilePromptChip(path, hostId, prompt);
        }
      })();
    },
  };
}
