import {
  acpHostRpc,
  DESKTOP_GIT_CHANGED_EVENT,
  type DesktopFileViewerPanelProps,
  type HostScope,
} from "@camber/features/acp";
import { getUnknownErrorMessage } from "@camber/lib/errors";
import { invoke } from "@tauri-apps/api/core";
import { message } from "@tauri-apps/plugin-dialog";
import { promptSaveFile } from "./rpc/host";

// The expired remote session cannot open a save panel. Only a basename
// crosses into the local dialog and the user chooses the destination.
export async function recoverRemoteDraft(
  path: string,
  session: DesktopFileViewerPanelProps["editSession"],
  confirm: boolean,
): Promise<boolean> {
  const draft = session.draft;
  if (!draft) return true;
  const filename = path.split(/[\\/]/).pop() || "Recovered file";
  if (confirm) {
    const choice = await promptSaveFile(filename, true);
    if (choice !== "save") return choice === "discard" && session.draft === draft;
  }
  const saved = await acpHostRpc.saveTextFile({
    title: "Save a local copy",
    defaultFileName: filename,
    contents: draft.contents,
  });
  if (!saved || session.draft !== draft) return false;
  delete session.draft;
  return true;
}

export async function confirmInactiveDesktopFileClose(
  path: string,
  session: DesktopFileViewerPanelProps["editSession"],
  setDirty: (dirty: boolean) => void,
  {
    camberEditorAction,
    camberEditorWatch,
  }: Pick<HostScope["api"], "camberEditorAction" | "camberEditorWatch">,
  writeDraft: (original: string, contents: string) => Promise<void>,
  hostEvents: EventTarget,
): Promise<boolean> {
  const filename = path.split(/[\\/]/).pop() || path;
  try {
    await session.pendingSave;
    if (session.expired) return await recoverRemoteDraft(path, session, true);
    await session.pendingInput;
    const id = session.neovimID;
    const draft = session.draft;
    if (id) {
      const { state } = await camberEditorWatch({ id, revision: 0, textVersion: 0 });
      if (!state || (state.exited && state.error)) {
        throw new Error(state?.error ?? "Unable to check for unsaved changes.");
      }
      if (!state.modified || state.exited) return true;
    } else if (!draft) {
      return true;
    }

    const choice = await promptSaveFile(filename);
    if (choice !== "save") return choice === "discard";
    if (id) {
      await camberEditorAction({ id, action: "save" });
      const { state } = await camberEditorWatch({ id, revision: 0, textVersion: 0 });
      if (!state || state.modified || state.error) {
        throw new Error(state?.error ?? "The file still has unsaved changes.");
      }
    } else if (draft) {
      await writeDraft(draft.original, draft.contents);
    }
    delete session.draft;
    setDirty(false);
    hostEvents.dispatchEvent(new CustomEvent(DESKTOP_GIT_CHANGED_EVENT));
    return true;
  } catch (error) {
    const title = `Unable to close ${filename}`;
    const description = getUnknownErrorMessage(error);
    await invoke("show_error_dialog", { request: { title, message: description } }).catch(() =>
      message(description, { title, kind: "error" }),
    );
    return false;
  }
}
