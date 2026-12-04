// Native commands return bytes only for the current clipboard selection or
// paths from the most recent OS drop into this window. These are client-side
// user gestures. Workspace RPC never receives a path from the Mac.
import type { TauriDragDropCallbacks } from "@camber/assistant/tauri-drag-drop";
import { INFO_MESSAGE_EVENT, InfoMessageType } from "@camber/rpc";
import { invoke } from "@tauri-apps/api/core";
import { getCurrentWebview } from "@tauri-apps/api/webview";

interface ImportedFile {
  name: string;
  mimeType: string;
  data: string;
}
function fileFromImport(item: ImportedFile): File {
  if (
    !item.name ||
    /[/\\]/.test(item.name) ||
    item.data.length > 4 * Math.ceil((20 * 1024 * 1024) / 3)
  ) {
    throw new Error("Invalid client file or file exceeds 20 MiB");
  }
  const binary = atob(item.data);
  const bytes = Uint8Array.from(binary, (char) => char.charCodeAt(0));
  return new File([bytes], item.name, { type: item.mimeType });
}
export async function clipboardFiles(): Promise<File[]> {
  const items = await invoke<ImportedFile[]>("read_clipboard_file_contents");
  return items.map(fileFromImport);
}
export function remoteDragDropSubscriber(callbacks: TauriDragDropCallbacks) {
  return getCurrentWebview().onDragDropEvent(async ({ payload }) => {
    if (payload.type === "enter") callbacks.onDragEnter();
    if (payload.type === "leave" || payload.type === "drop") callbacks.onDragLeave();
    if (payload.type !== "drop") return;
    try {
      const items = await invoke<ImportedFile[]>("take_dropped_file_contents");
      const consumed = !window.dispatchEvent(
        new CustomEvent("camber:desktop-client-files", {
          cancelable: true,
          detail: items.map(fileFromImport),
        }),
      );
      if (!consumed) throw new Error("Select a conversation before dropping files");
    } catch (error) {
      window.dispatchEvent(
        new CustomEvent(INFO_MESSAGE_EVENT, {
          detail: {
            message: `File attachment failed: ${String(error)}`,
            type: InfoMessageType.error,
          },
        }),
      );
    }
  });
}
