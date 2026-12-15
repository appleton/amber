export const DESKTOP_FILE_PROMPT_CHIP_EVENT = "camber:desktop-file-prompt-chip";

export interface DesktopFilePromptChipEventDetail {
  path: string;
  hostId?: string;
}

export function requestDesktopFilePromptChip(path: string, hostId?: string): boolean {
  return !window.dispatchEvent(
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
): boolean {
  return !window.dispatchEvent(
    new CustomEvent<DesktopImageAttachmentEventDetail>(DESKTOP_IMAGE_ATTACHMENT_EVENT, {
      cancelable: true,
      detail: { ...detail, hostId },
    }),
  );
}
