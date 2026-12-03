import type { AgentMessage, AgentNotice, SessionEvent } from "./types";

// codex-acp 2.6.0 sends each fallback warning as one anonymous text chunk.
// Model output normally has an item ID. Anonymous continuations must still
// be joined to their original message before considering a new notice.
export function codexNotice(message: AgentMessage, agentServer?: string): AgentNotice | undefined {
  if (
    agentServer !== "codex-acp" ||
    message.messageId != null ||
    message._meta ||
    message.content?.length !== 1
  )
    return;
  const block = message.content[0];
  if (block?.type !== "text" || typeof block.text !== "string") return;
  if (!block.text.startsWith("Warning: ") && !block.text.startsWith("Config warning: ")) return;
  // Frozen handoffs can contain coalesced anonymous chunks. Multi-paragraph
  // adapter notices (e.g. config details) always end with a blank line.
  if (block.text.includes("\n\n") && !block.text.endsWith("\n\n")) return;
  return { eventKind: "agent_notice", text: block.text, source: message };
}

// Keep schema-v1 handoff snapshots readable by clients predating notice rows.
export function handoffSnapshotEvent(event: SessionEvent): SessionEvent {
  return event.eventKind === "agent_notice" ? event.source : event;
}
