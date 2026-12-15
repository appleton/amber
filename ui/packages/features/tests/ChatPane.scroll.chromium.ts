import "#tailwind.css";
import { cleanup, render, waitFor } from "@testing-library/svelte";
import { cdp } from "@vitest/browser/context";
import type {} from "@vitest/browser/providers/playwright";
import { afterEach, expect, it, vi } from "vitest";
import { trackReadingRow } from "../../components/src/lib/components/virtual-list/readingRowAnchor";
import Harness from "../src/acp/components/chat/ChatPane.test.svelte";
import { ACPConversationRepositoryWriter } from "../src/acp/features/ConversationRepository.svelte";
import { ownedSessionFixture } from "../src/acp/features/testSupport/ownedSession";
import { appState } from "../src/acp/hostAdapter";
import { initializeStatefulModule } from "../src/acp/hostRpc";

afterEach(cleanup);

async function wheelTranscript(host: HTMLElement, deltaY: number) {
  const r = host.getBoundingClientRect();
  const iframe = window.frameElement?.getBoundingClientRect();
  await cdp().send("Input.dispatchMouseEvent", {
    type: "mouseWheel",
    x: r.left + 50 + (iframe?.left ?? 0),
    y: r.top + 100 + (iframe?.top ?? 0),
    deltaX: 0,
    deltaY,
  });
}

it.each([60, 120])(
  "keeps the reading row fixed during and after wheel input in a %i-row stream",
  async (count) => {
    initializeStatefulModule(vi.fn().mockResolvedValue(undefined));
    appState.update((s) => ({ ...s, environment: { ...s.environment, assistantHost: "desktop" } }));
    const f = ownedSessionFixture();
    f.append("sessionBound", f.binding);
    for (let i = 0; i < count - 1; i++) f.message("m" + i, "History " + i, "turn-" + i);
    f.append("turnStarted", { turnId: "stream" });
    const chunk = () =>
      f.append("acp", {
        method: "session/update",
        params: {
          sessionId: "session-a",
          update: {
            sessionUpdate: "agent_message_chunk",
            content: { type: "text", text: "\n\nAnother paragraph." },
          },
        },
      });
    chunk();
    const session = (await f.open())!;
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
      const host = container.querySelector<HTMLElement>("[data-chat-transcript-scroller]")!;
      host.style.cssText = "height:400px;flex:none;overflow:auto;width:700px";
      const frame = () => new Promise(requestAnimationFrame);
      await waitFor(() => {
        expect(Boolean(host.querySelector(".virtual-list--windowed"))).toBe(count > 60);
        expect(host.scrollTop).toBeGreaterThan(1000);
        expect(host.scrollHeight - host.scrollTop - host.clientHeight).toBeLessThan(2);
      });
      const scroll = vi.spyOn(host, "scrollTo");
      const bottomWrites: number[] = [];
      const scrollTop = Object.getOwnPropertyDescriptor(Element.prototype, "scrollTop")!;
      Object.defineProperty(host, "scrollTop", {
        get: () => scrollTop.get!.call(host),
        set: (value: number) => {
          if (value >= host.scrollHeight - host.clientHeight - 1) bottomWrites.push(value);
          scrollTop.set!.call(host, value);
        },
      });
      const wheel = (deltaY: number) => wheelTranscript(host, deltaY);
      // The review overlay reserves space with padding on the transcript.
      // A padding-only resize must finish the pin before the next wheel notch.
      const content = host.querySelector<HTMLElement>("[data-chat-transcript-content]")!;
      await frame();
      await frame();
      content.style.paddingBottom = parseFloat(getComputedStyle(content).paddingBottom) + 12 + "px";
      await frame();
      await frame();
      const pinnedTop = host.scrollTop;
      const tailRow = [...host.querySelectorAll<HTMLElement>("[data-vkey]")].at(-1)!;
      const pinnedRowBottom = tailRow.getBoundingClientRect().bottom;
      await wheel(53);
      for (let i = 0; i < 8; i++) {
        await frame();
        expect(host.scrollTop).toBe(pinnedTop);
        expect(tailRow.getBoundingClientRect().bottom).toBe(pinnedRowBottom);
      }
      // Give excess wheel travel somewhere observable to go. At the transcript
      // tail even the momentum portion of a gesture must leave the pane still.
      container.style.cssText = "height:600px;overflow:auto";
      const spacer = document.createElement("div");
      spacer.style.height = "100vh";
      container.append(spacer);
      try {
        await frame();
        const tail = [...host.querySelectorAll<HTMLElement>("[data-vkey]")].at(-1)!;
        const baseline = tail.getBoundingClientRect().bottom;
        for (const delta of [32, 12, 3, 1]) {
          await wheel(delta);
          await frame();
          await frame();
          expect(container.scrollTop).toBe(0);
          expect(Math.abs(tail.getBoundingClientRect().bottom - baseline)).toBeLessThan(1);
        }
      } finally {
        spacer.remove();
        container.style.cssText = "";
      }
      // Record from the first wheel input. CDP can deliver it a frame after
      // the initial layout has scheduled its legitimate opening pin.
      host.addEventListener(
        "wheel",
        () => {
          scroll.mockClear();
          bottomWrites.length = 0;
        },
        { once: true, capture: true },
      );
      await wheel(-280);
      await waitFor(() =>
        expect(host.scrollHeight - host.scrollTop - host.clientHeight).toBeGreaterThan(180),
      );
      for (const duringGesture of [true, false]) {
        if (duringGesture) {
          await wheel(-12);
          await frame();
          await frame();
        } else await new Promise((resolve) => setTimeout(resolve, 300));
        const rows = [...host.querySelectorAll<HTMLElement>("[data-vkey]")];
        const index = rows.findIndex(
          (row) => row.getBoundingClientRect().bottom > host.getBoundingClientRect().top,
        );
        const anchor = rows[index]!;
        const above = rows[index - 1]!;
        const below = rows.at(-1)!;
        const offset = () => anchor.getBoundingClientRect().top - host.getBoundingClientRect().top;
        const before = offset();
        above.style.paddingTop = duringGesture ? "48px" : "96px";
        below.style.paddingTop = duringGesture ? "70px" : "140px";
        if (count === 60 && duringGesture)
          f.append("acp", {
            method: "session/update",
            params: {
              update: {
                sessionUpdate: "tool_call",
                toolCallId: "tool",
                title: "Progress",
                status: "in_progress",
              },
            },
          });
        const seq = chunk();
        await session.stream.waitFor(() => session.stream.cursor >= seq);
        for (let i = 0; i < 5; i++) await frame();
        const readingRow = host.querySelector<HTMLElement>(`[data-vkey="${anchor.dataset.vkey}"]`)!;
        expect(host.querySelector(".virtual-list--windowed")).toBeTruthy();
        expect(
          Math.abs(
            readingRow.getBoundingClientRect().top - host.getBoundingClientRect().top - before,
          ),
        ).toBeLessThan(1);
        expect(scroll).not.toHaveBeenCalled();
        expect(bottomWrites).toEqual([]);
      }
      await wheel(100000);
      await waitFor(() =>
        expect(host.scrollHeight - host.scrollTop - host.clientHeight).toBeLessThan(2),
      );
      const seq = chunk();
      await session.stream.waitFor(() => session.stream.cursor >= seq);
      for (let i = 0; i < 5; i++) await frame();
      expect(host.scrollHeight - host.scrollTop - host.clientHeight).toBeLessThan(2);
    } finally {
      unmount();
      f.repo.dispose();
    }
  },
);

it("holds the paragraph inside a tall reading row when an earlier image grows", async () => {
  const host = document.createElement("div");
  host.style.cssText = "height:200px;overflow:auto;overflow-anchor:none";
  const root = document.createElement("div");
  const row = document.createElement("div");
  row.dataset.vkey = "long-answer";
  row.innerHTML =
    '<div style="height:700px"></div><p>Reading here</p><div style="height:700px"></div>';
  root.append(row);
  host.append(root);
  document.body.prepend(host);
  const paragraph = row.querySelector("p")!;
  host.scrollTop = paragraph.getBoundingClientRect().top - host.getBoundingClientRect().top + 4;
  const before = paragraph.getBoundingClientRect().top;
  const stop = trackReadingRow(root, host, () => false);
  try {
    (row.firstElementChild as HTMLElement).style.height = "900px";
    await new Promise(requestAnimationFrame);
    await new Promise(requestAnimationFrame);
    expect(paragraph.getBoundingClientRect().top).toBeCloseTo(before);
  } finally {
    stop();
    host.remove();
  }
});

it.each([
  { count: 0, source: "local", long: true },
  { count: 1, source: "local" },
  { count: 30, source: "local", reducedMotion: true },
  { count: 90, source: "local", long: true },
  { count: 90, source: "observed" },
])(
  "keeps the $source prompt at the top with $count previous messages",
  async ({ count, source, long, reducedMotion }) => {
    initializeStatefulModule(vi.fn().mockResolvedValue(undefined));
    appState.update((s) => ({ ...s, environment: { ...s.environment, assistantHost: "desktop" } }));
    const f = ownedSessionFixture();
    f.append("sessionBound", f.binding);
    if (!count) {
      f.append("sessionState", {
        legId: f.binding.legId,
        loadState: "ready",
        historyState: "empty",
        readOnly: false,
        capabilities: {},
      });
    }
    for (let i = 0; i < count; i++) f.message("history-" + i, "History " + i, "prior-" + i);
    const session = (await f.open())!;
    const animate = vi.spyOn(Element.prototype, "animate");
    const promptAnimations = () =>
      animate.mock.contexts.filter(
        (element) => element instanceof Element && element.matches("[data-user-message]"),
      );
    const conversations = Object.assign(new ACPConversationRepositoryWriter(), { projects: [] });
    conversations.refreshState = { status: "success", value: [] };
    const { container, getByText, getByRole, unmount } = render(Harness, {
      props: {
        sessionRepo: f.repo,
        conversationRepo: conversations.publicAPI(),
        activeConversationId: "a",
      },
    });
    try {
      if (reducedMotion)
        await cdp().send("Emulation.setEmulatedMedia", {
          features: [{ name: "prefers-reduced-motion", value: "reduce" }],
        });
      const host = container.querySelector<HTMLElement>("[data-chat-transcript-scroller]")!;
      host.style.cssText = "height:400px;flex:none;overflow:auto;width:700px";
      // At this height, publishing the user row after turnStarted brings a
      // previously virtualized history row into the window.
      if (source === "observed") host.style.height = "380px";
      // Exercise WebKit's layout clamp without Chromium compensating for it
      // through its own scroll anchoring.
      host.style.overflowAnchor = "none";
      const frame = () => new Promise(requestAnimationFrame);
      f.methods.sendBlocks.mockImplementationOnce(async ({ commandId }) => ({
        commandId,
        seq: session.stream.cursor + 2,
      }));
      if (count) await waitFor(() => expect(getByText("History " + (count - 1))).toBeVisible());
      await frame();
      await frame();
      const applied = (seq: number) => session.stream.waitFor(() => session.stream.cursor >= seq);
      const topInset = () =>
        host.querySelector(".virtual-list")!.getBoundingClientRect().top -
        host.querySelector("[data-chat-transcript-content]")!.getBoundingClientRect().top;
      expect(promptAnimations()).toHaveLength(0);
      let sent: Promise<unknown> | undefined;
      if (source === "local") {
        sent = f.scope.send("Current prompt", undefined);
      } else {
        // A remote start can arrive a frame before its prompt. Keep the
        // previous turn in place until there's a new row to scroll to.
        const previous = getByText("History " + (count - 1)).closest("[data-vkey]")!;
        const previousTop = () =>
          previous.getBoundingClientRect().top - host.getBoundingClientRect().top;
        await waitFor(() => expect(previousTop()).toBeCloseTo(topInset(), 0));
        await applied(f.append("turnStarted", { turnId: "turn" }));
        await frame();
        await frame();
        expect(previousTop()).toBeCloseTo(topInset(), 0);
        await applied(f.message("observed", "Current prompt"));
      }
      const prompt = () => getByText("Current prompt");
      const indicator = await waitFor(() => getByRole("status", { name: "Working..." }));
      let wheelCount = 0;
      host.addEventListener("wheel", () => wheelCount++);
      const inset = topInset();
      const promptTop = () =>
        prompt().closest("[data-user-message]")!.getBoundingClientRect().top -
        host.getBoundingClientRect().top;
      const check = async (phase: string) => {
        await frame();
        await frame();
        const before = prompt().getBoundingClientRect().top;
        expect(promptTop(), phase).toBeCloseTo(inset, 0);
        const initialWheels = wheelCount;
        for (const deltaY of [40, 120]) {
          await wheelTranscript(host, deltaY);
          for (let i = 0; i < 5; i++) {
            await frame();
            expect(prompt().getBoundingClientRect().top, phase).toBe(before);
            expect(
              Math.abs(host.scrollHeight - host.clientHeight - host.scrollTop),
              phase,
            ).toBeLessThan(2);
          }
        }
        expect(wheelCount - initialWheels, phase).toBe(2);
      };
      if (source === "local") {
        const bubble = prompt().closest("[data-user-message]")!;
        expect(promptAnimations()).toEqual(reducedMotion ? [] : [bubble]);
        await Promise.all(bubble.getAnimations().map((animation) => animation.finished));
        await check("submitted");
        await applied(f.append("turnStarted", { turnId: "turn" }));
        await check("turn started");
        const { commandId } = f.methods.sendBlocks.mock.calls[0]![0];
        await applied(f.message(commandId, "Current prompt"));
      }
      expect(getByRole("status", { name: "Working..." })).toBe(indicator);
      await check("acknowledged");
      const update = (update: unknown) =>
        applied(
          f.append("acp", {
            method: "session/update",
            params: { sessionId: session.sessionId, update },
          }),
        );
      for (const text of ["First reply", " and more"]) {
        await update({ sessionUpdate: "agent_message_chunk", content: { type: "text", text } });
        await check(text);
      }
      await update({
        sessionUpdate: "tool_call",
        toolCallId: "tool",
        title: "Progress",
        status: "in_progress",
      });
      await check("tool call");
      if (long) {
        await update({
          sessionUpdate: "agent_message_chunk",
          content: { type: "text", text: "A longer response.\n\n".repeat(30) },
        });
        await waitFor(() => expect(getByRole("button", { name: "Jump to bottom" })).toBeVisible());
        expect(promptTop()).toBeCloseTo(inset, 0);
        // Make the turn fit and then overflow again without user input.
        host.style.height = "2400px";
        await waitFor(() => expect(host.scrollHeight - host.scrollTop).toBe(host.clientHeight));
        host.style.height = "400px";
        await frame();
        await frame();
        expect(promptTop()).toBeCloseTo(inset, 0);
      }
      await applied(f.append("turnEnded", { turnId: "turn", status: "completed" }));
      await sent;
      if (long) {
        await frame();
        await frame();
        expect(promptTop()).toBeCloseTo(inset, 0);
        getByRole("button", { name: "Jump to bottom" }).click();
        await waitFor(() =>
          expect(host.scrollHeight - host.scrollTop - host.clientHeight).toBeLessThan(2),
        );
      } else {
        await check("finished");
      }
      expect(promptAnimations()).toHaveLength(source === "local" && !reducedMotion ? 1 : 0);
    } finally {
      animate.mockRestore();
      if (reducedMotion) await cdp().send("Emulation.setEmulatedMedia", { features: [] });
      unmount();
      f.repo.dispose();
    }
  },
);
