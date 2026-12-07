import type { AttachedFile } from "@camber/rpc";

export interface DesktopFileEditSession {
  draft?: { original: string; contents: string };
  pendingSave?: Promise<boolean>;
  confirmClose?: () => Promise<boolean>;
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
