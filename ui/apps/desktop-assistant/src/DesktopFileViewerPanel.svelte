<script lang="ts">
  import { isPreviewableImagePath, Tooltip, videoMimeType } from "@camber/components/assistant-ui";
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
    type DesktopEditorLineWrap,
    type DesktopFileViewerPanelProps,
    type DesktopOpenDiffTabEventDetail,
  } from "@camber/features/acp";
  import type { GitStatusOutput } from "@camber/helperapi";
  import type { NeovimActionParams, NeovimSnapshot } from "@camber/helperapi/schemas";
  import { getUnknownErrorMessage } from "@camber/lib/errors";
  import type { AttachedFile, ImageFileData } from "@camber/rpc";
  import { onMount, tick, untrack } from "svelte";
  import { derived, get } from "svelte/store";
  import { htmlFilePreview } from "./htmlFilePreview";

  import {
    checkEditorForClose,
    confirmInactiveDesktopFileClose,
    editorWithTimeout,
    recoverRemoteDraft,
  } from "./desktopFileClose";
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
    readFilePreview,
    readPdfPage,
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
    path: sourcePath,
    previewHtml = false,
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
  const hostEvents = scope.events ?? window;
  const isRemote = hostId !== "local" || get(appState).environment.isRemote === true;
  const path = $derived(isRemote ? serverPath(sourcePath) : sourcePath);
  // CompositeHost accepts an optional workspace root when resolving viewer paths.
  const rpc: {
    getFileContents(path: string, root?: string): Promise<AttachedFile | undefined>;
    getImageFileData(path: string, root?: string): Promise<ImageFileData | undefined>;
  } = scope.rpc;
  const settingsRpc = scope.rpc as typeof scope.rpc & {
    getDesktopSettings(): Promise<DesktopSettings>;
  };
  const previewHost: MarkdownHostAdapter = {
    state: derived(
      appState,
      ({ userSettings }) => ({ ...defaultMarkdownHostState, userSettings }),
      defaultMarkdownHostState,
    ),
  };

  type LoadState = "idle" | "loading" | "ready" | "error";
  type ViewerMode = "text" | "image" | "video" | "application" | "html" | "pdf";
  let pdfPage = $state(1);
  let pdfPages = $state(0);
  let htmlPreview = $state("");

  const DEFAULT_CODE_FONT_FAMILY = "Menlo";
  const DEFAULT_CODE_FONT_SIZE = 13;
  const NEOVIM_ERROR_DURATION_MS = 4000;
  const FILE_RENDER_TIMEOUT_MS = 10_000;

  let codeView = $state<ReturnType<typeof FileCodeView>>();
  let loadState = $state<LoadState>("idle");
  let textRendered = $state(false);
  let renderError = $state("");
  let viewerMode = $state<ViewerMode>("text");
  let previewMarkdown = $state(false);
  let previewContents = $state("");
  let errorMessage = $state("");
  let externalOpenError = $state("");
  let editError = $state("");
  let neovimError = $state<{ message: string }>();
  let imageSrc = $state("");
  let videoSrc = $state("");
  let video = $state<HTMLVideoElement>();
  let codeContent = $state("");
  let dirty = $state(false);
  let preferNeovim = $state(false);
  let tabNeovim = $state(untrack(() => editSession.tabNeovim));
  const useNeovim = $derived(tabNeovim ?? preferNeovim);
  let remoteNeovimAvailable = $state(false);
  let remoteNeovimStatus: Promise<boolean> | undefined;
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
  let editorLineWrap = $state<DesktopEditorLineWrap>("markdown");
  const wrap = $derived(
    editorLineWrap === "always" || (editorLineWrap === "markdown" && isMarkdownPath(path)),
  );
  let editorCursorBlink = $state(true);
  let loadVersion = 0;
  let gitDecorationsToken = 0;
  let previousFocusToken = 0;
  let previousOpenToken = 0;

  const displayPath = $derived(relativePathFromCwd(path, cwd));
  const gitRelativePath = $derived.by(() => {
    const worktree = cwd?.trim();
    if (!worktree) return undefined;
    if (isRemote) {
      const prefix = worktree.endsWith("/") ? worktree : worktree + "/";
      return path.startsWith(prefix) ? path.slice(prefix.length) : undefined;
    }
    const relative = relativePathFromCwd(path, worktree);
    if (!relative || relative === path) return undefined;
    return relative.replace(/\\/g, "/");
  });
  const canReviewDiff = $derived(hasGitChanges && gitRelativePath !== undefined);
  const loadingFile = $derived(
    loadState === "idle" ||
      loadState === "loading" ||
      (loadState === "ready" &&
        viewerMode === "text" &&
        !previewMarkdown &&
        !textRendered &&
        !renderError),
  );
  const editing = $derived(
    loadState === "ready" && viewerMode === "text" && (neovim !== undefined || !startingNeovim),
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
    if (
      !active ||
      loadState !== "ready" ||
      viewerMode !== "text" ||
      previewMarkdown ||
      textRendered ||
      renderError
    ) {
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
    const preview = previewHtml;
    untrack(() => void loadFile(nextPath, root, preview));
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
    const target = path;
    const write = fileWriter(target, cwd);
    const setDirty = untrack(() => onDirtyChange);
    delete session.checkInactiveBuffer;
    session.confirmClose = confirmClose;
    session.detachEditor = () => {
      ++loadVersion;
      remoteNeovimAvailable = false;
      startingNeovim = false;
      if (neovim) stopNeovim();
    };
    return () => {
      if (session.confirmClose !== confirmClose) return;
      delete session.detachEditor;
      const inactive = confirmInactiveDesktopFileClose.bind(
        undefined,
        target,
        session,
        setDirty,
        api,
        write,
        hostEvents,
      );
      session.confirmClose = inactive;
      // Read at eviction time: plugins can keep editing an inactive buffer.
      session.checkInactiveBuffer = async () => {
        const id = session.neovimID;
        const pending = session.pendingInput;
        if (!id || session.expired || session.closingWindow) return false;
        const { state } = await editorWithTimeout(
          Promise.resolve(pending).then(() =>
            api.camberEditorWatch({ id, revision: 0, textVersion: 0 }),
          ),
        );
        if (
          session.confirmClose !== inactive ||
          session.neovimID !== id ||
          session.pendingInput !== pending ||
          !state ||
          session.expired
        )
          return false;
        if (state.modified && state.contents !== undefined) {
          session.draft = { original: session.neovimOriginal ?? "", contents: state.contents };
          setDirty(true);
        }
        return !state.modified && !state.error;
      };
    };
  });

  $effect(() => {
    if (
      !editorSettingsLoaded ||
      editSession.expired ||
      loadState !== "ready" ||
      viewerMode !== "text"
    )
      return;
    if ((useNeovim && !dirty) || (dirty && editSession.neovimID)) {
      untrack(() => void startNeovim());
    } else if (!useNeovim && !dirty) {
      untrack(() => {
        attemptedNeovimVersion = 0;
        if (neovim) stopNeovim();
      });
    }
  });

  $effect(() => {
    const token = openToken;
    if (token === previousOpenToken) return;
    previousOpenToken = token;
    previewMarkdown = false;
    void tick().then(() => {
      if (loadState === "ready") jumpToLocation();
    });
  });

  $effect(() => {
    const token = focusToken;
    const view = codeView;
    if (
      !active ||
      previewMarkdown ||
      !view ||
      !textRendered ||
      !token ||
      token === previousFocusToken
    )
      return;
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
    hostEvents.addEventListener(DESKTOP_GIT_CHANGED_EVENT, onGitChanged);
    return () => hostEvents.removeEventListener(DESKTOP_GIT_CHANGED_EVENT, onGitChanged);
  });

  async function loadFile(nextPath: string, root: string | undefined, preview: boolean, page = 1) {
    const version = ++loadVersion;
    loadState = "loading";
    previewMarkdown = false;
    previewContents = "";
    htmlPreview = "";
    textRendered = false;
    renderError = "";
    errorMessage = "";
    externalOpenError = "";
    editError = "";
    neovimError = undefined;
    gitDecorations = emptyGitDecorations();
    hasGitChanges = false;
    onFileContextChange?.({ path: nextPath });
    const imagePath = isPreviewableImagePath(nextPath);
    if (!isRemote || !imagePath) {
      editorSettings ??= (isRemote ? settingsRpc.getDesktopSettings() : getDesktopSettings())
        .then(applyDesktopSettings)
        .catch((error) => console.debug("Unable to load desktop editor settings", error))
        .finally(() => (editorSettingsLoaded = true));
    }
    if (editSession.expired && editSession.draft) {
      savedContent = editSession.draft.original;
      codeContent = editSession.draft.contents;
      dirty = true;
      viewerMode = "text";
      loadState = "ready";
      return;
    }

    try {
      if (!isRemote && /\.pdf$/i.test(nextPath)) {
        const result = await readPdfPage(nextPath, page);
        if (version !== loadVersion) return;
        pdfPage = page;
        pdfPages = result.pages;
        imageSrc = "data:image/png;base64," + result.data;
        viewerMode = "pdf";
        loadState = "ready";
        return;
      }
      const bundle = /\.app$/i.test(nextPath);
      if (!isRemote && (bundle || (preview && /\.html?$/i.test(nextPath)))) {
        const bytes = await readFilePreview(nextPath);
        if (version !== loadVersion) return;
        if (bundle) {
          viewerMode = "application";
        } else {
          htmlPreview = htmlFilePreview(new TextDecoder("utf-8", { fatal: true }).decode(bytes));
          viewerMode = "html";
        }
        loadState = "ready";
        return;
      }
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

      if (imagePath) {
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

      // Desktop preferences only offer Vim mode when nvim is installed locally.
      // Also allow opting in per tab when only the remote helper has it.
      if (isRemote) {
        remoteNeovimStatus ??= checkNeovim().then((available) => {
          remoteNeovimAvailable = available;
          return available;
        });
      }
      const session = editSession;
      await session.pendingSave;
      if (version !== loadVersion) return;
      let contents: string;
      if (isRemote) {
        const [file] = await Promise.all([rpc.getFileContents(nextPath, root), editorSettings]);
        if (file?.content === undefined) throw new Error("Unable to open file.");
        contents = file.content;
        if (contents.slice(0, 512).includes("\0"))
          throw new Error("Binary files cannot be opened in Amber.");
      } else {
        const [file] = await Promise.all([readTextFile(nextPath, root), editorSettings]);
        contents = file.contents;
      }
      if (version !== loadVersion) return;

      onFileContextChange?.({ path: nextPath, content: contents });
      imageSrc = "";
      savedContent = session.draft?.original ?? contents;
      codeContent = session.draft?.contents ?? contents;
      dirty = session.draft !== undefined;
      viewerMode = "text";

      // Pick the backend before showing the buffer. The very first Neovim
      // snapshot has the cursor and gutter options for the requested line.
      const requestedLine = line;
      // Reattach before a clean local mirror can be mistaken for a clean backend.
      await session.pendingBackend;
      if (version !== loadVersion) return;
      if (session.neovimID || (useNeovim && !dirty)) {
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

  async function checkNeovim(): Promise<boolean> {
    try {
      return (await api.camberEditorNeovimStatus({})).available;
    } catch {
      return false;
    }
  }

  function startNeovim(initial = false): Promise<void> | undefined {
    const session = editSession;
    if (session.closingWindow || session.expired) return;
    if (session.pendingBackend) return session.pendingBackend;
    session.pendingBackend = openNeovim(initial).finally(() => delete session.pendingBackend);
    return session.pendingBackend;
  }

  function missingNeovimSession(error: unknown) {
    return getUnknownErrorMessage(error).includes("neovim editor session is no longer available");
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
        await editorWithTimeout(Promise.resolve(session.pendingInput));
        if (version !== loadVersion || session.neovimID !== id) return;
        ({ state } = await editorWithTimeout(
          // A disabled Vim preference can close a clean editor immediately.
          // Only accept a cached snapshot if the backend will stay attached.
          api.camberEditorWatch({ id, revision: 0, textVersion: 0, reattach: useNeovim }),
        ));
        if (!state) throw new Error("Unable to reconnect to the editor.");
      } else {
        const available = await (remoteNeovimStatus ?? checkNeovim());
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
          await editorWithTimeout(api.camberEditorClose({ id: opened.id })).catch(() => {});
        };
        state = opened.state;
      }
      if (!state || session.neovimID !== id || version !== loadVersion) return;
      viewerMode = "text";
      if (initial) {
        neovimContents = state.contents ?? codeContent;
        codeContent = neovimContents;
        loadState = "ready";
      }
      applyNeovimState(state);
      if (state.exited) return;
      void watchNeovim(id, version);
    } catch (error) {
      if (version === loadVersion) {
        // A temporary disconnect must not destroy an unmirrored buffer or
        // allow another editor to overwrite it.
        if (session.neovimID && initial) {
          if (!missingNeovimSession(error)) throw error;
          // A restarted helper cannot reattach. Leave the restored text and
          // draft in the plain editor without opening a new clean buffer.
          delete session.neovimID;
          delete session.closeBackend;
          delete session.pendingInput;
        }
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
        if (missingNeovimSession(error)) {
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
    // An unexpected exit can carry a final edit, or just an error without
    // the buffer. Keep the last mirror in the latter case.
    dirty = state.modified || Boolean(state.exited && state.error && editSession.draft);
    editSession.draft = dirty ? { original: savedContent, contents: neovimContents } : undefined;
    if (wasDirty !== dirty) onDirtyChange(dirty);
    if (!dirty && !state.error && (state.contents !== undefined || wasDirty)) {
      const savedChanges = wasDirty || savedContent !== neovimContents;
      savedContent = neovimContents;
      onFileContextChange?.({ path, content: savedContent });
      if (savedChanges) hostEvents.dispatchEvent(new CustomEvent(DESKTOP_GIT_CHANGED_EVENT));
    }
    editSession.neovimOriginal = savedContent;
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

  async function syncNeovim(): Promise<boolean> {
    const id = editSession.neovimID;
    if (!id || !neovim) return true;
    const pending = editSession.pendingInput;
    await pending;
    const { state } = await api.camberEditorWatch({ id, revision: 0, textVersion: 0 });
    if (!state || id !== editSession.neovimID || pending !== editSession.pendingInput) return false;
    applyNeovimState(state);
    return true;
  }

  async function toggleNeovim() {
    // A remote keypress can still be in flight before the dirty flag arrives.
    if (neovim && (!(await syncNeovim()) || dirty)) return;
    attemptedNeovimVersion = 0;
    tabNeovim = !neovim;
    editSession.tabNeovim = tabNeovim;
  }

  async function confirmClose(): Promise<boolean> {
    try {
      await editSession.pendingSave;
      if (editSession.confirmClose !== confirmClose) return false;
      if (editSession.expired) return await recoverRemoteDraft(path, editSession, true);
      if (editSession.neovimID) {
        const state = await checkEditorForClose(path, editSession, api.camberEditorWatch);
        if (editSession.confirmClose !== confirmClose) return false;
        if (typeof state === "boolean") return state;
        applyNeovimState(state);
      }
      const draft = editSession.draft;
      if (!draft) return true;
      const pending = editSession.pendingInput;
      const choice = await promptSaveFile(path.split(/[\\/]/).pop() || path);
      if (
        editSession.confirmClose !== confirmClose ||
        editSession.draft !== draft ||
        editSession.pendingInput !== pending ||
        editSession.expired
      )
        return false;
      if (choice === "save") return (await saveFile()) && editSession.confirmClose === confirmClose;
      return choice === "discard";
    } catch (error) {
      if (neovim) reportNeovimError(error);
      else editError = getUnknownErrorMessage(error);
      return false;
    }
  }

  function saveFile(): Promise<boolean> {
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
      const save = sendNeovimAction({ action: "save" });
      const pending = editSession.pendingInput;
      await save;
      const { state } = await api.camberEditorWatch({ id, revision: 0, textVersion: 0 });
      if (editSession.pendingInput !== pending || editSession.neovimID !== id) return false;
      if (version === loadVersion && state) applyNeovimState(state);
      return state !== undefined && !state.modified && !state.error;
    } catch (error) {
      if (version === loadVersion) reportNeovimError(error);
      return false;
    }
  }

  // Capture the destination for inactive tabs as well. A remote path must never
  // reach the local writer, including when a helper rejects a stale draft.
  function fileWriter(target: string, root?: string) {
    if (!isRemote)
      return (original: string, contents: string) => writeTextFile(target, original, contents);
    return async (original: string, content: string) => {
      if (
        !target.startsWith("/") ||
        target.split("/").some((part) => part === "." || part === "..")
      ) {
        throw new Error("Expected an absolute server path.");
      }
      if (content.slice(0, 512).includes("\0"))
        throw new Error("Binary files cannot be saved in Amber.");
      const workspace = root?.replace(/\/+$/, "") || "/";
      const prefix = workspace === "/" ? "/" : workspace + "/";
      const directory =
        root && target.startsWith(prefix)
          ? workspace
          : target.slice(0, target.lastIndexOf("/")) || "/";
      const digest = await crypto.subtle.digest("SHA-256", new TextEncoder().encode(original));
      const expectedSha256 = Array.from(new Uint8Array(digest), (byte) =>
        byte.toString(16).padStart(2, "0"),
      ).join("");
      await api.camberWorkspaceFilesWrite({
        root: directory,
        path: target.slice(directory === "/" ? 1 : directory.length + 1),
        content,
        expectedSha256,
      });
    };
  }

  async function writeDraft({ original, contents }: NonNullable<typeof editSession.draft>) {
    const version = loadVersion;
    const target = path;
    const session = editSession;
    const notifyDirtyChange = onDirtyChange;
    editError = "";
    try {
      if (session.expired) {
        if (!(await recoverRemoteDraft(target, session, false))) return false;
        savedContent = contents;
        dirty = false;
        notifyDirtyChange(false);
        return true;
      }
      await fileWriter(target, cwd)(original, contents);
      const current = session.draft?.contents ?? original;
      session.draft = current === contents ? undefined : { original: contents, contents: current };
      notifyDirtyChange(session.draft !== undefined);
      hostEvents.dispatchEvent(new CustomEvent(DESKTOP_GIT_CHANGED_EVENT));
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
        detail: { ...(isRemote ? { hostId } : {}), worktreePath, relativePath },
      }),
    );
  }

  async function openInExternalEditor() {
    if (isRemote) return;
    externalOpenError = "";
    try {
      if (/\.app$/i.test(path)) await revealPathInFinder(path);
      else await openPathWithOpener(path, "default");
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
    preferNeovim = settings.useNeovim === true;
    fileOpeners = settings.fileOpeners;
    codeFontFamily = normalizeCodeFontFamily(settings.codeFontFamily);
    codeFontSize = normalizeCodeFontSize(settings.codeFontSize);
    editorLineWrap = settings.editorLineWrap ?? "markdown";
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

  function releaseVideo() {
    if (videoSrc) URL.revokeObjectURL(videoSrc);
    videoSrc = "";
  }

  function isMarkdownPath(nextPath: string): boolean {
    const lowerPath = nextPath.toLowerCase();
    return lowerPath.endsWith(".md") || lowerPath.endsWith(".markdown");
  }

  function serverPath(value: string): string {
    if (!value.startsWith("file://")) return value;
    try {
      const url = new URL(value);
      if (!url.hostname || url.hostname === "localhost") return decodeURIComponent(url.pathname);
    } catch {
      // Let CompositeHost reject malformed or non-server file URLs.
    }
    return value;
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
    {#if viewerMode === "pdf" && pdfPages > 1 && loadState !== "error"}
      <button
        type="button"
        class="desktop-file-viewer-action"
        aria-label="Previous page"
        disabled={pdfPage <= 1 || loadState !== "ready"}
        onclick={() => void loadFile(path, cwd, false, pdfPage - 1)}
        ><Icon name="arrow-left" size={14} /></button
      >
      <span class="text-xs tabular-nums">{pdfPage} / {pdfPages}</span>
      <button
        type="button"
        class="desktop-file-viewer-action"
        aria-label="Next page"
        disabled={pdfPage >= pdfPages || loadState !== "ready"}
        onclick={() => void loadFile(path, cwd, false, pdfPage + 1)}
        ><Icon name="arrow-right" size={14} /></button
      >
    {/if}
    {#if remoteNeovimAvailable && loadState === "ready" && viewerMode === "text"}
      <button
        type="button"
        class="desktop-file-viewer-action"
        aria-label="Use Neovim for this file"
        aria-pressed={!!neovim}
        title={dirty ? "Save changes before switching editors" : "Use Neovim for this file"}
        disabled={dirty || startingNeovim}
        onclick={() => void toggleNeovim().catch(reportNeovimError)}
      >
        <Icon name="keyboard" size={14} aria-hidden="true" />
      </button>
    {/if}
    {#if loadState === "ready" && isMarkdownPath(path)}
      <button
        type="button"
        class="desktop-file-viewer-action"
        aria-label={previewMarkdown ? "Edit Markdown" : "Preview Markdown"}
        title={previewMarkdown ? "Edit Markdown" : "Preview Markdown"}
        onclick={() => {
          previewContents = editSession.draft?.contents ?? savedContent;
          previewMarkdown = !previewMarkdown;
          if (!previewMarkdown) void tick().then(() => codeView?.focus());
        }}
      >
        <Icon name={previewMarkdown ? "pencil" : "eye-visible"} size={14} aria-hidden="true" />
      </button>
    {/if}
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
    {#if !isRemote && !/\.app$/i.test(path)}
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
      <div class="desktop-file-viewer-editor" hidden={previewMarkdown}>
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
          onContentChange={neovim ? undefined : updateDraft}
          onEditorError={(error) => (editError = getUnknownErrorMessage(error))}
          {wrap}
          fontFamily={codeFontFamily}
          fontSize={codeFontSize}
          cursorBlink={editorCursorBlink}
        />
      </div>
      {#if previewMarkdown}
        <div class="desktop-file-viewer-markdown-frame">
          <MarkdownBlock content={neovim ? neovimContents : previewContents} host={previewHost} />
        </div>
      {/if}
    {:else if loadState === "ready" && viewerMode === "application"}
      <div class="desktop-file-viewer-message flex-col gap-2">
        <Icon type="file" name={path} fallback="file" size={48} aria-hidden="true" />
        <strong>{path.split("/").at(-1)}</strong>
        <span class="font-mono text-xs">{path}</span>
        <button type="button" class="text-psx-link" onclick={openInExternalEditor}
          >Reveal in Finder</button
        >
      </div>
    {:else if loadState === "ready" && viewerMode === "html"}
      <iframe
        title={displayPath}
        sandbox="allow-scripts"
        referrerpolicy="no-referrer"
        srcdoc={htmlPreview}
        class="h-full w-full border-0 bg-white"
      ></iframe>
    {:else if loadState === "ready" && viewerMode === "pdf"}
      <div class="desktop-file-viewer-media-frame">
        <img class="bg-white" src={imageSrc} alt={displayPath + ", page " + pdfPage} />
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
    {/if}
    {#if loadingFile}
      <div class="desktop-file-viewer-message desktop-file-viewer-message--render">
        Loading file...
      </div>
    {:else if renderError && !previewMarkdown}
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
    cursor: default;
  }

  .desktop-file-viewer-action[aria-pressed="true"],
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
