import type { ConversationSubagentHistory } from "@camber/helperapi/schemas";
import { buildSubagentTranscriptIndex } from "../../subagents";
import { TurnMaterializer, type TurnMetadata } from "../../TurnMaterializer";
import type { TranscriptUpdate } from "../../types";

type Page = Pick<ConversationSubagentHistory, "revision" | "updates">;
export type CodexHistory = Map<string, Page>;

// Poll from the mutable tail of the last turn. Revalidate the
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
      // A large turn can span transport pages. Its first update also
      // changes on completion, even when only the last page grew.
      if (
        page.updates.some((update) => {
          const meta = update._meta;
          return (
            meta &&
            typeof meta === "object" &&
            "camber/codexTurnStatus" in meta &&
            meta["camber/codexTurnStatus"] === "inProgress"
          );
        })
      )
        break;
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

// Each replayed turn marks its first update. Supply the same boundaries as
// the root session so inferred activity settles without overriding explicit
// provider status. Older helpers only supply the ID.
export function codexTranscript(
  updates: TranscriptUpdate[],
  agentServer: string,
  fallbackActive: boolean,
  replies?: ReadonlyMap<string, string>,
) {
  const transcript = new TurnMaterializer("complete", agentServer);
  const turns: TurnMetadata[] = [];
  let startIndex = 0;
  let status: unknown;
  function finishTurn() {
    if (startIndex >= transcript.events.length) return;
    turns.push({
      startIndex,
      endIndex: transcript.events.length - 1,
      startedAt: "",
      endedAt: "",
      interrupted: status === "interrupted",
    });
  }
  for (const update of updates) {
    if ("_meta" in update && update._meta?.["camber/codexTurnId"]) {
      finishTurn();
      startIndex = transcript.events.length;
      status = update._meta["camber/codexTurnStatus"];
      const turn = update._meta["camber/codexTurnId"];
      const text = typeof turn === "string" && replies?.get(turn);
      if (text && update.sessionUpdate !== "user_message_chunk") {
        transcript.apply({
          sessionUpdate: "user_message_chunk",
          messageId: "follow-up-" + turn,
          content: { type: "text", text },
        });
      }
    }
    transcript.apply(update);
  }
  const active = status === undefined ? fallbackActive : status === "inProgress";
  if (!active) finishTurn();
  const events = [...transcript.events];
  return {
    events,
    index: buildSubagentTranscriptIndex(events, turns, {
      codexTurnActive: active,
      codexActiveTurnStartIndex: active ? startIndex : undefined,
    }),
  };
}
