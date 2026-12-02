import { render } from "@testing-library/svelte";
import { beforeAll, describe, expect, it, vi } from "vitest";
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

  it("anchors a detached reader at the same pixel within a row when an earlier page is prepended", async () => {
    const items = makeItems(100);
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
    const { container, rerender } = render(SessionEventsRendererHarness, {
      props: { events: [], items, scrollElement, preserveScrollAnchor: true },
    });
    const root = container.querySelector<HTMLElement>(".virtual-list")!;
    root.getBoundingClientRect = () => rect(-scrollElement.scrollTop, 140 * rowStride);
    for (const row of root.querySelectorAll<HTMLElement>("[data-vkey]")) {
      const index = Number(row.dataset["vkey"]!.slice("event-".length));
      row.getBoundingClientRect = () => rect(index * rowStride - scrollElement.scrollTop, 200);
    }
    await rerender({ items: makeItems(140), prependedEvents: 40 });
    await vi.waitFor(() => expect(scrollElement.scrollTop).toBe(60 * rowStride + 37));
  });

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
