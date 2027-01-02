import { RemoteTerminals } from "@camber/remote-client";
import type { ACPAgentServerConfig, ACPAgentServers, OpenAcpChatOptions } from "@camber/rpc";
import type { RemoteSession } from "./helperBridge";
import type { DesktopFileTree, DesktopHost } from "./host";

export class RemoteActionUnavailable extends Error {
  readonly code = "UNAVAILABLE";
  constructor(method: string) {
    super(`${method} is unavailable in a remote workspace`);
  }
}

type Route = "presentation" | "helper" | "workspace" | "terminal" | "unavailable";

// Compile-time coverage of the public DesktopHost surface. Private transport
// entry points are unavailable to remote workspaces.
export const desktopRoutes = {
  handleHostRequest: "unavailable",
  handleHelperRequest: "unavailable",
  handleHelperNotifications: "unavailable",
  jsonrpc: "helper",
  jsonrpcNotify: "helper",
  checkFileExists: "workspace",
  getFileIconDefinition: "presentation",
  setFileIconDefinitionResolver: "unavailable",
  getCodeSymbols: "unavailable",
  openExternalURL: "presentation",
  openFile: "workspace",
  openImageFile: "workspace",
  getUrlContents: "unavailable",
  getFileContents: "workspace",
  getImageFileData: "workspace",
  getPromptContext: "unavailable",
  openTerminal: "unavailable",
  listAssistantTerminals: "terminal",
  createAssistantTerminal: "terminal",
  deleteAssistantTerminal: "terminal",
  writeAssistantTerminal: "terminal",
  clearAssistantTerminal: "terminal",
  resizeAssistantTerminal: "terminal",
  closeAssistantTerminalsForWorktree: "terminal",
  closeAssistantTerminalsForProject: "terminal",
  showInfoMessage: "presentation",
  mcpOAuthCallback: "helper",
  openSettings: "presentation",
  selectProjectFolder: "workspace",
  selectProjectIconFile: "presentation",
  saveTextFile: "presentation",
  getDesktopSettings: "presentation",
  getDesktopAppVersion: "presentation",
  openDesktopChangelog: "unavailable",
  ready: "presentation",
  reportError: "presentation",
  reportEvent: "presentation",
  setColorTheme: "presentation",
  setDesktopThemePreference: "unavailable",
  setDesktopChatPreferences: "unavailable",
  setDesktopCodePreferences: "unavailable",
  setDesktopUseNeovim: "unavailable",
  setDesktopCursorBlink: "unavailable",
  setDesktopTerminalPreferences: "unavailable",
  setDesktopToolActivity: "unavailable",
  setDesktopSteerWithEnter: "unavailable",
  setDesktopWindowVibrancy: "unavailable",
  setDesktopAppIconVariant: "unavailable",
  setDesktopUpdateChannel: "unavailable",
  switchDesktopToStable: "unavailable",
  setDesktopFileOpener: "unavailable",
  openPathWithOpener: "workspace",
  openAssistantConfigWithOpener: "unavailable",
  showDesktopFileTreeContextMenu: "presentation",
  showDesktopContextMenu: "presentation",
  showDesktopQuotaPopover: "presentation",
  updateDesktopQuotaPopover: "presentation",
  closeDesktopQuotaPopover: "presentation",
  showDesktopSystemContextMenu: "presentation",
  fileIconDataUri: "unavailable",
  systemSymbolDataUri: "unavailable",
  formatConversationTimes: "presentation",
  showNativeConfirmDialog: "presentation",
  showNativeErrorDialog: "presentation",
  fileUrlPasteboardHasFiles: "presentation",
  revealPathInFinder: "unavailable",
  writeFileUrlToPasteboard: "unavailable",
  trashPath: "workspace",
  pasteFilesIntoDirectory: "workspace",
  listDirectoryTree: "workspace",
  listDirectorySubtree: "workspace",
  setACPAgentServers: "unavailable",
  openAcpChat: "presentation",
  closeAcpChat: "unavailable",
  setWebviewFocus: "presentation",
  upsertSecret: "helper",
  deleteSecret: "helper",
  listSecrets: "helper",
  getSecret: "helper",
  writeToClipboard: "presentation",
  writeImageToPasteboard: "workspace",
  writeImageDataToPasteboard: "presentation",
  getConversationCapability: "helper",
  getConfiguration: "helper",
  getContext: "unavailable",
  updateHelperConfig: "unavailable",
} as const satisfies Record<keyof DesktopHost, Route>;

export interface RemoteWindowPort {
  request(method: string, params: object): Promise<unknown>;
  capability(): Promise<unknown>;
  notify(method: string, params: object): Promise<void>;
  emit(command: string, args: unknown[]): void;
  // Only files explicitly selected on the viewing machine. A native clipboard
  // adapter can return these directly, without exposing client paths on RPC.
  clipboardFiles(): Promise<File[]>;
  homeDirectory: string;
  webview?: { events: EventTarget; remoteSession: RemoteSession; ready(): void };
}

const prefix = "camber/workspaceFiles/";

const listAgentServers = "camber/acpNav/listAgentServers";

function remoteAgentConfig(config: ACPAgentServerConfig): ACPAgentServerConfig {
  if (config.type !== "registry") {
    return {
      type: config.type,
      default_config_options: config.default_config_options,
      pinned_config_options: config.pinned_config_options,
    };
  }
  return {
    ...config,
    env: undefined,
    binary:
      config.binary &&
      Object.fromEntries(
        Object.entries(config.binary).map(([target, distribution]) => [
          target,
          {
            ...distribution,
            archive: distribution.archive
              .replace(/^(https?:\/\/)[^/]*@/i, "$1")
              .split(/[?#]/, 1)[0],
            env: undefined,
          },
        ]),
      ),
  };
}

function remoteAgentSettings(state: {
  agentServers?: ACPAgentServers;
  defaultAgentServer?: string;
  default_agent_server_pinned?: boolean;
}) {
  const agentServers = Object.fromEntries(
    Object.entries(state.agentServers ?? {})
      .filter(([id]) => id !== "local")
      .map(([id, config]) => [id, remoteAgentConfig(config)]),
  );
  return {
    ...state,
    agentServers,
    ...(state.defaultAgentServer === "local" && {
      defaultAgentServer: Object.keys(agentServers).sort()[0],
      default_agent_server_pinned: false,
    }),
  };
}

function parent(path: string): string {
  return path.slice(0, path.lastIndexOf("/")) || "/";
}

export class CompositeHost {
  readonly terminals: RemoteTerminals;
  private generation = 0;
  private disposed = false;
  private watches = new Map<
    string,
    {
      consumers: number;
      registered: boolean;
      pending: Promise<void>;
      timer?: ReturnType<typeof setTimeout>;
    }
  >();
  constructor(
    private readonly local: DesktopHost,
    private readonly remote: RemoteWindowPort,
  ) {
    this.terminals = new RemoteTerminals(remote.request, remote.emit, true);
  }

  retain(root: string): () => void {
    if (this.disposed) return () => {};
    let watch = this.watches.get(root);
    if (!watch) {
      watch = { consumers: 0, registered: false, pending: Promise.resolve() };
      this.watches.set(root, watch);
    }
    watch.consumers++;
    if (watch.consumers === 1) this.syncWatch(root);
    return () => {
      if (this.disposed) return;
      if (--watch.consumers === 0) this.syncWatch(root);
    };
  }

  private syncWatch(root: string) {
    const watch = this.watches.get(root)!;
    clearTimeout(watch.timer);
    const generation = this.generation;
    watch.pending = watch.pending
      .then(async () => {
        if (this.generation !== generation || this.watches.get(root) !== watch) return;
        if (watch.consumers === 0) {
          // Unwatch is idempotent, including after a lost watch response.
          await this.remote.request(prefix + "unwatch", { root });
          if (this.generation !== generation) return;
          watch.registered = false;
          if (!watch.consumers) this.watches.delete(root);
          return;
        }
        if (watch.registered) return;
        const result = (await this.remote.request(prefix + "watch", { root })) as {
          partial: boolean;
        };
        if (this.generation !== generation) return;
        watch.registered = true;
        if (result.partial) {
          // Partial can mean either an incomplete scan or a full socket. Poll the
          // visible view until registration becomes complete.
          this.retryWatch(root, watch);
        }
      })
      .catch((error) => {
        if (this.generation !== generation) return;
        this.local.reportError(error);
        this.retryWatch(root, watch);
      });
  }

  private retryWatch(
    root: string,
    watch: { consumers: number; registered: boolean; timer?: ReturnType<typeof setTimeout> },
  ) {
    if (this.watches.get(root) !== watch) return;
    clearTimeout(watch.timer);
    watch.timer = setTimeout(() => {
      if (this.watches.get(root) !== watch) return;
      if (watch.consumers) {
        watch.registered = false;
        this.refreshRoots([root]);
      }
      this.syncWatch(root);
    }, 5000);
  }

  async reattach() {
    if (this.disposed) return;
    this.generation++;
    const roots: string[] = [];
    for (const [root, watch] of this.watches) {
      clearTimeout(watch.timer);
      if (!watch.consumers) {
        this.watches.delete(root);
        continue;
      }
      roots.push(root);
      watch.pending = Promise.resolve();
      watch.registered = false;
      this.syncWatch(root);
    }
    this.refreshRoots(roots);
    await this.terminals.reattach();
  }

  dispose(): void {
    this.disposed = true;
    this.generation++;
    for (const watch of this.watches.values()) clearTimeout(watch.timer);
    this.watches.clear();
  }

  handleNotification(method: string, params: unknown): boolean {
    if (this.disposed) return false;
    if (this.terminals.notification(method, params)) return true;
    if (method !== "camber/workspaceFiles/didChange") return false;
    this.events.dispatchEvent(
      new CustomEvent("camber:desktop-file-tree-changed", { detail: params }),
    );
    return true;
  }

  private get events(): EventTarget {
    return this.remote.webview?.events ?? window;
  }

  private refreshRoots(roots: string[]) {
    this.events.dispatchEvent(
      new CustomEvent("camber:desktop-file-tree-changed", {
        detail: { resync: true, changes: roots.map((path) => ({ path, type: 2 })) },
      }),
    );
    this.events.dispatchEvent(new Event("camber:desktop-git-changed"));
  }

  private file(path: string, viewerRoot?: unknown) {
    if (path.startsWith("file://")) {
      const url = new URL(path);
      if (url.hostname && url.hostname !== "localhost")
        throw new Error("Expected a file on this server");
      path = decodeURIComponent(url.pathname);
    }
    if (!path.startsWith("/") || path.split("/").some((part) => part === ".." || part === ".")) {
      throw new Error("Expected an absolute server path");
    }
    // A restored viewer can mount before the tree or alongside a nested project's tree.
    const containsFile = (dir: string) => dir && path.startsWith(dir === "/" ? "/" : dir + "/");
    const root =
      (typeof viewerRoot === "string" && containsFile(viewerRoot) && viewerRoot) ||
      [...this.watches.keys(), this.remote.homeDirectory]
        .filter(containsFile)
        .sort((a, b) => b.length - a.length)[0] ||
      parent(path);
    return { root, path: path.slice(root === "/" ? 1 : root.length + 1) };
  }
  async tree(root: string, path: string, includeGitIgnored: boolean) {
    const tree = (await this.remote.request(prefix + "list", {
      root,
      path,
      includeGitIgnored,
    })) as DesktopFileTree;
    // The native tree defers every directory, including ones whose contents
    // cannot be read. An expansion attempts its own list and handles the error.
    return {
      ...tree,
      deferredDirectories: tree.entries
        .filter((entry) => entry.kind === "directory")
        .map((entry) => entry.relativePath),
    };
  }
  private async pickFolder() {
    let root = this.remote.homeDirectory || "/";
    for (;;) {
      const tree = await this.tree(root, ".", true);
      const children = tree.entries.filter((e) => e.kind === "directory");
      const selected = await this.local.showDesktopSystemContextMenu({
        position: { x: 24, y: 48 },
        items: [
          { kind: "action", id: "select", label: `Add ${root}` },
          { kind: "action", id: "up", label: "Parent folder", enabled: root !== "/" },
          ...children.map((e) => ({ kind: "action" as const, id: e.path, label: e.relativePath })),
        ],
      });
      if (!selected) return undefined;
      if (selected === "select") return { path: root, name: root.split("/").pop() || "/" };
      root = selected === "up" ? parent(root) : selected;
    }
  }

  async handleHostRequest(method: string, args: unknown[]): Promise<unknown> {
    if (this.disposed) throw new Error("Conversation window has expired");
    if (!Object.hasOwn(desktopRoutes, method)) throw new RemoteActionUnavailable(method);
    switch (desktopRoutes[method as keyof typeof desktopRoutes]) {
      case "unavailable":
        throw new RemoteActionUnavailable(method);
      case "presentation":
        return this.presentation(method, args);
      case "terminal":
        return this.terminals.handle(method, args);
      case "helper":
        return this.helper(method, args);
      case "workspace":
        return this.workspace(method, args);
    }
  }

  private presentation(method: string, args: unknown[]): unknown {
    if (this.remote.webview) {
      const { remoteSession, events } = this.remote.webview;
      switch (method) {
        case "ready":
          return this.remote.webview.ready();
        case "setColorTheme":
          return this.remote.emit("setTheme", args);
        case "setWebviewFocus":
          return this.remote.emit("setEditorFocused", args);
        case "openAcpChat": {
          const options = args[0] as OpenAcpChatOptions | undefined;
          if (options?.conversationId)
            this.remote.emit("setCurrentConversation", [options.conversationId]);
          return;
        }
        case "fileUrlPasteboardHasFiles":
          return this.local.fileUrlPasteboardHasFiles(remoteSession);
        case "selectProjectIconFile":
          return this.local.selectProjectIconFile(
            args[0] as Parameters<DesktopHost["selectProjectIconFile"]>[0],
            remoteSession,
          );
        case "saveTextFile":
          return this.local.saveTextFile(
            args[0] as Parameters<DesktopHost["saveTextFile"]>[0],
            remoteSession,
          );
        case "showDesktopContextMenu":
          return this.local.showDesktopContextMenu(
            args[0] as Parameters<DesktopHost["showDesktopContextMenu"]>[0],
            remoteSession,
          );
        case "showDesktopFileTreeContextMenu":
          return this.local.showDesktopFileTreeContextMenu(
            args[0] as Parameters<DesktopHost["showDesktopFileTreeContextMenu"]>[0],
            { remoteSession, events },
          );
      }
    }
    const fn = this.local[method as keyof DesktopHost] as (...args: unknown[]) => unknown;
    return fn.apply(this.local, args);
  }

  private async helper(method: string, args: unknown[]) {
    switch (method) {
      case "getConversationCapability":
        return this.remote.capability();
      case "getConfiguration": {
        const { agentServers } = remoteAgentSettings(
          (await this.remote.request(listAgentServers, {})) as Parameters<
            typeof remoteAgentSettings
          >[0],
        );
        const settings = await this.local.getConfiguration();
        return { ...settings, agentServers, acpAgentServers: agentServers };
      }
      case "jsonrpcNotify": {
        const name = args[0] as string;
        if (
          !name.startsWith("camber/") ||
          name.startsWith("camber/conversation/") ||
          name.startsWith("camber/primary/") ||
          name.startsWith("camber/acp/session/")
        )
          throw new RemoteActionUnavailable(name);
        return this.remote.notify(name, args[1] as object);
      }
      case "jsonrpc": {
        const name = args[0] as string;
        const params = (args[1] ?? {}) as Record<string, unknown>;
        if (
          name === "camber/acpNav/setAgentServers" ||
          name === "camber/acpNav/checkNativeProviders" ||
          name === "camber/acpNav/installNativeProvider" ||
          name === "camber/acpNav/installAgentServer"
        ) {
          throw new RemoteActionUnavailable(name);
        }
        const result = await this.remote.request(name, params);
        // Older helpers may return stored definitions with credentials.
        if (name === listAgentServers) {
          return remoteAgentSettings(result as Parameters<typeof remoteAgentSettings>[0]);
        }
        if (
          name === "camber/app/installAgentServer" ||
          name === "camber/app/removeAgentServer" ||
          name === "camber/app/setDefaultAgentServer" ||
          name === "camber/app/setAgentDefaultConfigOption"
        ) {
          const { state, config, ...fields } = result as {
            state: Parameters<typeof remoteAgentSettings>[0];
            config?: ACPAgentServerConfig;
          };
          return {
            ...fields,
            state: remoteAgentSettings(state),
            ...(config && { config: remoteAgentConfig(config) }),
          };
        }
        return result;
      }
      case "mcpOAuthCallback":
        return this.remote.request("camber/mcpOAuthCallback", { url: args[0] });
      default:
        return this.remote.request("camber/" + method, args[0] as object);
    }
  }

  private async workspace(method: string, args: unknown[]) {
    const path = args[0] as string;
    switch (method) {
      case "selectProjectFolder":
        return this.pickFolder();
      case "listDirectoryTree":
        return this.tree(path, ".", Boolean(args[1]));
      case "listDirectorySubtree":
        return this.tree(path, args[1] as string, Boolean(args[2]));
      case "checkFileExists":
        return (
          (await this.remote.request(prefix + "exists", this.file(path))) as { exists: boolean }
        ).exists;
      case "getFileContents":
        return this.remote.request(prefix + "read", this.file(path, args[1]));
      case "getImageFileData":
        return this.remote.request(prefix + "read", { ...this.file(path, args[1]), image: true });
      case "writeImageToPasteboard": {
        const { data } = (await this.remote.request(prefix + "read", {
          ...this.file(path),
          image: true,
        })) as { data: string };
        return this.local.writeImageDataToPasteboard(data);
      }
      case "trashPath":
        return this.remote.request(prefix + "trash", this.file(path));
      case "pasteFilesIntoDirectory": {
        const files = await this.remote.clipboardFiles();
        if (!files.length) throw new Error("No files available on the clipboard");
        let pasted = 0;
        for (const file of files) {
          if (
            file.size > 20 * 1024 * 1024 ||
            !file.name ||
            /[/\\]/.test(file.name) ||
            file.name === "." ||
            file.name === ".."
          )
            throw new Error("Invalid upload name or file exceeds 20 MiB");
          const data = await new Promise<string>((resolve, reject) => {
            const reader = new FileReader();
            reader.onerror = () => reject(reader.error);
            reader.onload = () => resolve(String(reader.result).split(",")[1]);
            reader.readAsDataURL(file);
          });
          await this.remote.request(prefix + "upload", { root: path, path: file.name, data });
          pasted++;
        }
        return { pasted };
      }
      case "openPathWithOpener":
      case "openFile":
      case "openImageFile": {
        if (typeof path !== "string") throw new RemoteActionUnavailable(method);
        if (method === "openPathWithOpener" && args[1] !== "amber" && args[1] !== "poolside")
          throw new RemoteActionUnavailable(method);
        const i = method === "openPathWithOpener" ? 2 : 1;
        this.events.dispatchEvent(
          new CustomEvent("camber:desktop-open-file-tab", {
            detail: { path, line: args[i], column: args[i + 1] },
            cancelable: true,
          }),
        );
        return;
      }
      default:
        throw new RemoteActionUnavailable(method);
    }
  }
}
