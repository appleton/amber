import { getUnknownErrorMessage } from "@camber/lib/errors";
import type { AssistantTerminalTab } from "@camber/rpc";
import type { SplitsController, Tab, TabID } from "@camber/splits";
import type { getCurrentAssistantTerminalRepo } from "../../../features/AssistantTerminalRepository.svelte";
import { normalizeWorkspacePath } from "../../../prompt/menus/files/fileSearch";
import {
  controllerForTab,
  type DesktopSplitsEntry,
  type DesktopTabDescriptor,
  type TerminalCreateOptions,
} from "./desktopSplitsCache";

export function desktopTerminalTabs(
  assistantTerminals: ReturnType<typeof getCurrentAssistantTerminalRepo>,
  currentWorktree: () => string,
  setDescriptor: (
    entry: DesktopSplitsEntry,
    tabId: TabID,
    descriptor: DesktopTabDescriptor,
  ) => void,
) {
  function createTerminalForTab(
    targetEntry: DesktopSplitsEntry,
    controller: SplitsController,
    tab: Tab,
    options: TerminalCreateOptions,
  ): Promise<AssistantTerminalTab | undefined> {
    const requestId = crypto.randomUUID();
    const worktreePath = options.worktreePath || currentWorktree();
    setDescriptor(targetEntry, tab.id, {
      kind: "terminal",
      worktreePath,
      status: "pending",
      requestId,
    });
    controller.updateTab(tab.id, {
      title: "Terminal",
      icon: null,
    });

    const promise = (async () => {
      if (targetEntry.disposed) {
        return undefined;
      }

      if (!worktreePath) {
        setTerminalFailed(targetEntry, tab.id, requestId, "No workspace is available.");
        return undefined;
      }

      try {
        const terminal = await assistantTerminals.createTab(
          worktreePath,
          options.command,
          options.env,
          options.commandMode,
          options.cwd,
        );
        if (!terminal) {
          setTerminalFailed(targetEntry, tab.id, requestId, "Terminal could not be created.");
          return undefined;
        }

        if (targetEntry.disposed) {
          await deleteTerminal(terminal.id);
          return undefined;
        }

        const currentDescriptor = targetEntry.descriptors[tab.id];
        if (currentDescriptor?.kind !== "terminal" || currentDescriptor.requestId !== requestId) {
          await deleteTerminal(terminal.id);
          return undefined;
        }

        setDescriptor(targetEntry, tab.id, {
          kind: "terminal",
          worktreePath: terminal.worktreePath,
          status: "ready",
          terminalId: terminal.id,
          requestId,
        });
        controllerForTab(targetEntry, tab.id)?.updateTab(tab.id, {
          title: terminalDisplayTitle(terminal),
          icon: null,
        });
        // Any focus request belongs to the action that opened the tab.
        // The user may have moved to a different tab while the shell started.
        return terminal;
      } catch (error) {
        setTerminalFailed(targetEntry, tab.id, requestId, getUnknownErrorMessage(error));
        return undefined;
      }
    })();

    targetEntry.terminalPromises.set(tab.id, promise);
    void promise.finally(() => {
      if (targetEntry.terminalPromises.get(tab.id) === promise)
        targetEntry.terminalPromises.delete(tab.id);
    });
    return promise;
  }

  function setTerminalFailed(
    targetEntry: DesktopSplitsEntry,
    tabId: TabID,
    requestId: string,
    error: string,
  ) {
    if (targetEntry.disposed) return;
    const descriptor = targetEntry.descriptors[tabId];
    if (descriptor?.kind !== "terminal" || descriptor.requestId !== requestId) return;
    setDescriptor(targetEntry, tabId, {
      ...descriptor,
      status: "failed",
      error,
    });
    controllerForTab(targetEntry, tabId)?.updateTab(tabId, {
      title: "Terminal failed",
      icon: null,
    });
  }

  async function deleteTerminal(terminalId: string) {
    try {
      await assistantTerminals.deleteTab(terminalId);
    } catch (error) {
      console.debug("Unable to delete assistant terminal", error);
    }
  }

  return { createTerminalForTab, deleteTerminal };
}
function formatTerminalCwdTitle(path: string | undefined): string {
  if (!path) return "Terminal";

  const normalized = normalizeWorkspacePath(path);
  if (!normalized) return "Terminal";

  const homePath = inferHomePath(normalized);
  if (!homePath) return normalized;
  if (normalized === homePath) return "~";

  return `~/${normalized.slice(homePath.length).replace(/^\/+/, "")}`;
}

export function terminalDisplayTitle(terminal: AssistantTerminalTab): string {
  return formatTerminalCwdTitle(terminal.cwd || terminal.worktreePath || terminal.title);
}

function inferHomePath(path: string): string | null {
  const posixHome = path.match(/^\/(?:Users|home)\/[^/]+(?=\/|$)/);
  if (posixHome) return posixHome[0];

  const windowsHome = path.match(/^[a-z]:\/Users\/[^/]+(?=\/|$)/i);
  return windowsHome?.[0] ?? null;
}
