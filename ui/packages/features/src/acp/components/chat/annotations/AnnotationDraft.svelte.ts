import type { HighlightSource } from "./AnnotationHighlights";

export interface ChatAnnotation {
  id: string;
  highlightedText: string;
  source?: HighlightSource;
  comment?: string;
}
type Entry = Readonly<ChatAnnotation>;
export class AnnotationDraft {
  items = $state.raw<readonly Entry[]>([]);
  // A deferred editor clear must not remove entries edited after dispatch.
  clearing = false;
  private inFlight = $state(false);
  private owners = 0;
  constructor(private readonly key?: string) {}
  get sending() {
    return this.inFlight;
  }
  set sending(value: boolean) {
    this.inFlight = value;
    if (!value) this.releaseIfUnused();
  }
  retain() {
    this.owners++;
    return () => {
      this.owners--;
      // A replacement pane can mount in the same Svelte flush.
      queueMicrotask(() => this.releaseIfUnused());
    };
  }
  private releaseIfUnused() {
    if (
      this.key !== undefined &&
      !this.owners &&
      !this.items.length &&
      !this.sending &&
      drafts.get(this.key) === this
    )
      drafts.delete(this.key);
  }

  add(item: ChatAnnotation, index = this.items.length) {
    if (!this.items.some((i) => i.id === item.id))
      this.items = [...this.items.slice(0, index), { ...item }, ...this.items.slice(index)];
  }
  edit(id: string, comment: string) {
    this.items = this.items.map((i) => (i.id === id ? { ...i, comment } : i));
  }
  remove(id: string) {
    this.items = this.items.filter((i) => i.id !== id);
    this.releaseIfUnused();
  }
  // The text the agent receives: each annotation's highlighted text and comment, then the typed prompt.
  format(text: string) {
    if (!this.items.length) return text;
    const parts = this.items.flatMap(({ highlightedText, comment = "" }) => {
      const lines = highlightedText.replace(/^(?:[^\S\n]*\n)+|\s+$/g, "").split(/\r?\n/);
      // Two trailing spaces keep the line breaks when the quote renders.
      return [lines.map((line) => "> " + line).join("  \n"), comment];
    });
    return [...parts, text.trim()].filter(Boolean).join("\n\n");
  }

  // What the reader wrote, without the highlighted text, for conversation titles and previews.
  summary(text: string) {
    if (!this.items.length) return text;
    return [...this.items.map((item) => item.comment), text.trim()].filter(Boolean).join("\n\n");
  }

  // Snapshot the entries and remove them only once dispatch acknowledges them.
  // Only the session knows when delivery (including retries) becomes its responsibility.
  // Resolves false when there was nothing to send or dispatch declined.
  async submit(
    dispatch: (acknowledge: () => void) => Promise<void | false>,
    afterHandoff?: () => void,
  ) {
    if (!this.items.length || this.sending) return false;
    const snapshot = this.items;
    this.sending = true;
    let accepted = false;
    try {
      const result = await dispatch(() => {
        if (accepted) return;
        accepted = true;
        this.acknowledge(snapshot);
        this.sending = false;
        this.clearing = true;
        try {
          afterHandoff?.();
        } finally {
          this.clearing = false;
        }
      });
      if (result === false) return false;
      if (!accepted) throw new Error("The conversation is not ready to send.");
      return true;
    } finally {
      if (!accepted) this.sending = false;
    }
  }

  private acknowledge(snapshot: readonly Entry[]) {
    this.items = this.items.filter((i) => !snapshot.includes(i));
  }
}
const drafts = new Map<string, AnnotationDraft>();
export function draftFor(key: string) {
  let draft = drafts.get(key);
  if (!draft) drafts.set(key, (draft = new AnnotationDraft(key)));
  return draft;
}
