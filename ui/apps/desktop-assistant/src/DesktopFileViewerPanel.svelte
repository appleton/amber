<script lang="ts">
  import { isPreviewableImagePath, Tooltip } from "@camber/components/assistant-ui";
  import { FileCodeView, type GitGutterDecorations } from "@camber/components/file-diff";
  import Icon from "@camber/components/icon";
  import {
    defaultMarkdownHostState,
    MarkdownBlock,
    type MarkdownHostAdapter,
  } from "@camber/components/markdown";
  import {
    IN_APP_FILE_OPENER_ID,
    buildDesktopImageContextMenuItems,
    DESKTOP_GIT_CHANGED_EVENT,
    DESKTOP_OPEN_DIFF_TAB_EVENT,
    getHostScope,
    parseGitGutterDecorations,
    performDesktopImageContextMenuAction,
    requestDesktopImageAttachment,
    showDesktopContextMenu,
    type DesktopImageContextMenuRPC,
    type DesktopFileViewerPanelProps,
    type DesktopOpenDiffTabEventDetail,
  } from "@camber/features/acp";
  import type { GitStatusOutput } from "@camber/helperapi";
  import type { NeovimActionParams, NeovimSnapshot } from "@camber/helperapi/schemas";
  import { getUnknownErrorMessage } from "@camber/lib/errors";
  import type { AttachedFile, ImageFileData } from "@camber/rpc";
  import { onMount, tick, untrack } from "svelte";
  import { derived, get } from "svelte/store";

  import { confirmInactiveDesktopFileClose } from "./desktopFileClose";
  import {
    cursorToNeovim,
    neovimHistoryAction,
    neovimKey,
    neovimSelections,
  } from "./desktopNeovim";
  import {
    DESKTOP_SETTINGS_CHANGED_EVENT,
    getDesktopSettings,
    getImageFileData,
    openPathWithOpener,
    promptSaveFile,
    readTextFile,
    readVideoFile,
    revealPathInFinder,
    writeImageDataToPasteboard,
    writeImageToPasteboard,
    writeTextFile,
    writeToClipboard,
    type DesktopFileOpener,
    type DesktopSettings,
  } from "./rpc/host";

  let {
    path,
    cwd,
    line,
    openToken,
    focusToken,
    active = true,
    initialCodeFontFamily,
    initialCodeFontSize,
    editSession,
    onDirtyChange,
    onNeovimExit,
    onFileContextChange,
  }: DesktopFileViewerPanelProps = $props();

  const scope = getHostScope();
  const { api, appState, hostId } = scope;
  const isRemote = hostId !== "local" || get(appState).environment.isRemote === true;
  // CompositeHost accepts an optional workspace root when resolving viewer paths.
  const rpc: {
    getFileContents(path: string, root?: string): Promise<AttachedFile | undefined>;
    getImageFileData(path: string, root?: string): Promise<ImageFileData | undefined>;
  } = scope.rpc;
  const previewHost: MarkdownHostAdapter = {
    state: derived(
      appState,
      ({ userSettings }) => ({ ...defaultMarkdownHostState, userSettings }),
      defaultMarkdownHostState,
    ),
  };

  type LoadState = "idle" | "loading" | "ready" | "error";
  type ViewerMode = "text" | "markdown" | "image" | "video";

  const DEFAULT_CODE_FONT_FAMILY = "Menlo";
  const DEFAULT_CODE_FONT_SIZE = 13;
  const NEOVIM_ERROR_DURATION_MS = 4000;
  const FILE_RENDER_TIMEOUT_MS = 10_000;

  let codeView = $state<ReturnType<typeof FileCodeView>>();
  let loadState = $state<LoadState>("idle");
  let textRendered = $state(false);
  let renderError = $state("");
  let viewerMode = $state<ViewerMode>("text");
  let errorMessage = $state("");
  let externalOpenError = $state("");
  let editError = $state("");
  let neovimError = $state<{ message: string }>();
  let imageSrc = $state("");
  let videoSrc = $state("");
  let video = $state<HTMLVideoElement>();
  let codeContent = $state("");
  let dirty = $state(false);
  let useNeovim = $state(false);
  let editorSettingsLoaded = $state(false);
  let editorSettings: Promise<void> | undefined;
  let startingNeovim = $state(false);
  let neovim = $state.raw<NeovimSnapshot>();
  let neovimContents = $state("");
  const neovimLines = $derived(neovimContents.split(/\r\n|\r|\n/));
  let attemptedNeovimVersion = 0;
  let savedContent = "";
  let panel = $state<HTMLDivElement>();
  let gitDecorations = $state<GitGutterDecorations>(emptyGitDecorations());
  let hasGitChanges = $state(false);
  let fileOpeners = $state<DesktopFileOpener[]>([]);
  let codeFontFamily = $state(normalizeCodeFontFamily(initialCodeFontFamily));
  let codeFontSize = $state(normalizeCodeFontSize(initialCodeFontSize));
  let editorCursorBlink = $state(true);
  let loadVersion = 0;
  let gitDecorationsToken = 0;
  let previousFocusToken = 0;
  let previousOpenToken = 0;

  const displayPath = $derived(relativePathFromCwd(path, cwd));
  const gitRelativePath = $derived.by(() => {
    const worktree = cwd?.trim();
    if (!worktree) return undefined;
    const relative = relativePathFromCwd(path, worktree);
    if (!relative || relative === path) return undefined;
    return relative.replace(/\\/g, "/");
  });
  const canReviewDiff = $derived(!isRemote && hasGitChanges && gitRelativePath !== undefined);
  const loadingFile = $derived(
    loadState === "idle" ||
      loadState === "loading" ||
      (loadState === "ready" && viewerMode === "text" && !textRendered && !renderError),
  );
  const editing = $derived(
    !isRemote &&
      loadState === "ready" &&
      viewerMode === "text" &&
      (neovim !== undefined || !startingNeovim),
  );
  const externalEditor = $derived(
    neovim
      ? {
          contents: neovimContents,
          cursorLine: neovim.cursor.line,
          cursorStyle: neovim.cursorStyle,
          number: neovim.number,
          relative: neovim.relative,
          selections: neovim.error ? [] : neovimSelections(neovimLines, neovim),
          onKeyDown: handleNeovimKey,
          onPaste: (text: string) =>
            void sendNeovimAction({ action: "paste", text }).catch(reportNeovimError),
          onPickCursor: (line: number, character: number) =>
            void sendNeovimAction({
              action: "cursor",
              cursor: cursorToNeovim(neovimLines, line, character),
            }).catch(reportNeovimError),
        }
      : undefined,
  );
  const imageContextMenuRpc: DesktopImageContextMenuRPC = {
    getImageFileData,
    openPathWithOpener,
    revealPathInFinder,
    writeImageDataToPasteboard,
    writeImageToPasteboard,
    writeToClipboard,
  };

  onMount(() => {
    if (isRemote) return;
    const onSettingsChanged = (event: Event) => {
      applyDesktopSettings((event as CustomEvent<DesktopSettings>).detail);
    };
    window.addEventListener(DESKTOP_SETTINGS_CHANGED_EVENT, onSettingsChanged);
    return () => window.removeEventListener(DESKTOP_SETTINGS_CHANGED_EVENT, onSettingsChanged);
  });

  $effect(() => {
    if (!neovimError) return;
    const timer = setTimeout(() => (neovimError = undefined), NEOVIM_ERROR_DURATION_MS);
    return () => clearTimeout(timer);
  });

  $effect(() => {
    if (!active || loadState !== "ready" || viewerMode !== "text" || textRendered || renderError) {
      return;
    }
    const timer = setTimeout(
      () => (renderError = "The file view did not render."),
      FILE_RENDER_TIMEOUT_MS,
    );
    return () => clearTimeout(timer);
  });

  $effect(() => {
    if (!active) video?.pause();
  });

  $effect(() => {
    const nextPath = path;
    const root = cwd;
    untrack(() => void loadFile(nextPath, root));
    return () => {
      ++loadVersion;
      releaseVideo();
    };
  });

  $effect(() => {
    const root = cwd?.trim();
    if (root) return scope.retainWorkspace?.(root);
  });

  $effect(() => {
    const session = editSession;
    if (isRemote) {
      session.confirmClose = async () => true;
      return;
    }
    const target = path;
    const setDirty = untrack(() => onDirtyChange);
    session.confirmClose = confirmClose;
    return () => {
      if (session.confirmClose !== confirmClose) return;
      session.confirmClose = confirmInactiveDesktopFileClose.bind(
        undefined,
        target,
        session,
        setDirty,
        api,
      );
    };
  });

  $effect(() => {
    if (
      isRemote ||
      !editorSettingsLoaded ||
      loadState !== "ready" ||
      viewerMode === "image" ||
      viewerMode === "video"
    )
      return;
    if ((useNeovim && !dirty) || (dirty && editSession.neovimID)) {
      untrack(() => void startNeovim());
    } else if (!useNeovim && !dirty) {
      untrack(() => {
        attemptedNeovimVersion = 0;
        if (neovim) stopNeovim();
        else void editSession.closeBackend?.();
      });
    }
  });

  $effect(() => {
    const token = openToken;
    if (token === previousOpenToken) return;
    previousOpenToken = token;
    void tick().then(() => {
      if (loadState === "ready") jumpToLocation();
    });
  });

  $effect(() => {
    const token = focusToken;
    const view = codeView;
    if (!active || !view || !textRendered || !token || token === previousFocusToken) return;
    previousFocusToken = token;
    untrack(() => view.focus());
  });

  $effect(() => {
    void path;
    void cwd;
    untrack(() => void refreshGitDecorations());
  });

  $effect(() => {
    const onGitChanged = () => void refreshGitDecorations();
    window.addEventListener(DESKTOP_GIT_CHANGED_EVENT, onGitChanged);
    return () => window.removeEventListener(DESKTOP_GIT_CHANGED_EVENT, onGitChanged);
  });

  async function loadFile(nextPath: string, root?: string) {
    const version = ++loadVersion;
    loadState = "loading";
    textRendered = false;
    renderError = "";
    errorMessage = "";
    externalOpenError = "";
    editError = "";
    neovimError = undefined;
    gitDecorations = emptyGitDecorations();
    hasGitChanges = false;
    onFileContextChange?.({ path: nextPath });
    if (!isRemote) {
      editorSettings ??= getDesktopSettings()
        .then(applyDesktopSettings)
        .catch((error) => console.debug("Unable to load desktop editor settings", error))
        .finally(() => (editorSettingsLoaded = true));
    }

    try {
      const videoType = videoMimeType(nextPath);
      if (videoType) {
        if (isRemote) throw new Error("Video preview is unavailable on remote hosts.");
        const bytes = await readVideoFile(nextPath);
        if (version !== loadVersion) return;
        codeContent = "";
        imageSrc = "";
        videoSrc = URL.createObjectURL(new Blob([bytes], { type: videoType }));
        viewerMode = "video";
        loadState = "ready";
        return;
      }

      if (isPreviewableImagePath(nextPath)) {
        const image = await (isRemote
          ? rpc.getImageFileData(nextPath, root)
          : getImageFileData(nextPath, root));
        if (version !== loadVersion) return;
        if (!image) throw new Error("Image files of this type cannot be opened in Amber.");

        codeContent = "";
        imageSrc = `data:${image.mimeType};base64,${image.data}`;
        viewerMode = "image";
        loadState = "ready";
        return;
      }

      const session = isRemote ? undefined : editSession;
      let contents: string;
      if (isRemote) {
        const file = await rpc.getFileContents(nextPath, root);
        if (file?.content === undefined) throw new Error("Unable to open file.");
        contents = file.content;
      } else {
        await session?.pendingSave;
        if (version !== loadVersion) return;
        const [file] = await Promise.all([readTextFile(nextPath, root), editorSettings]);
        contents = file.contents;
      }
      if (version !== loadVersion) return;

      onFileContextChange?.({ path: nextPath, content: contents });
      imageSrc = "";
      savedContent = session?.draft?.original ?? contents;
      codeContent = session?.draft?.contents ?? contents;
      dirty = session?.draft !== undefined;
      viewerMode = isRemote && isMarkdownPath(nextPath) ? "markdown" : "text";

      // Pick the backend before showing the buffer. The very first Neovim
      // snapshot has the cursor and gutter options for the requested line.
      const requestedLine = line;
      if (session && ((useNeovim && !dirty) || (dirty && session.neovimID))) {
        await startNeovim(true);
        if (version !== loadVersion) return;
      }
      loadState = "ready";
      if (viewerMode === "text") {
        await tick();
        if (!neovim || line !== requestedLine) jumpToLocation();
        else if (line) codeView?.focus();
      }
    } catch (error) {
      if (version !== loadVersion) return;
      codeContent = "";
      imageSrc = "";
      gitDecorations = emptyGitDecorations();
      viewerMode = "text";
      loadState = "error";
      errorMessage = getUnknownErrorMessage(error);
    }
  }

  function updateDraft(contents: string) {
    editSession.draft =
      contents === savedContent ? undefined : { original: savedContent, contents };
    dirty = editSession.draft !== undefined;
    onDirtyChange(dirty);
  }

  function startNeovim(initial = false): Promise<void> | undefined {
    if (isRemote) return;
    const session = editSession;
    if (session.closingWindow) return;
    if (session.pendingBackend) return session.pendingBackend;
    session.pendingBackend = openNeovim(initial).finally(() => delete session.pendingBackend);
    return session.pendingBackend;
  }

  async function openNeovim(initial: boolean) {
    const version = loadVersion;
    if (attemptedNeovimVersion === version || neovim) return;
    attemptedNeovimVersion = version;
    const session = editSession;
    const target = path;
    const root = cwd;
    startingNeovim = true;
    try {
      let id = session.neovimID;
      let state: NeovimSnapshot | undefined;
      if (id) {
        ({ state } = await api.camberEditorWatch({ id, revision: 0, textVersion: 0 }));
      } else {
        const { available } = await api.camberEditorNeovimStatus({}).catch(() => ({
          available: false,
        }));
        if (!available || version !== loadVersion || !useNeovim || session.closingWindow) return;
        const opened = await api.camberEditorOpen({
          path: target,
          root,
          line: line ? Math.max(1, Math.round(line)) : undefined,
        });
        id = opened.id;
        if (version !== loadVersion || !useNeovim || session.closingWindow) {
          await api.camberEditorClose({ id });
          return;
        }
        session.neovimID = id;
        session.closeBackend = async () => {
          if (session.neovimID !== opened.id) return;
          delete session.neovimID;
          delete session.closeBackend;
          await api.camberEditorClose({ id: opened.id }).catch(() => {});
        };
        state = opened.state;
      }
      if (!state || session.neovimID !== id || version !== loadVersion) return;
      viewerMode = "text";
      if (initial) {
        codeContent = state.contents ?? codeContent;
        loadState = "ready";
      }
      applyNeovimState(state);
      if (state.exited) return;
      void watchNeovim(id, version);
    } catch (error) {
      if (version === loadVersion) {
        void session.closeBackend?.();
        reportNeovimError(error);
      }
    } finally {
      if (version === loadVersion) startingNeovim = false;
    }
  }

  function stopNeovim() {
    void editSession.closeBackend?.();
    codeContent = neovimContents;
    neovim = undefined;
    attemptedNeovimVersion = 0;
  }

  async function watchNeovim(id: string, version: number) {
    let failures = 0;
    while (version === loadVersion && editSession.neovimID === id && neovim) {
      try {
        const { state } = await api.camberEditorWatch({
          id,
          revision: neovim.revision,
          textVersion: neovim.textVersion,
        });
        if (version !== loadVersion || editSession.neovimID !== id) return;
        if (failures) neovimError = undefined;
        failures = 0;
        if (state) applyNeovimState(state);
      } catch (error) {
        if (version !== loadVersion || editSession.neovimID !== id) return;
        if (
          getUnknownErrorMessage(error).includes("neovim editor session is no longer available")
        ) {
          reportNeovimError(error);
          // Keep the last mirrored draft available if Neovim exits.
          stopNeovim();
          attemptedNeovimVersion = version;
          return;
        }
        if (!failures) reportNeovimError(error);
        await new Promise((resolve) => setTimeout(resolve, Math.min(500 * ++failures, 4000)));
      }
    }
  }

  function applyNeovimState(state: NeovimSnapshot) {
    if (neovim && state.revision <= neovim.revision) return;
    if (state.contents !== undefined) neovimContents = state.contents;
    const wasDirty = dirty;
    const hadError = neovim?.error;
    const previousCommandError = neovim?.commandError?.sequence;
    neovim = state;
    editSession.draft = state.modified
      ? { original: savedContent, contents: neovimContents }
      : undefined;
    dirty = state.modified;
    if (wasDirty !== dirty) onDirtyChange(dirty);
    if (!dirty && !state.error && (state.contents !== undefined || wasDirty)) {
      const savedChanges = wasDirty || savedContent !== neovimContents;
      savedContent = neovimContents;
      onFileContextChange?.({ path, content: savedContent });
      if (savedChanges) window.dispatchEvent(new CustomEvent(DESKTOP_GIT_CHANGED_EVENT));
    }
    if (state.error !== hadError) {
      if (state.error) reportNeovimError(state.error);
      else neovimError = undefined;
    }
    if (
      !state.error &&
      state.commandError &&
      state.commandError.sequence !== previousCommandError
    ) {
      reportNeovimError(state.commandError.message);
    }
    if (state.exited) {
      if (state.error) {
        stopNeovim();
        attemptedNeovimVersion = loadVersion;
      } else {
        onNeovimExit();
      }
    }
  }

  function sendNeovimAction(action: Omit<NeovimActionParams, "id">): Promise<void> {
    const session = editSession;
    const id = session.neovimID;
    if (!id) return Promise.resolve();
    const pending = (session.pendingInput ?? Promise.resolve()).then(async () => {
      if (session.neovimID === id) await api.camberEditorAction({ id, ...action });
    });
    session.pendingInput = pending.catch(() => {});
    return pending;
  }

  function handleNeovimKey(event: KeyboardEvent) {
    if (event.defaultPrevented || event.isComposing) return;
    const history = neovimHistoryAction(event);
    const keys = neovimKey(event);
    if (!history && !keys) return;
    event.preventDefault();
    event.stopPropagation();
    void sendNeovimAction(history ? { action: history } : { action: "input", text: keys }).catch(
      reportNeovimError,
    );
  }

  function reportNeovimError(error: unknown) {
    neovimError = { message: getUnknownErrorMessage(error) };
  }

  async function confirmClose(): Promise<boolean> {
    try {
      await editSession.pendingSave;
      if (neovim && editSession.neovimID) {
        await editSession.pendingInput;
        const { state } = await api.camberEditorWatch({
          id: editSession.neovimID,
          revision: 0,
          textVersion: neovim.textVersion,
        });
        if (state) applyNeovimState(state);
      }
      if (!editSession.draft) return true;
      const choice = await promptSaveFile(path.split(/[\\/]/).pop() || path);
      if (choice === "save") return await saveFile();
      return choice === "discard";
    } catch (error) {
      if (neovim) reportNeovimError(error);
      else editError = getUnknownErrorMessage(error);
      return false;
    }
  }

  function saveFile(): Promise<boolean> {
    if (isRemote) return Promise.resolve(false);
    const session = editSession;
    if (session.pendingSave) return session.pendingSave;
    if (session.neovimID && neovim) {
      const save = saveNeovimFile(session.neovimID).finally(() => {
        delete session.pendingSave;
      });
      session.pendingSave = save;
      return save;
    }
    if (!session.draft) return Promise.resolve(true);
    const save = writeDraft(session.draft).finally(() => {
      delete session.pendingSave;
    });
    session.pendingSave = save;
    return save;
  }

  async function saveNeovimFile(id: string): Promise<boolean> {
    neovimError = undefined;
    const version = loadVersion;
    try {
      await sendNeovimAction({ action: "save" });
      const { state } = await api.camberEditorWatch({ id, revision: 0, textVersion: 0 });
      if (version === loadVersion && state && editSession.neovimID === id) applyNeovimState(state);
      return state !== undefined && !state.modified && !state.error;
    } catch (error) {
      if (version === loadVersion) reportNeovimError(error);
      return false;
    }
  }

  async function writeDraft({ original, contents }: NonNullable<typeof editSession.draft>) {
    const version = loadVersion;
    const target = path;
    const session = editSession;
    const notifyDirtyChange = onDirtyChange;
    editError = "";
    try {
      await writeTextFile(target, original, contents);
      const current = session.draft?.contents ?? original;
      session.draft = current === contents ? undefined : { original: contents, contents: current };
      notifyDirtyChange(session.draft !== undefined);
      window.dispatchEvent(new CustomEvent(DESKTOP_GIT_CHANGED_EVENT));
      if (version === loadVersion) {
        savedContent = contents;
        dirty = session.draft !== undefined;
        onFileContextChange?.({ path: target, content: contents });
      }
      return session.draft === undefined;
    } catch (error) {
      if (version === loadVersion) editError = getUnknownErrorMessage(error);
      return false;
    }
  }

  function handleSaveShortcut(event: KeyboardEvent) {
    if (
      !editing ||
      !(event.metaKey || event.ctrlKey) ||
      event.altKey ||
      event.shiftKey ||
      event.key.toLowerCase() !== "s" ||
      !(event.target instanceof Node) ||
      !panel?.contains(event.target)
    )
      return;
    event.preventDefault();
    void saveFile();
  }

  async function refreshGitDecorations(): Promise<void> {
    const token = ++gitDecorationsToken;
    const worktree = cwd?.trim();
    const currentPath = path;
    const relative = gitRelativePath;
    if (!worktree || !relative) {
      gitDecorations = emptyGitDecorations();
      hasGitChanges = false;
      return;
    }

    let status: GitStatusOutput;
    try {
      status = await api.camberGitStatus({ path: worktree });
    } catch {
      if (token !== gitDecorationsToken || path !== currentPath) return;
      gitDecorations = emptyGitDecorations();
      hasGitChanges = false;
      return;
    }
    if (token !== gitDecorationsToken || path !== currentPath) return;
    if (!status.isRepo) {
      gitDecorations = emptyGitDecorations();
      hasGitChanges = false;
      return;
    }

    const staged = status.staged ?? [];
    const unstaged = status.unstaged ?? [];
    const untracked = status.untracked ?? [];
    const isUntracked = untracked.some((file) => file.path === relative);
    const isChanged = [...staged, ...unstaged, ...untracked].some((file) => file.path === relative);
    hasGitChanges = isChanged;
    if (!hasGitChanges) {
      gitDecorations = emptyGitDecorations();
      return;
    }

    try {
      const diff = await api.camberGitDiffFile({
        path: worktree,
        file: relative,
        head: !isUntracked,
        untracked: isUntracked,
      });
      if (token !== gitDecorationsToken || path !== currentPath) return;
      gitDecorations = diff.binary ? emptyGitDecorations() : parseGitGutterDecorations(diff.patch);
    } catch {
      if (token === gitDecorationsToken) gitDecorations = emptyGitDecorations();
    }
  }

  function openReviewDiff(): void {
    const worktreePath = cwd?.trim();
    const relativePath = gitRelativePath;
    if (!canReviewDiff || !worktreePath || !relativePath) return;
    window.dispatchEvent(
      new CustomEvent<DesktopOpenDiffTabEventDetail>(DESKTOP_OPEN_DIFF_TAB_EVENT, {
        detail: { worktreePath, relativePath },
      }),
    );
  }

  async function openInExternalEditor() {
    if (isRemote) return;
    externalOpenError = "";
    try {
      await openPathWithOpener(path, "default");
    } catch (error) {
      externalOpenError = getUnknownErrorMessage(error);
    }
  }

  async function openImageContextMenu(event: MouseEvent): Promise<void> {
    if (isRemote) return;
    event.preventDefault();
    const action = await showDesktopContextMenu(
      buildDesktopImageContextMenuItems({
        currentOpenerId: imageViewerOpenerId(),
        fileOpeners: fileOpeners.map(({ id, label }) => ({ id, label })),
      }),
      { x: event.clientX, y: event.clientY },
    );
    if (!action) return;

    externalOpenError = "";
    try {
      await performDesktopImageContextMenuAction({
        actionId: action,
        path,
        relativePath: displayPath,
        rpc: imageContextMenuRpc,
        attachImage: requestDesktopImageAttachment,
      });
    } catch (error) {
      externalOpenError = getUnknownErrorMessage(error);
    }
  }

  function imageViewerOpenerId(): string {
    return fileOpeners.find((opener) => opener.kind === "inApp")?.id ?? IN_APP_FILE_OPENER_ID;
  }

  function jumpToLocation() {
    if (!line) return;
    if (neovim) {
      const lastLine = neovimLines.length;
      void sendNeovimAction({
        action: "cursor",
        cursor: { line: Math.min(lastLine, Math.max(1, line)), byte: 0 },
      }).catch(reportNeovimError);
    }
    codeView?.revealLine(Math.max(1, line));
    codeView?.focus();
  }

  function applyDesktopSettings(settings: DesktopSettings) {
    useNeovim = settings.useNeovim === true;
    fileOpeners = settings.fileOpeners;
    codeFontFamily = normalizeCodeFontFamily(settings.codeFontFamily);
    codeFontSize = normalizeCodeFontSize(settings.codeFontSize);
    editorCursorBlink = settings.editorCursorBlink ?? true;
  }

  function normalizeCodeFontFamily(value: string | undefined): string {
    const trimmed = value?.trim() ?? "";
    return trimmed || DEFAULT_CODE_FONT_FAMILY;
  }

  function normalizeCodeFontSize(value: number | undefined): number {
    const fontSize = Math.round(Number(value));
    if (!Number.isFinite(fontSize)) return DEFAULT_CODE_FONT_SIZE;
    return Math.min(24, Math.max(8, fontSize));
  }

  function emptyGitDecorations(): GitGutterDecorations {
    return { added: [], modified: [], deletedAfter: [] };
  }

  function wordWrapForPath(nextPath: string): boolean {
    return nextPath.toLowerCase().endsWith(".txt");
  }

  function releaseVideo() {
    if (videoSrc) URL.revokeObjectURL(videoSrc);
    videoSrc = "";
  }

  function videoMimeType(path: string): string | undefined {
    switch (path.slice(path.lastIndexOf(".")).toLowerCase()) {
      case ".mp4":
      case ".m4v":
        return "video/mp4";
      case ".mov":
        return "video/quicktime";
      case ".webm":
        return "video/webm";
    }
  }

  function isMarkdownPath(nextPath: string): boolean {
    const lowerPath = nextPath.toLowerCase();
    return lowerPath.endsWith(".md") || lowerPath.endsWith(".markdown");
  }

  function relativePathFromCwd(nextPath: string, nextCwd: string | undefined): string {
    const trimmedCwd = nextCwd?.trim();
    if (!trimmedCwd) return nextPath;

    const normalizedPath = normalizePathForDisplay(nextPath);
    const normalizedCwd = normalizePathForDisplay(trimmedCwd);
    const prefix = normalizedCwd.endsWith("/") ? normalizedCwd : `${normalizedCwd}/`;

    if (normalizedPath.toLowerCase() === normalizedCwd.toLowerCase()) {
      return normalizedPath.split("/").pop() || normalizedPath;
    }
    if (normalizedPath.toLowerCase().startsWith(prefix.toLowerCase())) {
      return normalizedPath.slice(prefix.length);
    }

    return nextPath;
  }

  function normalizePathForDisplay(value: string): string {
    const normalized = value.replace(/\\/g, "/");
    return normalized.length > 1 ? normalized.replace(/\/+$/, "") : normalized;
  }
</script>

<svelte:window onkeydown={handleSaveShortcut} />

<div class="desktop-file-viewer" bind:this={panel}>
  <div class="desktop-file-viewer-toolbar">
    <div class="desktop-file-viewer-title" title={path}>
      <Icon type="file" name={path} fallback="file" size={16} aria-hidden="true" />
      <span>{displayPath}</span>
    </div>
    {#if !isRemote}
      <Tooltip text="Review Diff" placement="bottom" gutter={6} openDelay={300}>
        <button
          type="button"
          class="desktop-file-viewer-action"
          disabled={!canReviewDiff}
          aria-label="Review diff for {displayPath}"
          onclick={openReviewDiff}
        >
          <Icon name="diff" size={14} aria-hidden="true" />
        </button>
      </Tooltip>
      <Tooltip text="Open in external editor" placement="bottom" gutter={6} openDelay={300}>
        <button
          type="button"
          class="desktop-file-viewer-action"
          aria-label="Open in external editor"
          onclick={() => void openInExternalEditor()}
        >
          <Icon name="arrow-up-right" size={14} aria-hidden="true" />
        </button>
      </Tooltip>
    {/if}
  </div>

  <div class="desktop-file-viewer-body" aria-busy={loadingFile}>
    {#if loadState === "ready" && viewerMode === "text"}
      <div class="desktop-file-viewer-editor">
        <FileCodeView
          bind:this={codeView}
          content={codeContent}
          filename={path}
          gitDecorations={dirty ? undefined : gitDecorations}
          {editing}
          {externalEditor}
          onInitialRender={(error) => {
            textRendered = !error;
            renderError = error?.message ?? "";
          }}
          onContentChange={isRemote || neovim ? undefined : updateDraft}
          onEditorError={(error) => (editError = getUnknownErrorMessage(error))}
          wrap={wordWrapForPath(path)}
          fontFamily={codeFontFamily}
          fontSize={codeFontSize}
          cursorBlink={editorCursorBlink}
        />
      </div>
    {:else if loadState === "ready" && viewerMode === "image"}
      <div class="desktop-file-viewer-media-frame">
        <img
          src={imageSrc}
          alt={displayPath}
          oncontextmenu={isRemote ? undefined : openImageContextMenu}
        />
      </div>
    {:else if loadState === "ready" && viewerMode === "video"}
      <div class="desktop-file-viewer-media-frame">
        <!-- User-provided files may not have a caption track. -->
        <!-- svelte-ignore a11y_media_has_caption -->
        <video
          bind:this={video}
          src={videoSrc}
          aria-label={displayPath}
          controls
          playsinline
          onerror={() => {
            releaseVideo();
            errorMessage = "Amber couldn’t play this video. Try opening it in the default app.";
            loadState = "error";
          }}
        ></video>
      </div>
    {:else if loadState === "ready" && viewerMode === "markdown"}
      <div class="desktop-file-viewer-markdown-frame">
        <MarkdownBlock content={codeContent} host={previewHost} />
      </div>
    {/if}
    {#if loadingFile}
      <div class="desktop-file-viewer-message desktop-file-viewer-message--render">
        Loading file...
      </div>
    {:else if renderError}
      <div
        class="desktop-file-viewer-message desktop-file-viewer-message--render desktop-file-viewer-message--error"
        role="alert"
      >
        {renderError}
      </div>
    {:else if loadState === "error"}
      <div class="desktop-file-viewer-message desktop-file-viewer-message--error">
        {errorMessage || "Unable to open file."}
      </div>
    {/if}
  </div>

  {#if neovim?.commandLine}
    <div class="desktop-file-viewer-command">{neovim.commandLine}</div>
  {/if}
  {#if neovimError || editError}
    <div class="desktop-file-viewer-error" role="alert">{neovimError?.message ?? editError}</div>
  {/if}
  {#if externalOpenError}
    <div class="desktop-file-viewer-error">{externalOpenError}</div>
  {/if}
</div>

<style lang="postcss">
  .desktop-file-viewer-command {
    padding: 4px 8px;
    border-top: 1px solid var(--psx-border);
    font-family: var(--psx-font-mono);
    font-size: 12px;
    white-space: pre-wrap;
  }

  .desktop-file-viewer {
    display: flex;
    height: 100%;
    min-height: 0;
    min-width: 0;
    flex-direction: column;
    overflow: hidden;
    background: var(--psx-editor-background);
    color: var(--psx-foreground-primary);
  }

  .desktop-file-viewer-toolbar {
    display: flex;
    min-height: 34px;
    align-items: center;
    gap: 8px;
    border-bottom: 1px solid var(--psx-border);
    padding: 0 8px;
  }

  .desktop-file-viewer-title {
    display: flex;
    min-width: 0;
    flex: 1;
    align-items: center;
    gap: 6px;
    color: var(--psx-foreground-secondary);
    font-size: 12px;
  }

  .desktop-file-viewer-title span {
    min-width: 0;
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }

  .desktop-file-viewer-action {
    display: inline-flex;
    height: 24px;
    width: 24px;
    flex: 0 0 auto;
    align-items: center;
    justify-content: center;
    border: 0;
    border-radius: 5px;
    background: transparent;
    color: var(--psx-foreground-secondary);
    cursor: pointer;
  }

  .desktop-file-viewer-action:hover:not(:disabled) {
    background: var(--psx-menu-hover-background);
    color: var(--psx-foreground-primary);
  }

  .desktop-file-viewer-action:disabled {
    opacity: 0.4;
    cursor: default;
  }

  .desktop-file-viewer-action:focus-visible {
    outline: 2px solid var(--psx-focus);
    outline-offset: 1px;
  }

  .desktop-file-viewer-body {
    position: relative;
    min-height: 0;
    min-width: 0;
    flex: 1;
  }

  .desktop-file-viewer-editor {
    height: 100%;
    min-height: 0;
    min-width: 0;
  }

  .desktop-file-viewer-editor :global(.psx-file-code-view) {
    height: 100%;
  }

  .desktop-file-viewer-media-frame {
    position: absolute;
    inset: 0;
    display: flex;
    align-items: center;
    justify-content: center;
    overflow: auto;
    padding: 16px;
    background: var(--psx-editor-background);
  }

  .desktop-file-viewer-media-frame img,
  .desktop-file-viewer-media-frame video {
    max-height: 100%;
    max-width: 100%;
    object-fit: contain;
  }

  .desktop-file-viewer-markdown-frame {
    position: absolute;
    inset: 0;
    overflow: auto;
    padding: 18px 24px 32px;
    background: var(--psx-editor-background);
  }

  .desktop-file-viewer-message {
    position: absolute;
    inset: 0;
    display: flex;
    align-items: center;
    justify-content: center;
    padding: 20px;
    color: var(--psx-foreground-secondary);
    font-size: 13px;
    text-align: center;
  }

  .desktop-file-viewer-message--error {
    color: var(--psx-error-foreground);
  }

  .desktop-file-viewer-message--render {
    background: var(--psx-editor-background);
    pointer-events: none;
  }

  .desktop-file-viewer-error {
    border-top: 1px solid var(--psx-border);
    padding: 6px 10px;
    color: var(--psx-error-foreground);
    font-size: 12px;
  }
</style>
