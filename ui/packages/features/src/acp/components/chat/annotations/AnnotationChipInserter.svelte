<script lang="ts">
  import { getChips, getPrompt, type ChipNodeAttrs } from "@camber/components/prompt";
  import { onMount, untrack } from "svelte";
  import type { AnnotationDraft, ChatAnnotation } from "./AnnotationDraft.svelte";
  let { draft, edit }: { draft: AnnotationDraft; edit: (id: string) => void } = $props();
  const { editor } = getPrompt();
  const chips = getChips();
  // The prompt replaces its document with the saved text on mount. Add chips after that.
  let ready = $state(false);
  // What undo brings back. Kept as long as the editor's undo stack.
  const saved = new Map<string, { item: ChatAnnotation; index: number }>();
  onMount(() => {
    ready = true;
  });
  function register(item: ChatAnnotation): ChipNodeAttrs {
    const id = item.id as Parameters<typeof chips.register>[0];
    const text = item.highlightedText.replace(/\s+/g, " ").trim();
    const content = {
      value: "annotation:" + id,
      label: text.length > 32 ? text.slice(0, 32).trimEnd() + "…" : text,
      clipboard: "",
      icon: "chats" as const,
      tooltip: "Click to view",
    };
    if (!chips.get(id)) {
      chips.register(id, {
        content,
        onActivate: () => edit(id),
        onInsert: () => {
          const { item, index } = saved.get(id)!;
          draft.add(item, index);
        },
        onRemove: () => {
          if (!draft.clearing) draft.remove(id);
        },
      });
    }
    return { id, ...content };
  }
  // Keep the editor's annotation chips in step with the draft.
  $effect(() => {
    const ed = $editor;
    const items = draft.items;
    items.forEach((item, index) => saved.set(item.id, { item, index }));
    if (!ready || !ed) return;
    untrack(() =>
      ed.executeCommand(({ doc, schema, tr }, dispatch) => {
        const missing = new Map(items.map((item) => [item.id, item]));
        const stale: number[] = [];
        doc.descendants((node, pos) => {
          const { id, value } = node.attrs;
          if (node.type !== schema.nodes.chip || value !== "annotation:" + id) return;
          if (items.some((item) => item.id === id)) missing.delete(id);
          else stale.push(pos);
        });
        for (const pos of stale.reverse()) tr.delete(pos, pos + 1);
        for (const item of missing.values()) {
          // Like other chips, a trailing space gives the caret somewhere to land.
          tr.insert(tr.selection.to, [schema.nodes.chip.create(register(item)), schema.text(" ")]);
        }
        if (tr.docChanged) dispatch?.(tr);
        return tr.docChanged;
      }),
    );
  });
</script>
