import type { ColorTheme, FileIconTheme, ThemeRepository } from "@camber/components/providers";
import {
  getUserMCPServersRepo,
  notifyACPAgentServersDidChange,
  removeProjectFromApp,
  setACPActiveAgentServer,
  type ACPConversationRepository,
  type ACPProjectRepository,
  type ACPSession,
  type ACPSessionRepository,
  type ACPWorktreeRepository,
  type LocalInferenceRepository,
} from "@camber/features/acp";
import type { ContextRepository } from "@camber/features/context";
import {
  type ACPNavDidChangeParams,
  type JSONRPCErrorCode,
  type JSONRPCErrorData,
  type LocalInferenceDidChangeParams,
} from "@camber/helperapi/schemas";
import type {
  ActiveFileContext,
  AssistantTerminalTab,
  AssistantTerminalUpdate,
  Configuration,
  Keybindings,
  Language,
} from "@camber/rpc";
import type { Assistant, AssistantMessage } from "@camber/rpc/assistant";
import type { RPCError } from "@camber/rpc/generics";
import { focusPrompt } from "../../shared/Helpers";
import { type AppStore } from "../store";

export type WebviewRPCListener = Pick<Window, "addEventListener" | "removeEventListener">;

// Host-driven conversation navigation (e.g. a clicked desktop notification).
// The RPC server has no handle on navigation state, so it broadcasts a window
// event for the runtime that owns activeConversationId (see DesktopRuntime).
export const SET_CURRENT_CONVERSATION_EVENT = "camber:set-current-conversation";
type RPCMessageEvent = Pick<MessageEvent<AssistantMessage>, "data"> &
  Partial<Pick<MessageEvent, "source">>;

export type WebViewRPCResponseSender = (
  command: string,
  response: { requestId: string; response?: any; error?: RPCError },
) => void;

interface AssistantTerminalEventSink {
  terminalDidOpen(tab: AssistantTerminalTab): void;
  terminalDidUpdate(update: AssistantTerminalUpdate): void;
  terminalDidWrite(terminalId: string, data: string, historical?: boolean): void;
  terminalDidExit(terminalId: string, exitCode?: number): void;
  terminalDidClose(terminalId: string): void;
}

export class WebviewRPCServer implements Assistant {
  dispose: () => void;
  sendMessage: WebViewRPCResponseSender;

  constructor(
    win: WebviewRPCListener,
    messageSender: WebViewRPCResponseSender,
    readonly appState: AppStore,
    readonly contextRepo: ContextRepository,
    readonly assistantTerminals: AssistantTerminalEventSink,
    readonly acpRepo?: ACPSessionRepository,
    readonly getActiveSession?: () => ACPSession | null,
    readonly theme?: ThemeRepository,
    readonly acpProjectRepo?: ACPProjectRepository,
    readonly acpConversationRepo?: ACPConversationRepository,
    readonly localInferenceRepo?: LocalInferenceRepository,
    readonly acpWorktreeRepo?: Pick<ACPWorktreeRepository, "closeProject">,
    readonly conversationStream?: Pick<
      Assistant,
      | "conversationDidAppend"
      | "conversationResyncRequired"
      | "conversationDisconnected"
      | "conversationDebugDidChange"
      | "conversationOverviewDidChange"
      | "conversationAgentDidChange"
    >,
  ) {
    const handler = this.route.bind(this);
    win.addEventListener("message", handler);
    this.dispose = () => win.removeEventListener("message", handler);
    this.sendMessage = messageSender;
  }

  async route(e: RPCMessageEvent) {
    // Native hosts dispatch with no source; browser hosts use this window or
    // its parent. Embedded visualization frames must never supply host events.
    if (e.source && e.source !== window && e.source !== window.parent) return;
    if (!e.data || typeof e.data !== "object") return;
    const { command, payload, requestId } = e.data;

    // Ignore non RPC messages
    const handler = this[command];
    if (typeof handler !== "function") {
      return;
    }

    try {
      //@ts-ignore
      const response = await handler.apply(this, payload);
      this.sendMessage(command, { requestId, response });
    } catch (error) {
      const err = error as Error & { code?: JSONRPCErrorCode; data?: JSONRPCErrorData };
      this.sendMessage(command, {
        requestId,
        error: {
          message: err.message,
          code: err.code,
          data: err.data,
        },
      });
    }
  }

  conversationDidAppend(params: Parameters<Assistant["conversationDidAppend"]>[0]) {
    if (!this.conversationStream) throw new Error("Conversation subscription is unavailable");
    return this.conversationStream.conversationDidAppend(params);
  }

  conversationResyncRequired(params: Parameters<Assistant["conversationResyncRequired"]>[0]): void {
    this.conversationStream?.conversationResyncRequired(params);
  }

  conversationDisconnected() {
    this.conversationStream?.conversationDisconnected();
  }
  conversationDebugDidChange(params: Parameters<Assistant["conversationDebugDidChange"]>[0]) {
    this.conversationStream?.conversationDebugDidChange(params);
  }
  conversationOverviewDidChange(params: Parameters<Assistant["conversationOverviewDidChange"]>[0]) {
    this.conversationStream?.conversationOverviewDidChange(params);
  }
  conversationAgentDidChange(params: Parameters<Assistant["conversationAgentDidChange"]>[0]) {
    this.conversationStream?.conversationAgentDidChange(params);
  }

  acpNavDidChange(params: ACPNavDidChangeParams): void {
    this.acpProjectRepo?.replaceProjects(params.state.projects ?? []);
    this.acpConversationRepo?.replaceConversations(params.state.conversations ?? []);
  }

  localInferenceDidChange(params: LocalInferenceDidChangeParams): void {
    this.localInferenceRepo?.applyDidChange(params);
  }

  acpActiveAgentDidChange(params: {
    agentServer: string | null;
    supportsMcp?: boolean | null;
    allowCustomMcp?: boolean | null;
  }): void {
    setACPActiveAgentServer(
      params.agentServer,
      params.supportsMcp ?? null,
      params.allowCustomMcp ?? null,
    );
  }

  setCurrentConversation = (id: string) => {
    window.dispatchEvent(
      new CustomEvent(SET_CURRENT_CONVERSATION_EVENT, { detail: { conversationId: id } }),
    );
  };

  // Answers the helper's camber/desktopApp/removeProject (from `camber projects
  // remove`) with the same function the sidebar and project settings use.
  removeProject = async (path: string): Promise<void> => {
    if (!this.acpProjectRepo || !this.acpConversationRepo || !this.acpWorktreeRepo) {
      throw new Error("This window cannot remove projects");
    }
    await removeProjectFromApp(
      {
        projects: this.acpProjectRepo,
        worktrees: this.acpWorktreeRepo,
        conversations: this.acpConversationRepo,
      },
      path,
    );
  };

  mcpServersDidChange(): void {
    void getUserMCPServersRepo().load();
  }

  // The agent server store changed — on another surface, or through a
  // `camber` CLI action. The runtime's agent servers repository re-reads it.
  acpAgentServersDidChange(): void {
    notifyACPAgentServersDidChange();
  }

  // App state handlers
  setConfiguration = (configuration: Configuration) => {
    this.appState.update((s) => ({ ...s, userSettings: { ...s.userSettings, ...configuration } }));
  };

  setContext = (context: ActiveFileContext) => {
    // legacy path
    this.appState.update((state) => {
      const newState = { ...state, workspaces: context.workspaces };
      if (context.homeDirectory != null) {
        newState.homeDirectory = context.homeDirectory;
      }
      if (context.defaultCwd != null) {
        newState.defaultCwd = context.defaultCwd;
      }
      return newState;
    });

    // acp path
    this.contextRepo.setRecentFile(context.recentFile);
    this.contextRepo.setActiveFiles(context.activeFiles);
  };

  setKeybindings = (keybindings: Keybindings) => {
    this.appState.update((s) => ({ ...s, keybindings }));
  };

  setTheme = (theme: ColorTheme) => {
    if (!this.theme) return;
    this.theme.colorTheme = theme;
  };

  setFileIconTheme = (theme: FileIconTheme) => {
    if (!this.theme) return;
    this.theme.fileIconTheme = theme;
  };

  setLanguages = (languages: Language[]) => {
    this.appState.update(($state) => ({
      ...$state,
      languages,
    }));
  };

  setEditorFocused = (isEditorFocused: boolean) => {
    this.appState.update(($state) => ({
      ...$state,
      isEditorFocused,
    }));
  };

  togglePlanMode = () => {
    this.getActiveSession?.()?.togglePlanMode();
  };

  // Utility handlers
  focusInput = () => {
    focusPrompt();
  };

  acpAgentServerDidExit(params: { agentServer: string; error?: string }) {
    this.acpRepo?.handleAgentServerDidExit(params.agentServer, params.error);
  }

  assistantTerminalDidOpen(tab: AssistantTerminalTab): void {
    this.assistantTerminals.terminalDidOpen(tab);
  }

  assistantTerminalDidUpdate(params: AssistantTerminalUpdate): void {
    this.assistantTerminals.terminalDidUpdate(params);
  }

  assistantTerminalDidWrite(params: {
    terminalId: string;
    data: string;
    historical?: boolean;
  }): void {
    this.assistantTerminals.terminalDidWrite(params.terminalId, params.data, params.historical);
  }

  assistantTerminalDidExit(params: { terminalId: string; exitCode?: number }): void {
    this.assistantTerminals.terminalDidExit(params.terminalId, params.exitCode);
  }

  assistantTerminalDidClose(params: { terminalId: string }): void {
    this.assistantTerminals.terminalDidClose(params.terminalId);
  }

  jsonrpcNotify(payload: unknown) {
    if (
      !payload ||
      typeof payload !== "object" ||
      !("agentServer" in payload) ||
      typeof payload.agentServer !== "string" ||
      !("message" in payload)
    )
      return;
    const message = payload.message;
    if (
      !message ||
      typeof message !== "object" ||
      !("method" in message) ||
      (message.method !== "authenticate/update" && message.method !== "_authenticate/update") ||
      !("params" in message) ||
      !message.params ||
      typeof message.params !== "object"
    )
      return;
    this.acpRepo?.agents.handleAuthenticateUpdate({ ...message.params }, payload.agentServer);
  }
}
