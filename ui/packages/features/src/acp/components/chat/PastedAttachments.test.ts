import { fireEvent, render, screen, waitFor } from "@testing-library/svelte";
import { describe, expect, it, vi } from "vitest";
import { VIDEO_PREVIEW_ID } from "../content/videoFrame";
import {
  requestDesktopImageAttachment,
  requestDesktopVideoAttachment,
} from "./desktopFilePromptChip";
import Fixture from "./PastedAttachments.test.svelte";

describe("Prompt attachments", () => {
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
