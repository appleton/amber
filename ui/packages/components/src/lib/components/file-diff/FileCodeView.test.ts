import { render, waitFor } from "@testing-library/svelte";
import { beforeEach, describe, expect, it, vi } from "vitest";
import FileCodeView from "./FileCodeView.svelte";

const pierreMocks = vi.hoisted(() => ({
  cleanUp: vi.fn(),
  options: vi.fn(),
  scrollTo: vi.fn(),
  setItems: vi.fn(),
  setup: vi.fn(),
  renderedHost: undefined as HTMLElement | undefined,
  showRows: true,
  renderError: false,
}));

vi.mock("@pierre/diffs", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@pierre/diffs")>();
  return {
    ...actual,
    CodeView: class {
      private options?: { onPostRender?: (...args: unknown[]) => void };

      setup(root: HTMLElement): void {
        pierreMocks.setup(root);
      }

      setOptions(options: { onPostRender?: (...args: unknown[]) => void }): void {
        this.options = options;
        pierreMocks.options(options);
      }

      setItems(items: unknown): void {
        pierreMocks.setItems(items);
        const host = document.createElement("div");
        const shadow = host.attachShadow({ mode: "open" });
        shadow.innerHTML = `
          <div data-file>
            <div data-column-number="1" data-line-index="0">
              <span data-line-number-content>1</span>
            </div>
            <div data-column-number="2" data-line-index="1">
              <span data-line-number-content>2</span>
            </div>
            <div data-column-number="3" data-line-index="2">
              <span data-line-number-content>3</span>
            </div>
            ${pierreMocks.showRows ? "<div data-line>Code row</div>" : ""}
          </div>
        `;
        if (pierreMocks.renderError) {
          shadow.innerHTML = "<div data-error-message>Unable to render sample</div>";
        }
        pierreMocks.renderedHost = host;
        this.options?.onPostRender?.(host, undefined, "mount", undefined);
      }

      scrollTo(target: unknown): void {
        pierreMocks.scrollTo(target);
      }

      cleanUp(): void {
        pierreMocks.cleanUp();
      }
    },
  };
});

beforeEach(() => {
  vi.clearAllMocks();
  pierreMocks.renderedHost = undefined;
  pierreMocks.showRows = true;
  pierreMocks.renderError = false;
});

describe("FileCodeView", () => {
  it("sets up a Pierre CodeView with a virtualized file item", async () => {
    render(FileCodeView, {
      props: { content: "const answer = 42;", filename: "answer.ts" },
    });

    await waitFor(() => expect(pierreMocks.setItems).toHaveBeenCalled());
    expect(pierreMocks.setup).toHaveBeenCalledOnce();
    expect(pierreMocks.setItems).toHaveBeenLastCalledWith([
      expect.objectContaining({
        id: "file",
        type: "file",
        file: {
          name: "answer.ts",
          contents: "const answer = 42;",
          cacheKey: expect.any(String),
        },
      }),
    ]);
    expect(pierreMocks.options).toHaveBeenLastCalledWith(
      expect.objectContaining({
        layout: { paddingTop: 0, paddingBottom: 12, gap: 0 },
      }),
    );
    expect(
      pierreMocks.renderedHost?.shadowRoot?.querySelector<HTMLElement>("[data-column-number]")
        ?.dataset.lineType,
    ).toBe("context");
  });

  it("reports readiness once after the first code rows render", async () => {
    pierreMocks.showRows = false;
    const onInitialRender = vi.fn();
    const { rerender } = render(FileCodeView, {
      props: { content: "first", filename: "answer.ts", onInitialRender },
    });
    await waitFor(() => expect(pierreMocks.setItems).toHaveBeenCalled());
    expect(onInitialRender).not.toHaveBeenCalled();

    pierreMocks.showRows = true;
    await rerender({ content: "first\nsecond" });
    await waitFor(() => expect(onInitialRender).toHaveBeenCalledOnce());
    await rerender({ content: "first\nsecond\nthird" });
    expect(onInitialRender).toHaveBeenCalledOnce();
  });

  it("reports an initial render error and a subsequent recovery", async () => {
    pierreMocks.renderError = true;
    const onInitialRender = vi.fn();
    const { rerender } = render(FileCodeView, {
      props: { content: "first", filename: "answer.ts", onInitialRender },
    });
    await waitFor(() =>
      expect(onInitialRender).toHaveBeenCalledWith(new Error("Unable to render sample")),
    );

    pierreMocks.renderError = false;
    await rerender({ content: "first\nsecond" });
    await waitFor(() => expect(onInitialRender).toHaveBeenLastCalledWith());
  });

  it("keeps the worker cache key across option-only re-renders and advances it on content changes", async () => {
    const lastCacheKey = () => {
      const [items] = pierreMocks.setItems.mock.lastCall as [{ file: { cacheKey?: string } }[]];
      return items[0].file.cacheKey;
    };
    const { rerender } = render(FileCodeView, {
      props: { content: "const answer = 42;", filename: "answer.ts" },
    });
    await waitFor(() => expect(pierreMocks.setItems).toHaveBeenCalled());
    const initialKey = lastCacheKey();
    expect(initialKey).toBeDefined();
    const initialCalls = pierreMocks.setItems.mock.calls.length;

    // A presentation-only change re-renders with the same content; pierre's
    // worker cache must be able to reuse the highlighted AST.
    await rerender({
      gitDecorations: { added: [{ start: 1, end: 1 }], modified: [], deletedAfter: [] },
    });
    await waitFor(() =>
      expect(pierreMocks.setItems.mock.calls.length).toBeGreaterThan(initialCalls),
    );
    expect(lastCacheKey()).toBe(initialKey);

    // Pierre trusts equal cache keys as equal content, so a content change
    // must produce a different key.
    await rerender({ content: "const answer = 43;" });
    await waitFor(() => expect(lastCacheKey()).not.toBe(initialKey));
  });

  it("offsets displayed line numbers and applies Pierre bar indicators", async () => {
    render(FileCodeView, {
      props: {
        content: "first\nsecond",
        filename: "answer.ts",
        startLine: 40,
        gitDecorations: {
          added: [{ start: 1, end: 1 }],
          modified: [{ start: 2, end: 2 }],
          deletedAfter: [3],
        },
      },
    });

    await waitFor(() => expect(pierreMocks.renderedHost).toBeDefined());
    const gutters =
      pierreMocks.renderedHost?.shadowRoot?.querySelectorAll<HTMLElement>("[data-column-number]");
    expect(
      pierreMocks.renderedHost?.shadowRoot?.querySelector<HTMLElement>("[data-file]")?.dataset
        .indicators,
    ).toBe("bars");
    expect(gutters?.[0].textContent?.trim()).toBe("40");
    expect(gutters?.[0].dataset.lineType).toBe("change-addition");
    expect(gutters?.[0].hasAttribute("data-git-modified")).toBe(false);
    expect(gutters?.[1].textContent?.trim()).toBe("41");
    expect(gutters?.[1].dataset.lineType).toBe("change-addition");
    expect(gutters?.[1].hasAttribute("data-git-modified")).toBe(true);
    expect(gutters?.[2].textContent?.trim()).toBe("42");
    expect(gutters?.[2].dataset.lineType).toBe("change-deletion");
    expect(gutters?.[2].hasAttribute("data-git-modified")).toBe(false);
  });

  it("scrolls to a requested displayed line", async () => {
    const { component } = render(FileCodeView, {
      props: { content: "first\nsecond", filename: "answer.ts", startLine: 40 },
    });
    await waitFor(() => expect(pierreMocks.setItems).toHaveBeenCalled());

    component.revealLine(41);

    expect(pierreMocks.scrollTo).toHaveBeenLastCalledWith({
      type: "line",
      id: "file",
      lineNumber: 2,
      align: "center",
      behavior: "instant",
    });
  });

  it("positions an external cursor on the first render before its editor attaches", async () => {
    render(FileCodeView, {
      props: {
        content: "first\nsecond\nthird",
        filename: "file.txt",
        externalEditor: {
          contents: "first\nsecond\nthird",
          cursorLine: 3,
          number: true,
          relative: true,
          selections: [],
          onKeyDown: vi.fn(),
          onPaste: vi.fn(),
          onPickCursor: vi.fn(),
        },
      },
    });
    await waitFor(() => {
      expect(pierreMocks.scrollTo).toHaveBeenCalledWith({
        type: "line",
        id: "file",
        lineNumber: 3,
        align: "nearest",
        behavior: "instant",
      });
    });
  });

  it("leaves Find input to Pierre while forwarding file input to the external editor", async () => {
    const onKeyDown = vi.fn();
    const onPaste = vi.fn();
    render(FileCodeView, {
      props: {
        content: "",
        editing: true,
        externalEditor: {
          contents: "",
          cursorLine: 1,
          number: true,
          relative: false,
          selections: [],
          onKeyDown,
          onPaste,
          onPickCursor: vi.fn(),
        },
      },
    });
    await waitFor(() => expect(pierreMocks.setup).toHaveBeenCalled());
    const [root] = pierreMocks.setup.mock.lastCall as [HTMLElement];
    const panel = document.createElement("div");
    const input = document.createElement("input");
    panel.attachShadow({ mode: "open" }).append(input);
    const file = document.createElement("div");
    const content = document.createElement("div");
    content.dataset.content = "";
    file.attachShadow({ mode: "open" }).append(content);
    root.append(panel, file);

    const options = { bubbles: true, composed: true, cancelable: true };
    for (const event of [
      new KeyboardEvent("keydown", { ...options, key: "i" }),
      new InputEvent("beforeinput", { ...options, data: "i" }),
      new Event("paste", options),
      new Event("cut", options),
      new CompositionEvent("compositionend", { ...options, data: "é" }),
    ]) {
      const received = vi.fn();
      input.addEventListener(event.type, received);
      expect(input.dispatchEvent(event)).toBe(true);
      expect(received).toHaveBeenCalledOnce();
    }
    expect(onKeyDown).not.toHaveBeenCalled();
    expect(onPaste).not.toHaveBeenCalled();

    const key = new KeyboardEvent("keydown", { ...options, key: "i" });
    content.dispatchEvent(key);
    expect(onKeyDown).toHaveBeenCalledWith(key);
    expect(content.dispatchEvent(new InputEvent("beforeinput", { ...options, data: "a" }))).toBe(
      false,
    );
    expect(onPaste).toHaveBeenCalledWith("a");
  });

  it("forwards final composition text once even when WebKit also emits beforeinput", async () => {
    const onPaste = vi.fn();
    render(FileCodeView, {
      props: {
        content: "",
        filename: "file.txt",
        editing: true,
        externalEditor: {
          contents: "",
          cursorLine: 1,
          number: true,
          relative: false,
          selections: [],
          onKeyDown: vi.fn(),
          onPaste,
          onPickCursor: vi.fn(),
        },
      },
    });
    await waitFor(() => expect(pierreMocks.setup).toHaveBeenCalled());
    const [root] = pierreMocks.setup.mock.lastCall as [HTMLElement];
    root.dispatchEvent(
      new InputEvent("beforeinput", { inputType: "insertCompositionText", data: "e" }),
    );
    root.dispatchEvent(
      new InputEvent("beforeinput", { inputType: "insertFromComposition", data: "é" }),
    );
    root.dispatchEvent(new CompositionEvent("compositionend", { data: "é" }));
    expect(onPaste.mock.calls).toEqual([["é"]]);
  });
});
