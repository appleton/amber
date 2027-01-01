import { tick } from "svelte";
import { getPaneContext } from "../PaneProvider.svelte";
import { draftFor, type ChatAnnotation } from "./AnnotationDraft.svelte";

interface Options {
  draftKey: () => string;
}

interface Composer {
  writable: boolean;
  canSend: boolean;
  action: string;
  submit(): void;
}

/** Connects one pane's selection and composer to the draft shared by its conversation. */
export function createAnnotations(options: Options) {
  const pane = getPaneContext();
  const draft = $derived(draftFor(options.draftKey()));
  let composer = $state.raw<Composer>();
  let pending = $state.raw<ChatAnnotation>();
  const editing = $derived(draft.items.some((item) => item.id === pending?.id));
  const enabled = () => pane.isVisible && pane.promptTarget && !!composer?.writable;

  $effect(() => {
    const release = draft.retain();
    return () => {
      // An unadded selection belongs to the draft it was made for.
      pending = undefined;
      release();
    };
  });

  return {
    pane,
    get draft() {
      return draft;
    },
    get composer() {
      return composer;
    },
    get pending() {
      return pending;
    },
    /** Whether the pending annotation is already in the draft. */
    get editing() {
      return editing;
    },
    get enabled() {
      return enabled();
    },
    register(next: Composer) {
      composer = next;
      return () => {
        if (composer === next) composer = undefined;
      };
    },
    select(item: ChatAnnotation) {
      if (enabled()) pending = item;
    },
    edit(id: string) {
      if (enabled()) pending = draft.items.find((item) => item.id === id);
    },
    reset() {
      pending = undefined;
    },
    remove() {
      if (!enabled() || !pending) return;
      draft.remove(pending.id);
      pending = undefined;
    },
    async commit(input: string, send = false) {
      const target = composer;
      const owner = draft;
      const comment = input.trim();
      if (!enabled() || !pending || !comment || !target || (send && !target.canSend)) return;
      if (editing) owner.edit(pending.id, comment);
      else owner.add({ ...pending, comment });
      pending = undefined;
      if (send) {
        await tick();
        if (enabled() && owner === draft && target === composer && target.canSend) target.submit();
      }
    },
  };
}

export type Annotations = ReturnType<typeof createAnnotations>;
