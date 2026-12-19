import type { ContentBlock } from "@agentclientprotocol/sdk";

export type VideoFrame = Promise<string | undefined>;

// Never open paths supplied by the transcript. A path can also be reused,
// so key each still by its attachment ID or unique clipboard URI.
export const VIDEO_PREVIEW_ID = "camber.dev/videoPreviewId";
const sentFrames = new Map<string, VideoFrame>();

export function rememberVideoFrame(key: string, frame: VideoFrame) {
  sentFrames.delete(key);
  sentFrames.set(key, frame);
  if (sentFrames.size > 32) sentFrames.delete(sentFrames.keys().next().value!);
}

export function messageVideoFrame(block: ContentBlock): VideoFrame | undefined {
  if (block.type === "resource_link") {
    const id = block._meta?.[VIDEO_PREVIEW_ID];
    const clipboard = block.uri.startsWith("clipboard://") && block.mimeType?.startsWith("video/");
    const key = clipboard ? block.uri : id;
    if (typeof key !== "string") return;
    // On a cold start or cache eviction the thumbnail still shows the filename.
    return sentFrames.get(key) ?? Promise.resolve(undefined);
  }
  if (block.type !== "resource") return;
  const resource = block.resource;
  const mimeType = resource.mimeType;
  if (!mimeType?.startsWith("video/") || !("blob" in resource)) return;
  const clipboard = resource.uri.startsWith("clipboard://");
  const cached = clipboard && sentFrames.get(resource.uri);
  if (cached) return cached;
  const frame = createVideoFrame(async () => {
    const bytes = Uint8Array.from(atob(resource.blob), (char) => char.charCodeAt(0));
    return new Blob([bytes], { type: mimeType });
  });
  if (clipboard) rememberVideoFrame(resource.uri, frame);
  return frame;
}

// Draft and sent views share the same promise even when the user sends
// before the first frame is ready. Release the clip once the still is drawn.
export async function createVideoFrame(source: Blob | (() => Promise<Blob>)): VideoFrame {
  try {
    const blob = typeof source === "function" ? await source() : source;
    return await new Promise<string | undefined>((resolve) => {
      const player = document.createElement("video");
      const url = URL.createObjectURL(blob);
      const timeout = setTimeout(() => finish(), 10000);
      let callback: number | undefined;

      function finish(src?: string) {
        clearTimeout(timeout);
        if (callback !== undefined) player.cancelVideoFrameCallback(callback);
        player.onloadeddata = null;
        player.onerror = null;
        player.removeAttribute("src");
        URL.revokeObjectURL(url);
        resolve(src);
      }

      function capture() {
        const canvas = document.createElement("canvas");
        canvas.width = canvas.height = 128;
        const ctx = canvas.getContext("2d");
        const { videoWidth: width, videoHeight: height } = player;
        const size = Math.min(width, height);
        if (!ctx || !size) return finish();
        ctx.drawImage(player, (width - size) / 2, (height - size) / 2, size, size, 0, 0, 128, 128);
        finish(canvas.toDataURL());
      }

      player.muted = true;
      player.playsInline = true;
      player.preload = "auto";
      player.onerror = () => finish();
      // WebKit can fire loadeddata before it can draw the frame to canvas.
      if (typeof player.requestVideoFrameCallback === "function") {
        callback = player.requestVideoFrameCallback(capture);
      } else {
        player.onloadeddata = capture;
      }
      player.src = url;
    });
  } catch {
    return undefined;
  }
}
