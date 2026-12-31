<script lang="ts">
  import type { ContentBlock } from "@agentclientprotocol/sdk";
  import { videoMimeType } from "@camber/components/assistant-ui";
  import { getChips, getPrompt, type ChipNodeAttrs } from "@camber/components/prompt";
  import { basename } from "@camber/lib/path";
  import { generateId } from "@camber/lib/string";
  import { get } from "svelte/store";
  import MediaThumbnail from "../content/MediaThumbnail.svelte";
  import {
    createVideoFrame,
    rememberVideoFrame,
    VIDEO_PREVIEW_ID,
    type VideoFrame,
  } from "../content/videoFrame";
  import {
    DESKTOP_IMAGE_ATTACHMENT_EVENT,
    DESKTOP_VIDEO_ATTACHMENT_EVENT,
    type DesktopVideoAttachmentEventDetail,
    type DesktopImageAttachmentEventDetail,
  } from "./desktopFilePromptChip";

  import { DROP_MEDIA_EVENT, type DragMedia } from "./desktopAttachmentDrop";
  import { getHostScope } from "../../hostScope";

  const { hostId, events: hostEvents } = getHostScope();

  type PastedAttachment =
    | {
        id: string;
        name: string;
        fingerprint: string;
        kind: "image";
        data: string;
        mimeType: string;
      }
    | {
        id: string;
        name: string;
        fingerprint: string;
        kind: "text";
        text: string;
        mimeType: string;
      }
    | {
        id: string;
        name: string;
        fingerprint: string;
        kind: "video";
        path: string;
        video: VideoFrame;
      }
    | {
        id: string;
        name: string;
        fingerprint: string;
        kind: "blob";
        video?: VideoFrame;
        blob: string;
        mimeType: string;
      };

  let pastedAttachments = $state<PastedAttachment[]>([]);

  const { editor, attachmentState } = getPrompt();
  let pendingReads = $state(0);
  const media = $derived(pastedAttachments.filter(isMedia));

  function isMedia(attachment: PastedAttachment): attachment is PastedAttachment & DragMedia {
    return (
      attachment.kind === "image" ||
      attachment.kind === "video" ||
      (attachment.kind === "blob" && !!attachment.video)
    );
  }

  $effect(() => {
    $attachmentState = pendingReads ? "loading" : media.length ? "ready" : "empty";
  });

  export function mediaSummary(): string {
    return media.map((item) => item.name).join(", ");
  }

  const chips = getChips();

  // Untargeted actions (e.g. the image context menu) still go to the active prompt.
  let { enabled = true, dropTarget }: { enabled?: boolean; dropTarget?: HTMLElement } = $props();

  export function contentBlocks(): ContentBlock[] {
    return pastedAttachments.map((attachment) => {
      if (attachment.kind === "image") {
        return {
          type: "image",
          data: attachment.data,
          mimeType: attachment.mimeType,
        };
      }

      if (attachment.kind === "video") {
        rememberVideoFrame(attachment.id, attachment.video);
        return {
          type: "resource_link",
          _meta: { [VIDEO_PREVIEW_ID]: attachment.id },
          uri: attachment.path,
          title: attachment.path,
          name: attachment.name,
        };
      }

      const uri = `clipboard://${attachment.id}/${attachment.name}`;
      if (attachment.kind === "blob" && attachment.video) rememberVideoFrame(uri, attachment.video);
      const resource = {
        uri,
        mimeType: attachment.mimeType,
        ...(attachment.kind === "text" ? { text: attachment.text } : { blob: attachment.blob }),
      };

      return {
        type: "resource",
        resource,
      };
    });
  }

  export function clear(): void {
    pastedAttachments = [];
  }

  $effect(() => {
    const target = dropTarget;
    const accepts = (event: Event) =>
      event.currentTarget === target ? target?.hasAttribute("data-attachment-prompt") : enabled;

    const handleDrop = (event: Event) => {
      if (!accepts(event) || !(event instanceof CustomEvent)) return;
      const item: DragMedia = event.detail;
      const fingerprint =
        item.kind === "video"
          ? item.path
          : attachmentFingerprint(item.mimeType, item.kind === "image" ? item.data : item.blob);
      if (addAttachment({ ...item, id: generateId<string>(), fingerprint })) event.preventDefault();
    };

    const handlePaste = (event: ClipboardEvent) => {
      if (!isPromptPasteTarget()) return;
      void attachClipboardFiles(event);
    };

    const handleImageAttachment = (event: Event) => {
      if (!accepts(event)) return;
      if (!(event instanceof CustomEvent)) return;
      if (event.defaultPrevented) return;
      const detail = event.detail as DesktopImageAttachmentEventDetail;
      if ((detail?.hostId ?? "local") !== hostId) return;
      addAttachment(imageAttachmentFromDetail(detail));
      event.preventDefault();
    };

    const handleVideoAttachment = (event: Event) => {
      if (hostId !== "local") return;
      if (
        !accepts(event) ||
        event.defaultPrevented ||
        !(event instanceof CustomEvent) ||
        !get(editor)
      )
        return;
      event.preventDefault();
      const { path, load } = event.detail as DesktopVideoAttachmentEventDetail;
      if (pastedAttachments.some((item) => item.fingerprint === path)) return;
      addAttachment({
        id: generateId<string>(),
        kind: "video",
        path,
        name: basename(path),
        fingerprint: path,
        video: createVideoFrame(load),
      });
    };

    const events = hostEvents ?? window;
    const handleClientFiles = (event: Event) => {
      if (
        !accepts(event) ||
        event.defaultPrevented ||
        !(event instanceof CustomEvent) ||
        !get(editor)
      )
        return;
      const files: unknown = event.detail;
      if (!Array.isArray(files) || !files.every((file) => file instanceof File)) return;
      event.preventDefault();
      void attachFiles(files);
    };
    const controller = new AbortController();
    const options = { signal: controller.signal };
    target?.addEventListener(DROP_MEDIA_EVENT, handleDrop, options);
    target?.addEventListener("camber:desktop-client-files", handleClientFiles, options);
    target?.addEventListener(DESKTOP_IMAGE_ATTACHMENT_EVENT, handleImageAttachment, options);
    target?.addEventListener(DESKTOP_VIDEO_ATTACHMENT_EVENT, handleVideoAttachment, options);
    events.addEventListener("camber:desktop-client-files", handleClientFiles, options);
    window.addEventListener("paste", handlePaste, { ...options, capture: true });
    window.addEventListener(DESKTOP_IMAGE_ATTACHMENT_EVENT, handleImageAttachment, options);
    window.addEventListener(DESKTOP_VIDEO_ATTACHMENT_EVENT, handleVideoAttachment, options);
    return () => controller.abort();
  });

  async function attachClipboardFiles(event: ClipboardEvent): Promise<void> {
    const files = clipboardFiles(event);
    if (files.length === 0) return;

    event.preventDefault();
    await attachFiles(files);
  }

  async function attachFiles(files: File[]) {
    pendingReads++;
    try {
      for (const file of files) {
        const attachment = await fileAttachment(file);
        if (!get(editor)) return;
        addAttachment(attachment);
      }
    } finally {
      pendingReads--;
    }
  }

  function addAttachment(attachment: PastedAttachment): boolean {
    if (pastedAttachments.some((item) => item.fingerprint === attachment.fingerprint)) return false;
    pastedAttachments.push(attachment);
    if (!isMedia(attachment)) insertAttachmentChip(attachment);
    return true;
  }

  function clipboardFiles(event: ClipboardEvent): File[] {
    const filesByKey = new Map<string, File>();

    for (const file of event.clipboardData?.files ?? []) {
      filesByKey.set(fileKey(file), file);
    }

    for (const item of event.clipboardData?.items ?? []) {
      if (item.kind !== "file") continue;
      const file = item.getAsFile();
      if (!file) continue;
      filesByKey.set(fileKey(file), file);
    }

    return [...filesByKey.values()];
  }

  async function fileAttachment(file: File): Promise<PastedAttachment> {
    const name = file.name || fallbackFileName(file);
    const mimeType =
      !file.type || file.type === "application/octet-stream"
        ? (videoMimeType(name) ?? "application/octet-stream")
        : file.type;
    const base = {
      id: generateId<string>(),
      name,
      mimeType,
    };

    if (mimeType.startsWith("image/")) {
      const data = await fileBase64(file);
      return {
        ...base,
        fingerprint: attachmentFingerprint(mimeType, data),
        kind: "image",
        data,
      };
    }

    if (isTextFile(file)) {
      const text = await file.text();
      return {
        ...base,
        fingerprint: attachmentFingerprint(mimeType, text),
        kind: "text",
        text,
      };
    }

    const blob = await fileBase64(file);
    return {
      ...base,
      fingerprint: attachmentFingerprint(mimeType, blob),
      kind: "blob",
      video: mimeType.startsWith("video/") ? createVideoFrame(file) : undefined,
      blob,
    };
  }

  function insertAttachmentChip(attachment: PastedAttachment): void {
    const ed = get(editor);
    if (!ed) return;

    const id = generateId<Parameters<typeof chips.register>[0]>();
    const label = attachment.name;
    const content = {
      label,
      value: attachment.id,
      clipboard: label,
      icon: "file",
      fileIconPath: attachment.name,
      tooltip: label,
    } satisfies Parameters<typeof chips.register>[1]["content"];

    chips.register(id, {
      content,
      onRemove: () => removeAttachment(attachment.id),
    });

    ed.executeCommand((state, dispatch) => {
      const node = state.schema.nodes.chip.create({ id, ...content } satisfies ChipNodeAttrs);
      const { from, to } = state.selection;
      dispatch?.(state.tr.replaceRangeWith(from, to, node).insertText(" "));
      return true;
    });
  }

  function removeAttachment(id: string): void {
    pastedAttachments = pastedAttachments.filter((attachment) => attachment.id !== id);
  }

  function isPromptPasteTarget(): boolean {
    return get(editor)?.hasFocus() ?? false;
  }

  function isTextFile(file: File): boolean {
    return (
      file.type.startsWith("text/") ||
      file.type === "application/json" ||
      file.type === "application/xml" ||
      file.type.endsWith("+json") ||
      file.type.endsWith("+xml")
    );
  }

  async function fileBase64(file: File): Promise<string> {
    const dataUrl = await new Promise<string>((resolve, reject) => {
      const reader = new FileReader();
      reader.onload = () => resolve(String(reader.result ?? ""));
      reader.onerror = () => reject(reader.error);
      reader.readAsDataURL(file);
    });

    return dataUrl.split(",", 2)[1] ?? "";
  }

  function fileKey(file: File): string {
    return [file.name, file.type, file.size, file.lastModified].join("\0");
  }

  function fallbackFileName(file: File): string {
    if (file.type.startsWith("image/")) return "Pasted image";
    if (file.type.startsWith("video/")) return "Pasted video";
    return "Pasted file";
  }

  function attachmentFingerprint(mimeType: string, content: string): string {
    return `${mimeType}\0${content}`;
  }

  function imageAttachmentFromDetail(
    detail: DesktopImageAttachmentEventDetail,
  ): PastedAttachment & { kind: "image" } {
    return {
      id: generateId<string>(),
      name: detail.name,
      mimeType: detail.mimeType,
      fingerprint: attachmentFingerprint(detail.mimeType, detail.data),
      kind: "image",
      data: detail.data,
    };
  }
</script>

{#if media.length}
  <div
    data-prompt-media
    class="flex w-full min-w-0 shrink-0 gap-3 overflow-x-auto px-3 pb-1 pt-3"
    role="group"
    aria-label="Media attachments"
  >
    {#each media as item (item.id)}
      <MediaThumbnail
        name={item.name}
        media={item}
        onMoved={() => removeAttachment(item.id)}
        image={item.kind === "image" ? `data:${item.mimeType};base64,${item.data}` : undefined}
        video={"video" in item ? item.video : undefined}
        onRemove={() => {
          removeAttachment(item.id);
          get(editor)?.focus();
        }}
      />
    {/each}
  </div>
{/if}
