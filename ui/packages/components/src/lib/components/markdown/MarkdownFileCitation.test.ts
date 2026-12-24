import { render, screen, waitFor } from "@testing-library/svelte";
import { userEvent } from "@testing-library/user-event";
import { readable } from "svelte/store";
import { describe, expect, it, vi } from "vitest";
import MarkdownBlock from "./MarkdownBlock.svelte";
import type { MarkdownHostAdapter } from "./host.js";

const path = "/Users/example/Library/Messages/Attachments/Option Agreement (Non-US) %2F.pdf";
const label = "Option Agreement (Non-US) %2F.pdf";
const citation = `:codex-file-citation{path="${path}" purpose="source"}`;

function createHost(exists = true): MarkdownHostAdapter {
  return {
    state: readable({
      userSettings: {},
      environment: { assistantHost: "desktop" },
      workspaces: [{ path: "/repo" }],
    }),
    checkFileExists: vi.fn(async (candidate: string) => exists && candidate === path),
    openFile: vi.fn(),
  };
}

describe("Markdown file citations", () => {
  it("opens an out-of-workspace document with its exact path", async () => {
    const host = createHost();
    const { container } = render(MarkdownBlock, { content: `See ${citation}.`, host });
    const chip = await screen.findByRole("button", { name: `Open file ${label}` });

    expect(container).toHaveTextContent(`See ${label}`);
    expect(container.textContent).not.toContain(":codex-file-citation");
    await userEvent.click(chip);
    expect(host.openFile).toHaveBeenCalledWith(path, undefined, undefined, {
      preferredEditor: false,
    });
  });

  it("keeps missing documents readable with the full path on hover", async () => {
    const host = createHost(false);
    const { container } = render(MarkdownBlock, { content: citation, host });
    await waitFor(() => expect(host.checkFileExists).toHaveBeenCalledWith(path));

    expect(container.querySelector("a")?.textContent).toBe(label);
    expect(container.querySelector("a")).toHaveAttribute("title", path);
    expect(screen.queryByRole("button")).toBeNull();
  });

  it("preserves citations inside link labels without changing the destination", async () => {
    const host = createHost();
    const { container } = render(MarkdownBlock, {
      content: `[${citation}](https://example.com)`,
      host,
    });
    const link = await screen.findByRole("link", { name: citation });
    expect(link).toHaveAttribute("href", "https://example.com");
    expect(container.querySelectorAll("a")).toHaveLength(1);
    expect(container.querySelector("[data-file-link-target]")).toBeNull();
    expect(screen.queryByRole("button")).toBeNull();
  });

  it("preserves literal numeric filename suffixes instead of treating them as lines", async () => {
    const host = createHost();
    host.checkFileExists = vi.fn(async () => true);
    render(MarkdownBlock, {
      content: ':codex-file-citation{path="/tmp/report:2026" purpose="source"}',
      host,
    });
    const chip = await screen.findByRole("button", { name: "Open file report:2026" });
    await userEvent.click(chip);
    expect(host.openFile).toHaveBeenCalledWith("/tmp/report:2026", undefined, undefined, {
      preferredEditor: false,
    });
  });

  it("renders completed citations after streaming without interpreting unfinished ones", async () => {
    const host = createHost();
    const { container, rerender } = render(MarkdownBlock, {
      content: citation.slice(0, -1),
      streaming: true,
      host,
    });
    expect(container.querySelector("[data-file-link-target]")).toBeNull();

    await rerender({ content: citation, streaming: false, host });
    await screen.findByRole("button", { name: `Open file ${label}` });
  });

  it("leaves user messages and inline code examples literal", async () => {
    const host = createHost();
    const { container, rerender } = render(MarkdownBlock, {
      content: citation,
      isUser: true,
      host,
    });
    expect(container.textContent).toContain(citation);
    expect(container.querySelector("[data-file-link-target]")).toBeNull();

    await rerender({ content: `\`${citation}\``, isUser: false, host });
    expect(container.querySelector("code")?.textContent).toBe(citation);
    expect(container.querySelector("[data-file-link-target]")).toBeNull();
  });
});

describe("Local file links in assistant replies", () => {
  it.each([
    [
      "file:///Users/example/Desktop/Amber%20Tabs%20Test.app",
      "/Users/example/Desktop/Amber Tabs Test.app",
    ],
    ["file://localhost/tmp/My%20Gallery.html?download=1", "/tmp/My Gallery.html"],
    ["file:/tmp/screenshot%20%23%201.png", "/tmp/screenshot # 1.png"],
    ["sandbox:/tmp/notes%2520draft", "/tmp/notes%20draft"],
    ["/tmp/attachment", "/tmp/attachment"],
    ["docs/Makefile", "/repo/docs/Makefile"],
    ["~/Desktop/image.png", "/Users/example/Desktop/image.png"],
  ])(
    "keeps an explicit desktop link actionable even if the file check fails: %s",
    async (target, path) => {
      const host = createHost(false);
      host.state = readable({
        userSettings: {},
        environment: { assistantHost: "desktop" },
        homeDirectory: "/Users/example",
        workspaces: [{ path: "/repo" }],
      });
      host.showFileContextMenu = vi.fn();
      render(MarkdownBlock, { content: `**[View this](${target})**`, host });
      const chip = await screen.findByRole("button", { name: "Open file View this" });
      await userEvent.click(chip);
      expect(host.openFile).toHaveBeenCalledWith(path, undefined, undefined, {
        preferredEditor: false,
      });
      await userEvent.pointer({ keys: "[MouseRight]", target: chip });
      expect(host.showFileContextMenu).toHaveBeenCalledWith(expect.objectContaining({ path }));
    },
  );

  it.each([
    '<a href="/repo/demo%20page.html"><strong>Preview</strong></a>',
    '<a href="file:///repo/demo%20page.html">Preview</a>',
    "[Preview](file:///repo/demo%20page.html)",
    "[Preview](demo%20page.html)",
    '<a href="demo page.html">Preview</a>',
    "[Preview](sandbox:/repo/demo%20page.html)",
    "[Preview](/repo/demo%20page.html)",
  ])("opens %s as a file chip", async (content) => {
    const host = createHost();
    host.checkFileExists = vi.fn(async (candidate) => candidate === "/repo/demo page.html");
    render(MarkdownBlock, { content, host });
    await userEvent.click(await screen.findByRole("button", { name: "Open file Preview" }));
    expect(host.openFile).toHaveBeenCalledWith("/repo/demo page.html", undefined, undefined, {
      preferredEditor: false,
    });
  });

  it("resolves relative links from the conversation's working directory", async () => {
    const host = createHost(false);
    render(MarkdownBlock, {
      content: "[Source](src/main.ts#L42C3)",
      visualizationBasePath: "/worktree",
      host,
    });
    await userEvent.click(await screen.findByRole("button", { name: "Open file Source" }));
    expect(host.openFile).toHaveBeenCalledWith("/worktree/src/main.ts", 42, 3, {
      preferredEditor: false,
    });
  });

  it("resolves a relative path with a Codex line fragment", async () => {
    const host = createHost();
    host.checkFileExists = vi.fn(async (candidate) => candidate === "/repo/src/main.ts");
    render(MarkdownBlock, { content: "[Source](src/main.ts#L42C3)", host });
    await userEvent.click(await screen.findByRole("button", { name: "Open file Source" }));
    expect(host.openFile).toHaveBeenCalledWith("/repo/src/main.ts", 42, 3, {
      preferredEditor: false,
    });
  });
});

it("does not turn external destinations or their labels into local files", async () => {
  const host = createHost();
  host.checkFileExists = vi.fn(async () => true);
  const { container } = render(MarkdownBlock, {
    host,
    content:
      '<a href="https://example.org/page.html">src/main.ts</a> [Remote](file://server/share/a.html) [CDN](//cdn.example.org/a.html) <a href="javascript:alert(1)">Unsafe</a>',
  });
  expect(await screen.findByRole("link")).toHaveAttribute("href", "https://example.org/page.html");
  await waitFor(() => expect(container.querySelector("[data-markdown-pending]")).toBeNull());
  expect(host.checkFileExists).not.toHaveBeenCalled();
});
