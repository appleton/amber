import type { ConversationPreviewTool } from "@camber/helperapi/schemas";
import { untrack } from "svelte";
import { SvelteMap } from "svelte/reactivity";
import { getHostScope } from "../../hostScope";

type PreviewTarget = { id: string; active: boolean; updated: number };

function previewText(text: string, active: boolean) {
  // Strip Markdown while line boundaries still identify headings, then let
  // the available width determine where the two preview lines wrap.
  const plain = active
    ? text
    : text
        .replace(/^[ \t]*#{1,6} +/gm, "")
        .replace(/\[([^\]\n]+)\]\([^)\n]+\)/g, "$1")
        .replace(/\*\*([^*\n]+)\*\*/g, "$1")
        .replace(/`([^`\n]+)`/g, "$1");
  return plain.trim().replace(/\s+/g, " ");
}

// Home only exists while selected. Read settled rows once per revision and
// refresh just the active conversations, even if their tabs have been closed.
export function workspacePreviews(targets: () => PreviewTarget[]) {
  const { api } = getHostScope();
  const previews = new SvelteMap<string, { text: string; tools?: ConversationPreviewTool[] }>();
  const settled = new Map<string, number>();
  // Token and tool updates can cause the tree to be rebuilt. Restart only
  // when the set of conversations or their activity actually changes.
  const signature = $derived(JSON.stringify(targets().sort((a, b) => a.id.localeCompare(b.id))));
  $effect(() => {
    const current = JSON.parse(signature) as PreviewTarget[];
    const ids = new Set(current.map((row) => row.id));
    untrack(() => {
      for (const id of previews.keys()) {
        if (!ids.has(id)) {
          previews.delete(id);
          settled.delete(id);
        }
      }
    });
    const pending = current.filter(({ id, active, updated }) => {
      if (active) settled.delete(id);
      return !settled.has(id) || settled.get(id) !== updated;
    });
    const active = current.filter((row) => row.active);
    let disposed = false;
    let timer: ReturnType<typeof setTimeout>;
    async function read(rows: PreviewTarget[]) {
      for (let i = 0; i < rows.length; i += 32) {
        const batch = rows.slice(i, i + 32);
        try {
          const result = await api.camberConversationReadPreviews({
            conversationIds: batch.map((row) => row.id),
          });
          if (disposed || !result?.previews) return;
          for (const { id, active, updated } of batch) {
            previews.set(id, {
              text: previewText(result.previews[id] ?? "", active),
              tools: active ? result.tools?.[id] : undefined,
            });
            if (!active) settled.set(id, updated);
          }
        } catch {
          // Older or disconnected hosts may not offer preview reads.
          if (disposed) return;
        }
      }
      if (active.length && !disposed) timer = setTimeout(() => void read(active), 1000);
    }
    void read(pending);
    return () => {
      disposed = true;
      clearTimeout(timer);
    };
  });
  return previews;
}
