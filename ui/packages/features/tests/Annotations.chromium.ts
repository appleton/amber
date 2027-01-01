import "#tailwind.css";
import { cleanup, render, waitFor } from "@testing-library/svelte";
import { userEvent } from "@vitest/browser/context";
import type {} from "@vitest/browser/providers/playwright";
import { afterEach, expect, it, vi } from "vitest";

/* eslint-disable no-restricted-imports -- Chromium fixtures live outside src and use the internal ACP test harness. */
import {
  readSelection,
  visibleSelection,
} from "../src/acp/components/chat/annotations/AnnotationHighlights";
import PopoverHarness from "../src/acp/components/chat/annotations/AnnotationPopoverHarness.test.svelte";
import AnnotationsHarness from "../src/acp/components/chat/annotations/AnnotationsHarness.test.svelte";
import Harness from "../src/acp/components/chat/ChatPane.test.svelte";
import { SpeechRecorder } from "../src/acp/components/chat/speech/recorder";
import { VoiceInputStore } from "../src/acp/components/chat/speech/voiceInputStore.svelte";
import { ACPConversationRepositoryWriter } from "../src/acp/features/ConversationRepository.svelte";
import { ownedSessionFixture } from "../src/acp/features/testSupport/ownedSession";
import { appState } from "../src/acp/hostAdapter";
import { initializeStatefulModule } from "../src/acp/hostRpc";

/* eslint-enable no-restricted-imports */
afterEach(() => {
  cleanup();
  vi.restoreAllMocks();
});

it("anchors reverse list selections to wrapped text clipped to the scrollport", () => {
  const list = document.createElement("ol");
  list.style.cssText = "position:fixed;left:0;top:0;width:500px;font:14px/22px monospace";
  list.innerHTML = "<li>Alpha</li><li>Beta</li><li style=width:6ch>Gamma Delta</li><li>Last</li>";
  document.body.append(list);
  try {
    const selection = getSelection()!;
    const first = list.firstChild!.firstChild!,
      last = list.lastChild!.firstChild!;
    selection.setBaseAndExtent(last, 4, first, 0);
    const range = selection.getRangeAt(0);
    const full = visibleSelection(range, new DOMRect(0, 0, 500, 300));
    expect(full.visible).toHaveLength(5);
    expect(full.anchor!.right).toBeLessThan(150);
    const clip = new DOMRect(full.anchor!.left + 2, full.visible[1].top + 3, 22, 42);
    const partial = visibleSelection(range, clip);
    expect(partial.anchor!.toJSON()).toEqual(clip.toJSON());
    selection.setBaseAndExtent(first, 0, last, 4);
    expect(visibleSelection(selection.getRangeAt(0), clip).anchor!.toJSON()).toEqual(clip.toJSON());
  } finally {
    list.remove();
  }
});

it.each(["display:none", "visibility:hidden", "opacity:0"])(
  "rejects a selection spanning text hidden by %s",
  (style) => {
    const root = document.createElement("div");
    root.innerHTML = `<div data-agent-message><div style="display:contents" data-annotatable><p>one <span>two</span> three</p></div></div>`;
    document.body.append(root);
    try {
      const p = root.querySelector("p")!;
      getSelection()!.setBaseAndExtent(p.firstChild!, 0, p.lastChild!, 6);
      expect(readSelection(root)?.annotation.highlightedText).toBe("one two three");
      p.querySelector("span")!.style.cssText = style;
      expect(readSelection(root)).toBeUndefined();
    } finally {
      root.remove();
    }
  },
);

it("places the field above or below its selection and hides it once scrolled away", async () => {
  const pane = document.createElement("div");
  pane.style.cssText = "position:relative;width:500px;height:300px";
  pane.innerHTML = `<div data-chat-transcript-scroller style="height:300px;overflow:auto"><div style="height:1200px;padding-top:200px"><div data-agent-message><p data-annotatable style="margin:0">Select me</p></div></div></div>`;
  document.body.append(pane);
  const scroller = pane.firstElementChild as HTMLElement;
  const text = pane.querySelector("p")!;
  const glyphs = document.createRange();
  glyphs.selectNodeContents(text.firstChild!);
  const { annotations } = render(AnnotationsHarness, { props: { draftKey: "place" } }).component;
  annotations.register({ writable: true, canSend: true, action: "Send", submit: vi.fn() });
  render(PopoverHarness, {
    target: pane,
    props: { annotations, root: scroller.firstElementChild as HTMLElement },
  });
  try {
    getSelection()!.selectAllChildren(text);
    const box = await waitFor(() => {
      const el = pane.querySelector("[data-annotation]");
      expect(el).toBeTruthy();
      return el!;
    });
    const rects = () => ({
      box: box.getBoundingClientRect(),
      text: glyphs.getBoundingClientRect(),
      pane: pane.getBoundingClientRect(),
    });
    await waitFor(() => {
      const r = rects();
      expect(r.text.top - r.box.bottom).toBeCloseTo(18, 0);
    });
    expect(box.textContent).not.toContain("Select me");

    // Buttons sit beside a short comment and below a longer one.
    const field = box.querySelector("textarea")!;
    const below = () =>
      box.querySelector('[aria-label="Add annotation"]')!.getBoundingClientRect().top >=
      field.getBoundingClientRect().bottom;
    const height = () => field.getBoundingClientRect().height;
    await userEvent.fill(field, "Short");
    expect(below()).toBe(false);
    const line = height();
    await userEvent.fill(field, "This comment is too long to fit beside the buttons");
    expect(below()).toBe(true);
    await userEvent.fill(field, "A much longer comment ".repeat(6));
    expect(below()).toBe(true);
    expect(height()).toBeGreaterThan(line * 2);
    await userEvent.fill(field, "Two\nlines");
    expect(below()).toBe(true);
    await userEvent.fill(field, "Short");
    expect(below()).toBe(false);
    await waitFor(() => {
      const r = rects();
      expect(r.text.top - r.box.bottom).toBeCloseTo(18, 0);
    });
    scroller.scrollTop = 190;
    await waitFor(() => {
      const r = rects();
      expect(r.box.top - r.text.bottom).toBeCloseTo(18, 0);
    });
    scroller.scrollTop = 600;
    await waitFor(() => expect(getComputedStyle(box).opacity).toBe("0"));
    expect(document.activeElement).toBe(field);
    expect(field.value).toBe("Short");
    scroller.scrollTop = 190;
    await waitFor(() => expect(getComputedStyle(box).opacity).toBe("1"));

    // Without a way back to the text, keep the comment reachable at the bottom.
    scroller.scrollTop = 600;
    await waitFor(() => expect(getComputedStyle(box).opacity).toBe("0"));
    await userEvent.keyboard("!");
    await waitFor(() => {
      const r = rects();
      expect(getComputedStyle(box).opacity).toBe("1");
      expect(box.textContent).toContain("Select me");
      expect(r.pane.bottom - r.box.bottom).toBeCloseTo(6, 0);
      expect(r.pane.right - r.box.right).toBeCloseTo(6, 0);
    });
  } finally {
    cleanup();
    pane.remove();
  }
});

it("scrolls to unmounted highlighted text and restores its highlight when its chip is clicked", async () => {
  initializeStatefulModule(vi.fn().mockResolvedValue(undefined));
  appState.update((s) => ({ ...s, environment: { ...s.environment, assistantHost: "desktop" } }));
  const f = ownedSessionFixture();
  f.append("sessionBound", f.binding);
  for (let i = 0; i < 120; i++) f.message("m" + i, `Message ${i}. ` + "Some words. ".repeat(40));
  f.repo.agents.agentServerNames.push("codex-acp");
  await f.open();
  const conversations = Object.assign(new ACPConversationRepositoryWriter(), { projects: [] });
  conversations.refreshState = { status: "success", value: [] };
  const { container, unmount } = render(Harness, {
    props: {
      sessionRepo: f.repo,
      conversationRepo: conversations.publicAPI(),
      activeConversationId: "a",
    },
  });
  try {
    container.style.cssText = "height:600px;width:760px";
    const scroller = await waitFor(() => {
      const el = container.querySelector<HTMLElement>("[data-chat-transcript-scroller]");
      expect(el?.querySelector("[data-annotatable] p")).toBeTruthy();
      return el!;
    });
    const highlightedRow = () =>
      [...scroller.querySelectorAll("[data-annotatable] p")].find((p) =>
        p.textContent!.startsWith("Message 60."),
      );
    await waitFor(() => {
      scroller.dispatchEvent(new WheelEvent("wheel", { deltaY: -100 }));
      scroller.scrollTop = scroller.scrollHeight / 2;
      expect(highlightedRow()).toBeTruthy();
    });
    highlightedRow()!.scrollIntoView({ block: "center" });
    await new Promise((resolve) => setTimeout(resolve, 300));
    const text = highlightedRow()!.firstChild!;
    getSelection()!.setBaseAndExtent(text, 0, text, 11);
    const comment = () => container.querySelector<HTMLTextAreaElement>('[aria-label="Comment"]');
    await waitFor(() => expect(comment()).toBeTruthy());
    await userEvent.fill(comment()!, "Why?");
    await userEvent.keyboard("{Enter}");
    const chip = await waitFor(() => {
      const el = container.querySelector<HTMLElement>(
        "[data-editor] .chip-node[data-icon=chats] [role=button]",
      );
      expect(el).toBeTruthy();
      return el!;
    });
    const highlighted = () => [...(CSS.highlights.get("amber-annotation") ?? [])].map(String);
    await waitFor(() => {
      scroller.scrollTop = scroller.scrollHeight;
      expect(highlightedRow()).toBeUndefined();
    });
    await waitFor(() => expect(highlighted()).toEqual([]));

    const besideHighlight = () => {
      expect(highlighted()).toEqual(["Message 60."]);
      const row = highlightedRow()!.getBoundingClientRect();
      const view = scroller.getBoundingClientRect();
      expect(row.top).toBeGreaterThan(view.top);
      expect(row.top).toBeLessThan(view.top + view.height / 2);
      const box = comment()!.closest("[data-annotation]")!.getBoundingClientRect();
      expect(Math.abs(row.top - box.bottom)).toBeLessThan(40);
      expect(getComputedStyle(comment()!.closest("[data-annotation]")!).opacity).toBe("1");
    };
    await userEvent.click(chip);
    await waitFor(besideHighlight);
    expect(document.activeElement).toBe(comment());
    expect(comment()!.value).toBe("Why?");

    // Scrolling away hides the open field. Typing brings it back.
    await waitFor(() => {
      scroller.dispatchEvent(new WheelEvent("wheel", { deltaY: 100 }));
      scroller.scrollTop = scroller.scrollHeight;
      expect(highlightedRow()).toBeUndefined();
    });
    await waitFor(() =>
      expect(getComputedStyle(comment()!.closest("[data-annotation]")!).opacity).toBe("0"),
    );
    await userEvent.keyboard(" Really?");
    await waitFor(besideHighlight);
    expect(comment()!.value).toBe("Why? Really?");

    // Drafts outlive the pane, so leave none behind for the next test.
    await userEvent.keyboard("{Escape}");
    container.querySelector<HTMLElement>("[data-editor]")!.focus();
    document.execCommand("selectAll");
    document.execCommand("delete");
    await waitFor(() => expect(highlighted()).toEqual([]));
  } finally {
    unmount();
    f.repo.dispose();
  }
});

it.each(["desktop", "mobile"] as const)(
  "adds an annotation without moving focus and sends it once on %s",
  async (assistantHost) => {
    vi.spyOn(SpeechRecorder, "supported").mockReturnValue(true);
    vi.spyOn(VoiceInputStore.prototype, "ensureLoaded").mockImplementation(async function (
      this: VoiceInputStore,
    ) {
      this.availability = "available";
    });
    vi.spyOn(VoiceInputStore.prototype, "ready", "get").mockReturnValue(true);
    vi.spyOn(SpeechRecorder.prototype, "start").mockImplementation(async () => {
      window.dispatchEvent(new Event("blur"));
      document.body.dispatchEvent(new FocusEvent("focusin", { bubbles: true }));
    });
    vi.spyOn(SpeechRecorder.prototype, "recording", "get").mockReturnValue(true);
    vi.spyOn(SpeechRecorder.prototype, "stop").mockResolvedValue({
      durationMs: 500,
      sampleRate: 16000,
      samples: new Float32Array(8000),
    });
    const transcribe = vi.spyOn(VoiceInputStore.prototype, "transcribe").mockResolvedValue("voice");
    initializeStatefulModule(vi.fn().mockResolvedValue(undefined));
    appState.update((s) => ({ ...s, environment: { ...s.environment, assistantHost } }));
    const f = ownedSessionFixture();
    f.append("sessionBound", f.binding);
    f.append("acp", {
      method: "session/update",
      params: {
        sessionId: "session-a",
        update: {
          sessionUpdate: "available_commands_update",
          availableCommands: [
            {
              name: "$audit",
              description: "Audit",
              _meta: { "camber/slash_command_category": "skill" },
            },
          ],
        },
      },
    });
    f.message("m1", "Keep the existing database.", "turn-1");
    f.append("turnStarted", { turnId: "reply" });
    f.append("acp", {
      method: "session/update",
      params: {
        sessionId: "session-a",
        update: {
          sessionUpdate: "agent_message_chunk",
          content: { type: "text", text: "We can migrate later." },
        },
      },
    });
    f.append("turnEnded", { turnId: "reply", status: "completed" });
    f.repo.agents.agentServerNames.push("codex-acp");
    f.methods.sendBlocks.mockImplementation(async (p) => ({
      commandId: p.commandId,
      seq: f.message(p.commandId, p.text),
    }));
    await f.open();
    const conversations = Object.assign(new ACPConversationRepositoryWriter(), { projects: [] });
    conversations.refreshState = { status: "success", value: [] };
    const { container, unmount, rerender } = render(Harness, {
      props: {
        sessionRepo: f.repo,
        conversationRepo: conversations.publicAPI(),
        activeConversationId: "a",
      },
    });
    try {
      container.style.cssText = `height:600px;width:${assistantHost === "mobile" ? 375 : 760}px`;
      // Desktop split panes are focusable containers.
      container.tabIndex = -1;
      const source = await waitFor(() => {
        const el = container.querySelector("[data-annotatable] p");
        expect(el).toBeTruthy();
        return el!;
      });
      const editor = container.querySelector<HTMLElement>("[data-editor]")!;
      const waveform = '[data-testid="dictation-waveform"]';
      const promptMic = () =>
        container.querySelector<HTMLButtonElement>("form [data-testid=prompt-speech-button]")!;
      async function dictatePrompt(text: string) {
        transcribe.mockResolvedValueOnce(text);
        const mic = promptMic();
        await userEvent.click(mic);
        await waitFor(() => expect(mic.getAttribute("aria-pressed")).toBe("true"));
        expect(container.querySelectorAll(waveform)).toHaveLength(1);
        expect(container.querySelector(".dictation-recording")).toBeTruthy();
        await userEvent.click(mic);
        await waitFor(() => expect(editor.textContent).toContain(text));
        expect(container.querySelector(waveform)).toBeNull();
      }
      if (assistantHost === "desktop") {
        editor.focus();
        await userEvent.keyboard("$audit");
        await waitFor(() =>
          expect(container.querySelector("[role=option]")?.textContent).toContain("audit"),
        );
        await userEvent.keyboard("{Enter}");
        await waitFor(() =>
          expect(editor.querySelector(".chip-node[data-icon=skills]")).toBeTruthy(),
        );
        await dictatePrompt("Draft");
        expect(editor.querySelector(".chip-node[data-icon=skills]")).toBeTruthy();
        editor.blur();
      }
      const range = document.createRange();
      range.selectNodeContents(source);
      document.getSelection()!.removeAllRanges();
      document.getSelection()!.addRange(range);
      if (assistantHost === "desktop") {
        const show = async () => {
          const source = container.querySelector("[data-user-message] [data-annotatable] p")!;
          const range = document.createRange();
          range.selectNodeContents(source);
          source.dispatchEvent(
            new PointerEvent("pointerdown", { pointerType: "touch", bubbles: true }),
          );
          document.getSelection()!.removeAllRanges();
          document.getSelection()!.addRange(range);
          document.dispatchEvent(new Event("selectionchange"));
        };
        const comment = () =>
          container.querySelector<HTMLTextAreaElement>('[aria-label="Comment"]');
        await waitFor(() => expect(comment()).toBeTruthy());
        await userEvent.keyboard("discard{Escape}");
        await waitFor(() => expect(comment()).toBeNull());
        await show();
        await waitFor(() => expect(comment()?.value).toBe(""));
        // An input method composes in the comment, not in the prompt.
        document.body.dispatchEvent(
          new KeyboardEvent("keydown", { key: "a", bubbles: true, isComposing: true }),
        );
        expect(document.activeElement).toBe(comment());
        expect(comment()?.value).toBe("");

        // Desktop panes focus their prompt on any press that reaches them, and
        // are focusable themselves. Neither may take focus from the annotation.
        const focusPrompt = () => queueMicrotask(() => editor.focus());
        document.body.addEventListener("pointerdown", focusPrompt);
        const box = comment()!.closest<HTMLElement>("[data-annotation]")!;
        await userEvent.click(comment()!);
        expect(box.isConnected).toBe(true);
        expect(document.activeElement).toBe(comment());
        comment()!.blur();
        await userEvent.click(box, { position: { x: 5, y: box.offsetHeight / 2 } });
        expect(box.isConnected).toBe(true);
        expect(document.activeElement).toBe(comment());
        // The empty field disables the arrow. Pressing it must not dismiss the pill.
        const { left, top, width, height } = box
          .querySelector('[aria-label="Add annotation"]')!
          .getBoundingClientRect();
        const origin = box.getBoundingClientRect();
        await userEvent.click(box, {
          position: { x: left + width / 2 - origin.left, y: top + height / 2 - origin.top },
          force: true,
        });
        expect(comment()?.isConnected).toBe(true);
        expect(document.activeElement).toBe(comment());
        await userEvent.fill(comment()!, "hint");
        // A pressed tooltip stays closed until the pointer leaves it.
        await userEvent.hover(comment()!);
        await userEvent.hover(box.querySelector('[aria-label="Add annotation"]')!);
        const hint = await waitFor(() => {
          const el = document.querySelector("[role=tooltip]");
          expect(el).toBeTruthy();
          return el!;
        });
        const arrow = box.querySelector('[aria-label="Add annotation"]')!;
        document.documentElement.style.setProperty("--psx-chrome-hover", "rgb(1, 2, 3)");
        await waitFor(() => expect(getComputedStyle(arrow).backgroundColor).toBe("rgb(1, 2, 3)"));
        document.documentElement.style.removeProperty("--psx-chrome-hover");
        expect(hint.textContent).toMatch(/Add\s*↵\s*Send\s*(⌘|Ctrl )↵/);
        expect(box.isConnected).toBe(true);
        document.body.removeEventListener("pointerdown", focusPrompt);
        await userEvent.clear(comment()!);

        const mic = container.querySelector<HTMLButtonElement>(
          "[data-annotation] [data-testid=prompt-speech-button]",
        )!;
        await userEvent.click(mic);
        await waitFor(() => expect(mic.getAttribute("aria-pressed")).toBe("true"));
        expect(document.activeElement).toBe(mic);
        expect(container.querySelector(".dictation-recording")).toBeNull();
        expect(mic.title).toContain("Stop and transcribe");
        expect(promptMic().disabled).toBe(true);
        expect(comment()?.hidden).toBe(true);
        expect(container.querySelectorAll(waveform)).toHaveLength(1);
        expect(container.querySelector("[data-annotation] " + waveform)?.textContent).toMatch(
          /0:00/,
        );
        await userEvent.click(mic);
        await waitFor(() => expect(comment()?.value).toBe("voice"));
        expect(comment()?.hidden).toBe(false);
        await userEvent.click(comment()!);
        await userEvent.clear(comment()!);
        await userEvent.keyboard("temporary");
        await userEvent.click(mic);
        await waitFor(() => expect(mic.getAttribute("aria-pressed")).toBe("true"));
        expect(comment()?.value).toBe("temporary");
        await userEvent.click(mic);
        await waitFor(() => expect(comment()?.value).toBe("temporary voice"));
        expect(editor.textContent).not.toContain("voice");
        let finish!: (value: string) => void;
        transcribe.mockReturnValueOnce(
          new Promise<string>((resolve) => {
            finish = resolve;
          }),
        );
        await userEvent.click(mic);
        await waitFor(() => expect(mic.getAttribute("aria-pressed")).toBe("true"));
        await userEvent.click(mic);
        await waitFor(() => expect(transcribe).toHaveBeenCalledTimes(4));
        await userEvent.click(container.querySelector("[data-agent-message]")!);
        await waitFor(() => expect(comment()).toBeNull());
        editor.blur();
        await show();
        await waitFor(() => expect(comment()).toBeTruthy());
        finish("late");
        await new Promise((resolve) => requestAnimationFrame(resolve));
        expect(comment()?.value).toBe("");
        expect(editor.textContent).not.toContain("late");
        const nextMic = container.querySelector<HTMLButtonElement>(
          "[data-annotation] [data-testid=prompt-speech-button]",
        )!;
        await userEvent.click(comment()!);
        await userEvent.keyboard("keep");
        vi.mocked(SpeechRecorder.prototype.start).mockRejectedValueOnce(
          new DOMException("Denied", "NotAllowedError"),
        );
        await userEvent.click(nextMic);
        await waitFor(() =>
          expect(container.querySelector("[data-annotation] [role=alert]")).toBeTruthy(),
        );
        expect(comment()?.value).toBe("keep");
        await userEvent.click(nextMic);
        await waitFor(() => expect(comment()?.hidden).toBe(true));
        await userEvent.keyboard("{Escape}");
        await waitFor(() => expect(comment()).toBeNull());
        expect(container.querySelector(waveform)).toBeNull();
        expect(promptMic().disabled).toBe(false);
        editor.blur();
        await show();
      }
      const field = await waitFor(() => {
        const el = container.querySelector<HTMLTextAreaElement>('[aria-label="Comment"]');
        expect(el).toBeTruthy();
        return el!;
      });
      // Placement resolves in microtasks, before the field is first painted.
      await new Promise(requestAnimationFrame);
      const pill = field.closest("[data-annotation]")!.getBoundingClientRect();
      const selected = range.getBoundingClientRect();
      expect(pill.bottom <= selected.top || pill.top >= selected.bottom).toBe(true);
      expect(document.activeElement).not.toBe(field);
      if (assistantHost === "desktop") {
        for (const options of [{ metaKey: true }, { ctrlKey: true }, { altKey: true }]) {
          document.body.dispatchEvent(
            new KeyboardEvent("keydown", { key: "a", bubbles: true, ...options }),
          );
          expect(document.activeElement).not.toBe(field);
          expect(document.activeElement).not.toBe(editor);
        }
        await userEvent.keyboard("Why?");
        expect(document.activeElement).toBe(field);
        expect(field.value).toBe("Why?");
        expect(editor.textContent).toContain("Draft");
      }
      const add = container.querySelector<HTMLButtonElement>('[aria-label="Add annotation"]')!;
      await userEvent.fill(field, "  ");
      expect(add.disabled).toBe(true);
      await userEvent.keyboard("{Enter}");
      expect(field.isConnected).toBe(true);
      expect(field.value).toBe("  ");
      await userEvent.fill(field, "Why?");
      expect(add.disabled).toBe(false);
      await userEvent.click(add);
      const annotationChips = () =>
        editor.querySelectorAll<HTMLElement>(".chip-node[data-icon=chats] [role=button]");
      await waitFor(() => expect(annotationChips()).toHaveLength(1));
      expect(f.methods.sendBlocks).not.toHaveBeenCalled();
      const chip = annotationChips()[0]!;
      // Inserting an annotation does not add whitespace to the draft.
      const node = chip.closest(".chip-node")!;
      expect(node.nextSibling?.nodeType).not.toBe(Node.TEXT_NODE);
      if (assistantHost === "desktop") expect(node.previousSibling?.textContent).toBe(" Draft");
      else expect(node.previousSibling).toBeNull();
      const highlighted = () => [...(CSS.highlights.get("amber-annotation") ?? [])].map(String);
      await waitFor(() => expect(highlighted()).toEqual(["Keep the existing database."]));
      expect(chip.textContent).toContain("Keep the existing database.");
      if (assistantHost === "desktop")
        expect(editor.querySelectorAll(".chip-node")).toHaveLength(2);
      chip.focus();
      await userEvent.keyboard("{Enter}");
      const comment = () => container.querySelector<HTMLTextAreaElement>('[aria-label="Comment"]');
      const original = "Why?";
      await waitFor(() => expect(document.activeElement).toBe(comment()));
      expect(comment()!.value).toBe(original);
      await userEvent.keyboard(" discarded{Escape}");
      await waitFor(() => expect(comment()).toBeNull());
      // The icon on the highlight opens the same field.
      const highlightIcon = () => container.querySelector('[aria-label="Edit annotation"]');
      await waitFor(() => expect(highlightIcon()).toBeTruthy());
      container.style.setProperty("--psx-panel", "rgb(1, 2, 3)");
      container.style.setProperty("--psx-chrome-hover", "rgb(184 184 184 / 31%)");
      await userEvent.hover(highlightIcon()!);
      expect(getComputedStyle(highlightIcon()!).backgroundColor).toBe("rgb(1, 2, 3)");
      await userEvent.click(highlightIcon()!);
      await waitFor(() => expect(document.activeElement).toBe(comment()));
      expect(comment()!.value).toBe(original);
      expect(highlightIcon()).toBeNull();
      await userEvent.keyboard("{Escape}");
      await waitFor(() => expect(comment()).toBeNull());
      await userEvent.click(chip);
      await waitFor(() => expect(document.activeElement).toBe(comment()));
      expect(comment()!.value).toBe(original);
      // Saving needs a change that leaves some text.
      const button = (label: string) =>
        container.querySelector<HTMLButtonElement>(`[data-annotation] [aria-label="${label}"]`);
      expect(button("Add annotation")).toBeNull();
      expect(button("Save comment")!.disabled).toBe(true);
      await userEvent.fill(comment()!, " ");
      expect(button("Save comment")!.disabled).toBe(true);
      for (const label of ["Delete annotation", "Save comment"]) {
        const { width, height } = button(label)!.getBoundingClientRect();
        expect(height).toBe(width);
      }
      await userEvent.fill(comment()!, "Why? Yes");
      expect(button("Save comment")!.disabled).toBe(false);
      await userEvent.click(button("Save comment")!);
      await waitFor(() => expect(comment()).toBeNull());

      // Undoing a delete brings back the saved comment, not the original.
      await new Promise((resolve) => setTimeout(resolve, 600));
      await userEvent.click(annotationChips()[0]!);
      await waitFor(() => expect(comment()).toBeTruthy());
      await userEvent.click(button("Delete annotation")!);
      await waitFor(() => expect(annotationChips()).toHaveLength(0));
      expect(comment()).toBeNull();
      editor.focus();
      expect(document.execCommand("undo")).toBe(true);
      await waitFor(() => expect(annotationChips()).toHaveLength(1));
      expect(annotationChips()).toHaveLength(1);
      expect(f.methods.sendBlocks).not.toHaveBeenCalled();
      if (assistantHost === "desktop") {
        await new Promise((resolve) => requestAnimationFrame(() => requestAnimationFrame(resolve)));
        editor.focus();
        const caret = document.createRange();
        caret.setStartAfter(annotationChips()[0]!.closest(".chip-node")!);
        caret.collapse(true);
        document.getSelection()!.removeAllRanges();
        document.getSelection()!.addRange(caret);
        // The editor groups edits made within half a second into one undo step.
        await new Promise((resolve) => setTimeout(resolve, 600));
        expect(document.activeElement).toBe(editor);
        await userEvent.keyboard("{Backspace}");
        await waitFor(() => expect(annotationChips()).toHaveLength(0));
        expect(document.execCommand("undo")).toBe(true);
        await waitFor(() => expect(annotationChips()).toHaveLength(1));
        expect(document.execCommand("redo")).toBe(true);
        await waitFor(() => expect(annotationChips()).toHaveLength(0));
        expect(document.execCommand("undo")).toBe(true);
        await waitFor(() => expect(annotationChips()).toHaveLength(1));

        // Every kind of chip has a remove button while hovered.
        for (const icon of ["chats", "skills"]) {
          const find = () => editor.querySelector<HTMLElement>(`.chip-node[data-icon=${icon}]`);
          const remove = find()!.querySelector<HTMLElement>('[aria-label^="Remove "]')!;
          expect(getComputedStyle(remove).display).toBe("none");
          await userEvent.hover(find()!);
          expect(getComputedStyle(remove).display).toBe("grid");
          expect(getComputedStyle(remove.querySelector("svg")!).cursor).toBe("pointer");
          const button = remove.getBoundingClientRect();
          const clip = editor.getBoundingClientRect();
          const label = find()!.querySelector("div")!.getBoundingClientRect();
          expect(button.right - label.right).toBeCloseTo(6, 0);
          expect(button.top).toBeGreaterThanOrEqual(clip.top);
          expect(button.right).toBeLessThanOrEqual(clip.right);
          await new Promise((resolve) => setTimeout(resolve, 600));
          await userEvent.click(remove);
          await waitFor(() => expect(find()).toBeNull());
          expect(document.activeElement).toBe(editor);
          expect(comment()).toBeNull();
          if (icon === "chats") await waitFor(() => expect(highlighted()).toEqual([]));
          expect(document.execCommand("undo")).toBe(true);
          await waitFor(() => expect(find()).toBeTruthy());
        }
      }
      if (assistantHost === "mobile") {
        editor.focus();
        // Keep the deletion in its own undo step, as on desktop.
        await new Promise((resolve) => setTimeout(resolve, 600));
        await userEvent.keyboard("{Backspace}");
        await waitFor(() => expect(annotationChips()).toHaveLength(0));
        expect(highlighted()).toEqual([]);
        editor.focus();
        expect(document.execCommand("undo")).toBe(true);
        await waitFor(() => expect(annotationChips()).toHaveLength(1));
        editor.blur();
        const reply = container.querySelector("[data-agent-message] [data-annotatable] p")!;
        reply.dispatchEvent(
          new PointerEvent("pointerdown", { pointerType: "touch", bubbles: true }),
        );
        range.selectNodeContents(reply);
        document.getSelection()!.removeAllRanges();
        document.getSelection()!.addRange(range);
        const comment = await waitFor(() => {
          const el = container.querySelector<HTMLTextAreaElement>('[aria-label="Comment"]');
          expect(el).toBeTruthy();
          return el!;
        });
        comment.value = "When?";
        comment.dispatchEvent(new Event("input", { bubbles: true }));
        await rerender({ isSurfaceVisible: false });
        expect(container.querySelector('[aria-label="Comment"]')).toBeNull();
        await rerender({ isSurfaceVisible: true });
        expect(container.querySelector('[aria-label="Comment"]')).toBeNull();
        const next = document.createRange();
        const fresh = await waitFor(() => {
          const el = container.querySelector("[data-agent-message] [data-annotatable] p");
          expect(el).toBeTruthy();
          return el!;
        });
        fresh.dispatchEvent(
          new PointerEvent("pointerdown", { bubbles: true, pointerType: "touch" }),
        );
        next.selectNodeContents(fresh);
        document.getSelection()!.removeAllRanges();
        document.getSelection()!.addRange(next);
        const restored = await waitFor(() => {
          const el = container.querySelector<HTMLTextAreaElement>('[aria-label="Comment"]');
          expect(el).toBeTruthy();
          return el!;
        });
        expect(restored.value).toBe("");
        await userEvent.fill(restored, "When?");
        restored.dispatchEvent(
          new KeyboardEvent("keydown", {
            key: "Enter",
            metaKey: true,
            ctrlKey: true,
            bubbles: true,
          }),
        );
      } else {
        await dictatePrompt("again");
        expect(editor.querySelectorAll(".chip-node")).toHaveLength(2);
        await rerender({ readOnlyPreview: true });
        expect(editor.isConnected).toBe(false);
        await rerender({ readOnlyPreview: false });
        // The saved text comes back with its annotations. Skill chips return as text.
        await waitFor(() =>
          expect(
            container.querySelectorAll("[data-editor] .chip-node[data-icon=chats]"),
          ).toHaveLength(1),
        );
        const submit = await waitFor(() => {
          const el = container.querySelector<HTMLButtonElement>(
            "[data-testid=prompt-submit-button]",
          );
          expect(el).toBeTruthy();
          return el!;
        });
        submit.click();
      }
      await waitFor(() => expect(f.methods.sendBlocks).toHaveBeenCalledOnce());
      const sent = f.methods.sendBlocks.mock.calls[0]![0];
      const desktop = assistantHost === "desktop";
      expect(sent.text).toBe(desktop ? "Why? Yes\n\n$audit Draft again" : "Why? Yes\n\nWhen?");
      expect(sent.content[0]).toMatchObject({
        text:
          "> Keep the existing database.\n\nWhy? Yes" +
          (desktop ? "\n\n$audit Draft again" : "\n\n> We can migrate later.\n\nWhen?"),
      });
      expect(container.querySelector(".chip-node[data-icon=chats]")).toBeNull();
    } finally {
      unmount();
      f.repo.dispose();
    }
  },
);
