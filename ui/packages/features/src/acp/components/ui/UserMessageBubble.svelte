<script lang="ts">
  import { UserMessageBubble as SharedUserMessageBubble } from "@camber/components/assistant-ui";
  import type { ContentBlock, TextContent } from "@agentclientprotocol/sdk";
  import ImageBlock from "../content/ImageBlock.svelte";
  import type { DragMedia } from "../chat/desktopAttachmentDrop";
  import MediaThumbnail from "../content/MediaThumbnail.svelte";
  import TextBlock from "../content/TextBlock.svelte";
  import { messageVideoFrame, type VideoFrame } from "../content/videoFrame";
  import { getFilenameFromPath } from "../../shared/paths";

  interface Props {
    content: ContentBlock[];
    collapsible?: boolean;
    variant?: "default" | "enqueued" | "steer";
    nubbinPosition?: "top-right" | "bottom-right";
  }

  let {
    content,
    collapsible = false,
    variant = "default",
    nubbinPosition = "top-right",
  }: Props = $props();

  type MediaItem =
    | Extract<ContentBlock, { type: "image" }>
    | { type: "video"; name: string; frame: VideoFrame; attachment?: DragMedia };

  const { media, text } = $derived.by(() => {
    const media: MediaItem[] = [];
    const text: TextContent[] = [];
    for (const block of content) {
      if (block.type === "text" && block.text.trim()) text.push(block);
      if (block.type === "image") media.push(block);
      if (block.type !== "resource" && block.type !== "resource_link") continue;
      const frame = messageVideoFrame(block);
      if (!frame) continue;
      const name =
        block.type === "resource_link" ? block.name : getFilenameFromPath(block.resource.uri);
      // Reuse the rendered frame. Never read a path supplied by a transcript.
      const attachment: DragMedia | undefined =
        block.type === "resource" && "blob" in block.resource && block.resource.mimeType
          ? {
              kind: "blob",
              name,
              mimeType: block.resource.mimeType,
              blob: block.resource.blob,
              video: frame,
            }
          : block.type === "resource_link" && !block.uri.startsWith("clipboard://")
            ? { kind: "video", name, path: block.uri, video: frame }
            : undefined;
      media.push({ type: "video", name, frame, attachment });
    }
    return { media, text };
  });
</script>

{#if media.length}
  <div
    class="flex max-w-full shrink-0 gap-3 overflow-x-auto p-px"
    class:mb-2={variant !== "enqueued" && text.length > 0}
    role="group"
    aria-label="Media attachments"
  >
    {#each media as item, i (i)}
      {#if item.type === "image"}
        <ImageBlock {...item} thumbnail />
      {:else}
        <MediaThumbnail name={item.name} video={item.frame} media={item.attachment} />
      {/if}
    {/each}
  </div>
{/if}

{#if text.length}
  <SharedUserMessageBubble {collapsible} {variant} {nubbinPosition}>
    {#each text as block, i (i)}
      <TextBlock {...block} isUser />
    {/each}
  </SharedUserMessageBubble>
{/if}
