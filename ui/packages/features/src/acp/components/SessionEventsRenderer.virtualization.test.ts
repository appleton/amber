import { render } from "@testing-library/svelte";
import { beforeAll, describe, expect, it, vi } from "vitest";
import { ownedSessionFixture } from "../features/testSupport/ownedSession";
import SessionEventsRendererHarness from "./SessionEventsRenderer.test.svelte";
import type { GroupedItem } from "./SessionEventsState.svelte";
import { ESTIMATED_ROW_HEIGHT, VIRTUALIZE_THRESHOLD } from "./chat/threadVirtualization";

// jsdom does not perform layout, so ResizeObserver callbacks never fire and
// scrollHeight/clientHeight stay at 0. The windowed path therefore cannot be
// verified for pixel-accurate spacer math in unit tests — that requires a real
// browser (VirtualList has its own tests). This file verifies the ACP wiring:
//   1. Without a scrollElement, every row renders and nothing is windowed.
//   2. The component mounts without throwing.

beforeAll(() => {
  vi.stubGlobal(
    "ResizeObserver",
    vi.fn().mockImplementation(() => ({
      observe: vi.fn(),
      unobserve: vi.fn(),
      disconnect: vi.fn(),
    })),
  );
  vi.stubGlobal("requestAnimationFrame", (cb: FrameRequestCallback) => {
    setTimeout(() => cb(performance.now()), 0);
    return 0;
  });
});

function makeItems(count: number): GroupedItem[] {
  return Array.from({ length: count }, (_, i) => ({
    id: `event-${i}`,
    kind: "event" as const,
    index: i,
    event: {
      eventKind: "user_message" as const,
      messageId: `m-${i}`,
      content: [{ type: "text" as const, text: `Message ${i}` }],
    },
  }));
}

describe("SessionEventsRenderer virtualization", () => {
  it("renders every row and does not window when no scrollElement is provided", () => {
    const count = VIRTUALIZE_THRESHOLD - 1;
    const { container } = render(SessionEventsRendererHarness, {
      props: { events: [], items: makeItems(count) },
    });

    expect(container.querySelector(".virtual-list--windowed")).toBeNull();
    expect(container.querySelectorAll(".virtual-list__row")).toHaveLength(count);
  });

  it("renders every row even above the threshold when no scrollElement is provided", () => {
    // Windowing stays off without a scroll element, regardless of item count.
    const count = VIRTUALIZE_THRESHOLD + 10;
    const { container } = render(SessionEventsRendererHarness, {
      props: { events: [], items: makeItems(count) },
    });

    expect(container.querySelector(".virtual-list--windowed")).toBeNull();
    expect(container.querySelectorAll(".virtual-list__row")).toHaveLength(count);
  });

  it("does not throw when mounted without a scrollElement", () => {
    expect(() => {
      render(SessionEventsRendererHarness, {
        props: { events: [], items: makeItems(5) },
      });
    }).not.toThrow();
  });

  it.each(["wheel", "touchstart", "pointerdown"])(
    "anchors a detached reader with active %s intent at the same pixel within a row when an earlier page is prepended",
    async (intent) => {
      const f = ownedSessionFixture();
      f.append("sessionBound", f.binding);
      const chunk = (id: string) => ({
        sessionUpdate: "user_message_chunk" as const,
        messageId: id,
        content: { type: "text" as const, text: id },
      });
      const append = (id: string) =>
        f.append("acp", { method: "session/update", params: { update: chunk(id) } });
      for (let i = 0; i < 40; i++) append(i === 0 ? "m-10" : "old-" + i);
      for (let i = 0; i < 100; i++) append("m-" + i);
      const subscribe = f.methods.subscribeV2.getMockImplementation()!;
      f.methods.subscribeV2.mockImplementationOnce(async (params) => {
        const full = await subscribe(params);
        f.methods.readTurns = vi.fn(async () => ({
          firstSeq: 1,
          throughSeq: 41,
          events: full.events.slice(0, 41),
        }));
        return { ...full, firstSeq: 42, previousCursor: "older", events: full.events.slice(41) };
      });
      const session = (await f.open())!;
      const items = f.scope.timelineItems;
      const scrollElement = document.createElement("div");
      const rowStride = ESTIMATED_ROW_HEIGHT; // The border-box estimate includes the gap.
      Object.defineProperties(scrollElement, {
        scrollTop: { configurable: true, writable: true, value: 20 * rowStride + 37 },
        clientHeight: { value: 100 },
        scrollHeight: { value: 140 * rowStride },
      });
      const rect = (top: number, height: number) =>
        ({ top, bottom: top + height, height }) as DOMRect;
      scrollElement.getBoundingClientRect = () => rect(0, 100);
      document.body.append(scrollElement);
      const height = vi
        .spyOn(HTMLElement.prototype, "offsetHeight", "get")
        .mockImplementation(function (this: HTMLElement) {
          return this.dataset.vkey ? rowStride : 0;
        });
      const geometry = vi
        .spyOn(HTMLElement.prototype, "getBoundingClientRect")
        .mockImplementation(function (this: HTMLElement) {
          if (!this.dataset.vkey) return rect(0, 0);
          const root = this.parentElement!;
          const spacer =
            Number.parseFloat((root.firstElementChild as HTMLElement).style.height) || 0;
          const index = Array.from(root.children).indexOf(this) - 1;
          return rect(spacer + index * rowStride - scrollElement.scrollTop, rowStride);
        });
      const { container, rerender, unmount } = render(SessionEventsRendererHarness, {
        target: scrollElement,
        props: { events: [], items, scrollElement, preserveScrollAnchor: true },
      });
      const root = container.querySelector<HTMLElement>(".virtual-list")!;
      root.getBoundingClientRect = () => rect(-scrollElement.scrollTop, 140 * rowStride);
      scrollElement.dispatchEvent(
        Object.assign(new Event(intent, { bubbles: true }), {
          touches: [{ clientY: 45 }],
          deltaY: -40,
        }),
      );
      await session.loadOlder();
      const keys = f.scope.timelineItems.map((item) => item.id);
      expect(keys[0]).toBe(items[10]?.id);
      expect(keys[49]).toBe(items[9]?.id);
      expect(keys[59]).toBe(items[20]?.id);
      expect(new Set(keys).size).toBe(keys.length);
      await rerender({
        items: f.scope.timelineItems,
        prependedEvents: f.scope.timelinePrependCount,
      });
      await vi.waitFor(() => expect(scrollElement.scrollTop).toBe(59 * rowStride + 37));
      // First measurements of the newly mounted rows arrive after the keyed jump.
      await new Promise((resolve) => setTimeout(resolve, 50));
      expect(scrollElement.scrollTop).toBe(59 * rowStride + 37);
      unmount();
      geometry.mockRestore();
      height.mockRestore();
      f.repo.dispose();
    },
  );

  it("uses explicit scroll anchoring for a detached windowed transcript", () => {
    const { container } = render(SessionEventsRendererHarness, {
      props: {
        events: [],
        items: makeItems(VIRTUALIZE_THRESHOLD + 10),
        scrollElement: document.createElement("div"),
        preserveScrollAnchor: true,
      },
    });

    expect(container.querySelector(".virtual-list--windowed")).not.toBeNull();
    expect(container.querySelector(".virtual-list--manual-anchor")).not.toBeNull();
  });
});
