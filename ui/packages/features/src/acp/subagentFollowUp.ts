import type { CodexSubagentEntry, SubagentReference } from "./subagents";
import type { SessionEvent } from "./types";

// Only the parent owns the native child. Keep this request visible in the
// parent's history, including which existing agent should receive the text.
export function followUpRequest(child: SubagentReference, text: string): string {
  const target =
    child.provider === "codex"
      ? `Codex subagent ${JSON.stringify(child.agentPath ?? child.title)} (thread ${child.id})`
      : `Claude subagent ${JSON.stringify(child.title)} (original tool call ${child.id})`;
  return `Send this follow-up to the existing ${target}. If you cannot reach that same agent, tell me instead of starting another one.\n\n${text}`;
}

// Codex v2 omits delegated input from the child's history. Pair the user's
// request only with a confirmed interaction and its matching child turn.
export function codexFollowUpMessages(
  child: SubagentReference,
  entries: readonly CodexSubagentEntry[],
  events: readonly SessionEvent[],
): Map<string, string> {
  const messages = new Map<string, string>();
  const prefix = followUpRequest(child, "");
  let pending: string | undefined;
  for (const entry of entries) {
    if (entry.activity === "interacted" || entry.action === "sendInput") {
      pending = entry.prompt;
      for (let i = entry.index - 1; i >= 0; i--) {
        const event = events[i];
        if (event?.eventKind !== "user_message") continue;
        const block = event.content[0];
        if (block?.type === "text" && block.text.startsWith(prefix)) {
          pending = block.text.slice(prefix.length);
        }
        break;
      }
    } else if (entry.activity === "completed" || entry.activity === "interrupted") {
      const id = /^subagent-(?:completed|interrupted)-(.+)$/.exec(entry.event.toolCallId)?.[1];
      if (pending && id) messages.set(id, pending);
      pending = undefined;
    }
  }
  return messages;
}
