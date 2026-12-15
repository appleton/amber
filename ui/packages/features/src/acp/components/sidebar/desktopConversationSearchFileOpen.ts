export const IN_APP_FILE_OPENER_ID = "amber";

export function isInAppFileOpenerId(id: unknown): boolean {
  return id === IN_APP_FILE_OPENER_ID || id === "poolside";
}

type FileOpenKeyboardEvent = Pick<
  KeyboardEvent,
  "key" | "metaKey" | "ctrlKey" | "altKey" | "shiftKey"
>;

export function isExternalFileOpenShortcut(event: FileOpenKeyboardEvent): boolean {
  return (
    event.key === "Enter" && event.metaKey && !event.ctrlKey && !event.altKey && !event.shiftKey
  );
}

export function fileOpenerIdForSelection(
  configuredOpenerId: string,
  externalShortcut: boolean,
): string {
  return externalShortcut ? configuredOpenerId : IN_APP_FILE_OPENER_ID;
}
