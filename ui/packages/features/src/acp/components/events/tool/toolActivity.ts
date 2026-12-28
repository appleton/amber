import type { ToolCall } from "../../../types";
import type { SessionEventGroupItem } from "../../SessionEventsState.svelte";

function heading(value: unknown): string | undefined {
  if (typeof value !== "string") return;
  const text = value.trim();
  if (text && text.length <= 400 && !/[\p{Cc}\u2028\u2029]/u.test(text) && [...text].length <= 200)
    return text;
}

export function toolActivity(call: ToolCall) {
  const value = call._meta?.["camber/toolActivity"];
  if (!value || typeof value !== "object" || !("id" in value) || !("past" in value)) return;
  const past = heading(value.past);
  if (typeof value.id !== "string" || !value.id.trim() || !past) return;
  return { id: value.id, past, summary: "summary" in value ? heading(value.summary) : undefined };
}

// Live and reopened turns use the same boundaries. A summary may cover only
// part of a sequence, so never extend a label onto adjacent unlabelled calls.
export function toolRunRows(items: SessionEventGroupItem[]) {
  const rows: SessionEventGroupItem[][] = [];
  let run: SessionEventGroupItem[] = [];
  let calls = 0;
  let activityId: string | undefined;
  function flush() {
    if (calls >= 2) rows.push(run);
    else for (const item of run) rows.push([item]);
    run = [];
    calls = 0;
  }
  for (const item of items) {
    const { event } = item;
    if (event.eventKind === "agent_message") {
      flush();
      rows.push([item]);
      continue;
    }
    if (event.eventKind === "tool_call") {
      const id = toolActivity(event)?.id;
      if (calls && id !== activityId) flush();
      activityId = id;
      calls++;
    }
    run.push(item);
  }
  flush();
  return rows;
}
