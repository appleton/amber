import { render } from "@testing-library/svelte";
import { expect, it, vi } from "vitest";
import { AnnotationDraft, draftFor } from "./AnnotationDraft.svelte";
import AnnotationsHarness from "./AnnotationsHarness.test.svelte";

const pane = vi.hoisted(() => ({
  isVisible: true,
  promptTarget: true,
  markReadWhenVisible: true,
  shortcutsActive: true,
}));
vi.mock("../PaneProvider.svelte", () => ({ getPaneContext: () => pane }));

const annotation = {
  id: "a",
  highlightedText: "one\n\n  two",
};
it("formats full multiline highlighted text in order and summarizes only what was written", () => {
  const draft = new AnnotationDraft();
  expect(draft.format(" a ")).toBe(" a ");
  expect(draft.summary(" a ")).toBe(" a ");
  draft.add({ ...annotation, comment: "first" });
  draft.add({
    ...annotation,
    id: "b",
    highlightedText: " \n\n三\n",
    comment: "why?",
  });
  expect(draft.format("follow up")).toBe(
    "> one  \n>   \n>   two\n\nfirst\n\n> 三\n\nwhy?\n\nfollow up",
  );
  expect(draft.summary("follow up")).toBe("first\n\nwhy?\n\nfollow up");
});
it("acknowledges only submitted revisions", async () => {
  const d = new AnnotationDraft();
  d.add(annotation);
  d.add(annotation);
  expect(d.items).toHaveLength(1);
  await d.submit(async (acknowledge) => {
    d.edit("a", "changed");
    d.add({ ...annotation, id: "b" });
    acknowledge();
  });
  expect(d.items.map((i) => i.id)).toEqual(["a", "b"]);
  d.remove("a");
  expect(d.items[0]?.id).toBe("b");
});
it("replaces a pending selection and only sends once from its owner", async () => {
  const c = render(AnnotationsHarness, { props: { draftKey: "owner" } }).component.annotations;
  const d = c.draft;
  const submit = vi.fn();
  c.register({ writable: true, canSend: true, action: "Send", submit });
  c.select(annotation);

  c.select({ ...annotation, id: "b" });
  pane.isVisible = false;
  await c.commit("why?");
  expect(d.items).toHaveLength(0);
  pane.isVisible = true;
  await c.commit("  ", true);
  expect(c.pending?.id).toBe("b");
  expect(d.items).toHaveLength(0);
  await c.commit("why?");
  expect(d.items[0]?.id).toBe("b");
  c.select(annotation);
  pane.promptTarget = false;
  await c.commit("why?", true);
  expect(submit).not.toHaveBeenCalled();
  pane.promptTarget = true;
  await Promise.all([c.commit("why?", true), c.commit("why?", true)]);
  expect(submit).toHaveBeenCalledOnce();
  expect(d.items).toHaveLength(2);
});
it("edits an annotation in place", async () => {
  const c = render(AnnotationsHarness, { props: { draftKey: "edit" } }).component.annotations;
  c.register({ writable: true, canSend: true, action: "Send", submit: vi.fn() });
  c.select(annotation);
  expect(c.editing).toBe(false);
  await c.commit("first");
  c.select({ ...annotation, id: "b" });
  await c.commit("other");
  c.edit("a");
  expect(c.editing).toBe(true);
  expect(c.pending?.comment).toBe("first");
  await c.commit("second");
  expect(c.pending).toBeUndefined();
  expect(c.draft.items.map((i) => [i.id, i.comment])).toEqual([
    ["a", "second"],
    ["b", "other"],
  ]);
  c.edit("a");
  c.remove();
  expect(c.pending).toBeUndefined();
  expect(c.draft.items.map((i) => i.id)).toEqual(["b"]);
});
it("drops an unadded selection when the draft changes", async () => {
  const { component, rerender } = render(AnnotationsHarness, { props: { draftKey: "first" } });
  const c = component.annotations;
  c.register({ writable: true, canSend: true, action: "Send", submit: vi.fn() });
  c.select(annotation);
  expect(c.pending).toBeDefined();
  await rerender({ draftKey: "second" });
  expect(c.draft).toBe(draftFor("second"));
  expect(c.pending).toBeUndefined();
  await rerender({ draftKey: "first" });
  expect(c.pending).toBeUndefined();
});
it("releases empty drafts after the final pane leaves and keeps unsent annotations", async () => {
  const draft = draftFor("shared");
  const left = draft.retain(),
    right = draft.retain();
  left();
  await Promise.resolve();
  expect(draftFor("shared")).toBe(draft);
  draft.add(annotation);
  right();
  await Promise.resolve();
  expect(draftFor("shared")).toBe(draft);
  await draft.submit(async (accept) => {
    accept();
  });
  expect(draftFor("shared")).not.toBe(draft);
});
it("preserves rejected submissions and hands off exactly once even if delivery fails", async () => {
  const draft = new AnnotationDraft();
  draft.add(annotation);
  const clear = vi.fn();
  await draft.submit(async () => false, clear);
  expect(draft.items).toHaveLength(1);
  await expect(draft.submit(async () => {}, clear)).rejects.toThrow("not ready");
  expect(draft.sending).toBe(false);
  const send = vi.fn(async (accept: () => void) => {
    accept();
    accept();
    throw new Error("delivery");
  });
  const attempts = [draft.submit(send, clear), draft.submit(send, clear)];
  await expect(attempts[0]).rejects.toThrow("delivery");
  expect(await attempts[1]).toBe(false);
  expect(await draft.submit(send, clear)).toBe(false);
  expect(clear).toHaveBeenCalledOnce();
  expect(send).toHaveBeenCalledOnce();
  expect(draft.items).toHaveLength(0);
});
