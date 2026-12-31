import {
  ACP_CHAT_WORKSPACE_PATH,
  ACP_DEBUG_DUMP_LOADED_EVENT,
  DESKTOP_OPEN_CONVERSATION_SEARCH_EVENT,
  RejectedFirstPrompt,
  WorkspaceCreation,
  acpWorkspaceFolders,
  createACPChatWorkingDirectory,
  desktopWorkspaceLayoutKey,
  extractErrorMessage,
  getACPGithubRepo,
  getACPWorktreeRepo,
  getHostScope,
  isWorkspaceDraft,
  newConversationID,
  readStoredDesktopLayout,
  remoteConversationWorkspace,
  wireACPSessionSync,
  type ACPDebugDumpLoadedEventDetail,
  type ACPGithubRepository,
  type ACPWorktreeRepository,
  type DesktopOpenerInfo,
  type DesktopSplitsCache,
  type FirstPromptSubmission,
  type RemoteWorkspaceTarget,
} from "@camber/features/acp";
import { auditUnwiredCommands } from "@camber/features/keybindings";
import { onDestroy, onMount } from "svelte";
import { get } from "svelte/store";

import { SET_CURRENT_CONVERSATION_EVENT } from "../../lib/rpc/server";
import { focusPrompt, focusPromptIfUnchanged } from "../../shared/Helpers";
import { DesktopBottomPanel } from "./desktop/DesktopBottomPanel.svelte";
import type { DesktopNavigationEntry } from "./desktop/DesktopNavigationHistory";
import { DesktopRightSidebar } from "./desktop/DesktopRightSidebar.svelte";
import { DesktopSidebarResize } from "./desktop/DesktopSidebarResize.svelte";
import { DesktopViewState, isSettingsView } from "./desktop/DesktopViewState.svelte";
import {
  initTauriDragDrop,
  makeTauriDragDropCallbacks,
  type TauriDragDropSubscriber,
} from "./desktop/TauriDragDrop.svelte";
import { findNextUnreadConversation } from "./desktop/unreadConversation";
import {
  defaultDesktopConversationCwd,
  readStoredLastConversationCwd,
  resolveConversationWorkspaceScope,
  resolveDesktopWorkspaceRoot,
  writeStoredLastConversationCwd,
} from "./desktop/workspacePaths";
import { PendingSessionBootstrap } from "./shared/PendingSessionBootstrap.svelte";
import type { Runtime } from "./shared/types";

const DESKTOP_OPEN_SETTINGS_PANEL_EVENT = "camber:desktop-open-settings-panel";
const DESKTOP_OPEN_TARGET_OPENER_STORAGE_KEY = "camber:desktop-open-target-opener-id";
const DESKTOP_WORKSPACE_PANEL_STATE_STORAGE_KEY = "camber.desktop.workspacePanelState.v1";

interface DesktopWorkspacePanelState {
  rightSidebarVisible: boolean;
  bottomPanelVisible: boolean;
}

export type DesktopWorkspaceTarget = RemoteWorkspaceTarget & {
  acknowledge?: (error?: string) => Promise<void>;
};

const DEFAULT_WORKSPACE_PANEL_STATE: DesktopWorkspacePanelState = {
  rightSidebarVisible: false,
  bottomPanelVisible: false,
};

// Desktop target: view routing, sidebar resize, project gating, and conversation lifecycle on a
// CoreRuntime.
//
// NOTE: the Visual Studio extension currently mounts this same target (it has no panel-based
// experience yet), so the runtime still branches on `#isDesktop` (assistantHost === "desktop") to
// tell the real desktop app from VS. Once VS gets its own panels those branches — and this note —
// should go away.
export class DesktopRuntime {
  #core: Runtime;
  // The shell owns the window commands and panel geometry, including when
  // the visible workspace uses another helper.
  hostedWorkspace = $state.raw<DesktopRuntime>();
  get visibleWorkspace(): DesktopRuntime {
    return this.hostedWorkspace ?? this;
  }

  #host = getHostScope();
  #appStateSnapshot = $state(get(this.#host.appState));
  #viewState = new DesktopViewState();
  #isDesktop = $derived(this.#appStateSnapshot.environment.assistantHost === "desktop");
  #desktopSidebar = new DesktopSidebarResize({ isDesktop: () => this.#isDesktop });
  #workspacePanelStates = $state<Record<string, DesktopWorkspacePanelState>>(
    readStoredDesktopWorkspacePanelStates(),
  );
  #desktopRightSidebar = new DesktopRightSidebar({
    isDesktop: () => this.#isDesktop,
    isVisible: () => this.desktopRightSidebarVisible,
  });
  #desktopBottomPanel = new DesktopBottomPanel({
    isDesktop: () => this.#isDesktop,
    isVisible: () => this.desktopBottomPanelVisible,
  });
  #bootstrap: PendingSessionBootstrap;
  #addingProject = $state(false);
  #addingWorktree = false;
  #hasLoadedProjectsOnce = $state(false);
  #worktreeRepo?: ACPWorktreeRepository;
  #githubRepo?: ACPGithubRepository;
  #lastFocusedConversationId: string | null = null;
  #onNavigationChange?: () => void;
  #newConversationGeneration = 0;
  #takeInitialWorkspaceTarget?: () => Promise<DesktopWorkspaceTarget | null>;
  #openingInitialWorkspace = $state(false);
  #initialWorkspacePath?: string;
  workspaceTargetError = $state<string | null>(null);

  #activeSession = $derived.by(() =>
    this.#core.acpRepo.getSessionByConversationId(this.#core.activeConversationId),
  );
  #isSessionLoading = $derived(this.#activeSession?.loadState.status === "loading");
  // History is still loading with no transcript to show. The composer and
  // shell remain available; only the transcript area displays a loading state.
  #isBlockingSessionLoading = $derived(
    this.#isSessionLoading && (this.#activeSession?.events.length ?? 0) === 0,
  );
  // Navigation must be known before choosing a new target. Loading the
  // currently selected agent session does not prevent opening another draft.
  #isNavigationLoading = $derived.by(
    () => this.#core.acpConversationRepo.refreshState.status === "loading",
  );
  #firstProject = $derived.by(
    () =>
      this.#core.acpProjectRepo.projects.find((project) => !project.isWorktree) ??
      this.#core.acpProjectRepo.projects[0],
  );
  // The root project owning the currently visible conversation: the closest project
  // containing the conversation's cwd, with a worktree mapped back to its parent.
  // Undefined when the cwd is outside every known project.
  #currentProject = $derived.by(() => {
    const projects = this.#core.acpProjectRepo.projects;
    const root = resolveDesktopWorkspaceRoot(this.#currentConversationCwd, projects);
    const project = projects.find((candidate) => candidate.path === root);
    if (!project?.isWorktree) return project;
    return projects.find((candidate) => candidate.path === project.parentPath);
  });
  #currentConversationCwd = $derived(
    this.#activeSession?.sessionInfo?.cwd ??
      this.#activeSession?.pendingCwd ??
      this.#pendingConversationCwd(),
  );
  #currentACPWorkspaceFolders = $derived.by(() =>
    acpWorkspaceFolders(this.#appStateSnapshot, this.terminalWorktreePath),
  );
  // Desktop project gating: don't auto-create a session until projects have loaded once
  // (#shouldWaitForInitialProject). Once they have, a user with no projects lands directly in a
  // fresh chat (#hasNoProjectsOnDesktop drives #bootstrapLaunchChat) rather than a project-scoped
  // conversation. The IDE has an implicit workspace, so both are always false there.
  #shouldWaitForInitialProject = $derived(this.#isDesktop && !this.#hasLoadedProjectsOnce);
  #hasNoProjectsOnDesktop = $derived.by(
    () =>
      this.#isDesktop &&
      this.#hasLoadedProjectsOnce &&
      this.#core.acpProjectRepo.projects.length === 0,
  );
  #shouldOpenProject = $derived.by(
    () => this.#hasNoProjectsOnDesktop && !this.#activeSession?.isChat,
  );
  // Guards the async launch-chat bootstrap against re-entrancy while its working directory is
  // being created. A plain field (not $state) so toggling it never re-triggers the effect.
  #creatingLaunchChat = false;

  // Thin pass-throughs to the view/sidebar sub-objects. Bound fields (not getters) so the panel can
  // hand them straight to child components as event handlers without losing `this`.
  DESKTOP_SIDEBAR_MIN_WIDTH = this.#desktopSidebar.DESKTOP_SIDEBAR_MIN_WIDTH;
  DESKTOP_SIDEBAR_MAX_WIDTH = this.#desktopSidebar.DESKTOP_SIDEBAR_MAX_WIDTH;
  DESKTOP_RIGHT_SIDEBAR_MIN_WIDTH = this.#desktopRightSidebar.DESKTOP_RIGHT_SIDEBAR_MIN_WIDTH;
  DESKTOP_RIGHT_SIDEBAR_MAX_WIDTH = this.#desktopRightSidebar.DESKTOP_RIGHT_SIDEBAR_MAX_WIDTH;
  DESKTOP_BOTTOM_PANEL_MIN_HEIGHT = this.#desktopBottomPanel.DESKTOP_BOTTOM_PANEL_MIN_HEIGHT;
  DESKTOP_BOTTOM_PANEL_MAX_HEIGHT = this.#desktopBottomPanel.DESKTOP_BOTTOM_PANEL_MAX_HEIGHT;

  setDesktopSidebarWidth = this.#desktopSidebar.setWidth;
  startDesktopSidebarResize = this.#desktopSidebar.startResize;
  moveDesktopSidebarResize = this.#desktopSidebar.moveResize;
  stopDesktopSidebarResize = this.#desktopSidebar.stopResize;
  setDesktopRightSidebarWidth = this.#desktopRightSidebar.setWidth;
  startDesktopRightSidebarResize = this.#desktopRightSidebar.startResize;
  moveDesktopRightSidebarResize = this.#desktopRightSidebar.moveResize;
  stopDesktopRightSidebarResize = this.#desktopRightSidebar.stopResize;
  setDesktopBottomPanelHeight = this.#desktopBottomPanel.setHeight;
  startDesktopBottomPanelResize = this.#desktopBottomPanel.startResize;
  moveDesktopBottomPanelResize = this.#desktopBottomPanel.moveResize;
  stopDesktopBottomPanelResize = this.#desktopBottomPanel.stopResize;
  setSidebarCollapsed = this.#viewState.setSidebarCollapsed;
  toggleSidebarCollapsed = this.#viewState.toggleSidebarCollapsed;
  showSettings = () => this.#showView(this.#viewState.showSettings);
  showShortcuts = () => this.#showView(this.#viewState.showShortcuts);
  showVoice = () => this.#showView(this.#viewState.showVoice);
  showConnectors = () => this.#showView(this.#viewState.showConnectors);
  showHosts = () => this.#showView(this.#viewState.showHosts);
  showGithub = () => this.#showView(this.#viewState.showGithub);
  showAgents = () => this.#showView(this.#viewState.showAgents);
  showArchived = () => this.#showView(this.#viewState.showArchived);
  showRemote = () => this.#showView(this.#viewState.showRemote);
  showSettingsSection = (section: Parameters<DesktopViewState["showSettingsSection"]>[0]) => {
    this.#viewState.showSettingsSection(section);
    this.#onNavigationChange?.();
  };
  showProjectSettings = (path?: string | null) => {
    this.#viewState.showProjectSettings(path);
    this.#onNavigationChange?.();
  };
  showChat = () => this.#showView(this.#viewState.showChat);
  expandSidebar = this.#viewState.expandSidebar;

  onWorkspaceCreation?: (creation: WorkspaceCreation) => void;
  newConversationShortcut?: () => void;
  nextUnreadShortcut?: () => void;
  #tauriDragDropSubscriber?: TauriDragDropSubscriber;
  #dropRemoteFiles?: (hostId: string, target: EventTarget) => void;

  constructor(
    core: Runtime,
    {
      tauriDragDropSubscriber,
      dropRemoteFiles,
      onNavigationChange,
      takeInitialWorkspaceTarget,
    }: {
      tauriDragDropSubscriber?: TauriDragDropSubscriber;
      dropRemoteFiles?: (hostId: string, target: EventTarget) => void;
      onNavigationChange?: () => void;
      takeInitialWorkspaceTarget?: () => Promise<DesktopWorkspaceTarget | null>;
    } = {},
  ) {
    this.#core = core;
    this.#tauriDragDropSubscriber = tauriDragDropSubscriber;
    this.#dropRemoteFiles = dropRemoteFiles;
    this.#onNavigationChange = onNavigationChange;
    if (this.#appStateSnapshot.environment.isRemote && takeInitialWorkspaceTarget) {
      this.#takeInitialWorkspaceTarget = takeInitialWorkspaceTarget;
      this.#openingInitialWorkspace = true;
    }

    // Auto-create an empty pending session only while the chat view is actually showing an idle,
    // resolvable conversation: on chat (not settings/agents), not pointing at a not-yet-loaded id,
    // and past the desktop project gates. With no projects we drive #bootstrapLaunchChat instead,
    // so this project-scoped bootstrap stays off. See PendingSessionBootstrap for the rest.
    this.#bootstrap = new PendingSessionBootstrap(core, {
      prepareWhileConfigLoading: true,
      enabled: () =>
        this.#host.hostId === "local" &&
        !this.#openingInitialWorkspace &&
        this.#viewState.view === "chat" &&
        !(this.#core.activeConversationId !== null && this.#activeSession === null) &&
        !this.#shouldWaitForInitialProject &&
        !this.#hasNoProjectsOnDesktop,
      activeSession: () => this.#activeSession,
      agentServer: () => this.#activeConversationAgentServer(),
      cwd: () => this.#pendingConversationCwd(),
      pendingConversationId: () => this.#activeSession?.pendingConversationId ?? null,
    });
  }

  // Registers every effect/onMount this controller owns. Must be called during component init.
  initialize() {
    this.#initializeWorkspaceTarget();
    this.#bootstrap.initialize();
    this.#worktreeRepo = getACPWorktreeRepo();
    this.#githubRepo = getACPGithubRepo();
    onMount(() => this.#host.appState.subscribe((value) => (this.#appStateSnapshot = value)));
    // Latch: flips true on the first successful project refresh and never back. Drives the desktop
    // project gates so they only apply before projects have ever loaded.
    $effect(() => {
      if (this.#core.acpProjectRepo.refreshState.status === "success") {
        this.#hasLoadedProjectsOnce = true;
      }
    });

    onMount(() => {
      const activeSession = () => this.#activeSession;
      return wireACPSessionSync({
        emitter: this.#core.acpConversationRepo.emitter,
        sessions: this.#core.acpRepo,
        session: {
          get sessionId() {
            return activeSession()?.sessionId ?? null;
          },
          get sessionAgentServer() {
            return activeSession()?.agentServer ?? null;
          },
          get pendingConversationId() {
            return activeSession()?.pendingConversationId ?? null;
          },
          clearActiveSession: () => {
            this.handleActiveConversationIdChange(null);
          },
        },
      });
    });
    // Window shortcuts, native events and the startup draft belong to the shell.
    if (this.#host.hostId !== "local") return;

    // With no projects, land the user directly in a ready-to-type chat instead of a "get started"
    // page. Mirrors the project-scoped PendingSessionBootstrap (create an ephemeral session while
    // the target is idle), but a chat needs an async working directory so it lives here. The
    // in-flight guard plus the isChat check keep it to a single chat until one exists; if that chat
    // is later deselected/archived, #activeSession stops being a chat and a fresh one is seeded.
    $effect(() => {
      if (
        this.#openingInitialWorkspace ||
        !this.#hasNoProjectsOnDesktop ||
        this.#viewState.view !== "chat" ||
        this.#creatingLaunchChat ||
        this.#activeSession?.isChat ||
        this.#core.acpAgentServers.state.status === "loading"
      ) {
        return;
      }
      this.#creatingLaunchChat = true;
      void this.#bootstrapLaunchChat().finally(() => {
        this.#creatingLaunchChat = false;
      });
    });

    // Subscribe to Tauri file drag-drop events. The subscriber is injected by the desktop-assistant
    // app (which has access to @tauri-apps/api); non-desktop hosts leave it undefined, making this
    // a no-op. HTML5 drag events are suppressed by Tauri's native handler, so we drive both the
    // drag-over visual affordance and chip insertion through Tauri events instead.
    initTauriDragDrop(
      makeTauriDragDropCallbacks({ rpc: this.#host.rpc, dropRemoteFiles: this.#dropRemoteFiles }),
      this.#tauriDragDropSubscriber,
    );

    // Attach desktop keyboard-shortcut behavior by id. Declarations + chords live in the
    // shared keybindings registry; the dispatcher (installed by RuntimeProviders) fires
    // these when the matching chord is pressed. (approve/reject are `external` — handled
    // by the permission prompt component, so they are not registered here.)
    onMount(() => {
      const keybindings = this.#core.keybindings;
      const registered = [
        "newConversation",
        "searchConversations",
        "nextUnreadConversation",
        "newProject",
        "newWorktree",
        "openInIde",
        "focusInput",
        "togglePlanMode",
        "toggleLeftPanel",
        "toggleRightPanel",
        "toggleBottomPanel",
      ] as const;
      const disposers = [
        keybindings.register("newConversation", () => {
          if (this.newConversationShortcut) this.newConversationShortcut();
          else void this.handleNewConversation();
        }),
        keybindings.register("searchConversations", () => {
          window.dispatchEvent(new CustomEvent(DESKTOP_OPEN_CONVERSATION_SEARCH_EVENT));
        }),
        keybindings.register("nextUnreadConversation", () =>
          (this.nextUnreadShortcut ?? this.handleNextUnreadConversation)(),
        ),
        keybindings.register("newProject", () => void this.handleAddProject()),
        keybindings.register(
          "newWorktree",
          () => void this.visibleWorkspace.handleAddWorktree(this.onWorkspaceCreation),
        ),
        keybindings.register("openInIde", () => this.visibleWorkspace.handleOpenInIde()),
        keybindings.register("focusInput", () => focusPrompt()),
        keybindings.register(
          "togglePlanMode",
          () => void this.visibleWorkspace.activeSession?.togglePlanMode(),
        ),
        keybindings.register("toggleLeftPanel", () => this.toggleLeftPanel()),
        keybindings.register("toggleRightPanel", () => this.toggleDesktopRightSidebarVisible()),
        keybindings.register("toggleBottomPanel", () => this.toggleDesktopBottomPanelVisible()),
      ];
      if (import.meta.env.DEV) {
        auditUnwiredCommands(registered);
      }
      return () => disposers.forEach((dispose) => dispose());
    });

    // Host bridges: restore sidebar width, open settings on the desktop menu event, jump to a
    // conversation when a debug dump loads, and clear/replace the active session when sync says so.
    onMount(() => {
      this.#desktopSidebar.loadSavedWidth();
      this.#desktopRightSidebar.loadSavedState();
      this.#desktopBottomPanel.loadSavedState();

      const openDesktopSettings = (event: Event) => {
        if (!this.#isDesktop) return;
        const section = (event as CustomEvent<{ section?: string }>).detail?.section;
        if (section && isSettingsView(section)) {
          this.showSettingsSection(section);
        } else {
          this.showSettings();
        }
      };
      const handleSetCurrentConversation = (event: Event) => {
        const conversationId = (event as CustomEvent<{ conversationId?: string }>).detail
          ?.conversationId;
        if (!conversationId) return;
        // A notification click or "chat open" can target the active chat
        // while the user is looking at a file in the same workspace.
        this.conversationFocusToken++;
        this.openConversation(conversationId);
      };
      const handleDebugDumpLoaded = (event: Event) => {
        const detail = (event as CustomEvent<ACPDebugDumpLoadedEventDetail>).detail;
        if (!detail?.conversationId) return;
        this.#viewState.showChat();
        this.#core.activeConversationId = detail.conversationId;
        this.#onNavigationChange?.();
      };
      window.addEventListener(DESKTOP_OPEN_SETTINGS_PANEL_EVENT, openDesktopSettings);
      window.addEventListener(SET_CURRENT_CONVERSATION_EVENT, handleSetCurrentConversation);
      this.#core.acpRepo.emitter.addEventListener(
        ACP_DEBUG_DUMP_LOADED_EVENT,
        handleDebugDumpLoaded,
      );
      return () => {
        window.removeEventListener(DESKTOP_OPEN_SETTINGS_PANEL_EVENT, openDesktopSettings);
        window.removeEventListener(SET_CURRENT_CONVERSATION_EVENT, handleSetCurrentConversation);
        this.#core.acpRepo.emitter.removeEventListener(
          ACP_DEBUG_DUMP_LOADED_EVENT,
          handleDebugDumpLoaded,
        );
      };
    });

    // Remember the project/worktree of the active conversation so the next "New
    // conversation" reopens there, even across app restarts.
    $effect(() => {
      const cwd = this.#currentConversationCwd;
      if (!this.#isDesktop || !cwd) return;
      if (this.#core.acpProjectRepo.projects.some((project) => project.path === cwd)) {
        writeStoredLastConversationCwd(cwd);
      }
    });

    // DesktopSplitsPane owns focus for desktop layouts. For the standalone
    // chat, focus on selection without waiting for history. A late result
    // must never steal focus from the search box, another pane or settings.
    $effect(() => {
      if (this.#isDesktop) return;
      const conversationId = this.#core.activeConversationId;
      if (!conversationId || this.#lastFocusedConversationId === conversationId) return;
      this.#lastFocusedConversationId = conversationId;
      return focusPromptIfUnchanged(
        () => this.#viewState.view === "chat" && this.#core.activeConversationId === conversationId,
      );
    });
  }

  get view() {
    return this.#viewState.view;
  }
  get projectSettingsPath() {
    return this.#viewState.projectSettingsPath;
  }
  get projectSettingsProject() {
    return this.#core.acpProjectRepo.projects.find(
      (candidate) => candidate.path === this.#viewState.projectSettingsPath,
    );
  }
  get sidebarCollapsed() {
    return this.#viewState.sidebarCollapsed;
  }
  get desktopSidebarWidth() {
    return this.#desktopSidebar.width;
  }
  get desktopSidebarResizing() {
    return this.#desktopSidebar.resizing;
  }
  get desktopRightSidebarVisible() {
    return this.#currentWorkspacePanelState().rightSidebarVisible;
  }
  get desktopRightSidebarWidth() {
    return this.#desktopRightSidebar.width;
  }
  get desktopRightSidebarResizing() {
    return this.#desktopRightSidebar.resizing;
  }
  get desktopBottomPanelVisible() {
    return this.#currentWorkspacePanelState().bottomPanelVisible;
  }
  get desktopBottomPanelHeight() {
    return this.#desktopBottomPanel.height;
  }
  get desktopBottomPanelResizing() {
    return this.#desktopBottomPanel.resizing;
  }
  get addingProject() {
    return this.#addingProject;
  }
  get activeConversationId() {
    return this.#core.activeConversationId;
  }
  get activeSession() {
    return this.#activeSession;
  }
  get isDesktop() {
    return this.#isDesktop;
  }
  get isBlockingSessionLoading() {
    return this.#isBlockingSessionLoading;
  }
  get initialScreenSettled() {
    const projectStatus = this.#core.acpProjectRepo.refreshState.status;
    const conversationStatus = this.#core.acpConversationRepo.refreshState.status;
    const agentServersStatus = this.#core.acpAgentServers.state.status;
    const statuses = [projectStatus, conversationStatus, agentServersStatus];

    if (statuses.some((status) => status === "failure")) return true;
    if (this.#openingInitialWorkspace) return false;
    if (statuses.some((status) => status !== "success")) return false;
    if (this.#core.acpProjectRepo.projects.length === 0) return true;
    if (this.#bootstrap.sessionError()) return true;
    if (this.#core.acpRepo.agents.authRequiredForAgent(this.#activeConversationAgentServer())) {
      return true;
    }

    const session = this.#activeSession;
    return session !== null && session !== undefined && session.loadState.status !== "loading";
  }
  get initialAgentReady() {
    const agent = this.#activeConversationAgentServer();
    return (
      this.#core.acpAgentServers.state.status === "success" &&
      this.#activeSession != null &&
      !this.#isSessionLoading &&
      !this.#core.acpRepo.agents.isConfigCacheLoadingFor(agent) &&
      !this.#core.acpRepo.agents.authRequiredForAgent(agent) &&
      !this.#core.acpRepo.agents.authInProgressForAgent(agent) &&
      !this.#bootstrap.sessionError()
    );
  }
  // Diagnostic snapshot of every input to initialScreenSettled, consumed by the
  // desktop host's startup-diagnostics probe while the startup frame is
  // visible. Read-only; safe to call from outside the reactive graph.
  startupDiagnosticsSnapshot(): Record<string, unknown> {
    const session = this.#activeSession;
    const agentServer = this.#activeConversationAgentServer();
    let initialScreenSettled: unknown;
    try {
      initialScreenSettled = this.initialScreenSettled;
    } catch (error) {
      initialScreenSettled = `threw: ${String(error)}`;
    }
    let sessionError: unknown;
    try {
      const error = this.#bootstrap.sessionError();
      sessionError =
        error == null ? null : String((error as { message?: unknown }).message ?? error);
    } catch (error) {
      sessionError = `threw: ${String(error)}`;
    }
    return {
      initialScreenSettled,
      view: this.#viewState.view,
      projectStatus: this.#core.acpProjectRepo.refreshState.status,
      conversationStatus: this.#core.acpConversationRepo.refreshState.status,
      agentServersStatus: this.#core.acpAgentServers.state.status,
      projectCount: this.#core.acpProjectRepo.projects.length,
      conversationCount: this.#core.acpConversationRepo.sessions.length,
      hasLoadedProjectsOnce: this.#hasLoadedProjectsOnce,
      isDesktop: this.#isDesktop,
      activeConversationId: this.#core.activeConversationId,
      hasActiveSession: session != null,
      activeSessionLoadState: session?.loadState.status ?? null,
      activeSessionIsChat: session?.isChat ?? null,
      activeSessionAgentSessionId: session?.sessionId ?? null,
      agentServer,
      defaultAgentServer: this.#core.acpRepo.agents.defaultAgentServer,
      authRequired: this.#core.acpRepo.agents.authRequiredForAgent(agentServer),
      configCacheLoading: this.#core.acpRepo.agents.isConfigCacheLoadingFor(agentServer),
      sessionError,
      isBlockingSessionLoading: this.#isBlockingSessionLoading,
    };
  }
  get currentACPWorkspaceFolders() {
    return this.#currentACPWorkspaceFolders;
  }
  #storedWorkspace(row: { workspacePath?: string; cwd: string }) {
    return this.#appStateSnapshot.environment.isRemote
      ? remoteConversationWorkspace(
          row,
          this.#core.acpProjectRepo.projects,
          this.#appStateSnapshot.homeDirectory || this.#appStateSnapshot.defaultCwd,
        )
      : row.workspacePath || row.cwd;
  }

  get workspacePath() {
    const row = this.#core.acpConversationRepo.sessions.find(
      (row) => row.id === this.#core.activeConversationId,
    );
    if (row?.workspacePath) return this.#storedWorkspace(row);
    if (this.#activeSession?.isChat) return ACP_CHAT_WORKSPACE_PATH;
    return resolveDesktopWorkspaceRoot(
      row?.cwd ||
        (this.#appStateSnapshot.environment.isRemote && this.#activeSession?.cwd) ||
        this.#currentConversationCwd,
      this.#core.acpProjectRepo.projects,
    );
  }

  get workspaceLayoutKey() {
    return desktopWorkspaceLayoutKey(
      this.#host.hostId,
      this.workspacePath,
      this.activeConversationId,
    );
  }

  get terminalWorktreePath() {
    if (this.workspacePath !== ACP_CHAT_WORKSPACE_PATH) return this.workspacePath;
    const session = this.#activeSession;
    const cwd = this.#appStateSnapshot.environment.isRemote && session?.cwd;
    if (cwd && session?.isChat) return cwd;
    return resolveDesktopWorkspaceRoot(
      cwd || this.#currentConversationCwd,
      this.#core.acpProjectRepo.projects,
    );
  }

  restoreNavigation = (
    entry: Pick<DesktopNavigationEntry, "view" | "projectSettingsPath" | "conversationId">,
  ) => {
    this.#viewState.restore(entry.view, entry.projectSettingsPath);
    this.#core.activeConversationId = entry.conversationId;
  };

  splitsCache?: DesktopSplitsCache;
  conversationFocusToken = $state(0);

  // Only reuse an open tab. Closing the last chat must still produce a fresh draft.
  workspaceDraftId(path: string) {
    if (!this.splitsCache) return;
    const key = desktopWorkspaceLayoutKey(this.#host.hostId, path, this.activeConversationId);
    const layout = this.splitsCache.get(key) ?? readStoredDesktopLayout(key);
    if (!layout) return;
    for (const tab of Object.values(layout.descriptors)) {
      if (tab.kind !== "chat" || !tab.conversationId) continue;
      const id = tab.conversationId;
      const row = this.#core.acpConversationRepo.sessions.find((row) => row.id === id);
      const session = this.#core.acpRepo.getSessionByConversationId(id);
      if (!isWorkspaceDraft(session, row)) continue;
      const current = row
        ? this.#storedWorkspace(row)
        : session?.isChat
          ? ACP_CHAT_WORKSPACE_PATH
          : session?.pendingCwd;
      if (current === path) return id;
    }
  }

  #focusWorkspaceDraft(path: string) {
    const id = this.workspaceDraftId(path);
    if (!id) return;
    const sessions = this.#core.acpRepo;
    let session = sessions.getSessionByConversationId(id);
    if (!session) {
      const row = this.#core.acpConversationRepo.sessions.find((row) => row.id === id);
      if (!row) return;
      session = sessions.createSession(row.cwd, row.agentServer, id, {
        isChat: path === ACP_CHAT_WORKSPACE_PATH,
        isPendingConversationPersisted: true,
      });
    }
    this.#newConversationGeneration++;
    this.conversationFocusToken++;
    this.openConversation(id);
    session.requestPromptFocus();
    return id;
  }

  newWorkspaceDraft = async (path = this.workspacePath) => {
    if (path === ACP_CHAT_WORKSPACE_PATH) return this.handleNewChat();
    return (
      this.#focusWorkspaceDraft(path) ??
      this.#createNewConversation(path, { conversationId: newConversationID() })
    );
  };

  handleNewConversation = async (cwd?: string) => {
    // The desktop fallback cwd can be "/" with no projects. A draft
    // stored there belongs to neither the Chats list nor a project.
    if (cwd === undefined && this.#hasNoProjectsOnDesktop) return await this.handleNewChat();
    cwd ??= this.#newConversationDefaultCwd();
    if (this.#isRemoteChat(cwd)) return await this.handleNewChat();
    return this.#focusWorkspaceDraft(cwd) ?? this.#createNewConversation(cwd);
  };

  // A remote sidebar entry opens the same composer, but its destination owns
  // the persisted conversation once the first message is sent.
  createHostedDraft = async (conversationId: string) => {
    if (!this.#hasNoProjectsOnDesktop)
      return this.#createNewConversation(this.#newConversationDefaultCwd(), {
        conversationId,
      });
    const isCurrent = this.#captureNewConversationRequest();
    const cwd = await createACPChatWorkingDirectory(
      conversationId,
      this.#host.api.camberAcpNavCreateChat,
    );
    if (!isCurrent()) return null;
    return this.#createNewConversation(cwd, { conversationId, isChat: true });
  };

  #isRemoteChat(cwd: string) {
    const projects = this.#core.acpProjectRepo.projects;
    const root = resolveDesktopWorkspaceRoot(cwd, projects);
    return (
      this.#appStateSnapshot.environment.isRemote &&
      !projects.some((project) => project.path === root)
    );
  }

  // Seed a chat for the no-projects launch without stealing focus during startup.
  async #bootstrapLaunchChat() {
    if (this.#core.acpAgentServers.state.status !== "success") return;
    if (!this.#core.acpRepo.agents.agentServerNames.length) return;
    if (this.#isNavigationLoading) {
      return;
    }
    const previousConversationId = this.#core.activeConversationId;
    const conversationId = newConversationID();
    const cwd = await createACPChatWorkingDirectory(
      conversationId,
      this.#host.api.camberAcpNavCreateChat,
    );
    if (
      this.#viewState.view !== "chat" ||
      this.#core.activeConversationId !== previousConversationId ||
      !this.#hasNoProjectsOnDesktop
    )
      return;
    const agentServer = this.#core.acpRepo.agents.defaultAgentServer;
    const { cwd: protocolCwd } = resolveConversationWorkspaceScope(this.#appStateSnapshot, cwd);
    this.#bootstrap.markPrepared(agentServer, protocolCwd);
    const session = this.#core.acpRepo.createSession(protocolCwd, agentServer, conversationId, {
      isChat: true,
    });
    this.#core.activeConversationId = session.conversationId;
    this.#onNavigationChange?.();
  }

  handleNewChat = async () => {
    if (this.#isNavigationLoading) {
      return null;
    }
    const existing = this.#focusWorkspaceDraft(ACP_CHAT_WORKSPACE_PATH);
    if (existing) return existing;
    const isCurrent = this.#captureNewConversationRequest();
    const conversationId = newConversationID();
    const cwd = await createACPChatWorkingDirectory(
      conversationId,
      this.#host.api.camberAcpNavCreateChat,
    );
    if (!isCurrent()) return null;
    return await this.#createNewConversation(cwd, { conversationId, isChat: true });
  };

  async #createNewConversation(
    cwd: string,
    options: { conversationId?: string; isChat?: boolean } = {},
  ) {
    if (this.#isNavigationLoading) {
      return null;
    }
    this.#viewState.showChat();
    const isCurrent = this.#captureNewConversationRequest();
    if (this.#core.acpAgentServers.state.status !== "success") {
      await this.#core.acpAgentServers.refresh();
      if (!isCurrent()) return null;
    }
    if (!this.#core.acpRepo.agents.agentServerNames.length) return null;
    const agentServer = this.#core.acpRepo.agents.defaultAgentServer;
    const { cwd: protocolCwd } = resolveConversationWorkspaceScope(this.#appStateSnapshot, cwd);
    cwd = protocolCwd;

    const activeSession = this.#activeSession;
    if (
      !options.conversationId &&
      activeSession?.sessionId === null &&
      !activeSession.isSending &&
      (activeSession.events?.length ?? 0) === 0 &&
      (!this.#appStateSnapshot.environment.isRemote ||
        Boolean(activeSession.isChat) === Boolean(options.isChat)) &&
      cwd === (activeSession.cwd ?? "")
    ) {
      activeSession.requestPromptFocus();
      this.#onNavigationChange?.();
      return activeSession.conversationId;
    }

    this.#bootstrap.markPrepared(agentServer, cwd);
    // The tab needs a stable ID now. The prompt persists the draft on first input.
    const session = options.isChat
      ? this.#core.acpRepo.createSession(cwd, agentServer, options.conversationId ?? null, {
          isChat: true,
        })
      : this.#core.acpRepo.createSession(cwd, agentServer, options.conversationId ?? null);
    session.requestPromptFocus();
    this.#core.activeConversationId = session.conversationId;
    this.#onNavigationChange?.();
    return session.conversationId;
  }

  #captureNewConversationRequest() {
    const generation = ++this.#newConversationGeneration;
    const conversationId = this.#core.activeConversationId;
    const view = this.#viewState.view;
    const projectSettingsPath = this.#viewState.projectSettingsPath;
    // Directory creation and agent discovery can outlive a navigation choice.
    // Also discard older New commands even if the newer one is still waiting.
    return () =>
      generation === this.#newConversationGeneration &&
      conversationId === this.#core.activeConversationId &&
      view === this.#viewState.view &&
      projectSettingsPath === this.#viewState.projectSettingsPath;
  }

  // Deselecting (id === null) doesn't leave the user on a blank screen: unless a settings view or a
  // project gate is in the way, it immediately seeds a fresh empty session to land back on.
  handleActiveConversationIdChange = (id: string | null): string | null => {
    if (id === null) {
      this.#core.activeConversationId = null;
      if (
        this.#viewState.view !== "chat" ||
        this.#shouldWaitForInitialProject ||
        this.#shouldOpenProject ||
        !this.#core.acpRepo.agents.agentServerNames.length
      ) {
        this.#onNavigationChange?.();
        return null;
      }
      const cwd = this.#defaultConversationCwd();
      const agentServer = this.#core.acpRepo.agents.defaultAgentServer;
      this.#bootstrap.markPrepared(agentServer, cwd);
      const replacementConversationId = this.#core.acpRepo.createSession(
        cwd,
        agentServer,
        null,
        ...(this.#isRemoteChat(cwd) ? [{ isChat: true }] : []),
      ).conversationId;
      this.#core.activeConversationId = replacementConversationId;
      this.#onNavigationChange?.();
      return replacementConversationId;
    }
    this.#core.activeConversationId = id;
    this.#onNavigationChange?.();
    return id;
  };

  handleAddProject = async () => {
    if (this.#addingProject) return;
    this.#addingProject = true;
    try {
      const project = await this.#host.rpc.selectProjectFolder();
      if (!project?.path) return;
      await this.#core.acpProjectRepo.upsertProject({
        path: project.path,
        name: project.name || project.path,
      });
      await this.#core.acpConversationRepo.refresh();
      // Land in a ready-to-type draft conversation for the new project.
      await this.handleNewConversation(project.path);
    } finally {
      this.#addingProject = false;
    }
  };

  // Simplified worktree creation for the keyboard shortcut: prepare + create on the
  // project owning the visible conversation, then open a conversation in it. No-ops
  // when that project is unknown or not a git repository. The sidebar button keeps
  // the richer optimistic/abortable flow.
  handleAddWorktree = async (show?: (creation: WorkspaceCreation) => void) => {
    if (this.#addingWorktree) return;
    const project = this.#currentProject;
    if (!project) return;
    const creation = new WorkspaceCreation(project.nickname || project.name);
    creation.prepare(project.path, !!project.setupScript?.trim());
    show?.(creation);
    try {
      const path = await this.createProjectWorktree(project.path, show ? creation : undefined);
      if (path && !creation.dismissed) {
        const id = await this.handleNewConversation(path);
        if (id && show)
          this.#core.acpProjectRepo.draftWorkspaceProgress.set(
            id,
            creation.completedProgress(path),
          );
      }
      creation.dismissed = true;
    } catch (error) {
      if (!show) throw error;
      creation.error = extractErrorMessage(error, "Failed to create workspace");
    }
  };

  createProjectWorktree = async (projectPath: string, creation?: WorkspaceCreation) => {
    if (this.#addingWorktree) return;
    const worktrees = this.#worktreeRepo;
    if (!worktrees) return;
    // Same gate as the sidebar button: disabled only on a confirmed non-repo
    // (undefined = status not loaded yet, let the attempt proceed).
    if (this.#githubRepo?.isRepoFor(projectPath) === false) return;
    this.#addingWorktree = true;
    try {
      const prepared = await worktrees.prepareWorktree(projectPath);
      if (!prepared) return;
      // prepareWorktree reserves the worktree server-side; release the reservation
      // if creation throws or yields nothing, so failed shortcut presses don't leak.
      let created: Awaited<ReturnType<typeof worktrees.createWorktree>>;
      try {
        created = await worktrees.createWorktree(
          projectPath,
          prepared,
          undefined,
          undefined,
          creation ? { onProgress: creation.report } : undefined,
        );
      } catch (error) {
        await worktrees.discardPreparedWorktree(prepared.path).catch(() => {});
        throw error;
      }
      if (!created?.path) {
        await worktrees.discardPreparedWorktree(prepared.path).catch(() => {});
        return;
      }
      await this.#core.acpProjectRepo.refresh();
      await this.#core.acpConversationRepo.refresh();
      return created.path;
    } finally {
      this.#addingWorktree = false;
    }
  };

  handleOpenInIde = () => {
    if (this.#appStateSnapshot.environment.isRemote) return;
    const path = this.#currentACPWorkspaceFolders[0]?.path ?? this.#currentConversationCwd;
    if (!path) return;
    const openerId = resolveDesktopOpenTargetOpenerId(
      this.#appStateSnapshot.environment.desktopFileOpenerId,
      this.#appStateSnapshot.environment.desktopOpeners,
    );
    // openPathWithOpener is a desktop-host-only RPC method, not on the shared RPCClient type.
    const desktopRpc = this.#host.rpc as unknown as {
      openPathWithOpener(path: string, openerId: string): Promise<void>;
    };
    void desktopRpc.openPathWithOpener(path, openerId).catch(() => {});
  };

  // Jump to an existing conversation (e.g. the host relaying a clicked
  // notification), leaving any settings view for the chat.
  openConversation = (conversationId: string) => {
    this.#viewState.showChat();
    this.handleActiveConversationIdChange(conversationId);
  };

  #initializeWorkspaceTarget() {
    const takeTarget = this.#takeInitialWorkspaceTarget;
    if (!takeTarget) return;
    const isCurrent = this.#captureNewConversationRequest();
    let target = $state.raw<DesktopWorkspaceTarget | null>(null);
    let started = false;
    let destroyed = false;
    onDestroy(() => (destroyed = true));
    const reportFailure = (error: unknown) => {
      if (!destroyed) {
        this.workspaceTargetError = extractErrorMessage(error, "The remote request failed.");
      }
    };
    onMount(() => {
      void takeTarget()
        .then((initialTarget) => {
          if (destroyed) return initialTarget?.acknowledge?.("The remote pane closed.");
          target = initialTarget;
          if (!target) this.#openingInitialWorkspace = false;
        })
        .catch((error) => {
          reportFailure(error);
          this.#openingInitialWorkspace = false;
        });
    });
    $effect(() => {
      if (started || !target) return;

      const projects = this.#core.acpProjectRepo.refreshState.status;
      const conversations = this.#core.acpConversationRepo.refreshState.status;
      const failed = projects === "failure" || conversations === "failure";
      if (!failed && (projects !== "success" || conversations !== "success")) return;
      started = true;
      void this.deliverWorkspaceTarget(target, failed, () => !destroyed && isCurrent())
        .catch(reportFailure)
        .finally(() => {
          this.#openingInitialWorkspace = false;
        });
    });
  }

  async deliverWorkspaceTarget(
    target: DesktopWorkspaceTarget,
    navigationFailed: boolean,
    isCurrent: () => boolean,
  ) {
    try {
      if (navigationFailed) throw new Error("Could not load the destination workspace.");
      if (!isCurrent()) {
        if (target.acknowledge || target.firstPrompt) {
          throw new Error("The destination conversation changed.");
        }
        return;
      }
      await this.openWorkspaceTarget(target, isCurrent);
      this.#openingInitialWorkspace = false;
    } catch (error) {
      await target.acknowledge?.(
        error instanceof RejectedFirstPrompt
          ? error.serialize()
          : extractErrorMessage(error, "The remote request failed."),
      );
      throw error;
    }
    await target.acknowledge?.();
  }

  submitWorkspacePrompt = async (
    workspacePath: string,
    prompt: FirstPromptSubmission,
    conversationId: string,
    isCurrent: () => boolean = () => true,
  ) => {
    const { acpRepo, acpProjectRepo, acpAgentServers } = this.#core;
    const isChat = workspacePath === ACP_CHAT_WORKSPACE_PATH;
    if (!isChat && !acpProjectRepo.projects.some(({ path }) => path === workspacePath)) {
      await acpProjectRepo.refresh();
    }
    const workspace = acpProjectRepo.projects.find(({ path }) => path === workspacePath);
    if (!isChat && (!workspace || workspace.busy || workspace.deleteRequested))
      throw new Error("The destination workspace is unavailable.");
    if (acpAgentServers.state.status !== "success") await acpAgentServers.refresh();
    if (!acpRepo.agents.agentServerNames.includes(prompt.agentServer))
      throw new Error("The selected agent is unavailable on the destination host.");

    const existing = acpRepo.getSessionByConversationId(conversationId);
    const cwd = isChat
      ? ((existing?.isChat ? existing.pendingCwd : undefined) ??
        (await createACPChatWorkingDirectory(
          conversationId,
          this.#host.api.camberAcpNavCreateChat,
        )))
      : workspacePath;
    if (!isCurrent()) throw new Error("The destination conversation changed.");
    const session =
      existing?.pendingCwd === cwd &&
      existing.agentServer === prompt.agentServer &&
      !!existing.isChat === isChat
        ? existing
        : isChat
          ? acpRepo.createSession(cwd, prompt.agentServer, conversationId, { isChat: true })
          : acpRepo.createSession(cwd, prompt.agentServer, conversationId);
    if (
      session.agentServer !== prompt.agentServer ||
      session.cwd !== cwd ||
      !!session.isChat !== isChat
    )
      throw new Error("The destination conversation changed before submission.");
    const accepted = await session.send(prompt.text, undefined, undefined, cwd, prompt.content, {
      commandId: prompt.commandId ?? conversationId.replace(/^conversation:/, ""),
      draftConfig: { selections: prompt.config, ...(prompt.mode && { modeId: prompt.mode }) },
    });
    if (!accepted)
      throw new Error(session.promptError?.error.message ?? "Could not submit the prompt.");
    if (!isCurrent()) return;
    this.openConversation(conversationId);
    if (workspace) void this.#revealWorkspace(workspace.parentPath, workspace.path);
  };

  async openWorkspaceTarget(
    { workspacePath, conversationId, newChat, firstPrompt }: RemoteWorkspaceTarget,
    isCurrent: () => boolean = () => true,
  ) {
    if (firstPrompt) {
      if (!conversationId || newChat) throw new Error("Invalid destination for the first prompt.");
      await this.submitWorkspacePrompt(workspacePath, firstPrompt, conversationId, isCurrent);
      return;
    }
    const repo = this.#core.acpProjectRepo;
    if (
      (workspacePath !== ACP_CHAT_WORKSPACE_PATH &&
        !repo.projects.some((p) => p.path === workspacePath)) ||
      (conversationId &&
        !this.#core.acpConversationRepo.sessions.some((s) => s.id === conversationId))
    ) {
      await Promise.all([repo.refresh(), this.#core.acpConversationRepo.refresh()]);
    }
    if (!isCurrent()) throw new Error("The destination conversation changed.");
    const workspace = repo.projects.find(({ path }) => path === workspacePath);
    if (!workspace && !(conversationId && workspacePath === ACP_CHAT_WORKSPACE_PATH)) {
      throw new Error("The requested workspace is no longer registered on this host.");
    }
    if (conversationId) {
      const conversation = this.#core.acpConversationRepo.sessions.find(
        ({ id }) => id === conversationId,
      );
      if (!conversation || this.#storedWorkspace(conversation) !== workspacePath) {
        throw new Error("The requested conversation is no longer in this workspace.");
      }
      // Resolve the sidebar selection against the destination helper’s session records.
      const { sessionId, cwd, agentServer } = conversation;
      const options = workspacePath === ACP_CHAT_WORKSPACE_PATH ? { isChat: true } : {};
      const sessions = this.#core.acpRepo;
      if (sessionId) {
        const load = sessions.loadSessionRecord(
          sessionId,
          cwd,
          { ...conversation, sessionId, conversationId },
          agentServer,
          options,
        );
        this.openConversation(conversationId);
        const loaded = await load;
        if (!loaded || loaded.conversationId !== conversationId) {
          throw new Error("Could not load the requested remote conversation.");
        }
      } else {
        this.#bootstrap.markPrepared(agentServer, cwd);
        sessions.createSession(cwd, agentServer, conversationId, {
          ...options,
          isPendingConversationPersisted: true,
        });
        this.openConversation(conversationId);
      }
    } else if (newChat) {
      if (!(await this.handleNewConversation(workspacePath))) {
        throw new Error("A new chat could not be started in this workspace.");
      }
    } else {
      this.#initialWorkspacePath = workspacePath;
      this.expandSidebar();
    }

    if (workspace) void this.#revealWorkspace(workspace.parentPath, workspace.path);
  }

  async #revealWorkspace(parentPath: string | undefined, workspacePath: string) {
    const repo = this.#core.acpProjectRepo;
    // A worktree can be hidden by its own disclosure or by its parent's.
    for (const path of [parentPath, workspacePath]) {
      if (path && repo.projects.find((project) => project.path === path)?.collapsed) {
        await repo.setProjectCollapsed(path, false).catch((error) => {
          console.error("Could not expand remote workspace", error);
        });
      }
    }
  }

  // Switch to the next conversation flagged unread (forward-scan with wrap-around;
  // see findNextUnreadConversation). No-op when nothing is unread.
  handleNextUnreadConversation = () => {
    const next = findNextUnreadConversation(
      this.#core.acpConversationRepo.sessions,
      this.#core.activeConversationId,
    );
    if (!next) return;
    this.#viewState.showChat();
    this.handleActiveConversationIdChange(next.id);
  };

  toggleLeftPanel = () => {
    this.setSidebarCollapsed(!this.sidebarCollapsed);
  };

  setDesktopRightSidebarVisible = (visible: boolean) => {
    this.#setWorkspacePanelState({ rightSidebarVisible: visible });
  };

  toggleDesktopRightSidebarVisible = () => {
    this.setDesktopRightSidebarVisible(!this.desktopRightSidebarVisible);
  };

  setDesktopBottomPanelVisible = (visible: boolean) => {
    this.#setWorkspacePanelState({ bottomPanelVisible: visible });
  };

  toggleDesktopBottomPanelVisible = () => {
    this.setDesktopBottomPanelVisible(!this.desktopBottomPanelVisible);
  };

  #currentWorkspacePanelState(): DesktopWorkspacePanelState {
    return (
      this.#workspacePanelStates[this.visibleWorkspace.workspaceLayoutKey] ??
      DEFAULT_WORKSPACE_PANEL_STATE
    );
  }

  #setWorkspacePanelState(next: Partial<DesktopWorkspacePanelState>) {
    const key = this.visibleWorkspace.workspaceLayoutKey;
    const current = this.#currentWorkspacePanelState();
    this.#workspacePanelStates = {
      ...this.#workspacePanelStates,
      [key]: {
        ...current,
        ...next,
      },
    };
    writeStoredDesktopWorkspacePanelStates(this.#workspacePanelStates);
  }

  #showView(show: () => void) {
    show();
    this.#onNavigationChange?.();
  }

  // Where a user-initiated "New conversation" opens: on desktop, the
  // project/worktree of the conversation the user is currently in, or (across
  // restarts) the last one they used, so it lands where they left off.
  // Auto-seeded landing drafts (e.g. when removing a workspace) use
  // #defaultConversationCwd instead, which always resolves to a stable default.
  #newConversationDefaultCwd(): string {
    if (this.#isDesktop) {
      const isKnownWorkspace = (path: string | null | undefined): path is string =>
        !!path && this.#core.acpProjectRepo.projects.some((project) => project.path === path);
      const activeCwd = this.#activeSession?.cwd;
      if (isKnownWorkspace(activeCwd)) return activeCwd;
      const storedCwd = readStoredLastConversationCwd();
      if (isKnownWorkspace(storedCwd)) return storedCwd;
    }
    return this.#defaultConversationCwd();
  }

  #defaultConversationCwd(): string {
    const initialWorkspace = this.#core.acpProjectRepo.projects.find(
      ({ path }) => path === this.#initialWorkspacePath,
    );
    return defaultDesktopConversationCwd({
      appState: this.#appStateSnapshot,
      isDesktop: this.#isDesktop,
      firstProject: initialWorkspace ?? this.#firstProject,
    });
  }

  #activeConversationAgentServer(): string {
    return this.#activeSession?.agentServer ?? this.#core.acpRepo.agents.defaultAgentServer;
  }

  #pendingConversationCwd(): string {
    return this.#activeSession?.pendingConversationId && this.#activeSession.pendingCwd
      ? this.#activeSession.pendingCwd
      : this.#defaultConversationCwd();
  }
}

function resolveDesktopOpenTargetOpenerId(
  fallbackOpenerId: string | undefined,
  openers: DesktopOpenerInfo[] | undefined,
): string {
  const desktopOpeners = Array.isArray(openers) ? openers : [];
  const storedOpenerId = readStoredDesktopOpenTargetOpenerId();
  if (storedOpenerId && hasDesktopOpener(desktopOpeners, storedOpenerId)) {
    return storedOpenerId;
  }

  if (fallbackOpenerId && hasDesktopOpener(desktopOpeners, fallbackOpenerId)) {
    return fallbackOpenerId;
  }

  return desktopOpeners[0]?.id ?? fallbackOpenerId ?? "default";
}

function hasDesktopOpener(openers: DesktopOpenerInfo[], openerId: string): boolean {
  return openers.some((opener) => opener.id === openerId);
}

function readStoredDesktopOpenTargetOpenerId(): string | null {
  try {
    return globalThis.localStorage?.getItem(DESKTOP_OPEN_TARGET_OPENER_STORAGE_KEY) ?? null;
  } catch {
    return null;
  }
}

function readStoredDesktopWorkspacePanelStates(): Record<string, DesktopWorkspacePanelState> {
  try {
    const value = globalThis.localStorage?.getItem(DESKTOP_WORKSPACE_PANEL_STATE_STORAGE_KEY);
    if (!value) return {};

    const parsed = JSON.parse(value);
    if (!parsed || typeof parsed !== "object" || Array.isArray(parsed)) return {};

    const states: Record<string, DesktopWorkspacePanelState> = {};
    for (const [key, state] of Object.entries(parsed)) {
      if (!key || !state || typeof state !== "object" || Array.isArray(state)) continue;
      states[key] = {
        rightSidebarVisible:
          (state as Partial<DesktopWorkspacePanelState>).rightSidebarVisible === true,
        bottomPanelVisible:
          (state as Partial<DesktopWorkspacePanelState>).bottomPanelVisible === true,
      };
    }
    return states;
  } catch {
    return {};
  }
}

function writeStoredDesktopWorkspacePanelStates(
  states: Record<string, DesktopWorkspacePanelState>,
) {
  try {
    globalThis.localStorage?.setItem(
      DESKTOP_WORKSPACE_PANEL_STATE_STORAGE_KEY,
      JSON.stringify(states),
    );
  } catch {
    // Best-effort UI preference persistence.
  }
}
