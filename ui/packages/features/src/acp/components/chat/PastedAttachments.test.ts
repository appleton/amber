import { fireEvent, render, screen, waitFor } from "@testing-library/svelte";
import { describe, expect, it, vi } from "vitest";
import { VIDEO_PREVIEW_ID } from "../content/videoFrame";
import UserMessageBubble from "../ui/UserMessageBubble.svelte";
import {
  requestDesktopImageAttachment,
  requestDesktopVideoAttachment,
} from "./desktopFilePromptChip";
import Fixture from "./PastedAttachments.test.svelte";

describe("Prompt attachments", () => {
  it("moves a draft image and video by dropping anywhere in another pane", async () => {
    const source = render(Fixture);
    const destination = render(Fixture, { props: { enabled: false } });
    const prompt = destination.container.querySelector<HTMLElement>("[data-attachment-prompt]")!;
    const image = { name: "example.png", mimeType: "image/png", data: "YWJj" };
    requestDesktopImageAttachment(image);
    const load = vi.fn(async () => {
      throw new Error("no preview");
    });
    requestDesktopVideoAttachment({ path: "/tmp/movie.mov", load });
    await screen.findByText("movie.mov");
    const original = document.elementFromPoint;
    const pane = prompt.closest<HTMLElement>("[data-chat-drop-zone]")!;
    document.elementFromPoint = () => pane;
    try {
      for (const node of [screen.getByAltText("example.png"), screen.getByText("movie.mov")]) {
        await fireEvent.pointerDown(node, { button: 0, pointerId: 1, clientX: 10, clientY: 10 });
        await fireEvent.pointerMove(window, { pointerId: 1, clientX: 90, clientY: 30 });
        expect(prompt).toHaveAttribute("data-attachment-hover");
        expect(pane).not.toHaveAttribute("data-attachment-hover");
        await fireEvent.pointerUp(window, { pointerId: 1, clientX: 90, clientY: 30 });
        expect(prompt).not.toHaveAttribute("data-attachment-hover");
      }
      expect(source.component.blocks()).toEqual([]);
      expect(destination.component.mediaSummary()).toBe("example.png, movie.mov");
      expect(destination.component.blocks()).toMatchObject([
        { type: "image", data: "YWJj", mimeType: "image/png" },
        { type: "resource_link", uri: "/tmp/movie.mov" },
      ]);
      expect(load).toHaveBeenCalledOnce();
    } finally {
      document.elementFromPoint = original;
    }
  });

  it("keeps a draft attachment when cancelled or rejected as a duplicate", async () => {
    const source = render(Fixture);
    const destination = render(Fixture, { props: { enabled: false } });
    const prompt = destination.container.querySelector<HTMLElement>("[data-attachment-prompt]")!;
    const image = { name: "example.png", mimeType: "image/png", data: "YWJj" };
    requestDesktopImageAttachment(image);
    const node = await screen.findByAltText("example.png");
    const original = document.elementFromPoint;
    document.elementFromPoint = () => prompt;
    try {
      for (const cancel of [true, false]) {
        if (!cancel) requestDesktopImageAttachment(image, "local", prompt);
        await fireEvent.pointerDown(node, { button: 0, pointerId: 1, clientX: 10, clientY: 10 });
        await fireEvent.pointerMove(window, { pointerId: 1, clientX: 90, clientY: 30 });
        if (cancel) await fireEvent.keyDown(window, { key: "Escape" });
        await fireEvent.pointerUp(window, { pointerId: 1, clientX: 90, clientY: 30 });
        expect(source.component.mediaSummary()).toBe("example.png");
        expect(destination.component.blocks()).toHaveLength(cancel ? 0 : 1);
      }
    } finally {
      document.elementFromPoint = original;
    }
  });

  it("cancels a transcript drag with Escape and can then copy to an inactive tab", async () => {
    const source = render(UserMessageBubble, {
      content: [{ type: "image", mimeType: "image/png", data: "YWJj" }],
    });
    source.container.dataset.chatDropZone = "local";
    const destination = render(Fixture, { props: { enabled: false } });
    const panel = destination.container;
    panel.classList.add("desktop-splits-panel");
    panel.querySelector<HTMLElement>("[data-chat-drop-zone]")!.dataset.desktopTabContentTabId =
      "chat";
    const tab = document.createElement("button");
    tab.dataset.splitsTabId = "chat";
    panel.append(tab);
    const clicked = vi.fn();
    tab.addEventListener("click", clicked);
    const original = document.elementFromPoint;
    document.elementFromPoint = () => tab;
    vi.useFakeTimers();
    try {
      const start = async () => {
        await fireEvent.pointerDown(screen.getByAltText("Image"), {
          button: 0,
          pointerId: 1,
          clientX: 5,
          clientY: 5,
        });
        await fireEvent.pointerMove(window, { pointerId: 1, clientX: 120, clientY: 12 });
        expect(tab).toHaveAttribute("data-attachment-hover");
      };
      const release = () =>
        fireEvent.pointerUp(window, { pointerId: 1, clientX: 120, clientY: 12 });
      await start();
      await fireEvent.keyDown(window, { key: "Escape" });
      await release();
      vi.advanceTimersByTime(600);
      expect(tab).not.toHaveAttribute("data-attachment-hover");
      expect(destination.component.blocks()).toEqual([]);
      expect(clicked).not.toHaveBeenCalled();
      await start();
      vi.advanceTimersByTime(300);
      expect(clicked).not.toHaveBeenCalled();
      await fireEvent.pointerMove(window, { pointerId: 1, clientX: 121, clientY: 12 });
      vi.advanceTimersByTime(200);
      expect(clicked).toHaveBeenCalledOnce();
      expect(destination.component.blocks()).toEqual([]);
      tab.setAttribute("aria-selected", "true");
      await release();
      expect(clicked).toHaveBeenCalledOnce();
      expect(destination.component.blocks()).toEqual([
        { type: "image", mimeType: "image/png", data: "YWJj" },
      ]);
    } finally {
      vi.useRealTimers();
      document.elementFromPoint = original;
    }
  });

  it("keeps pasted media outside the editor, deduplicates, removes and sends without text", async () => {
    const { component } = render(Fixture);
    const editor = screen.getByTestId("prompt-input");
    const submit = screen.getByRole("button", { name: "Submit" });
    expect(submit).toBeDisabled();
    editor.focus();
    const image = new File(["abc"], "example.png", { type: "image/png" });
    const video = new File(["xyz"], "clip.mp4", { type: "video/mp4" });
    await fireEvent.paste(editor, { clipboardData: { files: [image, video], items: [] } });
    await screen.findByRole("button", { name: "Remove clip.mp4" });
    expect(screen.getByAltText("example.png")).toBeInTheDocument();
    expect(editor.textContent).toBe("");
    expect(submit).toBeEnabled();
    requestDesktopImageAttachment({ name: image.name, mimeType: image.type, data: "YWJj" });
    expect(component.blocks()).toEqual([
      { type: "image", data: "YWJj", mimeType: image.type },
      {
        type: "resource",
        resource: { uri: expect.stringContaining("/clip.mp4"), mimeType: video.type, blob: "eHl6" },
      },
    ]);
    await fireEvent.click(screen.getByRole("button", { name: "Remove clip.mp4" }));
    expect(component.blocks()).toHaveLength(1);
    expect(component.mediaSummary()).toBe(image.name);
    await fireEvent.click(submit);
    expect(component.blocks()).toEqual([]);
    expect(screen.queryByRole("group", { name: "Media attachments" })).toBeNull();
    expect(submit).toBeDisabled();
  });

  it("retains a dropped video path even when a preview cannot be read", async () => {
    const { component } = render(Fixture);
    const path = "/tmp/clip.mov";
    const load = vi.fn().mockRejectedValue(new Error("Too large"));
    expect(requestDesktopVideoAttachment({ path, load })).toBe(true);
    expect(requestDesktopVideoAttachment({ path, load })).toBe(true);
    expect(load).toHaveBeenCalledOnce();
    await screen.findByText("clip.mov");
    expect(component.mediaSummary()).toBe("clip.mov");
    expect(component.blocks()).toEqual([
      {
        type: "resource_link",
        name: "clip.mov",
        uri: path,
        title: path,
        _meta: { [VIDEO_PREVIEW_ID]: expect.any(String) },
      },
    ]);
    await fireEvent.click(screen.getByRole("button", { name: "Remove clip.mov" }));
    expect(screen.getByRole("button", { name: "Submit" })).toBeDisabled();
    expect(component.blocks()).toEqual([]);
  });

  it("waits for a second attachment to finish reading before sending", async () => {
    const { component } = render(Fixture);
    const submit = screen.getByRole("button", { name: "Submit" });
    requestDesktopImageAttachment({ name: "a.png", mimeType: "image/png", data: "YWJj" });
    await waitFor(() => expect(submit).toBeEnabled());
    const editor = screen.getByTestId("prompt-input");
    editor.focus();
    const video = new File(["xyz"], "clip.mov", { type: "video/quicktime" });
    let resume!: () => void;
    const read = vi.spyOn(FileReader.prototype, "readAsDataURL").mockImplementationOnce(function (
      this: FileReader,
    ) {
      resume = () => this.readAsDataURL(video);
    });
    try {
      await fireEvent.paste(editor, { clipboardData: { files: [video], items: [] } });
      expect(submit).toBeDisabled();
      resume();
      await waitFor(() => expect(submit).toBeEnabled());
      expect(component.blocks()).toHaveLength(2);
    } finally {
      read.mockRestore();
    }
  });

  it("keeps ordinary files inline on a mixed client drop", async () => {
    const { component } = render(Fixture);
    window.dispatchEvent(
      new CustomEvent("camber:desktop-client-files", {
        cancelable: true,
        detail: [new File(["abc"], "a.png", { type: "image/png" }), new File(["xyz"], "data.bin")],
      }),
    );
    const editor = screen.getByTestId("prompt-input");
    await waitFor(() => expect(editor).toHaveTextContent("data.bin"));
    expect(editor).not.toHaveTextContent("a.png");
    expect(component.blocks()).toHaveLength(2);
  });
});
