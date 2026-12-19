import {
  buildDesktopFileTreeContextMenuSpec,
  decodeFileTreeActionId,
  desktopFileTreeContextMenuNeedsPasteboard,
  fileTreeSpecToGenericSpec,
  resolveNativeMenuTheme,
  type DesktopContextMenuRequest,
  type DesktopQuotaPopoverContent,
  type DesktopQuotaPopoverRequest,
  type DesktopSystemContextMenuRequest,
  type NativeConfirmationRequest,
  type NativeErrorRequest,
} from "@camber/features/acp";
import type {
  DeleteSecretParams,
  GetSecretParams,
  ListSecretsParams,
  UpsertSecretParams,
} from "@camber/helperapi/schemas";
import { getUnknownErrorMessage } from "@camber/lib/errors";
import { negotiateSubscription } from "@camber/remote-client";
import {
  INFO_MESSAGE_EVENT,
  InfoMessageType,
  type ACPAgentServers,
  type AssistantTerminalTab,
  type ImageFileData,
  type OpenAcpChatOptions,
  type SaveTextFileOptions,
} from "@camber/rpc";
import { webviewCommandForHelperNotification } from "@camber/rpc/assistant";
import { getVersion } from "@tauri-apps/api/app";
import { Channel, invoke } from "@tauri-apps/api/core";
import { LogicalPosition } from "@tauri-apps/api/dpi";
import { Menu, type MenuOptions } from "@tauri-apps/api/menu";
import { getCurrentWindow } from "@tauri-apps/api/window";
import { ask, message, open, save } from "@tauri-apps/plugin-dialog";

import { logStartupDiagnostic } from "../startupDiagnostics";
import { clipboardFiles } from "./clientFileImports";
import { CompositeHost, RemoteActionUnavailable } from "./compositeHost";

const WEBVIEW_RESPONSE_EVENT = "camber:desktop:webview-response";
// Notification handlers are synchronous in the webview. If no response comes
// back promptly, the webview was reloaded or the bridge message was lost; fail
// before the native 30-second ACK timeout so it can retry the batch safely.
const HELPER_NOTIFICATION_WEBVIEW_TIMEOUT_MS = 10_000;
// Native delivery owns the renewable idle deadline. Retire the matching webview
// listener when that subscription stops or its bridge generation goes away.
const deliveries = new Map<string, AbortController>();
function retireDeliveries(subscriptionId?: string) {
  for (const [id, call] of deliveries) {
    if (subscriptionId === undefined || subscriptionId === id) {
      deliveries.delete(id);
      call.abort();
    }
  }
}

// The helper waits 15s for camber/desktopApp/* answers; fail first with a reason.
const DESKTOP_APP_REQUEST_TIMEOUT_MS = 10_000;
export const DESKTOP_SETTINGS_CHANGED_EVENT = "camber:desktop-settings-changed";
export const DESKTOP_OPEN_SETTINGS_PANEL_EVENT = "camber:desktop-open-settings-panel";
export const DESKTOP_NEW_CONVERSATION_EVENT = "camber:desktop-new-conversation";
export const DESKTOP_NEW_PROJECT_EVENT = "camber:desktop-new-project";
export const DESKTOP_OPEN_HOSTS_EVENT = "camber:desktop-open-hosts";
export const DESKTOP_OPEN_IN_IDE_EVENT = "camber:desktop-open-in-ide";
export const DESKTOP_DEEP_LINK_EVENT = "camber:desktop-deep-link";
// OAuth redirect deep links (must match the helper's DeepLinkOAuthRedirectURI):
// the browser lands here after sign-in and the OS hands the URL to this app,
// which forwards it to the helper to complete the pending flow.
export const MCP_OAUTH_CALLBACK_DEEP_LINK = "camber://oauth/callback";
export const DESKTOP_NEW_TAB_EVENT = "camber:desktop-new-tab";
export const DESKTOP_OPEN_CONVERSATION_SEARCH_EVENT = "camber:desktop-open-conversation-search";
export const DESKTOP_CLOSE_TAB_EVENT = "camber:desktop-close-tab";
export const DESKTOP_REOPEN_CLOSED_TAB_EVENT = "camber:desktop-reopen-closed-tab";
export const DESKTOP_OPEN_FILE_TAB_EVENT = "camber:desktop-open-file-tab";
export const DESKTOP_SELECT_PREVIOUS_TAB_EVENT = "camber:desktop-select-previous-tab";
export const DESKTOP_SELECT_NEXT_TAB_EVENT = "camber:desktop-select-next-tab";
export const DESKTOP_SPLIT_RIGHT_EVENT = "camber:desktop-split-right";
export const DESKTOP_SPLIT_DOWN_EVENT = "camber:desktop-split-down";
export const DESKTOP_TOGGLE_LEFT_SIDEBAR_EVENT = "camber:desktop-toggle-left-sidebar";
export const DESKTOP_TOGGLE_RIGHT_SIDEBAR_EVENT = "camber:desktop-toggle-right-sidebar";
export const DESKTOP_TOGGLE_BOTTOM_PANEL_EVENT = "camber:desktop-toggle-bottom-panel";
export const DESKTOP_SAVE_LAYOUT_AS_DEFAULT_EVENT = "camber:desktop-save-layout-as-default";
export const DESKTOP_CHECK_FOR_UPDATES_EVENT = "camber:desktop-check-for-updates";
export const DESKTOP_STABLE_UPDATE_OFFERED_EVENT = "camber:desktop-stable-update-offered";
export const DESKTOP_UPDATE_PROGRESS_EVENT = "camber:desktop-update-progress";
export const DESKTOP_BUNDLE_REPLACED_EVENT = "camber:desktop-bundle-replaced";
export const DESKTOP_NAVIGATE_BACK_EVENT = "camber:desktop-navigate-back";
export const DESKTOP_NAVIGATE_FORWARD_EVENT = "camber:desktop-navigate-forward";
export const DESKTOP_NAVIGATION_AVAILABILITY_EVENT = "camber:desktop-navigation-availability";
export const DESKTOP_CLOSE_WINDOW_EVENT = "camber:desktop-close-window";
export const DESKTOP_FILE_TREE_CONTEXT_MENU_ACTION_EVENT =
  "camber:desktop-file-tree-context-menu-action";
export const DESKTOP_FILE_TREE_CHANGED_EVENT = "camber:desktop-file-tree-changed";

type TauriMenuItemOptions = NonNullable<MenuOptions["items"]>[number];

const DESKTOP_SYSTEM_CONTEXT_MENU_CLOSE_DELAY_MS = 30_000;

let activeDesktopSystemContextMenu: { menu: Menu; dismiss: () => Promise<void> } | undefined;

type AssistantTerminalCommandMode = "interactive" | "nonInteractive" | "agentLogin";
export const TERMINAL_DID_OPEN_EVENT = "camber:assistant-terminal-did-open";
export const TERMINAL_DID_UPDATE_EVENT = "camber:assistant-terminal-did-update";
export const TERMINAL_DID_WRITE_EVENT = "camber:assistant-terminal-did-write";
export const TERMINAL_DID_EXIT_EVENT = "camber:assistant-terminal-did-exit";
export const TERMINAL_DID_CLOSE_EVENT = "camber:assistant-terminal-did-close";

export interface DesktopSettings {
  themePreference: DesktopThemePreference;
  chatFontSize: number;
  codeFontFamily: string;
  codeFontFamilies: string[];
  codeFontSize: number;
  editorCursorBlink: boolean;
  useNeovim?: boolean;
  terminalFontFamily: string;
  terminalFontFamilies: string[];
  terminalFontSize: number;
  terminalCursorStyle: DesktopTerminalCursorStyle;
  terminalCursorBlink: boolean;
  toolActivity: DesktopToolActivity;
  steerWithEnter: boolean;
  windowVibrancy: boolean;
  appIconVariant: AppIconVariant;
  updateChannel: DesktopUpdateChannel;
  nativeProvidersEnabled?: boolean;
  fileOpenerId: string;
  fileOpeners: DesktopFileOpener[];
  desktopOpeners: DesktopFileOpener[];
}

export interface HelperNotificationBatchApplyResult {
  /** Original native notifications applied in order before the first failure. */
  applied: number;
  error?: string;
}

/**
 * The macOS accent colours, resolved under each appearance because they differ
 * (a purple accent is #953D96 in light and #A550A7 in dark). `null` off macOS.
 * See src-tauri/src/system_accent.rs.
 */
export interface SystemAccentColors {
  light: SystemAccentPalette;
  dark: SystemAccentPalette;
}

export interface SystemAccentPalette {
  /** `NSColor.controlAccentColor`. */
  accent: string;
  /** Black or white, whichever AppKit would draw on top of `accent`. */
  foreground: string;
  /** `NSColor.selectedTextBackgroundColor`. */
  selection: string;
}

export type DesktopThemePreference = "system" | "light" | "dark";
export type AppIconVariant = "default" | "plain";

export type DesktopTerminalCursorStyle = "block" | "bar" | "underline";
export type DesktopToolActivity = "detailed" | "grouped" | "compact";
export type DesktopUpdateChannel = "stable" | "nightly";

/** Update available on the selected channel's feed. */
export interface DesktopUpdateInfo {
  version: string;
  downloaded: boolean;
  /** Release notes from the update feed (the CrabNebula release notes). */
  notes?: string | null;
}

export interface DesktopStableSwitchResult {
  status: "alreadyStable" | "noUpdate" | "cancelled" | "available";
  currentVersion: string;
  version?: string;
  notes?: string | null;
}

export interface DesktopFileOpener {
  id: string;
  label: string;
  kind: "inApp" | "default" | "editorEnv" | "application" | "terminal";
  appPath?: string;
  bundleId?: string;
  iconDataUri?: string;
}

export interface DesktopOpenFileTabPayload {
  path: string;
  line?: number;
  column?: number;
}

export interface DesktopTextFile {
  path: string;
  contents: string;
}

export interface DesktopFileTree {
  rootPath: string;
  entries: DesktopFileTreeEntry[];
  deferredDirectories: string[];
  gitStatus: DesktopFileTreeGitStatusEntry[];
}

export interface DesktopFileTreeEntry {
  path: string;
  relativePath: string;
  kind: "directory" | "file";
  gitIgnored: boolean;
}

export interface DesktopFileTreeChangedPayload {
  changes: DesktopFileTreeChange[];
}

export interface DesktopFileTreeChange {
  path: string;
  type: number;
}

export type DesktopFileTreeContextMenuAction =
  | "open"
  | "openWith"
  | "revealInFinder"
  | "openInTerminal"
  | "addFileToChat"
  | "viewDiff"
  | "cut"
  | "copy"
  | "paste"
  | "copyPath"
  | "copyRelativePath"
  | "delete"
  // Git actions used by the changes-list variant of the context menu.
  | "gitStage"
  | "gitUnstage"
  | "gitDiscard";

export interface DesktopFileTreeContextMenuActionPayload {
  requestId: string;
  action: DesktopFileTreeContextMenuAction;
  openerId?: string;
}

export interface DesktopFileTreeContextMenuRequest {
  requestId: string;
  item: {
    kind: DesktopFileTreeEntry["kind"];
  };
  position: {
    x: number;
    y: number;
  };
  currentOpenerId: string;
  fileOpeners: DesktopFileTreeContextMenuOpener[];
  desktopOpeners: DesktopFileTreeContextMenuOpener[];
}

export interface DesktopFileTreeContextMenuOpener {
  id: string;
  label: string;
}

export type DesktopFilePasteboardOperation = "copy" | "cut";

export interface DesktopFilePasteResult {
  pasted: number;
}

export interface DesktopFileTreeGitStatusEntry {
  path: string;
  status: DesktopFileTreeGitStatus;
}

export type DesktopFileTreeGitStatus =
  | "added"
  | "deleted"
  | "ignored"
  | "modified"
  | "renamed"
  | "untracked";

interface ProjectFolder {
  path: string;
  name: string;
}

export interface DesktopInitialState {
  userSettings: {
    uri: string;
    agentServers?: ACPAgentServers;
    [key: string]: unknown;
  };
  environment: Record<string, unknown>;
  workspaces: unknown[];
  keybindings: Record<string, string | undefined>;
  [key: string]: unknown;
}

export interface HelperJsonRpcError {
  message: string;
  code?: number;
  data?: unknown;
}

export interface HelperJsonRpcRequestEvent {
  id: unknown;
  method: string;
  params: unknown;
}

export interface HelperJsonRpcNotificationEvent {
  method: string;
  params: unknown;
}

export interface HelperJsonRpcNotificationBatchEvent {
  id: number;
  notifications: HelperJsonRpcNotificationEvent[];
}

interface PrimaryConversationBridge {
  endpoint: string;
  capability: {
    batchDelivery?: boolean;
    turnPaging?: boolean;
    packedTail?: boolean;
    pagedHistory?: boolean;
    deferSettledTools?: boolean;
    boundedTail?: boolean;
    protocolVersion: 2;
    storeId: string;
    mode: "owned";
  };
}

// Module state belongs to this document and is discarded on webview reload.
let primaryBridge: PrimaryConversationBridge | null = null;
let bridgeStartupError: unknown;
let bindingEndpoint: string | undefined;
let bridgeRetired = false;
let reconnect: Promise<PrimaryConversationBridge["capability"]> | undefined;
let negotiatedStoreId: string | undefined;
let documentRetired = false;
let reconnectTimer: number | undefined;
let signalConnection: (
  command: "conversationDisconnected" | "conversationResyncRequired",
  isCurrent: () => boolean,
) => void;
let finishBridgeSetup!: () => void;
const bridgeSetup = new Promise<void>((resolve) => {
  finishBridgeSetup = resolve;
});
let applyPrivateBatch: (
  batch: HelperJsonRpcNotificationBatchEvent,
  isCurrent: () => boolean,
) => Promise<HelperNotificationBatchApplyResult>;

type WebviewResponsePayload = {
  requestId: string;
  response?: unknown;
  error?: unknown;
};

export type WebviewResponseSender = (command: string, payload: WebviewResponsePayload) => void;

// One native binding per document, including helpers imported directly by the file viewer.

export class DesktopHost {
  private static current?: DesktopHost;
  static get remoteWorkspace() {
    return DesktopHost.current?.composite;
  }
  private readonly composite?: CompositeHost;
  private fileIconDefinitionResolver?: (iconName: string) => Promise<string | undefined>;
  private readonly webviewReady: Promise<void>;
  private resolveReady!: () => void;
  #quotaPopoverCommands = Promise.resolve();

  constructor(
    private readonly initialState: DesktopInitialState,
    private readonly postWebviewMessage: (message: {
      command: string;
      payload: unknown[];
      requestId: string;
    }) => void,
  ) {
    if (initialState.environment.isRemote === true) {
      this.composite = new CompositeHost(this, {
        homeDirectory: String(initialState.homeDirectory || ""),
        request: helperJsonRpc,
        notify: helperJsonRpcNotify,
        capability: () => this.getConversationCapability(),
        emit: (command, args) =>
          void this.callWebview(command, args).catch((error) => this.reportError(error)),
        clipboardFiles,
      });
    }
    DesktopHost.current = this;
    signalConnection = (command, isCurrent) => {
      if (command === "conversationResyncRequired" && isCurrent()) {
        void this.composite?.reattach().catch((error) => this.reportError(error));
      }
      const payload = command === "conversationDisconnected" ? [] : [{}];
      void this.callWebview(
        command,
        payload,
        HELPER_NOTIFICATION_WEBVIEW_TIMEOUT_MS,
        isCurrent,
      ).catch(() => {});
    };
    applyPrivateBatch = (batch, isCurrent) =>
      this.handleHelperNotifications(batch.notifications, isCurrent);
    this.webviewReady = new Promise((resolve) => {
      this.resolveReady = resolve;
    });
  }

  async handleHostRequest(method: string, args: unknown[]): Promise<unknown> {
    if (this.composite) return this.composite.handleHostRequest(method, args);
    const handler = (this as unknown as Record<string, unknown>)[method];
    if (typeof handler !== "function") return undefined;
    return await handler.apply(this, args);
  }

  async handleHelperRequest({ id, method, params }: HelperJsonRpcRequestEvent): Promise<void> {
    try {
      const result = await this.dispatchHelperRequest(method, params);
      await helperJsonRpcRespond(id, result);
    } catch (error) {
      await helperJsonRpcRespond(id, undefined, toHelperJsonRpcError(error));
    }
  }

  async handleHelperNotifications(
    notifications: readonly HelperJsonRpcNotificationEvent[],
    isCurrent?: () => boolean,
  ): Promise<HelperNotificationBatchApplyResult> {
    let applied = 0;
    for (const { method, params } of notifications) {
      try {
        await this.dispatchHelperNotification(method, params, isCurrent);
        applied += 1;
      } catch (error) {
        return { applied, error: getUnknownErrorMessage(error) };
      }
    }
    return { applied };
  }

  async jsonrpc(methodName: string, params: object): Promise<unknown> {
    return await helperJsonRpc(methodName, params);
  }

  async jsonrpcNotify(methodName: string, params: object): Promise<void> {
    await helperJsonRpcNotify(methodName, params);
  }

  async checkFileExists(path: string): Promise<boolean> {
    return await invokeCheckFileExists(path);
  }

  async getFileIconDefinition(iconName: string): Promise<string | undefined> {
    return await this.fileIconDefinitionResolver?.(iconName);
  }

  setFileIconDefinitionResolver(resolver: (iconName: string) => Promise<string | undefined>): void {
    this.fileIconDefinitionResolver = resolver;
  }

  async getCodeSymbols(): Promise<{ symbols: unknown[] }> {
    return { symbols: [] };
  }

  openExternalURL(url: string): void {
    void openExternalUrl(url).catch((error) => {
      console.debug("Unable to open external URL", error);
    });
  }

  openFile(path: string, line?: number, column?: number): void {
    void invokeOpenFile(path, line, column).catch((error) => {
      console.debug("Unable to open file", error);
    });
  }

  openImageFile(): void {}

  async getUrlContents(): Promise<undefined> {
    return undefined;
  }

  async getFileContents(path: string): Promise<{ path: string; content: string } | undefined> {
    if (!(await invokeCheckFileExists(path))) return undefined;
    const file = await readTextFile(path);
    return { path: file.path, content: file.contents };
  }

  async getImageFileData(path: string): Promise<ImageFileData | undefined> {
    return await invokeGetImageFileData(path);
  }

  async getPromptContext(): Promise<unknown[]> {
    return [];
  }

  openTerminal(): void {}

  async listAssistantTerminals(worktreePath: string): Promise<AssistantTerminalTab[]> {
    return await invoke("list_assistant_terminals", { worktreePath });
  }

  async createAssistantTerminal(
    worktreePath: string,
    command?: string,
    env?: Record<string, string>,
    commandMode?: AssistantTerminalCommandMode,
    cwd?: string,
    cols?: number,
    rows?: number,
  ): Promise<AssistantTerminalTab> {
    return await invoke("create_assistant_terminal", {
      worktreePath,
      command,
      env,
      commandMode,
      cwd,
      cols,
      rows,
    });
  }

  async deleteAssistantTerminal(terminalId: string): Promise<void> {
    await invoke("delete_assistant_terminal", { terminalId });
  }

  async writeAssistantTerminal(terminalId: string, data: string): Promise<void> {
    await invoke("write_assistant_terminal", { terminalId, data });
  }

  async clearAssistantTerminal(terminalId: string): Promise<void> {
    await invoke("clear_assistant_terminal", { terminalId });
  }

  async resizeAssistantTerminal(terminalId: string, cols: number, rows: number): Promise<void> {
    await invoke("resize_assistant_terminal", { terminalId, cols, rows });
  }

  async closeAssistantTerminalsForWorktree(worktreePath: string): Promise<void> {
    await invoke("close_assistant_terminals_for_worktree", { worktreePath });
  }

  async closeAssistantTerminalsForProject(projectPath: string): Promise<void> {
    await invoke("close_assistant_terminals_for_project", { projectPath });
  }

  showInfoMessage(message: string, type: InfoMessageType = InfoMessageType.info): void {
    window.dispatchEvent(new CustomEvent(INFO_MESSAGE_EVENT, { detail: { message, type } }));
    const log = type === InfoMessageType.error ? console.error : console.info;
    log(`camber: ${message}`);
  }

  async mcpOAuthCallback(url: string): Promise<void> {
    await helperJsonRpc("camber/mcpOAuthCallback", { url });
  }

  async openSettings(setting?: string): Promise<void> {
    // detail carries the target section (a DesktopSettingsSection); the
    // runtime falls back to plain settings for unknown values.
    window.dispatchEvent(
      new CustomEvent(DESKTOP_OPEN_SETTINGS_PANEL_EVENT, { detail: { section: setting } }),
    );
  }

  /**
   * Guards the out-of-process AppKit panels below.
   *
   * macOS launches `NSOpenPanel`/`NSSavePanel` in a separate process that
   * validates the caller against its on-disk bundle. Once that bundle has been
   * replaced the service exits immediately and takes this process with it — a
   * hard crash with no report (see bundle_guard.rs). Offer the restart that
   * fixes it instead of opening the panel.
   *
   * NSAlert is in-process, so the prompt itself is safe in this state.
   */
  private async nativeFilePanelIsSafe(): Promise<boolean> {
    let replaced = false;
    try {
      replaced = await desktopBundleReplaced();
    } catch (error) {
      // Never block a panel that would have worked.
      console.debug("bundle replacement check failed", error);
      return true;
    }
    if (!replaced) return true;

    window.dispatchEvent(new CustomEvent(DESKTOP_BUNDLE_REPLACED_EVENT));
    const restart = await this.showNativeConfirmDialog({
      title: "Restart to finish updating",
      description:
        "Amber was updated on disk while it was running. Opening files or folders will quit this window until you restart.",
      confirmLabel: "Restart",
    });
    if (restart) await restartDesktop();
    return false;
  }

  async selectProjectFolder(): Promise<ProjectFolder | undefined> {
    if (!(await this.nativeFilePanelIsSafe())) return undefined;
    const selected = await open({
      directory: true,
      multiple: false,
      title: "Add Project",
    });
    if (typeof selected !== "string") return undefined;

    return {
      path: selected,
      name: projectFolderName(selected),
    };
  }

  async selectProjectIconFile(
    projectPath: string,
  ): Promise<{ name: string; data: string } | undefined> {
    if (!(await this.nativeFilePanelIsSafe())) return undefined;
    const file = await invoke<{ path: string; data: string } | null>("select_project_icon_file", {
      projectPath: this.composite ? undefined : projectPath,
    });
    if (!file) return undefined;
    const prefix = projectPath.replace(/\/+$/, "") + "/";
    const name =
      !this.composite && file.path.startsWith(prefix)
        ? file.path.slice(prefix.length)
        : projectFolderName(file.path);
    return { name, data: file.data };
  }

  async saveTextFile(options: SaveTextFileOptions): Promise<string | undefined> {
    if (this.composite)
      return (await invoke<string | null>("save_remote_text_export", { options })) ?? undefined;
    if (!(await this.nativeFilePanelIsSafe())) return undefined;
    const path = await save({
      title: options.title,
      defaultPath: options.defaultFileName,
      filters: options.filters,
    });
    if (!path) return undefined;

    await invokeWriteTextFile(path, options.contents);
    return path;
  }

  async getDesktopSettings(): Promise<DesktopSettings> {
    return await getDesktopSettings();
  }

  async getDesktopAppVersion(): Promise<string> {
    return await getVersion();
  }

  async openDesktopChangelog(): Promise<void> {
    await openDesktopChangelog();
  }

  ready(): void {
    this.resolveReady();
    if (!this.composite) this.queueHelperConfigUpdate();
  }

  reportError(error: unknown): void {
    console.debug("Assistant reported an error", error);
    logStartupDiagnostic("assistant.reportError", error);
  }

  reportEvent(name: string, data: unknown): void {
    console.debug("Assistant reported an event", { name, data });
  }

  setColorTheme(colorTheme: object): void {
    void this.callWebview("setTheme", [colorTheme]);
  }

  async setDesktopThemePreference(
    themePreference: DesktopThemePreference,
  ): Promise<DesktopSettings> {
    return await setDesktopThemePreference(themePreference);
  }

  async setDesktopChatPreferences(chatFontSize: number): Promise<DesktopSettings> {
    return await setDesktopChatPreferences(chatFontSize);
  }

  async setDesktopCodePreferences(
    codeFontFamily: string,
    codeFontSize: number,
  ): Promise<DesktopSettings> {
    return await setDesktopCodePreferences(codeFontFamily, codeFontSize);
  }

  async setDesktopUseNeovim(useNeovim: boolean): Promise<DesktopSettings> {
    return await invoke("set_desktop_use_neovim", { useNeovim });
  }

  async setDesktopCursorBlink(
    target: "editor" | "terminal",
    enabled: boolean,
  ): Promise<DesktopSettings> {
    return await invoke("set_desktop_cursor_blink", { target, enabled });
  }

  async setDesktopTerminalPreferences(
    terminalFontFamily: string,
    terminalFontSize: number,
    terminalCursorStyle: DesktopTerminalCursorStyle,
  ): Promise<DesktopSettings> {
    return await setDesktopTerminalPreferences(
      terminalFontFamily,
      terminalFontSize,
      terminalCursorStyle,
    );
  }

  async setDesktopToolActivity(toolActivity: DesktopToolActivity): Promise<DesktopSettings> {
    return await setDesktopToolActivity(toolActivity);
  }

  async setDesktopSteerWithEnter(steerWithEnter: boolean): Promise<DesktopSettings> {
    return await setDesktopSteerWithEnter(steerWithEnter);
  }

  async setDesktopWindowVibrancy(windowVibrancy: boolean): Promise<DesktopSettings> {
    return await setDesktopWindowVibrancy(windowVibrancy);
  }

  async setDesktopAppIconVariant(appIconVariant: AppIconVariant): Promise<DesktopSettings> {
    return await setDesktopAppIconVariant(appIconVariant);
  }

  async setDesktopUpdateChannel(updateChannel: DesktopUpdateChannel): Promise<DesktopSettings> {
    return await setDesktopUpdateChannel(updateChannel);
  }
  async switchDesktopToStable(): Promise<DesktopStableSwitchResult> {
    const result = await switchDesktopToStable();
    if (result.status === "available" || result.status === "alreadyStable") {
      window.dispatchEvent(
        new CustomEvent(DESKTOP_STABLE_UPDATE_OFFERED_EVENT, { detail: result }),
      );
    }
    return result;
  }

  async setDesktopFileOpener(fileOpenerId: string): Promise<DesktopSettings> {
    return await setDesktopFileOpener(fileOpenerId);
  }

  async openPathWithOpener(
    path: string,
    openerId: string,
    line?: number,
    column?: number,
  ): Promise<void> {
    await openPathWithOpener(path, openerId, line, column);
  }

  async openAssistantConfigWithOpener(openerId: string): Promise<void> {
    await openAssistantConfigWithOpener(openerId);
  }

  async showDesktopFileTreeContextMenu(request: DesktopFileTreeContextMenuRequest): Promise<void> {
    return await showDesktopFileTreeContextMenu(request);
  }

  async showDesktopContextMenu(request: DesktopContextMenuRequest): Promise<string | null> {
    return await showDesktopContextMenu(request);
  }

  async showDesktopQuotaPopover(request: DesktopQuotaPopoverRequest): Promise<boolean> {
    let onClosed!: Channel<boolean>;
    const selected = new Promise<boolean>((resolve) => {
      onClosed = new Channel(resolve);
    });
    const { hoverBackground, hoverBorder } = resolveNativeMenuTheme();
    await this.#invokeQuotaPopover("show_native_quota_popover", {
      request: { ...request, hoverBackground, hoverBorder },
      onClosed,
    });
    return await selected;
  }

  async updateDesktopQuotaPopover(id: string, content: DesktopQuotaPopoverContent): Promise<void> {
    await this.#invokeQuotaPopover("update_native_quota_popover", { id, content });
  }

  async closeDesktopQuotaPopover(id: string): Promise<void> {
    await this.#invokeQuotaPopover("close_native_quota_popover", { id });
  }

  #invokeQuotaPopover(command: string, args: Record<string, unknown>): Promise<void> {
    // Keep presentation, content updates, and teardown in order. A show's
    // command resolves after presentation, while its channel reports dismissal.
    const completion = this.#quotaPopoverCommands.then(() => invoke<void>(command, args));
    this.#quotaPopoverCommands = completion.catch(() => {});
    return completion;
  }

  async showDesktopSystemContextMenu(
    request: DesktopSystemContextMenuRequest,
  ): Promise<string | null> {
    return await showDesktopSystemContextMenu(request);
  }

  async fileIconDataUri(path: string): Promise<string | undefined> {
    return await fileIconDataUri(path);
  }

  async systemSymbolDataUri(name: string): Promise<string | undefined> {
    return await systemSymbolDataUri(name);
  }

  // Native OS counterparts of the webview ConfirmationDialog, advertised via
  // the `nativeConfirmDialog` capability. The webview cannot keep a native
  // dialog open while an action runs, so failures report through
  // showNativeErrorDialog afterwards.
  //
  // The custom NSAlert command carries the app icon and a red destructive
  // confirm button, which tauri-plugin-dialog's `ask()` cannot do; the plugin
  // remains the fallback on other platforms (or if the command fails).
  async showNativeConfirmDialog(request: NativeConfirmationRequest): Promise<boolean> {
    try {
      return await invoke<boolean>("show_confirm_dialog", { request });
    } catch (error) {
      console.warn("show_confirm_dialog failed; falling back to plugin dialog", error);
      return await ask(request.description, {
        title: request.title,
        kind: request.destructive ? "warning" : "info",
        okLabel: request.confirmLabel,
        cancelLabel: "Cancel",
      });
    }
  }

  async showNativeErrorDialog(request: NativeErrorRequest): Promise<void> {
    try {
      await invoke("show_error_dialog", { request });
    } catch (error) {
      console.warn("show_error_dialog failed; falling back to plugin dialog", error);
      await message(request.message, { title: request.title, kind: "error" });
    }
  }

  async fileUrlPasteboardHasFiles(): Promise<boolean> {
    return await fileUrlPasteboardHasFiles();
  }

  async revealPathInFinder(path: string): Promise<void> {
    await revealPathInFinder(path);
  }

  async writeFileUrlToPasteboard(
    path: string,
    operation: DesktopFilePasteboardOperation,
  ): Promise<void> {
    await writeFileUrlToPasteboard(path, operation);
  }

  async trashPath(path: string): Promise<void> {
    await trashPath(path);
  }

  async pasteFilesIntoDirectory(destination: string): Promise<DesktopFilePasteResult> {
    return await pasteFilesIntoDirectory(destination);
  }

  async listDirectoryTree(path: string, includeGitIgnored = false): Promise<DesktopFileTree> {
    return await listDirectoryTree(path, includeGitIgnored);
  }

  async listDirectorySubtree(
    rootPath: string,
    relativePath: string,
    includeGitIgnored = false,
  ): Promise<DesktopFileTree> {
    return await listDirectorySubtree(rootPath, relativePath, includeGitIgnored);
  }

  async setACPAgentServers(agentServers: ACPAgentServers): Promise<void> {
    await helperJsonRpc("camber/acpNav/setAgentServers", { agentServers });
    this.initialState.userSettings.acpAgentServers = agentServers;
    await this.updateHelperConfig();
  }

  private async refreshCachedAgentServers(): Promise<void> {
    try {
      const state = (await helperJsonRpc("camber/acpNav/listAgentServers", {})) as {
        agentServers?: ACPAgentServers;
      } | null;
      if (state?.agentServers) {
        this.initialState.userSettings.acpAgentServers = state.agentServers;
      }
    } catch (error) {
      console.debug("Unable to refresh cached ACP agent servers", error);
    }
  }

  async openAcpChat(opts?: OpenAcpChatOptions): Promise<void> {
    await this.focusWindow();
    // Desktop is a single window, so "open" means selecting the conversation
    // in place (e.g. a clicked notification, or `amber chat open` through
    // camber/desktopApp/openConversation), not revealing a per-session panel.
    if (opts?.conversationId) {
      void this.callWebview("setCurrentConversation", [opts.conversationId]);
    }
  }

  private async focusWindow(): Promise<void> {
    const win = getCurrentWindow();
    await win.unminimize();
    await win.setFocus();
  }

  async closeAcpChat(): Promise<void> {}

  setWebviewFocus(focused: boolean): void {
    void this.callWebview("setEditorFocused", [focused]);
  }

  async upsertSecret(params: UpsertSecretParams): Promise<unknown> {
    return await helperJsonRpc("camber/upsertSecret", params);
  }

  async deleteSecret(params: DeleteSecretParams): Promise<unknown> {
    return await helperJsonRpc("camber/deleteSecret", params);
  }

  async listSecrets(params: ListSecretsParams): Promise<unknown> {
    return await helperJsonRpc("camber/listSecrets", params);
  }

  async getSecret(params: GetSecretParams): Promise<unknown> {
    return await helperJsonRpc("camber/getSecret", params);
  }

  async writeToClipboard(text: string): Promise<void> {
    await writeToClipboard(text);
  }

  async writeImageToPasteboard(path: string): Promise<void> {
    await writeImageToPasteboard(path);
  }

  async writeImageDataToPasteboard(data: string): Promise<void> {
    await writeImageDataToPasteboard(data);
  }

  async getConversationCapability() {
    await ensureConversationBridge(true);
    if (bridgeStartupError) throw bridgeStartupError;
    if (!primaryBridge) throw new Error("Conversation endpoint is unavailable");
    return primaryBridge.capability;
  }

  async getConfiguration() {
    return this.initialState.userSettings;
  }

  async getContext() {
    return {
      workspaces: [],
      recentFile: undefined,
      activeFiles: [],
    };
  }

  async updateHelperConfig(): Promise<void> {
    if (this.composite) throw new RemoteActionUnavailable("updateHelperConfig");
    // ACP-chat-only: the legacy auth/apiUrl/completion-model fields were removed
    // from the helper's RuntimeSettings, so we no longer send them.
    await helperJsonRpcNotify("workspace/didChangeConfiguration", {
      settings: {
        agentServers: this.initialState.userSettings.agentServers,
        agentId: "",
        chatModelId: "",
        editorSettings: this.initialState.userSettings,
        featureFlags: {},
      },
    });
  }

  private queueHelperConfigUpdate(): void {
    void this.updateHelperConfig().catch((error) => {
      console.debug("Unable to update amber-helper configuration", error);
    });
  }

  private async dispatchHelperRequest(method: string, params: unknown): Promise<unknown> {
    switch (method) {
      // camber CLI control actions that need this window's own state; each
      // runs the same app function its UI uses.
      case "camber/desktopApp/openConversation": {
        // openAcpChat's steps, waiting for the webview to apply the selection.
        const { conversationId } = desktopAppParams(params, "conversationId");
        await this.focusWindow();
        await this.callWebview(
          "setCurrentConversation",
          [conversationId],
          DESKTOP_APP_REQUEST_TIMEOUT_MS,
        );
        return {};
      }
      case "camber/desktopApp/removeProject": {
        const { path } = desktopAppParams(params, "path");
        await this.callWebview("removeProject", [path], DESKTOP_APP_REQUEST_TIMEOUT_MS);
        return {};
      }
      default:
        return undefined;
    }
  }

  private async dispatchHelperNotification(
    method: string,
    params: unknown,
    isCurrent?: () => boolean,
  ): Promise<void> {
    // Desktop-specific handling first; everything that forwards into the
    // webview as-is routes through the shared table so a new helper
    // notification needs one entry there instead of a case per host.
    if (this.composite) {
      if (isCurrent && !isCurrent()) return;
      if (this.composite.terminals.notification(method, params)) return;
      if (method === "camber/workspaceFiles/didChange") {
        window.dispatchEvent(new CustomEvent(DESKTOP_FILE_TREE_CHANGED_EVENT, { detail: params }));
        return;
      }
    }
    switch (method) {
      case "camber/conversation/didAppend":
      case "camber/primary/resync":
        if (isCurrent) {
          const isBatch =
            method === "camber/conversation/didAppend" &&
            params !== null &&
            typeof params === "object" &&
            "events" in params;
          const subscriptionId =
            params &&
            typeof params === "object" &&
            "subscriptionId" in params &&
            typeof params.subscriptionId === "string"
              ? params.subscriptionId
              : undefined;
          if (method === "camber/primary/resync" || subscriptionId)
            retireDeliveries(subscriptionId);
          const delivery = isBatch && subscriptionId ? new AbortController() : undefined;
          if (delivery && subscriptionId) deliveries.set(subscriptionId, delivery);
          let ack: unknown;
          try {
            ack = await this.callWebview(
              method === "camber/primary/resync"
                ? "conversationResyncRequired"
                : "conversationDidAppend",
              [params],
              HELPER_NOTIFICATION_WEBVIEW_TIMEOUT_MS,
              isCurrent,
              delivery?.signal,
            );
          } finally {
            if (subscriptionId && deliveries.get(subscriptionId) === delivery)
              deliveries.delete(subscriptionId);
          }
          if (isBatch) {
            const events = params.events;
            if (
              !Array.isArray(events) ||
              !events.length ||
              !ack ||
              typeof ack !== "object" ||
              !("appliedSeq" in ack) ||
              ack.appliedSeq !== events.at(-1)?.seq
            )
              throw new Error("Conversation batch was not applied");
          }
          return;
        }
        return; // Owned stream traffic belongs to the private endpoint.
      case "camber/mcpOAuthURL":
        if (!this.composite) this.openExternalURL(helperAuthURL(params));
        return;
      case "camber/acpNav/agentServersDidChange":
        // Agent servers now change through helper operations (Settings >
        // Agents, default pins, the camber CLI) rather than this host's
        // setACPAgentServers, so keep the cached initial state current here.
        void this.refreshCachedAgentServers();
        break;
    }
    const command = webviewCommandForHelperNotification(method, params);
    if (!command) {
      console.debug("desktop host: unhandled helper notification", method);
      return;
    }
    await this.callWebview(command, [params], HELPER_NOTIFICATION_WEBVIEW_TIMEOUT_MS, isCurrent);
  }

  private async callWebview(
    command: string,
    payload: unknown[],
    timeoutMs?: number,
    isCurrent?: () => boolean,
    signal?: AbortSignal,
  ): Promise<unknown> {
    if (timeoutMs === undefined) {
      await this.webviewReady;
    } else {
      await new Promise<void>((resolve, reject) => {
        const timeoutId = window.setTimeout(
          () => reject(new Error(`Timed out waiting for webview readiness for ${command}`)),
          timeoutMs,
        );
        void this.webviewReady.then(() => {
          window.clearTimeout(timeoutId);
          resolve();
        });
      });
    }

    if (isCurrent && !isCurrent()) throw new Error("Conversation window has expired");
    return await new Promise((resolve, reject) => {
      const requestId = crypto.randomUUID();
      let timeoutId: number | undefined;
      const abort = () => {
        cleanup();
        reject(new Error("Conversation delivery retired"));
      };
      const cleanup = () => {
        signal?.removeEventListener("abort", abort);
        window.removeEventListener(WEBVIEW_RESPONSE_EVENT, listener);
        if (timeoutId !== undefined) window.clearTimeout(timeoutId);
      };
      const listener = (event: Event) => {
        const customEvent = event as CustomEvent<{
          command: string;
          payload: WebviewResponsePayload;
        }>;
        if (
          customEvent.detail.command !== command ||
          customEvent.detail.payload.requestId !== requestId
        ) {
          return;
        }

        cleanup();
        if (customEvent.detail.payload.error) {
          reject(customEvent.detail.payload.error);
        } else {
          resolve(customEvent.detail.payload.response);
        }
      };

      window.addEventListener(WEBVIEW_RESPONSE_EVENT, listener);
      if (signal) {
        signal.addEventListener("abort", abort, { once: true });
        if (signal.aborted) {
          abort();
          return;
        }
      } else if (timeoutMs !== undefined) {
        timeoutId = window.setTimeout(() => {
          cleanup();
          reject(new Error(`Timed out waiting for webview command ${command}`));
        }, timeoutMs);
      }
      try {
        this.postWebviewMessage({ command, payload, requestId });
      } catch (error) {
        cleanup();
        reject(error);
      }
    });
  }
}

export function createWebviewResponseSender(): WebviewResponseSender {
  return (command, payload) => {
    window.dispatchEvent(
      new CustomEvent(WEBVIEW_RESPONSE_EVENT, {
        detail: { command, payload },
      }),
    );
  };
}

async function helperJsonRpc(method: string, params: object): Promise<unknown> {
  try {
    if (method.startsWith("camber/conversation/")) {
      // A fresh state read can discover a closed channel before the shell
      // receives its resync notification. Reattach before issuing that read.
      await ensureConversationBridge(
        method === "camber/conversation/subscribeV2" ||
          method === "camber/conversation/agent/state",
      );
      if (bridgeStartupError) throw bridgeStartupError;
      if (!primaryBridge) throw new Error("Conversation endpoint is unavailable");
      const bridge = primaryBridge;
      if (
        method === "camber/conversation/unsubscribe" &&
        "subscriptionId" in params &&
        typeof params.subscriptionId === "string"
      )
        retireDeliveries(params.subscriptionId);
      return await invoke("helper_jsonrpc", {
        method,
        params:
          method === "camber/conversation/subscribeV2"
            ? negotiateSubscription(params, bridge.capability)
            : params,
        endpoint: bridge.endpoint,
      });
    }
    return await invoke("helper_jsonrpc", { method, params });
  } catch (error) {
    throw toHelperJsonRpcError(error);
  }
}

async function helperJsonRpcNotify(method: string, params: object): Promise<void> {
  try {
    await invoke("helper_jsonrpc_notify", { method, params });
  } catch (error) {
    throw toHelperJsonRpcError(error);
  }
}

export async function acknowledgeHelperNotificationBatch(
  id: number,
  applied: number,
): Promise<void> {
  await invoke("helper_jsonrpc_notification_batch_ack", { id, applied });
}

async function ensureConversationBridge(canReconnect: boolean): Promise<void> {
  await bridgeSetup;
  if (documentRetired) throw new Error("Conversation window has expired");
  if (bridgeRetired && canReconnect) {
    // Reattach the endpoint once. Leave in-flight command outcomes with the caller.
    reconnect ??= markHelperNotificationBridgeReady().finally(() => {
      reconnect = undefined;
    });
    await reconnect;
  }
}

function scheduleBridgeReconnect(): void {
  if (documentRetired || !bridgeRetired || reconnectTimer !== undefined) return;
  // An instance with no open conversation still watches overview and agent state.
  reconnectTimer = window.setTimeout(() => {
    reconnectTimer = undefined;
    void ensureConversationBridge(true).catch(scheduleBridgeReconnect);
  }, 1000);
}

export function retireBridge(endpoint: string): void {
  if (documentRetired || (primaryBridge?.endpoint !== endpoint && bindingEndpoint !== endpoint))
    return;
  bindingEndpoint = undefined;
  bridgeRetired = true;
  bridgeStartupError = { message: "Conversation helper disconnected" };
  primaryBridge = null;
  retireDeliveries();
  signalConnection("conversationDisconnected", () => bridgeRetired && !documentRetired);
  scheduleBridgeReconnect();
}

function closeConversationDocument(): void {
  documentRetired = true;
  window.clearTimeout(reconnectTimer);
  const bridge = primaryBridge;
  primaryBridge = null;
  retireDeliveries();
  if (bridge) detachEndpoint(bridge);
}

function detachEndpoint(bridge: PrimaryConversationBridge): void {
  void invoke("helper_jsonrpc", {
    method: "camber/primary/detach",
    params: {},
    endpoint: bridge.endpoint,
  }).catch(() => {});
}

export async function markHelperNotificationBridgeReady(
  onNegotiated?: (capability: PrimaryConversationBridge["capability"]) => void,
): Promise<PrimaryConversationBridge["capability"]> {
  try {
    const negotiated = await invoke<PrimaryConversationBridge | null>(
      "helper_jsonrpc_notification_bridge_ready",
    );
    if (!negotiated) throw new Error("Owned conversation transport is unavailable");
    if (negotiatedStoreId && negotiatedStoreId !== negotiated.capability.storeId) {
      closeConversationDocument();
      window.location.reload();
      throw new Error("Conversation store changed");
    }
    // Mount the selected shell now. Its conversation calls await bridgeSetup,
    // while native attach can wait behind a broadcast destined for this shell.
    bindingEndpoint = negotiated.endpoint;
    negotiatedStoreId = negotiated.capability.storeId;
    onNegotiated?.(negotiated.capability);
    let closed = false;
    const binding: { bridge?: PrimaryConversationBridge } = {};
    window.addEventListener("pagehide", closeConversationDocument, { once: true });
    // Tauri binds this channel to the actual invoking webview. Its callback
    // and the native endpoint both belong to this document generation.
    const pending: HelperJsonRpcNotificationBatchEvent[] = [];
    function applyBatch(batch: HelperJsonRpcNotificationBatchEvent) {
      const current = binding.bridge;
      if (!current || primaryBridge !== current) return;
      void applyPrivateBatch(batch, () => primaryBridge === current)
        .then(
          (result) => result.applied,
          () => 0,
        )
        .then((applied) =>
          invoke("helper_jsonrpc_notification_batch_ack", {
            id: batch.id,
            endpoint: current.endpoint,
            applied,
          }),
        )
        .catch((error) => console.warn("Unable to acknowledge conversation delivery", error));
    }
    const channel = new Channel<HelperJsonRpcNotificationBatchEvent | { closed: true }>(
      (payload) => {
        const bridge = binding.bridge;
        if ("closed" in payload) {
          closed = true;
          if (bridge) retireBridge(bridge.endpoint);
        } else if (!bridge) {
          // Independent subscriptions can arrive before the bind response.
          pending.push(payload);
        } else {
          applyBatch(payload);
        }
      },
    );
    const bridge = await invoke<PrimaryConversationBridge>(
      "helper_jsonrpc_notification_bridge_ready",
      { channel, endpoint: negotiated.endpoint },
    );
    binding.bridge = bridge;
    if (documentRetired) {
      detachEndpoint(bridge);
      throw new Error("Conversation window has expired");
    }
    if (closed || bindingEndpoint !== negotiated.endpoint) {
      bridgeRetired = true;
      throw new Error("Conversation helper disconnected during attach");
    }
    bindingEndpoint = undefined;
    const reattached = bridgeRetired;
    bridgeRetired = false;
    bridgeStartupError = undefined;
    primaryBridge = bridge;
    negotiatedStoreId = bridge.capability.storeId;
    for (const batch of pending.splice(0)) applyBatch(batch);
    if (reattached) signalConnection("conversationResyncRequired", () => primaryBridge === bridge);
    return bridge.capability;
  } catch (error) {
    if (bindingEndpoint || bridgeRetired) {
      bindingEndpoint = undefined;
      bridgeRetired = true;
      scheduleBridgeReconnect();
    }
    bridgeStartupError = toHelperJsonRpcError(error);
    throw bridgeStartupError;
  } finally {
    finishBridgeSetup();
  }
}

async function helperJsonRpcRespond(
  id: unknown,
  result?: unknown,
  error?: HelperJsonRpcError,
): Promise<void> {
  await invoke("helper_jsonrpc_respond", {
    id,
    result: result ?? null,
    error: error ?? null,
  });
}

// `boot: true` returns the response without opener icons — only the startup
// path may use it (the post-mount openers refresh restores the full set).
export async function getDesktopSettings(options?: { boot?: boolean }): Promise<DesktopSettings> {
  return await invoke("get_desktop_settings", { boot: options?.boot ?? false });
}

export async function setDesktopNavigationMenuEnabled(
  backEnabled: boolean,
  forwardEnabled: boolean,
): Promise<void> {
  await invoke("set_navigation_menu_enabled", { backEnabled, forwardEnabled });
}

export async function refreshDesktopOpenersCache(): Promise<void> {
  await invoke("refresh_desktop_openers_cache");
}

export async function setDesktopThemePreference(
  themePreference: DesktopThemePreference,
): Promise<DesktopSettings> {
  return await invoke("set_desktop_theme_preference", { themePreference });
}

export async function setDesktopChatPreferences(chatFontSize: number): Promise<DesktopSettings> {
  return await invoke("set_desktop_chat_preferences", { chatFontSize });
}

export async function setDesktopCodePreferences(
  codeFontFamily: string,
  codeFontSize: number,
): Promise<DesktopSettings> {
  return await invoke("set_desktop_code_preferences", { codeFontFamily, codeFontSize });
}

export async function setDesktopTerminalPreferences(
  terminalFontFamily: string,
  terminalFontSize: number,
  terminalCursorStyle: DesktopTerminalCursorStyle,
): Promise<DesktopSettings> {
  return await invoke("set_desktop_terminal_preferences", {
    terminalFontFamily,
    terminalFontSize,
    terminalCursorStyle,
  });
}

export async function setDesktopToolActivity(
  toolActivity: DesktopToolActivity,
): Promise<DesktopSettings> {
  return await invoke("set_desktop_tool_activity", { toolActivity });
}

export async function setDesktopSteerWithEnter(steerWithEnter: boolean): Promise<DesktopSettings> {
  return await invoke("set_desktop_steer_with_enter", { steerWithEnter });
}

export async function setDesktopWindowVibrancy(windowVibrancy: boolean): Promise<DesktopSettings> {
  return await invoke("set_desktop_window_vibrancy", { windowVibrancy });
}

export async function setDesktopAppIconVariant(
  appIconVariant: AppIconVariant,
): Promise<DesktopSettings> {
  return await invoke("set_desktop_app_icon_variant", { appIconVariant });
}

export async function getSystemAccentColors(): Promise<SystemAccentColors | null> {
  return await invoke("get_system_accent_colors");
}

export async function setDesktopUpdateChannel(
  updateChannel: DesktopUpdateChannel,
): Promise<DesktopSettings> {
  return await invoke("set_desktop_update_channel", { updateChannel });
}

/** Check the selected channel for updates. */
export async function checkDesktopUpdate(): Promise<DesktopUpdateInfo | null> {
  return await invoke("check_desktop_update");
}

export async function downloadDesktopUpdate(
  version: string,
): Promise<"downloaded" | "offerChanged"> {
  return await invoke("download_desktop_update", { version });
}

export type DesktopInstallResult = "cancelled" | "needsDownload" | "restarting";

export async function installStagedDesktopUpdate(): Promise<DesktopInstallResult> {
  return await invoke("install_staged_desktop_update");
}

export async function restartDesktop(): Promise<boolean> {
  return await invoke("restart_desktop");
}

/** True once the running .app has been replaced on disk (see bundle_guard.rs). */
export async function desktopBundleReplaced(): Promise<boolean> {
  return await invoke("desktop_bundle_replaced");
}

/** Open (or focus) the Changelog window rendering the bundled release notes. */
export async function openDesktopChangelog(): Promise<void> {
  await invoke("open_changelog");
}

/**
 * The freshly installed version to announce, exactly once per update. The host
 * persists the returned version as seen, so a dismissed toast never repeats.
 */
export async function takePendingUpdateAnnouncement(): Promise<string | null> {
  return await invoke("take_pending_update_announcement");
}

/** Explicitly switch an installed Preview build to the signed Stable feed. */
export async function switchDesktopToStable(): Promise<DesktopStableSwitchResult> {
  return await invoke("switch_desktop_to_stable");
}

export async function setDesktopFileOpener(fileOpenerId: string): Promise<DesktopSettings> {
  return await invoke("set_desktop_file_opener", { fileOpenerId });
}

export async function openPathWithOpener(
  path: string,
  openerId: string,
  line?: number,
  column?: number,
): Promise<void> {
  if (DesktopHost.remoteWorkspace) {
    await DesktopHost.remoteWorkspace.handleHostRequest("openPathWithOpener", [
      path,
      openerId,
      line,
      column,
    ]);
    return;
  }
  await invoke("open_path_with_opener", { path, openerId, line, column });
}

export async function openAssistantConfigWithOpener(openerId: string): Promise<void> {
  if (DesktopHost.remoteWorkspace) {
    throw new RemoteActionUnavailable("openAssistantConfigWithOpener");
  }
  await invoke("open_assistant_config_with_opener", { openerId });
}

/**
 * Present a native context menu via the `show_native_menu` command. Resolves
 * with the selected action id once the menu closes, or `null` when it was
 * dismissed without a selection.
 */
export async function showDesktopContextMenu(
  request: DesktopContextMenuRequest,
): Promise<string | null> {
  return await invoke<string | null>("show_native_menu", { request });
}

/** Present an ordinary OS-styled context menu through Tauri's menu API. */
async function showDesktopSystemContextMenu(
  request: DesktopSystemContextMenuRequest,
): Promise<string | null> {
  await closeActiveDesktopSystemContextMenu();

  let menu: Menu | undefined;
  let closeTimeout: number | undefined;
  let settled = false;
  let resolveSelection!: (selection: string | null) => void;
  const selection = new Promise<string | null>((resolve) => {
    resolveSelection = resolve;
  });

  const settle = (selected: string | null) => {
    if (settled) return;
    settled = true;
    window.clearTimeout(closeTimeout);
    resolveSelection(selected);
  };

  const dismiss = async () => {
    if (!menu) {
      settle(null);
      return;
    }
    if (activeDesktopSystemContextMenu?.menu === menu) {
      activeDesktopSystemContextMenu = undefined;
    }
    const menuToClose = menu;
    menu = undefined;
    settle(null);
    await menuToClose.close().catch((error) => {
      console.debug("Unable to close system context menu", error);
    });
  };

  const select = (id: string) => {
    settle(id);
    window.setTimeout(() => void dismiss(), 0);
  };

  menu = await Menu.new({
    items: tauriMenuItemsForDesktopSystemContextMenu(request.items, select),
  });
  activeDesktopSystemContextMenu = { menu, dismiss };

  try {
    await menu.popup(new LogicalPosition(request.position.x, request.position.y));
    if (!settled && menu) {
      closeTimeout = window.setTimeout(
        () => void dismiss(),
        DESKTOP_SYSTEM_CONTEXT_MENU_CLOSE_DELAY_MS,
      );
    }
    return await selection;
  } catch (error) {
    await dismiss();
    throw error;
  }
}

/**
 * The OS's own icon for the file at `path` (as Finder shows it) as a PNG data
 * URI, rendered natively at 32×32 px — 2x a 16pt display box, so webview
 * `<img>`s stay sharp on retina displays. `undefined` off macOS or when the
 * icon cannot be encoded.
 */
export async function fileIconDataUri(path: string): Promise<string | undefined> {
  if (DesktopHost.remoteWorkspace) throw new RemoteActionUnavailable("fileIconDataUri");
  const base64 = await invoke<string | null>("file_icon_png", { path });
  return base64 ? `data:image/png;base64,${base64}` : undefined;
}

/**
 * An SF Symbol rendered natively as a black-on-transparent PNG data URI, for
 * use as an alpha mask. `undefined` off macOS or when the symbol is unknown.
 */
export async function systemSymbolDataUri(name: string): Promise<string | undefined> {
  const base64 = await invoke<string | null>("system_symbol_png", { name });
  return base64 ? `data:image/png;base64,${base64}` : undefined;
}

async function closeActiveDesktopSystemContextMenu(): Promise<void> {
  await activeDesktopSystemContextMenu?.dismiss();
}

function tauriMenuItemsForDesktopSystemContextMenu(
  spec: DesktopSystemContextMenuRequest["items"],
  select: (id: string) => void,
): TauriMenuItemOptions[] {
  return spec.map((item): TauriMenuItemOptions => {
    if (item.kind === "separator") {
      return { item: "Separator" };
    }

    return {
      text: item.label,
      enabled: item.enabled,
      accelerator: item.accelerator,
      action: () => select(item.id),
    };
  });
}

export async function showDesktopFileTreeContextMenu(
  request: DesktopFileTreeContextMenuRequest,
): Promise<void> {
  const pasteboardHasFiles = desktopFileTreeContextMenuNeedsPasteboard(request)
    ? await fileUrlPasteboardHasFiles()
    : false;
  const fileTreeSpec = buildDesktopFileTreeContextMenuSpec(
    request,
    pasteboardHasFiles,
    Boolean(DesktopHost.remoteWorkspace),
  );
  const genericItems = fileTreeSpecToGenericSpec(fileTreeSpec);

  const selected = await showDesktopContextMenu({
    position: request.position,
    // This path builds its request directly (it does not go through the
    // features-side transport), so it resolves the webview menu theme itself.
    theme: resolveNativeMenuTheme(),
    items: genericItems,
  });
  if (selected === null) return;

  const decoded = decodeFileTreeActionId(selected);
  window.dispatchEvent(
    new CustomEvent<DesktopFileTreeContextMenuActionPayload>(
      DESKTOP_FILE_TREE_CONTEXT_MENU_ACTION_EVENT,
      { detail: { requestId: request.requestId, ...decoded } },
    ),
  );
}

export async function fileUrlPasteboardHasFiles(): Promise<boolean> {
  return await invoke("file_url_pasteboard_has_files");
}

export async function revealPathInFinder(path: string): Promise<void> {
  if (DesktopHost.remoteWorkspace) {
    await DesktopHost.remoteWorkspace.handleHostRequest("revealPathInFinder", [path]);
    return;
  }
  await invoke("reveal_path_in_finder", { path });
}

export async function writeFileUrlToPasteboard(
  path: string,
  operation: DesktopFilePasteboardOperation,
): Promise<void> {
  if (DesktopHost.remoteWorkspace) {
    throw new RemoteActionUnavailable("writeFileUrlToPasteboard");
  }
  await invoke("write_file_url_to_pasteboard", { path, operation });
}

export async function writeImageToPasteboard(path: string): Promise<void> {
  if (DesktopHost.remoteWorkspace) {
    await DesktopHost.remoteWorkspace.handleHostRequest("writeImageToPasteboard", [path]);
    return;
  }
  await invoke("write_image_to_pasteboard", { path });
}

export async function writeImageDataToPasteboard(data: string): Promise<void> {
  await invoke("write_image_data_to_pasteboard", { data });
}

export async function writeToClipboard(text: string): Promise<void> {
  try {
    await invoke("write_text_to_pasteboard", { text });
  } catch (error) {
    // The native command currently uses NSPasteboard on macOS. Preserve the
    // browser path on other desktop platforms until they have native bridges.
    if (!navigator.clipboard?.writeText) throw error;
    await navigator.clipboard.writeText(text);
  }
}

export async function trashPath(path: string): Promise<void> {
  if (DesktopHost.remoteWorkspace) {
    await DesktopHost.remoteWorkspace.handleHostRequest("trashPath", [path]);
    return;
  }
  await invoke("trash_path", { path });
}

export async function pasteFilesIntoDirectory(
  destination: string,
): Promise<DesktopFilePasteResult> {
  if (DesktopHost.remoteWorkspace)
    return (await DesktopHost.remoteWorkspace.handleHostRequest("pasteFilesIntoDirectory", [
      destination,
    ])) as DesktopFilePasteResult;
  return await invoke("paste_files_into_directory", { destination });
}

export async function listDirectoryTree(
  path: string,
  includeGitIgnored = false,
): Promise<DesktopFileTree> {
  if (DesktopHost.remoteWorkspace)
    return (await DesktopHost.remoteWorkspace.handleHostRequest("listDirectoryTree", [
      path,
      includeGitIgnored,
    ])) as DesktopFileTree;
  return await invoke("list_directory_tree", { path, includeGitIgnored });
}

export async function listDirectorySubtree(
  rootPath: string,
  relativePath: string,
  includeGitIgnored = false,
): Promise<DesktopFileTree> {
  if (DesktopHost.remoteWorkspace)
    return (await DesktopHost.remoteWorkspace.handleHostRequest("listDirectorySubtree", [
      rootPath,
      relativePath,
      includeGitIgnored,
    ])) as DesktopFileTree;
  return await invoke("list_directory_subtree", { rootPath, relativePath, includeGitIgnored });
}

export async function readTextFile(path: string, root?: string): Promise<DesktopTextFile> {
  if (DesktopHost.remoteWorkspace) {
    const file = (await DesktopHost.remoteWorkspace.handleHostRequest("getFileContents", [
      path,
      root,
    ])) as {
      path: string;
      content: string;
    };
    return { path: file.path, contents: file.content };
  }
  return await invoke("read_text_file", { path });
}

export function promptSaveFile(filename: string): Promise<"save" | "discard" | "cancel"> {
  return invoke("prompt_save_file", { filename });
}

export async function writeTextFile(
  path: string,
  original: string,
  contents: string,
): Promise<void> {
  if (DesktopHost.remoteWorkspace) {
    throw new RemoteActionUnavailable("writeTextFile");
  }
  await invokeWriteTextFile(path, contents, original);
}

export async function getImageFileData(
  path: string,
  root?: string,
): Promise<ImageFileData | undefined> {
  if (DesktopHost.remoteWorkspace)
    return (await DesktopHost.remoteWorkspace.handleHostRequest("getImageFileData", [
      path,
      root,
    ])) as ImageFileData;
  return await invokeGetImageFileData(path);
}

export async function readVideoFile(path: string): Promise<ArrayBuffer> {
  if (DesktopHost.remoteWorkspace) throw new RemoteActionUnavailable("Video preview");
  return invoke("read_video_file", { path });
}

async function openExternalUrl(url: string): Promise<void> {
  await invoke("open_external_url", { url });
}

async function invokeCheckFileExists(path: string): Promise<boolean> {
  return await invoke("check_file_exists", { path });
}

async function invokeWriteTextFile(
  path: string,
  contents: string,
  original?: string,
): Promise<void> {
  await invoke("write_text_file", { path, contents, original });
}

async function invokeOpenFile(path: string, line?: number, column?: number): Promise<void> {
  await invoke("open_file", { path, line, column });
}

async function invokeGetImageFileData(path: string): Promise<ImageFileData | undefined> {
  return (await invoke("get_image_file_data", { path })) ?? undefined;
}

// Reads one required string field of a camber/desktopApp/* request.
function desktopAppParams<K extends string>(params: unknown, key: K): Record<K, string> {
  const value = (params as Record<string, unknown> | null)?.[key];
  if (typeof value !== "string" || value === "") {
    throw new Error(`Desktop app request is missing ${key}`);
  }
  return { [key]: value } as Record<K, string>;
}

function projectFolderName(path: string): string {
  const trimmed = path.replace(/[\\/]+$/, "");
  return trimmed.split(/[\\/]/).pop() || path;
}

function toHelperJsonRpcError(error: unknown): HelperJsonRpcError {
  // Any Error is already an object with a string message, so isHelperJsonRpcError
  // covers it; everything else falls through to the same normalization.
  if (isHelperJsonRpcError(error)) {
    return { ...error, message: getUnknownErrorMessage(error) };
  }
  return { message: getUnknownErrorMessage(error) };
}

function isHelperJsonRpcError(error: unknown): error is HelperJsonRpcError {
  return (
    typeof error === "object" &&
    error !== null &&
    "message" in error &&
    typeof (error as { message: unknown }).message === "string"
  );
}

function helperAuthURL(params: unknown): string {
  const authURL = (params as { authURL?: unknown } | undefined)?.authURL;
  if (typeof authURL !== "string" || !authURL) {
    throw new Error("MCP OAuth notification did not include an auth URL");
  }
  return authURL;
}
