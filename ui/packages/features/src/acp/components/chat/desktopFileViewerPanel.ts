import type { AttachedFile } from "@camber/rpc";

export const DESKTOP_CONFIRM_WINDOW_CLOSE_EVENT = "camber:desktop-confirm-window-close";

export type DesktopEditorLineWrap = "always" | "never" | "markdown";

export interface DesktopConfirmWindowCloseDetail {
  confirm: (
    decision: Promise<boolean>,
    releaseEditors?: (appExit?: boolean) => Promise<void>,
  ) => void;
}

export interface DesktopFileEditSession {
  draft?: { original: string; contents: string };
  pendingSave?: Promise<boolean>;
  confirmClose?: () => Promise<boolean>;
  pendingInput?: Promise<void>;
  neovimID?: string;
  checkInactiveBuffer?: () => Promise<boolean>;
  tabNeovim?: boolean;
  neovimOriginal?: string;
  pendingBackend?: Promise<void>;
  closingWindow?: boolean;
  /** The helper store was replaced. Never write this buffer to its replacement. */
  expired?: boolean;
  detachEditor?: () => void;
  closeBackend?: () => Promise<void>;
}

export interface DesktopFileViewerPanelProps {
  path: string;
  previewHtml?: boolean;
  cwd?: string;
  line?: number;
  column?: number;
  openToken: number;
  focusToken: number;
  active?: boolean;
  initialCodeFontFamily?: string;
  initialCodeFontSize?: number;
  editSession: DesktopFileEditSession;
  onDirtyChange: (dirty: boolean) => void;
  onNeovimExit: () => void;
  onFileContextChange?: (file: AttachedFile) => void;
}
