export const DESKTOP_FILE_PROMPT_CHIP_EVENT = "camber:desktop-file-prompt-chip";

export interface DesktopFilePromptChipEventDetail {
  path: string;
  hostId?: string;
}

export function requestDesktopFilePromptChip(
  path: string,
  hostId?: string,
  target: EventTarget = window,
): boolean {
  return !target.dispatchEvent(
    new CustomEvent<DesktopFilePromptChipEventDetail>(DESKTOP_FILE_PROMPT_CHIP_EVENT, {
      cancelable: true,
      detail: { path, hostId },
    }),
  );
}

export const DESKTOP_IMAGE_ATTACHMENT_EVENT = "camber:desktop-image-attachment";

export interface DesktopImageAttachmentEventDetail {
  name: string;
  data: string;
  mimeType: string;
  hostId?: string;
}

export function requestDesktopImageAttachment(
  detail: DesktopImageAttachmentEventDetail,
  hostId?: string,
  target: EventTarget = window,
): boolean {
  return !target.dispatchEvent(
    new CustomEvent<DesktopImageAttachmentEventDetail>(DESKTOP_IMAGE_ATTACHMENT_EVENT, {
      cancelable: true,
      detail: { ...detail, hostId },
    }),
  );
}

export const DESKTOP_VIDEO_ATTACHMENT_EVENT = "camber:desktop-video-attachment";

export interface DesktopVideoAttachmentEventDetail {
  path: string;
  load: () => Promise<Blob>;
}

export function requestDesktopVideoAttachment(
  detail: DesktopVideoAttachmentEventDetail,
  target: EventTarget = window,
): boolean {
  return !target.dispatchEvent(
    new CustomEvent<DesktopVideoAttachmentEventDetail>(DESKTOP_VIDEO_ATTACHMENT_EVENT, {
      cancelable: true,
      detail,
    }),
  );
}
