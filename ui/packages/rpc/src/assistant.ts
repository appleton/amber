import type {
  ACPNavDidChangeParams,
  ConversationEventV2,
  LocalInferenceDidChangeParams,
} from "@camber/helperapi/schemas";
import type { Messages } from "./generics";
import type {
  ActiveFileContext,
  AssistantTerminalTab,
  AssistantTerminalUpdate,
  Configuration,
  FileIconTheme,
  Keybindings,
  Language,
} from "./host";

/**
 * Assistant encodes all RPC methods that can be sent from an extension host to the webview based
 * assistant instance
 */
export type ConversationAppend = { subscriptionId: string } & (
  | { event: ConversationEventV2 }
  | { events: ConversationEventV2[] }
);
export interface Assistant {
  conversationDisconnected(): void;
  conversationOverviewDidChange(params: { revision: number }): void;
  conversationAgentDidChange(params: { agentServer: string; revision: number }): void;
  conversationDebugDidChange(params: { captureId: string; revision: number }): void;
  conversationDidAppend(
    params: ConversationAppend,
  ): Promise<{ appliedSeq: number } | undefined> | void;
  conversationResyncRequired(params: { subscriptionId?: string }): void;
  /**
   * The user's MCP connector store changed — possibly on another surface or in
   * another app instance sharing it. The webview re-lists the store and
   * re-injects connectors into its live agent sessions.
   */
  mcpServersDidChange(): void;
  /**
   * The agent server store changed (a settings panel, a default pin, another
   * surface, or a `camber` CLI action). The webview re-lists the store.
   */
  acpAgentServersDidChange(): void;
  focusInput(): void;
  setConfiguration(configuration: Configuration): void;
  setContext(context: ActiveFileContext): void;
  setCurrentConversation(id: string): void;
  /**
   * Remove a project as the desktop sidebar does (`camber projects remove`,
   * through the helper's camber/desktopApp/removeProject request).
   */
  removeProject(path: string): Promise<void>;
  setKeybindings(keybindings: Keybindings): void;
  setTheme(theme: object): void;
  setFileIconTheme(theme: FileIconTheme): void;
  setLanguages(languages: Language[]): void;
  setEditorFocused(focused: boolean): void;
  togglePlanMode(): void;
  acpAgentServerDidExit(params: { agentServer: string; error?: string }): void;
  acpNavDidChange(params: ACPNavDidChangeParams): void;
  localInferenceDidChange(params: LocalInferenceDidChangeParams): void;
  /** The agent of the most-recently-active ACP chat (so the sidebar can reflect it). */
  acpActiveAgentDidChange(params: {
    agentServer: string | null;
    supportsMcp?: boolean | null;
    allowCustomMcp?: boolean | null;
  }): void;
  assistantTerminalDidOpen(tab: AssistantTerminalTab): void;
  assistantTerminalDidUpdate(params: AssistantTerminalUpdate): void;
  assistantTerminalDidWrite(params: {
    terminalId: string;
    data: string;
    historical?: boolean;
  }): void;
  assistantTerminalDidExit(params: { terminalId: string; exitCode?: number }): void;
  assistantTerminalDidClose(params: { terminalId: string }): void;
  jsonrpcNotify(params: unknown): void;
}

type AssistantMessages = Messages<Assistant>;
export type AssistantMessage = AssistantMessages[keyof AssistantMessages];

export const HELPER_NOTIFICATION_WEBVIEW_COMMANDS = {
  "camber/conversation/overviewDidChange": "conversationOverviewDidChange",
  "camber/conversation/agent/didChange": "conversationAgentDidChange",
  "camber/conversation/debug/didChange": "conversationDebugDidChange",
  "camber/conversation/didAppend": "conversationDidAppend",
  "camber/primary/resync": "conversationResyncRequired",
  // Pushed nav state carries per-conversation liveStatus (working, waiting,
  // unread) — it is how a surface learns about turns started on OTHER
  // surfaces (e.g. a phone remote prompting while the desktop watches).
  "camber/acpNav/didChange": "acpNavDidChange",
  "camber/acp/serverDidExit": "acpAgentServerDidExit",
  "camber/mcpServers/didChange": "mcpServersDidChange",
  // The agent server store changed (any surface, or a CLI action) — the
  // webview re-lists it so agent pickers and settings stay current.
  "camber/acpNav/agentServersDidChange": "acpAgentServersDidChange",
  "camber/localInference/didChange": "localInferenceDidChange",
} as const satisfies Record<string, keyof Assistant>;

export function webviewCommandForHelperNotification(
  method: string,
  params?: unknown,
): keyof Assistant | undefined {
  // Interactive authentication progress is endpoint-local and has no conversation stream.
  if (method === "camber/jsonrpc/notify") {
    const message = record(record(params)?.message);
    return message?.method === "authenticate/update" || message?.method === "_authenticate/update"
      ? "jsonrpcNotify"
      : undefined;
  }
  return (HELPER_NOTIFICATION_WEBVIEW_COMMANDS as Record<string, keyof Assistant>)[method];
}

const COALESCIBLE_ACP_TEXT_CHUNKS = new Set([
  "user_message_chunk",
  "agent_message_chunk",
  "agent_thought_chunk",
]);

interface ParsedACPTextChunk {
  content: Record<string, unknown>;
  envelope: Record<string, unknown>;
  message: Record<string, unknown>;
  params: Record<string, unknown>;
  sequence: number | undefined;
  signature: string;
  text: string;
  update: Record<string, unknown>;
}

function record(value: unknown): Record<string, unknown> | undefined {
  return value !== null && typeof value === "object" && !Array.isArray(value)
    ? (value as Record<string, unknown>)
    : undefined;
}

function without(source: Record<string, unknown>, keys: readonly string[]) {
  return Object.fromEntries(Object.entries(source).filter(([key]) => !keys.includes(key)));
}

function parseACPTextChunk(value: unknown): ParsedACPTextChunk | undefined {
  const envelope = record(value);
  const message = record(envelope?.message);
  const params = record(message?.params);
  const update = record(params?.update);
  const content = record(update?.content);
  if (
    !envelope ||
    !message ||
    !params ||
    !update ||
    !content ||
    message.method !== "session/update" ||
    typeof update.sessionUpdate !== "string" ||
    !COALESCIBLE_ACP_TEXT_CHUNKS.has(update.sessionUpdate) ||
    content.type !== "text" ||
    typeof content.text !== "string"
  ) {
    return undefined;
  }

  const sequence = typeof envelope.sessionSeq === "number" ? envelope.sessionSeq : undefined;
  const signature = JSON.stringify([
    without(envelope, ["message", "sessionSeq"]),
    without(message, ["params"]),
    without(params, ["update"]),
    without(update, ["content"]),
    without(content, ["text"]),
  ]);

  return {
    content,
    envelope,
    message,
    params,
    sequence,
    signature,
    text: content.text,
    update,
  };
}

function consecutive(previous: number | undefined, next: number | undefined): boolean {
  if (previous === undefined || next === undefined) return previous === next;
  return next === previous + 1;
}

function rebuildACPTextChunk(chunk: ParsedACPTextChunk, text: string): unknown {
  return {
    ...chunk.envelope,
    message: {
      ...chunk.message,
      params: {
        ...chunk.params,
        update: {
          ...chunk.update,
          content: {
            ...chunk.content,
            text,
          },
        },
      },
    },
  };
}

/** Preserve message boundaries while grouping adjacent text chunks for the debug dump. */
export function coalesceACPTextChunkNotificationBatch(notifications: readonly unknown[]): {
  notifications: unknown[];
} {
  const result: unknown[] = [];
  let pending:
    | {
        chunk: ParsedACPTextChunk;
        parts: string[];
        sequence: number | undefined;
        signature: string;
      }
    | undefined;

  const flush = () => {
    if (!pending) return;
    result.push(rebuildACPTextChunk(pending.chunk, pending.parts.join("")));
    pending = undefined;
  };

  for (const notification of notifications) {
    const chunk = parseACPTextChunk(notification);
    if (!chunk) {
      flush();
      result.push(notification);
      continue;
    }

    if (
      pending &&
      pending.signature === chunk.signature &&
      consecutive(pending.sequence, chunk.sequence)
    ) {
      pending.chunk = chunk;
      pending.parts.push(chunk.text);
      pending.sequence = chunk.sequence;
      continue;
    }

    flush();
    pending = {
      chunk,
      parts: [chunk.text],
      sequence: chunk.sequence,
      signature: chunk.signature,
    };
  }

  flush();
  return { notifications: result };
}
