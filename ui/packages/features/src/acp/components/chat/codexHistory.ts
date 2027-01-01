import type { ConversationSubagentHistory } from "@camber/helperapi/schemas";
import type { TranscriptUpdate } from "../../types";

type Page = Pick<ConversationSubagentHistory, "revision" | "updates">;
export type CodexHistory = Map<string, Page>;

// Only the last page can still be growing during a turn. Revalidate the
// entire chain when selecting a tab or observing new parent activity.
export async function readCodexHistory(
  fetchPage: (cursor: string, knownRevision?: string) => Promise<ConversationSubagentHistory>,
  previous: CodexHistory | undefined,
  poll: boolean,
  disposed: () => boolean,
): Promise<CodexHistory | undefined> {
  let cursor = "";
  const pages: CodexHistory = new Map();
  if (poll && previous?.size) {
    for (const [key, page] of previous) {
      pages.set(key, page);
      cursor = key;
    }
    pages.delete(cursor);
    // Never combine an old fragment with the new tail of a growing event.
    for (const [key, page] of [...pages].reverse()) {
      const last = page.updates.at(-1);
      if (!last?.historyFragment || last.final) break;
      cursor = key;
      pages.delete(key);
    }
  }
  let changed = false;
  do {
    if (pages.has(cursor)) throw new Error("Repeated subagent history cursor");
    const cached = previous?.get(cursor);
    const page = await fetchPage(cursor, cached?.revision);
    if (disposed()) return;
    if (page.append && cached && !page.updates.length) {
      pages.set(cursor, cached);
    } else {
      changed = true;
      pages.set(cursor, {
        revision: page.revision,
        updates: page.append && cached ? cached.updates.concat(page.updates) : page.updates,
      });
    }
    cursor = page.nextCursor ?? "";
  } while (cursor);
  return changed || pages.size !== previous?.size ? pages : previous;
}

// Oversized native events span transport pages. Reassemble the exact JSON
// before applying it so the transcript never sees a partial tool call.
export function* codexHistoryUpdates(pages: CodexHistory): Generator<TranscriptUpdate> {
  const parts: string[] = [];
  for (const page of pages.values()) {
    for (const update of page.updates) {
      if (typeof update.historyFragment === "string") {
        parts.push(update.historyFragment);
        if (!update.final) continue;
        yield JSON.parse(parts.join("")) as TranscriptUpdate;
        parts.length = 0;
      } else {
        if (parts.length) throw new Error("Incomplete subagent history update");
        yield update as TranscriptUpdate;
      }
    }
  }
  if (parts.length) throw new Error("Incomplete subagent history update");
}
