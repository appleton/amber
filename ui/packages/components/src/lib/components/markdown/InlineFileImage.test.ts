import { fireEvent, render, screen, waitFor } from "@testing-library/svelte";
import { readable } from "svelte/store";
import { expect, it, vi } from "vitest";
import MarkdownBlock from "./MarkdownBlock.svelte";
import type { MarkdownHostAdapter } from "./host.js";

const source = "![Three sidebar indicator options](file:///private/tmp/Sidebar%20indicators.png)";
function setup(assistantHost = "desktop") {
  const host = {
    state: readable({
      userSettings: {},
      environment: { assistantHost },
      homeDirectory: "/Users/test",
      workspaces: [{ path: "/repo" }],
    }),
    getImageFileData: vi.fn<NonNullable<MarkdownHostAdapter["getImageFileData"]>>(async (path) => ({
      path,
      mimeType: "image/png",
      data: "AAAA",
    })),
    openFile: vi.fn(),
  };
  return host;
}

it.each([
  [source, "/private/tmp/Sidebar indicators.png"],
  ["![Chart](sandbox:/tmp/My%20chart.png)", "/tmp/My chart.png"],
  ["![Chart](assets/plot.png)", "/project/assets/plot.png"],
  ["![Chart](~/Desktop/chart.png)", "/Users/test/Desktop/chart.png"],
  ["![Chart](/tmp/plot%2520file.png)", "/tmp/plot%20file.png"],
])("loads a desktop reply image and opens it on click: %s", async (content, path) => {
  const host = setup();
  render(MarkdownBlock, {
    content,
    host,
    allowVisualizations: true,
    visualizationBasePath: "/project",
  });
  const image = await screen.findByRole("img");
  expect(image).toHaveAttribute("src", "data:image/png;base64,AAAA");
  expect(image).toHaveAttribute("data-camber-image-path", path);
  expect(host.getImageFileData).toHaveBeenCalledExactlyOnceWith(path, true);
  expect(host.openFile).not.toHaveBeenCalled();
  await fireEvent.click(image);
  expect(host.openFile).toHaveBeenCalledWith(path);
});

it("renders a local thumbnail and opens the enclosing file link", async () => {
  const host = setup();
  render(MarkdownBlock, {
    content: "[![Preview](thumb.png)](file:///tmp/Full%20size.png)",
    host,
    allowVisualizations: true,
  });
  const image = await screen.findByRole("img", { name: "Preview" });
  expect(host.getImageFileData).toHaveBeenCalledExactlyOnceWith("/repo/thumb.png", true);
  await fireEvent.click(image);
  expect(host.openFile).toHaveBeenCalledExactlyOnceWith("/tmp/Full size.png", undefined, undefined);
});

it("keeps the destination and line when a linked thumbnail cannot load", async () => {
  const host = setup();
  host.getImageFileData.mockResolvedValueOnce(undefined);
  render(MarkdownBlock, {
    content: "[![Preview](/tmp/missing.png)](src/main.ts#L12C3)",
    host,
    allowVisualizations: true,
  });
  await fireEvent.click(await screen.findByRole("button", { name: "Open file Preview" }));
  expect(host.openFile).toHaveBeenCalledWith("/repo/src/main.ts", 12, 3, {
    preferredEditor: false,
  });
});

it("leaves links to web pages around local thumbnails intact", async () => {
  const host = setup();
  render(MarkdownBlock, {
    content: "[![Preview](/tmp/thumb.png)](https://example.org/)",
    host,
    allowVisualizations: true,
  });
  const image = await screen.findByRole("img", { name: "Preview" });
  expect(image.closest("a")).toHaveAttribute("href", "https://example.org/");
  expect(host.openFile).not.toHaveBeenCalled();
});

it("preserves web images and never reads raw HTML, forged markers, remote file URLs or code", async () => {
  const host = setup();
  const content = [
    "![Web](https://example.org/web.png)",
    '<img src="file:///tmp/test.png">',
    '<span data-local-image="/tmp/test.png"></span>',
    "![Other](file://server/example.png)",
    "![Other](//server/example.png)",
    "![No](file:///tmp/password.txt)",
    "`" + source + "`",
  ].join("\n\n");
  render(MarkdownBlock, { content, host, allowVisualizations: true });
  expect(await screen.findByAltText("Web")).toHaveAttribute("src", "https://example.org/web.png");
  expect(host.getImageFileData).not.toHaveBeenCalled();
});

it("keeps missing and undecodable images clickable", async () => {
  const host = setup();
  host.getImageFileData.mockRejectedValueOnce(new Error("missing"));
  const view = render(MarkdownBlock, { content: source, host, allowVisualizations: true });
  await fireEvent.click(
    await screen.findByRole("button", { name: "Open file Three sidebar indicator options" }),
  );
  expect(host.openFile).toHaveBeenCalledWith(
    "/private/tmp/Sidebar indicators.png",
    undefined,
    undefined,
    { preferredEditor: false },
  );
  await view.rerender({ content: "![Broken](/tmp/broken.png)" });
  await fireEvent.error(await screen.findByAltText("Broken"));
  expect(await screen.findByRole("button", { name: "Open file Broken" })).toBeInTheDocument();
});

it("waits for a completed assistant image and resolves it again when reopening a cached reply", async () => {
  const host = setup();
  const view = render(MarkdownBlock, {
    content: source,
    host,
    allowVisualizations: true,
    streaming: true,
  });
  await view.rerender({ streaming: false });
  await screen.findByAltText("Three sidebar indicator options");
  await waitFor(() => expect(host.getImageFileData).toHaveBeenCalledOnce());
  view.unmount();
  render(MarkdownBlock, { content: source, host, allowVisualizations: true });
  await waitFor(() => expect(host.getImageFileData).toHaveBeenCalledTimes(2));
});

it.each([
  ["vscode", false, true],
  ["desktop", true, true],
  ["desktop", false, false],
] as const)(
  "does not auto-read outside desktop agent replies (%s, user=%s, agent=%s)",
  async (platform, isUser, allowVisualizations) => {
    const host = setup(platform);
    render(MarkdownBlock, { content: source, host, allowVisualizations, isUser });
    await screen.findByAltText("Three sidebar indicator options");
    expect(host.getImageFileData).not.toHaveBeenCalled();
  },
);
