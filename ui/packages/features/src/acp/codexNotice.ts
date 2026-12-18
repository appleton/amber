import { isRecord } from "./owned/wire";
import type { AgentMessage, AgentNotice, SessionEvent } from "./types";

export function isCodexServer(server?: string) {
  return server === "codex-native" || server === "codex" || server === "codex-acp";
}

export function codexResumeWarningModel(text: string) {
  return /^Warning: This session was recorded with model `([^`]+)` but is resuming with `[^`]+`\. Consider switching back to `\1` as it may affect Codex performance\.\s*$/.exec(
    text,
  )?.[1];
}

export function codexConnectorNotice(
  meta: Record<string, unknown> | null | undefined,
  agentServer?: string,
): AgentNotice | undefined {
  const codex = meta?.codex;
  if (!isCodexServer(agentServer) || !isRecord(codex)) return;
  const failure = codex.mcpStartupFailure;
  if (!isRecord(failure) || typeof failure.name !== "string" || typeof failure.error !== "string")
    return;
  const text = `MCP server ${failure.name} failed to start`;
  return {
    eventKind: "agent_notice",
    text,
    details: failure.error.trim(),
    // Schema-v1 handoffs serialize the original anonymous chunk.
    source: {
      eventKind: "agent_message",
      messageId: null,
      content: [{ type: "text", text: `${text}: ${failure.error}\n` }],
    },
  };
}

// codex-acp 2.6.0 sends each fallback warning as one anonymous text chunk.
// Model output normally has an item ID. Anonymous continuations must still
// be joined to their original message before considering a new notice.
export function codexNotice(message: AgentMessage, agentServer?: string): AgentNotice | undefined {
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
  // Also recognize anonymous diagnostics persisted by earlier native builds.
  const failure = /^(MCP server [^\n]+? failed to start): ([\s\S]*)\n$/.exec(text);
  if (failure)
    return {
      eventKind: "agent_notice",
      text: failure[1]!,
      details: failure[2]?.trim(),
      source: message,
    };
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
