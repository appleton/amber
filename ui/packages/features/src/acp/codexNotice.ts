import type { AgentMessage, AgentNotice, SessionEvent } from "./types";

export function isCodexServer(server?: string) {
  return server === "codex-native" || server === "codex" || server === "codex-acp";
}

export function codexResumeWarningModel(text: string) {
  return /^Warning: This session was recorded with model `([^`]+)` but is resuming with `[^`]+`\. Consider switching back to `\1` as it may affect Codex performance\.\s*$/.exec(
    text,
  )?.[1];
}

// codex-acp 2.6.0 sends each fallback warning as one anonymous text chunk.
// Model output normally has an item ID. Anonymous continuations must still
// be joined to their original message before considering a new notice.
export function codexNotice(
  message: AgentMessage,
  agentServer?: string,
): AgentNotice | "ignore" | undefined {
  if (
    !isCodexServer(agentServer) ||
    message.messageId != null ||
    message._meta ||
    message.content?.length !== 1
  )
    return;
  const block = message.content[0];
  if (block?.type !== "text" || typeof block.text !== "string") return;
  const text = block.text;
  // Early native previews saved startup diagnostics as anonymous messages.
  if (/^MCP server [^\n]+? failed to start: [\s\S]*\n$/.test(text)) return "ignore";
  if (
    !/^Warning: Falling back from WebSockets to HTTPS transport\.(?: [^\n]+)?(?:\n\n)?$/.test(
      text,
    ) &&
    !codexResumeWarningModel(text) &&
    !/^Config warning: [^\n]+(?:\n\n[\s\S]+)?\n\n$/.test(text)
  )
    return;
  return { eventKind: "agent_notice", text, source: message };
}

// Keep schema-v1 handoff snapshots readable by clients predating notice rows.
export function handoffSnapshotEvent(event: SessionEvent): SessionEvent {
  return event.eventKind === "agent_notice" ? event.source : event;
}
