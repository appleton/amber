import { isLocalVisualizationPath, type MarkdownHostAdapter } from "@camber/components/markdown";
import * as api from "@camber/helperapi";
import { normalize, relative } from "@camber/lib/path";
import { InfoMessageType } from "@camber/rpc";
import { get } from "svelte/store";
import { requestDesktopFilePromptChip } from "./components/chat/desktopFilePromptChip";
import {
  performDesktopFilesTreeAction,
  type DesktopFileTreeContextMenuActionPayload,
  type DesktopFilesTreeActionRPC,
} from "./components/chat/desktopFilesTreeActions";
import type {
  DesktopFileTreeContextMenuOpener,
  DesktopFileTreeContextMenuRequest,
} from "./components/chat/desktopFilesTreeContextMenu";
import { desktopHostEvents } from "./components/chat/desktopHostEvents";
import { slashCommandIcon } from "./components/chat/goalPresentation";
import { getInstalledSkills } from "./components/chat/menus/command/InstalledSkillsRepository.svelte";
import { resolvedSlashCommandNames } from "./components/chat/menus/command/serverCommands";
import { getACPChatSessionScope } from "./features/ChatSessionScope.svelte";
import { appState, trackClick, type AppState } from "./hostAdapter";
import { rpc, type RPCClient } from "./hostRpc";
import type { HostScope } from "./hostScope";

interface DesktopSettings {
  fileOpenerId: string;
  fileOpeners: DesktopFileOpener[];
  desktopOpeners: DesktopFileOpener[];
}

interface DesktopFileOpener {
  id: string;
  label: string;
}

type DesktopMarkdownRPC = RPCClient & {
  getDesktopSettings(): Promise<DesktopSettings>;
  openPathWithOpener(path: string, openerId: string, line?: number, column?: number): Promise<void>;
  showDesktopFileTreeContextMenu(request: DesktopFileTreeContextMenuRequest): Promise<void>;
  revealPathInFinder(path: string): Promise<void>;
  writeFileUrlToPasteboard(path: string, operation: "copy" | "cut"): Promise<void>;
  pasteFilesIntoDirectory(destination: string): Promise<unknown>;
  trashPath(path: string): Promise<void>;
} & DesktopFilesTreeActionRPC;

const DESKTOP_OPEN_FILE_TAB_EVENT = "camber:desktop-open-file-tab";
const DESKTOP_FILE_TREE_CONTEXT_MENU_ACTION_EVENT = "camber:desktop-file-tree-context-menu-action";

export const markdownHost = createMarkdownHost({ appState, rpc, api, hostId: "local" });

export function getMarkdownHost(host: HostScope): MarkdownHostAdapter {
  if (
    host.hostId === "local" &&
    host.rpc === rpc &&
    host.appState === appState &&
    host.api === api
  ) {
    return markdownHost;
  }
  return createMarkdownHost(host);
}

function createMarkdownHost(host: HostScope): MarkdownHostAdapter {
  const { appState, rpc, api, hostId } = host;
  const desktopRpc = rpc as DesktopMarkdownRPC;
  const installedSkills = getInstalledSkills(api);
  const isDesktopHost = () => get(appState).environment.assistantHost === "desktop";

  return {
    state: appState,
    checkFileExists(path) {
      return rpc.checkFileExists(path);
    },
    async openFile(path, line, column, options) {
      if (!isDesktopHost()) {
        return rpc.openFile(path, line, column);
      }

      if (options?.preferredEditor) {
        const settings = await desktopRpc.getDesktopSettings();
        return desktopRpc.openPathWithOpener(
          path,
          settings.fileOpenerId || "default",
          line,
          column,
        );
      }

      // The native PDF renderer is available on macOS. Never send a remote
      // path to the local machine's system viewer.
      if (
        hostId === "local" &&
        /\.pdf$/i.test(path) &&
        get(appState).environment.operatingSystem !== "darwin"
      ) {
        return desktopRpc.openPathWithOpener(path, "default", line, column);
      }

      window.dispatchEvent(
        new CustomEvent(DESKTOP_OPEN_FILE_TAB_EVENT, {
          detail: {
            path,
            line,
            column,
            ...(hostId === "local" && !line && /\.html?$/i.test(path) && { previewHtml: true }),
            ...(hostId === "local" ? {} : { hostId }),
          },
          cancelable: true,
        }),
      );
    },
    async showFileContextMenu({ path, position }) {
      if (!isDesktopHost()) return;

      const settings = await desktopRpc.getDesktopSettings();
      const hostEvents = desktopHostEvents(host);
      const requestId = crypto.randomUUID();
      const entry = {
        path,
        relativePath: relativePathForFile(path, get(appState).workspaces),
        kind: "file" as const,
      };

      const onContextMenuAction = (event: Event) => {
        const payload = (event as CustomEvent<DesktopFileTreeContextMenuActionPayload>).detail;
        if (payload.requestId !== requestId) return;
        cleanup();

        void performDesktopFilesTreeAction({
          payload,
          entry,
          currentFileOpenerId: settings.fileOpenerId || "default",
          rpc: desktopRpc,
          openTerminal: (cwd) => desktopRpc.openTerminal(undefined, cwd),
          insertFileChip: (path) => requestDesktopFilePromptChip(path, hostId),
        });
      };

      const cleanup = () => {
        window.clearTimeout(timeout);
        hostEvents.removeEventListener(
          DESKTOP_FILE_TREE_CONTEXT_MENU_ACTION_EVENT,
          onContextMenuAction,
        );
      };

      const timeout = window.setTimeout(cleanup, 30_000);
      hostEvents.addEventListener(DESKTOP_FILE_TREE_CONTEXT_MENU_ACTION_EVENT, onContextMenuAction);

      try {
        await desktopRpc.showDesktopFileTreeContextMenu({
          requestId,
          item: { kind: "file" },
          position,
          currentOpenerId: settings.fileOpenerId || "default",
          fileOpeners: contextMenuOpeners(settings.fileOpeners),
          desktopOpeners: contextMenuOpeners(settings.desktopOpeners),
        });
      } catch (error) {
        cleanup();
        return rpc.showInfoMessage(
          `Unable to show file menu: ${error instanceof Error ? error.message : String(error)}`,
          InfoMessageType.error,
        );
      }
    },
    openImageFile(svgContent, filename) {
      return rpc.openImageFile(svgContent, filename);
    },
    getImageFileData(path, inlinePreview) {
      return inlinePreview
        ? rpc.getImageFileData(path, undefined, true)
        : rpc.getImageFileData(path);
    },
    get readVisualizationFile() {
      // IDE native bridges and their read limits need separate verification
      // before executing untrusted scripts in those hosts.
      if (!isDesktopHost()) return undefined;
      return async (path: string) => {
        if (!isLocalVisualizationPath(path)) throw new Error("Invalid visualization file path.");
        return (await rpc.getFileContents(path))?.content;
      };
    },
    openTerminal(command) {
      return rpc.openTerminal(command);
    },
    writeToClipboard(text) {
      return rpc.writeToClipboard?.(text);
    },
    onCopyError(error) {
      return rpc.showInfoMessage(
        `Error copying to clipboard: ${error.message}`,
        InfoMessageType.error,
      );
    },
    getSlashCommands() {
      let chatSession;
      try {
        chatSession = getACPChatSessionScope();
      } catch {
        return { skills: [], commands: [] };
      }
      return resolvedSlashCommandNames(chatSession.availableCommands, installedSkills.commands);
    },
    getSlashCommandIcon: slashCommandIcon,
    trackClick,
  };
}

function contextMenuOpeners(openers: DesktopFileOpener[] = []): DesktopFileTreeContextMenuOpener[] {
  return openers.map(({ id, label }) => ({ id, label }));
}

function relativePathForFile(path: string, workspaces: AppState["workspaces"]): string {
  const normalizedPath = normalize(path);
  const workspace = workspaces.find((candidate) => {
    const workspacePath = normalize(candidate.path);
    return normalizedPath === workspacePath || normalizedPath.startsWith(`${workspacePath}/`);
  });

  if (!workspace) return path;

  const nextRelativePath = normalize(relative(normalize(workspace.path), normalizedPath));
  if (!nextRelativePath || nextRelativePath === "." || nextRelativePath.startsWith("../")) {
    return path;
  }
  return nextRelativePath;
}
