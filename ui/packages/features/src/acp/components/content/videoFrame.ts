import type { ContentBlock } from "@agentclientprotocol/sdk";

export type VideoFrame = Promise<string | undefined>;

// A local drop or a non-embedded clipboard attachment reaches the transcript as
// a link. Reuse the small still without opening files named by transcript data.
const sentFrames = new Map<string, VideoFrame>();

export function rememberVideoFrame(uri: string, frame: VideoFrame) {
  sentFrames.delete(uri);
  sentFrames.set(uri, frame);
  if (sentFrames.size > 32) sentFrames.delete(sentFrames.keys().next().value!);
}

export function messageVideoFrame(block: ContentBlock): VideoFrame | undefined {
  if (block.type === "resource_link") return sentFrames.get(block.uri);
  if (block.type !== "resource") return;
  const resource = block.resource;
  const mimeType = resource.mimeType;
  if (!mimeType?.startsWith("video/") || !("blob" in resource)) return;
  const cached = sentFrames.get(resource.uri);
  if (cached) return cached;
  const frame = createVideoFrame(async () => {
    const bytes = Uint8Array.from(atob(resource.blob), (char) => char.charCodeAt(0));
    return new Blob([bytes], { type: mimeType });
  });
  rememberVideoFrame(resource.uri, frame);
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
