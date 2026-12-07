import type { AttachedFile } from "@camber/rpc";

export const DESKTOP_CONFIRM_WINDOW_CLOSE_EVENT = "camber:desktop-confirm-window-close";

export interface DesktopConfirmWindowCloseDetail {
  confirm: (decision: Promise<boolean>) => void;
}

export interface DesktopFileEditSession {
  draft?: { original: string; contents: string };
  pendingSave?: Promise<boolean>;
  confirmClose?: () => Promise<boolean>;
  pendingInput?: Promise<void>;
  neovimID?: string;
  closeBackend?: () => void;
}

export interface DesktopFileViewerPanelProps {
  path: string;
  cwd?: string;
  line?: number;
  column?: number;
  openToken: number;
  focusToken: number;
  initialCodeFontFamily?: string;
  initialCodeFontSize?: number;
  editSession: DesktopFileEditSession;
  onDirtyChange: (dirty: boolean) => void;
  onNeovimExit: () => void;
  onFileContextChange?: (file: AttachedFile) => void;
}
