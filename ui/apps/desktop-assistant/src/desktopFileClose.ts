import {
  acpHostRpc,
  DESKTOP_GIT_CHANGED_EVENT,
  type DesktopFileViewerPanelProps,
  type HostScope,
} from "@camber/features/acp";
import { getUnknownErrorMessage } from "@camber/lib/errors";
import { invoke } from "@tauri-apps/api/core";
import { ask, message } from "@tauri-apps/plugin-dialog";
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
  // A later tab may still veto window close. A local copy does not mark
  // a live remote buffer as saved.
  if (!confirm || session.expired) delete session.draft;
  return true;
}

type EditSession = DesktopFileViewerPanelProps["editSession"];

export async function editorWithTimeout<T>(work: Promise<T>): Promise<T> {
  let timer: ReturnType<typeof setTimeout> | undefined;
  try {
    return await Promise.race([
      work,
      new Promise<never>((_, reject) => {
        timer = setTimeout(() => reject(new Error("The editor did not respond.")), 5000);
      }),
    ]);
  } finally {
    clearTimeout(timer);
  }
}

// A failed status request is different from a failed save. Only the former
// offers recovery from the local mirror or an explicit close without checking.
export async function checkEditorForClose(
  path: string,
  session: EditSession,
  watch: HostScope["api"]["camberEditorWatch"],
) {
  const id = session.neovimID;
  const pending = session.pendingInput;
  if (!id) return false;
  try {
    const { state } = await editorWithTimeout(
      Promise.resolve(pending).then(() => watch({ id, revision: 0, textVersion: 0 })),
    );
    if (id !== session.neovimID || pending !== session.pendingInput) return false;
    // The user may cancel quit, then lose the host before this tab remounts.
    if (state?.modified && state.contents !== undefined) {
      session.draft = {
        original: session.draft?.original ?? session.neovimOriginal ?? "",
        contents: state.contents,
      };
    } else if (state && !state.modified && !state.error) {
      delete session.draft;
      if (state.contents !== undefined) session.neovimOriginal = state.contents;
    }
    if (state && !(state.exited && state.error)) return state;
  } catch {
    // Offline or no longer attached to this editor.
  }
  if (id !== session.neovimID || pending !== session.pendingInput) return false;
  const confirmed = session.draft
    ? await recoverRemoteDraft(path, session, true)
    : (await ask("Amber can’t check this editor for unsaved changes. Closing it may lose edits.", {
        title: "Close " + (path.split(/[\\/]/).pop() || "file") + " anyway?",
        kind: "warning",
        okLabel: "Close Anyway",
        cancelLabel: "Cancel",
      })) && !session.draft;
  return confirmed && id === session.neovimID && pending === session.pendingInput;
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
  const owner = session.confirmClose;
  try {
    await session.pendingSave;
    if (session.confirmClose !== owner) return false;
    if (session.expired) return await recoverRemoteDraft(path, session, true);
    const id = session.neovimID;
    const pending = session.pendingInput;
    if (id) {
      const state = await checkEditorForClose(path, session, camberEditorWatch);
      if (session.confirmClose !== owner) return false;
      if (typeof state === "boolean") return state;
      setDirty(!!session.draft);
      if (!state.modified || state.exited) return true;
    } else if (!session.draft) {
      return true;
    }

    const draft = session.draft;
    const unchanged = () =>
      session.confirmClose === owner &&
      !session.expired &&
      session.neovimID === id &&
      session.pendingInput === pending &&
      session.draft === draft;
    const choice = await promptSaveFile(filename);
    if (!unchanged() || session.pendingSave) return false;
    if (choice !== "save") return choice === "discard";
    // A remounted editor waits for pendingSave before reading the file. Only
    // the original owner may approve closing the tab after the write.
    async function save() {
      if (id) {
        await camberEditorAction({ id, action: "save" });
        const { state } = await camberEditorWatch({ id, revision: 0, textVersion: 0 });
        if (!state || state.modified || state.error) {
          throw new Error(state?.error ?? "The file still has unsaved changes.");
        }
      } else if (draft) {
        await writeDraft(draft.original, draft.contents);
      }
      hostEvents.dispatchEvent(new CustomEvent(DESKTOP_GIT_CHANGED_EVENT));
      if (session.draft !== draft) {
        if (!id && draft) {
          session.draft = {
            original: draft.contents,
            contents: session.draft?.contents ?? draft.original,
          };
          setDirty(true);
        }
        return false;
      }
      if (session.neovimID !== id || session.pendingInput !== pending || session.expired)
        return false;
      delete session.draft;
      setDirty(false);
      return session.confirmClose === owner;
    }
    const saving = save();
    // The close request reports write errors. A viewer waiting to remount
    // should still load the unsaved draft after a failed write.
    session.pendingSave = saving.catch(() => false);
    try {
      return await saving;
    } finally {
      delete session.pendingSave;
    }
  } catch (error) {
    const title = `Unable to close ${filename}`;
    const description = getUnknownErrorMessage(error);
    await invoke("show_error_dialog", { request: { title, message: description } }).catch(() =>
      message(description, { title, kind: "error" }),
    );
    return false;
  }
}
