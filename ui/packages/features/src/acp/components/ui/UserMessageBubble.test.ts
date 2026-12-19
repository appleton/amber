import { render, screen, within } from "@testing-library/svelte";
import { describe, expect, it } from "vitest";
import { rememberVideoFrame, VIDEO_PREVIEW_ID } from "../content/videoFrame";
import UserMessageBubble from "./UserMessageBubble.svelte";

const image = {
  type: "image",
  mimeType: "image/png",
  data: "YWJj",
  uri: "/workspace/a.png",
} as const;

describe("User message media", () => {
  it.each(["default", "steer", "enqueued"] as const)(
    "places %s previews before the bubble in attachment order",
    async (variant) => {
      const uri = "/workspace/demo.mp4";
      const src = "data:image/png;base64,ZWZn";
      rememberVideoFrame("first", Promise.resolve(src));
      rememberVideoFrame("second", Promise.resolve("different frame"));
      const { container } = render(UserMessageBubble, {
        variant,
        content: [
          { type: "text", text: "Compare these files" },
          image,
          { type: "resource_link", name: "demo.mp4", uri, _meta: { [VIDEO_PREVIEW_ID]: "first" } },
          { type: "resource_link", name: "ordinary link", uri },
        ],
      });
      const row = screen.getByRole("group", { name: "Media attachments" });
      const bubble = container.querySelector<HTMLElement>(".user-bubble")!;
      expect(row.nextElementSibling).toContainElement(bubble);
      expect(bubble).toHaveTextContent("Compare these files");
      expect(bubble.querySelector("img")).toBeNull();
      expect(within(row).queryByRole("button")).toBeNull();
      expect(await within(row).findByAltText("demo.mp4")).toHaveAttribute("src", src);
      expect(within(row).queryByTitle("ordinary link")).toBeNull();
      const [first, second] = within(row).getAllByRole("img");
      expect(first).toHaveAttribute("data-camber-image-path", image.uri);
      expect(second).toHaveAttribute("alt", "demo.mp4");
    },
  );

  it("keeps video-only messages visible after the frame cache is lost", async () => {
    const { container } = render(UserMessageBubble, {
      content: [
        {
          type: "resource_link",
          name: "drop.mov",
          uri: "/tmp/drop.mov",
          _meta: { [VIDEO_PREVIEW_ID]: "expired" },
        },
        {
          type: "resource_link",
          name: "paste.mp4",
          uri: "clipboard://expired/paste.mp4",
          mimeType: "video/mp4",
        },
      ],
    });
    const row = screen.getByRole("group", { name: "Media attachments" });
    expect(await within(row).findByText("drop.mov")).toBeInTheDocument();
    expect(await within(row).findByText("paste.mp4")).toBeInTheDocument();
    expect(container.querySelector(".user-bubble")).toBeNull();
  });

  it("avoids an empty bubble on image-only messages", () => {
    const { container } = render(UserMessageBubble, {
      content: [image, { type: "text", text: " " }],
    });
    expect(screen.getByAltText("Image")).toBeInTheDocument();
    expect(container.querySelector(".user-bubble")).toBeNull();
  });

  it("does not load arbitrary video links from the transcript", () => {
    render(UserMessageBubble, {
      content: [
        { type: "text", text: "See file" },
        { type: "resource_link", name: "other.mov", uri: "/tmp/other.mov" },
      ],
    });
    expect(screen.queryByRole("group")).toBeNull();
    expect(screen.getByText("See file")).toBeInTheDocument();
  });
});
