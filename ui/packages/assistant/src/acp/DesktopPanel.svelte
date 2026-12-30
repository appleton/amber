<script lang="ts">
  import {
    AcpChatPane,
    ACP_CHAT_WORKSPACE_PATH,
    type FederatedConversationTarget,
    AcpConnectorsView,
    AcpHostsView,
    HostedAgentSettings,
    AcpDesktopSplitsPane,
    DESKTOP_CONFIRM_WINDOW_CLOSE_EVENT,
    DESKTOP_SPLITS_CACHE_LIMIT,
    DESKTOP_SETTINGS_SECTIONS,
    DesktopProjectSettingsView,
    DesktopSettingsView,
    DesktopSideBar,
    FederatedWorkspaces,
    newConversationID,
    type HostedWorkspace,
    type WorkspaceCreation,
    DesktopSplitsCache,
    desktopWorkspaceLayoutKey,
    isWorkspaceDraft,
    readStoredDesktopLayout,
    getCurrentAssistantTerminalRepo,
    IDE_SETTINGS_SECTIONS,
    IDESideBar,
    ProjectSettingsView,
    terminalIdsForDesktopSplitsEntry,
    type DesktopSettingsSection,
    type DesktopConfirmWindowCloseDetail,
    type DesktopSplitNavigationLocation,
    type DesktopSplitNavigationRequest,
    type DesktopSplitsEntry,
    type DesktopFileViewerPanelProps,
    type DesktopNewTabAvailability,
    type RemoteHostsApi,
    type RemoteWorkspaceTarget,
    setHostView,
    setWorkspaceActions,
    extractErrorMessage,
  } from "@camber/features/acp";
  import { onDestroy, onMount, tick, untrack, type Component } from "svelte";

  import { SvelteMap } from "svelte/reactivity";
  import { findNextUnreadConversation } from "./runtime/desktop/unreadConversation";
  import HostProvider from "./HostProvider.svelte";
  import HostedChat from "./HostedChat.svelte";
  import { setConnector, type ConnectHost } from "./runtime/hostConnection";
  import ACPAgentUpdateBanner from "./AgentUpdateBanner.svelte";
  import AssistantConfigErrorBanner from "./AssistantConfigErrorBanner.svelte";
  import Button from "../lib/ui/AmberButton.svelte";
  import { installPinchZoomBlocker } from "../lib/utils/pinchZoom";
  import RuntimeProviders from "./RuntimeProviders.svelte";
  import { DesktopRuntime, type DesktopWorkspaceTarget } from "./runtime/DesktopRuntime.svelte";
  import { CoreRuntime, type TargetProps } from "./runtime/CoreRuntime.svelte";
  import {
    DesktopNavigationHistory,
    type DesktopNavigationEntry,
  } from "./runtime/desktop/DesktopNavigationHistory";
  import type { TauriDragDropSubscriber } from "./runtime/desktop/TauriDragDrop.svelte";

  interface Props extends TargetProps {
    desktopFileViewerPanel?: Component<DesktopFileViewerPanelProps>;
    tauriDragDropSubscriber?: TauriDragDropSubscriber;
    /** Remote host enrolment; only the local desktop window provides it. */
    remoteHosts?: RemoteHostsApi;
    connectHost?: ConnectHost;
    takeInitialWorkspaceTarget?: () => Promise<DesktopWorkspaceTarget | null>;
    /** Chrome and navigation handlers are mounted; agent/history work may still be pending. */
    onShellInteractive?: () => void;
    onInitialScreenSettled?: () => void;
    onConversationActivityChange?: (active: boolean) => void;
  }

  const DESKTOP_NEW_CONVERSATION_EVENT = "camber:desktop-new-conversation";
  const DESKTOP_NEW_PROJECT_EVENT = "camber:desktop-new-project";
  const DESKTOP_OPEN_HOSTS_EVENT = "camber:desktop-open-hosts";
  const DESKTOP_OPEN_IN_IDE_EVENT = "camber:desktop-open-in-ide";
  const DESKTOP_TOGGLE_LEFT_SIDEBAR_EVENT = "camber:desktop-toggle-left-sidebar";
  const DESKTOP_TOGGLE_RIGHT_SIDEBAR_EVENT = "camber:desktop-toggle-right-sidebar";
  const DESKTOP_TOGGLE_BOTTOM_PANEL_EVENT = "camber:desktop-toggle-bottom-panel";
  const DESKTOP_NAVIGATE_BACK_EVENT = "camber:desktop-navigate-back";
  const DESKTOP_NAVIGATE_FORWARD_EVENT = "camber:desktop-navigate-forward";
  const DESKTOP_NAVIGATION_AVAILABILITY_EVENT = "camber:desktop-navigation-availability";

  let {
    desktopFileViewerPanel,
    tauriDragDropSubscriber,
    remoteHosts,
    connectHost,
    takeInitialWorkspaceTarget,
    onShellInteractive,
    onInitialScreenSettled,
    onConversationActivityChange,
    ...runtimeProps
  }: Props = $props();

  let agentSettingsHost = $state("local");
  let returnToDraft = $state(false);
  untrack(() => {
    if (connectHost) {
      setConnector(connectHost);
      setHostView(HostProvider);
    }
  });
  let request = $state.raw<{
    hostId: string;
    target: DesktopWorkspaceTarget;
    cancel: () => void;
  }>();
  let archiveHostId = $state("local");
  let projectHostId = $state<string>();
  const dropRemoteFiles = new Map<string, () => void>();
  const caches = new Map<string, DesktopSplitsCache>();
  let desktopSidebar = $state<ReturnType<typeof DesktopSideBar>>();
  const views = new Map<string, DesktopRuntime>();
  const preparedDrafts = new SvelteMap<string, string>();
  const connectionErrors = new SvelteMap<string, string>();
  const pendingReconnects = new SvelteMap<string, () => void>();
  let remoteReady = $state(false);

  let remoteSelection = $state<DesktopNavigationEntry["remote"]>();
  let pendingCreation = $state.raw<WorkspaceCreation>();
  const workspaceCreation = $derived(pendingCreation?.dismissed ? undefined : pendingCreation);

  function beginWorkspaceCreation(creation: WorkspaceCreation) {
    if (desktop.view !== "chat") desktop.showChat();
    if (pendingCreation) pendingCreation.dismissed = true;
    pendingCreation = creation;
  }

  function closeWorkspace() {
    if (pendingCreation) pendingCreation.dismissed = true;
    pendingCreation = undefined;
    request?.cancel();
    request = undefined;
    remoteReady = false;
    remoteSelection = undefined;
  }
  onDestroy(closeWorkspace);
  const core = new CoreRuntime({ target: "desktop", ...runtimeProps });
  core.initialize();
  $effect(() =>
    onConversationActivityChange?.(
      core.acpRepo.hasActiveConversations ||
        (!!federation &&
          [...federation.runtimes.values()].some(({ acpRepo }) => acpRepo.hasActiveConversations)),
    ),
  );
  const desktop = new DesktopRuntime(core, {
    tauriDragDropSubscriber:
      tauriDragDropSubscriber &&
      ((callbacks) =>
        tauriDragDropSubscriber!({
          ...callbacks,
          onDrop(paths, readVideoFile) {
            if (visibleHost) dropRemoteFiles.get(visibleHost)?.();
            else callbacks.onDrop(paths, readVideoFile);
          },
        })),
    onNavigationChange: () => {
      closeWorkspace();
      if (desktop.view !== "project-settings") projectHostId = undefined;
      if (desktop.view !== "agents") {
        agentSettingsHost = "local";
        returnToDraft = false;
      }
      scheduleDesktopNavigationRecord();
    },
    takeInitialWorkspaceTarget: untrack(() => takeInitialWorkspaceTarget),
  });
  desktop.initialize();
  const federation = $derived(
    desktop.isDesktop && remoteHosts?.workspaces
      ? new FederatedWorkspaces(
          remoteHosts,
          { ...remoteHosts.workspaces, open: openWorkspace },
          () => core.acpProjectRepo.projects,
        )
      : undefined,
  );
  setWorkspaceActions(() => federation, {
    refreshProjects: () => core.acpProjectRepo.refresh({ showLoading: false }),
    createWorktree: createProjectWorktree,
  });
  $effect(() => federation?.start());

  let workspacePane = $state<ReturnType<typeof AcpDesktopSplitsPane>>();
  let hostsView = $state<ReturnType<typeof AcpHostsView>>();

  async function openAddHost() {
    desktop.showHosts();
    await tick();
    hostsView?.openAdding();
  }

  function showAgentsForHost(hostId = "local", fromDraft = false) {
    desktop.showAgents();
    agentSettingsHost = hostId;
    returnToDraft = fromDraft;
    scheduleDesktopNavigationRecord();
  }

  const draftId = $derived(
    desktop.activeSession?.pendingConversationId ??
      (!desktop.activeConversationId ? federation?.unboundDraftId : undefined),
  );
  const draft = $derived.by(() => {
    if (!draftId || remoteReady || (request && !request.target.firstPrompt)) return;
    const target = federation?.draftTargets.get(draftId);
    if (target && target.hostId !== "local") return { id: draftId, target };
  });
  const visibleHost = $derived(
    workspaceCreation
      ? undefined
      : remoteReady
        ? request?.hostId
        : draft && preparedDrafts.get(draft.target.hostId) === draft.id
          ? draft.target.hostId
          : undefined,
  );
  const onlineHosts = $derived(
    connectHost ? (federation?.catalogs.filter((c) => c.online).map((c) => c.host.id) ?? []) : [],
  );
  // A transport interruption must not dispose a host’s open editors or unsaved drafts.
  const mountedHosts = $derived(
    connectHost
      ? (federation?.catalogs
          .filter(
            (c) => c.online || c.status === "storeChanged" || federation?.runtimes.has(c.host.id),
          )
          .map((c) => c.host.id) ?? [])
      : [],
  );
  const visibleArchiveHost = $derived(
    desktop.view === "archived" &&
      onlineHosts.includes(archiveHostId) &&
      federation?.runtimes.has(archiveHostId)
      ? archiveHostId
      : "local",
  );
  $effect(() => {
    const current = request;
    if (!current) return;
    if (remoteReady) {
      if (!mountedHosts.includes(current.hostId)) untrack(closeWorkspace);
      return;
    }
    const error =
      connectionErrors.get(current.hostId) ??
      (!onlineHosts.includes(current.hostId) ? "The host is offline." : undefined);
    if (error) untrack(() => void current.target.acknowledge?.(error));
  });

  function chooseWorkspace(workspace: HostedWorkspace, creation?: WorkspaceCreation) {
    return chooseTarget({ hostId: workspace.host.id, workspace }, false, creation);
  }
  async function chooseTarget(
    target: FederatedConversationTarget,
    restoring = false,
    creation?: WorkspaceCreation,
  ) {
    if (!federation) return;
    const path = target.chat
      ? ACP_CHAT_WORKSPACE_PATH
      : target.workspace?.host.id === target.hostId
        ? target.workspace.project.path
        : undefined;
    const view = views.get(target.hostId);
    const existing = path && view?.workspaceDraftId(path);
    if (view && existing && path && !federation.submittingDrafts.has(existing)) {
      if (federation.draftTargets.get(existing)?.hostId === target.hostId) {
        if (creation) federation.transferProgress.set(existing, creation.completedProgress(path));
        if (!restoring) {
          restoreWorkspace = undefined;
          view.conversationFocusToken++;
        }
        if (!core.acpRepo.agents.agentServerNames.length) {
          federation.unboundDraftId = existing;
          desktop.showChat();
          desktop.handleActiveConversationIdChange(null);
        } else if (core.acpRepo.getSessionByConversationId(existing)) {
          desktop.openConversation(existing);
        } else {
          await desktop.createHostedDraft(existing);
        }
        if (!restoring && view.activeConversationId === existing)
          view.activeSession?.requestPromptFocus();
        return;
      }
      return openWorkspace(target.hostId, { workspacePath: path, conversationId: existing });
    }
    const id = newConversationID();
    federation.draftTargets.set(id, target);
    if (creation && path) federation.transferProgress.set(id, creation.completedProgress(path));
    if (
      target.hostId !== "local" &&
      !core.acpRepo.agents.agentServerNames.length &&
      (core.acpAgentServers.state.status === "success" ||
        core.acpAgentServers.state.status === "failure")
    ) {
      federation.unboundDraftId = id;
      desktop.showChat();
      desktop.handleActiveConversationIdChange(null);
      return;
    }
    if (!(await desktop.createHostedDraft(id))) {
      federation.draftTargets.delete(id);
      federation.transferProgress.delete(id);
    }
  }

  function closeConversationForRemoval(hostId: string, id: string) {
    const view = desktop.visibleWorkspace;
    const replacement = workspacePane?.closeConversationForRemoval(hostId, id);
    if (!replacement) return;
    // A file or terminal can take focus without changing the active conversation.
    return replacement.then(async (conversationId) => {
      await tick();
      const tabId = activeSplitNavigation?.tabId;
      return () => {
        if (
          desktop.view === "chat" &&
          desktop.visibleWorkspace === view &&
          view.activeConversationId === conversationId &&
          activeSplitNavigation?.tabId === tabId
        ) {
          view.openConversation(id);
        }
      };
    });
  }

  function newWorkspaceConversation(cwd?: string) {
    if (workspaceCreation) workspaceCreation.dismissed = true;
    const current = remoteSelection;
    if (current && onlineHosts.includes(current.hostId)) {
      const path = cwd ?? current.workspacePath;
      const workspace = federation?.projects
        .flatMap((p) => p.workspaces)
        .find((w) => w.host.id === current.hostId && w.project.path === path);
      return workspace
        ? chooseWorkspace(workspace)
        : chooseTarget({ hostId: current.hostId, chat: true });
    }
    if (draft && onlineHosts.includes(draft.target.hostId)) {
      if (!cwd && desktop.view === "chat") {
        restoreWorkspace = undefined;
        desktop.visibleWorkspace.conversationFocusToken++;
        desktop.visibleWorkspace.activeSession?.requestPromptFocus();
        return;
      }
      if (!cwd) return chooseTarget(draft.target);
      const hostId = draft.target.hostId;
      const workspace = federation?.projects
        .flatMap((p) => p.workspaces)
        .find((w) => w.host.id === hostId && w.project.path === cwd);
      return workspace ? chooseWorkspace(workspace) : chooseTarget({ hostId, chat: true });
    }
    return desktop.handleNewConversation(current ? undefined : cwd);
  }
  let restoreWorkspace = $state<string>();

  async function selectWorkspace(hostId: string, path: string, ids: string[]) {
    if (workspaceCreation) workspaceCreation.dismissed = true;
    const key = desktopWorkspaceLayoutKey(hostId, path, ids[0] ?? null);
    const local = hostId === "local";
    const view = local ? desktop : views.get(hostId);
    if (
      desktop.view === "chat" &&
      (visibleHost ?? "local") === hostId &&
      view?.workspaceLayoutKey === key &&
      view.activeConversationId
    )
      return;
    const saved =
      (local ? desktopSplitsCache : caches.get(hostId))?.get(key) ?? readStoredDesktopLayout(key);
    const last = saved?.lastChatTab && saved.descriptors[saved.lastChatTab];
    const remembered = last && last.kind === "chat" ? last.conversationId : undefined;
    splitNavigationRequest = undefined;
    try {
      // A draft can own the last chat tab before it appears in the host's sidebar data.
      const draftId = view?.workspaceDraftId(path);
      if (draftId && (remembered === draftId || !remembered)) {
        const target = federation?.draftTargets.get(draftId);
        if (!local && target?.hostId === hostId && !federation?.submittingDrafts.has(draftId)) {
          restoreWorkspace = key;
          await chooseTarget(target, true);
          return;
        }
        if (local && core.acpRepo.getSessionByConversationId(draftId)) {
          restoreWorkspace = key;
          desktop.openConversation(draftId);
          return;
        }
      }
      const id = remembered && ids.includes(remembered) ? remembered : ids[0];
      if (!id) {
        restoreWorkspace = undefined;
        if (local) await desktop.newWorkspaceDraft(path);
        else if (path === ACP_CHAT_WORKSPACE_PATH) await chooseTarget({ hostId, chat: true });
        else {
          const workspace = federation?.projects
            .flatMap((p) => p.workspaces)
            .find((w) => w.host.id === hostId && w.project.path === path);
          if (workspace) await chooseWorkspace(workspace);
        }
        return;
      }
      restoreWorkspace = saved ? key : undefined;
      if (local) await desktop.openWorkspaceTarget({ workspacePath: path, conversationId: id });
      else await openWorkspace(hostId, { workspacePath: path, conversationId: id }, true);
    } catch (error) {
      desktop.workspaceTargetError = extractErrorMessage(error, "Could not open workspace.");
    }
  }

  function newChat(hostId: string) {
    if (hostId === "local") return desktop.handleNewChat();
    if (onlineHosts.includes(hostId)) return chooseTarget({ hostId, chat: true });
  }
  async function createProjectWorktree(hostId: string, path: string, creation: WorkspaceCreation) {
    const view = hostId === "local" ? desktop : views.get(hostId);
    if (!view) throw new Error("The host is still connecting.");
    const created = await view.createProjectWorktree(path, creation);
    if (!created) throw new Error("Could not create the workspace.");
    if (hostId !== "local") await federation?.refreshCatalog(hostId, { force: true });
    return created;
  }

  async function createWorktree(hostId: string, path: string, creation: WorkspaceCreation) {
    if (!federation) throw new Error("The host is still connecting.");
    const created = await createProjectWorktree(hostId, path, creation);
    const workspace = federation.projects
      .flatMap((p) => p.workspaces)
      .find((w) => w.host.id === hostId && w.project.path === created);
    if (creation?.dismissed) return;
    if (!workspace) throw new Error("Could not open the new workspace.");
    await chooseWorkspace(workspace, creation);
  }

  desktop.onWorkspaceCreation = beginWorkspaceCreation;
  desktop.newConversationShortcut = () => void newWorkspaceConversation();
  desktop.nextUnreadShortcut = () => {
    const local = core.acpConversationRepo.sessions.map((c) => ({
      ...c,
      hostId: "local",
      conversationId: c.id,
      id: JSON.stringify(["local", c.id]),
    }));
    const remote =
      federation?.catalogs.flatMap(({ host, online, state }) =>
        online
          ? (state?.conversations ?? [])
              .filter((c) => c.active && !c.archived)
              .map((c) => ({
                ...c,
                hostId: host.id,
                conversationId: c.id,
                id: JSON.stringify([host.id, c.id]),
              }))
          : [],
      ) ?? [];
    const next = findNextUnreadConversation(
      [...local, ...remote],
      JSON.stringify([
        remoteSelection?.hostId ?? "local",
        remoteSelection?.conversationId ?? desktop.activeConversationId,
      ]),
    );
    if (!next) return;
    if (next.hostId === "local") desktop.openConversation(next.conversationId);
    else
      void openWorkspace(next.hostId, {
        conversationId: next.conversationId,
        workspacePath: next.workspacePath ?? ACP_CHAT_WORKSPACE_PATH,
      }).catch(
        (error) =>
          (desktop.workspaceTargetError = extractErrorMessage(
            error,
            "Could not open conversation.",
          )),
      );
  };
  function hostedNavigation(hostId: string, conversationId: string | null, workspacePath: string) {
    if (
      !remoteReady ||
      request?.hostId !== hostId ||
      remoteSelection?.conversationId === conversationId
    )
      return;
    if (!conversationId) {
      closeWorkspace();
      desktop.handleActiveConversationIdChange(null);
      return;
    }
    remoteSelection = { hostId, conversationId, workspacePath };
    scheduleDesktopNavigationRecord();
  }

  async function openRemoteConversation(workspace: HostedWorkspace, conversationId: string) {
    await federation?.api.open(workspace.host.id, {
      workspacePath: workspace.project.path,
      conversationId,
    });
  }

  function openWorkspace(
    hostId: string,
    target: RemoteWorkspaceTarget,
    restoring = false,
  ): Promise<void> {
    if (workspaceCreation) workspaceCreation.dismissed = true;
    if (!connectHost || !target.conversationId)
      return Promise.reject(new Error("The workspace is unavailable."));
    if (desktop.view !== "chat") desktop.showChat();
    // Keep the mounted host and live panels when the user selects a sibling tab.
    const current = remoteReady && request?.hostId === hostId ? views.get(hostId) : undefined;
    if (
      current &&
      !target.firstPrompt &&
      !target.newChat &&
      current.workspacePath === target.workspacePath
    ) {
      if (!restoring) {
        restoreWorkspace = undefined;
        splitNavigationRequest = undefined;
        current.conversationFocusToken++;
      }
      return current.openWorkspaceTarget(target, () => request?.hostId === hostId);
    }
    closeWorkspace();
    if (!restoring) {
      restoreWorkspace = undefined;
      activeSplitNavigation = undefined;
      splitNavigationRequest = undefined;
    }
    remoteSelection = {
      hostId,
      workspacePath: target.workspacePath,
      conversationId: target.conversationId,
    };
    scheduleDesktopNavigationRecord();
    return new Promise((resolve, reject) => {
      const cancel = () => reject(new Error("The destination conversation changed."));
      const acknowledge = async (error?: string) => {
        if (request?.cancel !== cancel) return;
        if (error) {
          reject(new Error(error));
          closeWorkspace();
          scheduleDesktopNavigationRecord();
          return;
        }
        const view = views.get(hostId);
        if (view && !restoring) view.conversationFocusToken++;
        remoteReady = true;
        resolve();
      };
      request = { hostId, target: { ...target, acknowledge }, cancel };
    });
  }

  // Optional startup-diagnostics hooks installed by the desktop host (see
  // desktop-assistant/src/startupDiagnostics.ts) for debugging launches stuck
  // on the startup frame: the probe samples every input to the initial-screen
  // gate. Inert on hosts that don't install the globals.
  const startupDiagnostics = globalThis as {
    __camberStartupDiag?: (event: string, data?: unknown) => void;
    __camberRegisterStartupProbe?: (name: string, probe: () => unknown) => void;
  };
  startupDiagnostics.__camberRegisterStartupProbe?.("initialScreenGate", () =>
    desktop.startupDiagnosticsSnapshot(),
  );
  onMount(() => {
    startupDiagnostics.__camberStartupDiag?.("desktopPanel.shellInteractive");
    onShellInteractive?.();
  });
  let initialScreenSettledNotified = false;
  $effect(() => {
    if (initialScreenSettledNotified || !desktop.initialScreenSettled) return;
    initialScreenSettledNotified = true;
    startupDiagnostics.__camberStartupDiag?.("desktopPanel.initialScreenSettled");
    onInitialScreenSettled?.();
  });
  let initialAgentReadyNotified = false;
  $effect(() => {
    if (initialAgentReadyNotified || !desktop.initialAgentReady) return;
    initialAgentReadyNotified = true;
    startupDiagnostics.__camberStartupDiag?.("desktopPanel.agentReadyForPrompt");
  });
  let activeSplitNavigation = $state<DesktopSplitNavigationLocation>();
  let splitNavigationRequest = $state<DesktopSplitNavigationRequest>();
  let splitNavigationRequestToken = 0;
  let navigationRecordQueued = false;
  const desktopNavigationHistory = new DesktopNavigationHistory(currentDesktopNavigationEntry());
  queueMicrotask(syncDesktopNavigationAvailability);
  const assistantTerminals = getCurrentAssistantTerminalRepo();
  let desktopNewTabAvailability = $state<DesktopNewTabAvailability>({});
  const desktopSplitsCache = new DesktopSplitsCache({
    maxEntries: DESKTOP_SPLITS_CACHE_LIMIT,
    onEvictEntry: closeDesktopSplitsEntryTerminals,
  });
  desktop.splitsCache = desktopSplitsCache;
  onDestroy(installPinchZoomBlocker());

  // The layout owns selection even while its focused tab has no saved conversation.
  const sidebarWorkspace = $derived.by(() => {
    if (desktop.view !== "chat" || workspaceCreation) return;
    if (draft) {
      const { hostId, workspace } = draft.target;
      // A push preview still points at the source project until the destination exists.
      if (workspace?.host.id !== hostId) return;
      return { hostId, workspacePath: workspace.project.path };
    }
    if (remoteSelection && !remoteReady) return remoteSelection;
    const view = desktop.visibleWorkspace;
    const workspacePath = view.workspacePath;
    if (workspacePath === ACP_CHAT_WORKSPACE_PATH)
      return { hostId: visibleHost ?? "local", workspacePath };
    if (
      !visibleHost &&
      !core.acpProjectRepo.projects.some((project) => project.path === workspacePath)
    )
      return;
    return { hostId: visibleHost ?? "local", workspacePath };
  });

  const newConversationSelected = $derived.by(() => {
    if (desktop.view !== "chat") return false;
    if (workspaceCreation) return true;
    if (sidebarWorkspace) return false;
    const view = desktop.visibleWorkspace;
    // A terminal or review tab can have focus while a blank chat is still open.
    const focus = activeSplitNavigation;
    if (focus?.tabId && focus.layoutKey === view.workspaceLayoutKey) {
      const tab = view.splitsCache?.get(focus.layoutKey)?.descriptors[focus.tabId];
      if (tab && tab.kind !== "chat") return false;
    }
    const session = view.activeSession;
    if (!session) return !view.activeConversationId && !remoteSelection;
    if (!isWorkspaceDraft(session) || session.pendingHandoff) return false;
    const id = session.conversationId;
    if (visibleHost) {
      const catalog = federation?.catalogs.find((c) => c.host.id === visibleHost);
      return !catalog?.state?.conversations.some((row) => row.id === id);
    }
    return !core.acpConversationRepo.sessions.some((row) => row.id === id);
  });

  function currentDesktopNavigationEntry(): DesktopNavigationEntry {
    const split =
      desktop.view === "chat" &&
      activeSplitNavigation?.layoutKey ===
        (remoteSelection
          ? desktopWorkspaceLayoutKey(
              remoteSelection.hostId,
              remoteSelection.workspacePath,
              remoteSelection.conversationId,
            )
          : desktop.visibleWorkspace.workspaceLayoutKey)
        ? activeSplitNavigation
        : undefined;
    return {
      view: desktop.view,
      projectSettingsPath: desktop.projectSettingsPath,
      conversationId: desktop.activeConversationId,
      projectHostId,
      ...(desktop.view === "archived" && { archiveHostId }),
      split,
      remote: remoteSelection,
      ...(desktop.view === "agents" && {
        agentSettingsHost,
        returnToDraft,
      }),
    };
  }

  function scheduleDesktopNavigationRecord() {
    if (navigationRecordQueued) return;
    navigationRecordQueued = true;
    queueMicrotask(() => {
      navigationRecordQueued = false;
      desktopNavigationHistory.record(currentDesktopNavigationEntry());
      syncDesktopNavigationAvailability();
    });
  }

  function syncDesktopNavigationAvailability() {
    window.dispatchEvent(
      new CustomEvent(DESKTOP_NAVIGATION_AVAILABILITY_EVENT, {
        detail: {
          canGoBack: desktopNavigationHistory.canGoBack,
          canGoForward: desktopNavigationHistory.canGoForward,
        },
      }),
    );
  }

  function handleSplitNavigationChange(location: DesktopSplitNavigationLocation) {
    activeSplitNavigation = location;
    scheduleDesktopNavigationRecord();
  }

  function applyDesktopNavigation(entry: DesktopNavigationEntry | undefined) {
    if (!entry) return;
    closeWorkspace();
    desktop.restoreNavigation(entry);
    restoreWorkspace = undefined;
    agentSettingsHost = entry.agentSettingsHost ?? "local";
    returnToDraft = entry.returnToDraft ?? false;
    archiveHostId = entry.archiveHostId ?? "local";
    projectHostId = entry.projectHostId;
    activeSplitNavigation = entry.split;
    splitNavigationRequest = entry.split
      ? { location: entry.split, token: ++splitNavigationRequestToken }
      : undefined;
    if (entry.remote && federation) {
      const { hostId, workspacePath, conversationId } = entry.remote;
      void openWorkspace(hostId, { workspacePath, conversationId }, true).catch((error) => {
        desktop.workspaceTargetError = extractErrorMessage(
          error,
          "Could not open the remote conversation.",
        );
      });
      return;
    }
  }

  function handleNavigateBack(event: Event) {
    if (!desktop.isDesktop) return;
    const entry = desktopNavigationHistory.back();
    syncDesktopNavigationAvailability();
    applyDesktopNavigation(entry);
    event.preventDefault();
  }

  function handleNavigateForward(event: Event) {
    if (!desktop.isDesktop) return;
    const entry = desktopNavigationHistory.forward();
    syncDesktopNavigationAvailability();
    applyDesktopNavigation(entry);
    event.preventDefault();
  }

  function closeDesktopSplitsEntryTerminals(entry: DesktopSplitsEntry) {
    for (const terminalId of terminalIdsForDesktopSplitsEntry(entry)) {
      void assistantTerminals.deleteTab(terminalId).catch((error) => {
        console.debug("Unable to delete cached assistant terminal", error);
      });
    }
  }

  function handleDesktopNewTabAvailabilityChange(next: DesktopNewTabAvailability) {
    if (desktopNewTabAvailabilityEquals(desktopNewTabAvailability, next)) return;
    desktopNewTabAvailability = next;
  }

  function desktopNewTabAvailabilityEquals(
    left: DesktopNewTabAvailability,
    right: DesktopNewTabAvailability,
  ): boolean {
    for (const kind of [
      "chat",
      "terminal",
      "files",
      "diff",
      "review",
      "github",
      "changes",
    ] as const) {
      const leftState = left[kind];
      const rightState = right[kind];
      if (leftState?.disabled !== rightState?.disabled) return false;
      if (leftState?.disabledReason !== rightState?.disabledReason) return false;
    }
    return true;
  }

  $effect(() => {
    window.addEventListener(DESKTOP_CONFIRM_WINDOW_CLOSE_EVENT, handleDesktopConfirmWindowClose);
    window.addEventListener(DESKTOP_NEW_CONVERSATION_EVENT, handleNewConversationEvent);
    window.addEventListener(DESKTOP_NEW_PROJECT_EVENT, handleNewProjectEvent);
    window.addEventListener(DESKTOP_OPEN_HOSTS_EVENT, handleOpenHostsEvent);
    window.addEventListener(DESKTOP_OPEN_IN_IDE_EVENT, handleOpenInIdeEvent);
    window.addEventListener(DESKTOP_TOGGLE_LEFT_SIDEBAR_EVENT, handleToggleLeftSidebarEvent);
    window.addEventListener(DESKTOP_TOGGLE_RIGHT_SIDEBAR_EVENT, handleToggleRightSidebarEvent);
    window.addEventListener(DESKTOP_TOGGLE_BOTTOM_PANEL_EVENT, handleToggleBottomPanelEvent);
    window.addEventListener(DESKTOP_NAVIGATE_BACK_EVENT, handleNavigateBack);
    window.addEventListener(DESKTOP_NAVIGATE_FORWARD_EVENT, handleNavigateForward);

    return () => {
      window.removeEventListener(
        DESKTOP_CONFIRM_WINDOW_CLOSE_EVENT,
        handleDesktopConfirmWindowClose,
      );
      window.removeEventListener(DESKTOP_NEW_CONVERSATION_EVENT, handleNewConversationEvent);
      window.removeEventListener(DESKTOP_NEW_PROJECT_EVENT, handleNewProjectEvent);
      window.removeEventListener(DESKTOP_OPEN_HOSTS_EVENT, handleOpenHostsEvent);
      window.removeEventListener(DESKTOP_OPEN_IN_IDE_EVENT, handleOpenInIdeEvent);
      window.removeEventListener(DESKTOP_TOGGLE_LEFT_SIDEBAR_EVENT, handleToggleLeftSidebarEvent);
      window.removeEventListener(DESKTOP_TOGGLE_RIGHT_SIDEBAR_EVENT, handleToggleRightSidebarEvent);
      window.removeEventListener(DESKTOP_TOGGLE_BOTTOM_PANEL_EVENT, handleToggleBottomPanelEvent);
      window.removeEventListener(DESKTOP_NAVIGATE_BACK_EVENT, handleNavigateBack);
      window.removeEventListener(DESKTOP_NAVIGATE_FORWARD_EVENT, handleNavigateForward);
    };
  });

  function handleDesktopConfirmWindowClose(event: Event) {
    if (!desktop.isDesktop) return;
    (event as CustomEvent<DesktopConfirmWindowCloseDetail>).detail.confirm(
      confirmFileEdits(),
      (appExit) => releaseFileEditors(undefined, appExit),
    );
  }

  function fileEditSessions(hostId?: string, remoteOnly = false) {
    const targets =
      hostId !== undefined
        ? [caches.get(hostId)]
        : remoteOnly
          ? [...caches.values()]
          : [desktopSplitsCache, ...caches.values()];
    return targets.flatMap(
      (cache) =>
        cache?.keys().flatMap((key) => [...(cache.get(key)?.fileEdits?.values() ?? [])]) ?? [],
    );
  }

  async function confirmFileEdits(hostId?: string): Promise<boolean> {
    for (const edit of fileEditSessions(hostId)) {
      if ((edit.draft || edit.pendingSave || edit.neovimID) && !(await edit.confirmClose?.())) {
        return false;
      }
    }
    return true;
  }

  async function releaseFileEditors(hostId?: string, appExit = false) {
    // App shutdown stops the local helper (already stopped during updates).
    // Only remote helpers outlive the application.
    await Promise.allSettled(
      fileEditSessions(hostId, appExit).map(async (edit) => {
        edit.closingWindow = true;
        try {
          await edit.pendingBackend?.catch(() => {});
          await edit.closeBackend?.();
        } finally {
          // Forget can fail and leave these sessions mounted.
          if (hostId !== undefined) delete edit.closingWindow;
        }
      }),
    );
  }

  function handleNewConversationEvent(event: Event) {
    if (!desktop.isDesktop) return;
    void newWorkspaceConversation();
    event.preventDefault();
  }

  function handleNewProjectEvent(event: Event) {
    if (!desktop.isDesktop) return;
    void desktop.handleAddProject();
    event.preventDefault();
  }

  // File > Open Remote Server… shows the Hosts page.
  function handleOpenHostsEvent(event: Event) {
    if (!desktop.isDesktop || !remoteHosts) return;
    desktop.showHosts();
    event.preventDefault();
  }

  function handleOpenInIdeEvent(event: Event) {
    if (!desktop.isDesktop) return;
    desktop.visibleWorkspace.handleOpenInIde();
    event.preventDefault();
  }

  function handleToggleLeftSidebarEvent(event: Event) {
    if (!desktop.isDesktop) return;
    desktop.toggleLeftPanel();
    event.preventDefault();
  }

  function handleToggleRightSidebarEvent(event: Event) {
    if (!desktop.isDesktop) return;
    desktop.toggleDesktopRightSidebarVisible();
    event.preventDefault();
  }

  function handleToggleBottomPanelEvent(event: Event) {
    if (!desktop.isDesktop) return;
    desktop.toggleDesktopBottomPanelVisible();
    event.preventDefault();
  }

  onDestroy(() => desktopSplitsCache.disposeAll());

  // "connectors" is intentionally not a settings view: it renders as its own
  // destination (AcpConnectorsView), not inside the settings frame/nav.
  function isSettingsView(view: string): boolean {
    return (
      view === "settings" ||
      view === "shortcuts" ||
      view === "voice" ||
      view === "github" ||
      view === "agents" ||
      view === "archived" ||
      view === "remote"
    );
  }

  function isSettingsSidebarView(view: string): boolean {
    return isSettingsView(view) || view === "project-settings";
  }

  function activeSettingsSection(view: string, isDesktop: boolean): DesktopSettingsSection {
    if (
      view === "shortcuts" ||
      view === "voice" ||
      view === "connectors" ||
      view === "github" ||
      view === "agents" ||
      view === "archived" ||
      view === "remote"
    ) {
      return view;
    }
    // Fall back to a section the host actually renders: the IDE section list
    // (IDE_SETTINGS_SECTIONS) has no "preferences", so it would come up empty.
    return isDesktop ? "preferences" : "connectors";
  }

  function showSettingsSection(section: DesktopSettingsSection) {
    if (section === "preferences") {
      desktop.showSettings();
    } else {
      desktop.showSettingsSection(section);
    }
  }

  // Coalesce resize-drag mousemoves to one geometry update per frame. On
  // high-refresh displays, mousemove can fire more often than frames render;
  // applying every event forces redundant layout work mid-drag.
  let pendingResizeMoveEvent: MouseEvent | undefined;
  let resizeMoveFrame: number | undefined;

  function handleResizeMouseMove(event: MouseEvent) {
    // Only queue while a resize drag is active. Besides skipping rAF work on
    // ordinary mouse motion, this keeps a mousemove that landed just before
    // the resize mousedown from being replayed into the fresh drag (the move
    // handlers check their resizing flags at rAF time, not enqueue time).
    if (
      !desktop.desktopSidebarResizing &&
      !desktop.desktopRightSidebarResizing &&
      !desktop.desktopBottomPanelResizing
    ) {
      return;
    }
    pendingResizeMoveEvent = event;
    resizeMoveFrame ??= requestAnimationFrame(applyPendingResizeMove);
  }

  function applyPendingResizeMove() {
    resizeMoveFrame = undefined;
    const event = pendingResizeMoveEvent;
    pendingResizeMoveEvent = undefined;
    if (!event) return;
    desktop.moveDesktopSidebarResize(event);
    desktop.moveDesktopRightSidebarResize(event);
    desktop.moveDesktopBottomPanelResize(event);
  }

  function handleResizeMouseUp() {
    if (resizeMoveFrame !== undefined) {
      cancelAnimationFrame(resizeMoveFrame);
      resizeMoveFrame = undefined;
    }
    // Apply the final position before ending the gesture so the release
    // point is never dropped.
    const event = pendingResizeMoveEvent;
    pendingResizeMoveEvent = undefined;
    if (event) {
      desktop.moveDesktopSidebarResize(event);
      desktop.moveDesktopRightSidebarResize(event);
      desktop.moveDesktopBottomPanelResize(event);
    }
    desktop.stopDesktopSidebarResize();
    desktop.stopDesktopRightSidebarResize();
    desktop.stopDesktopBottomPanelResize();
  }

  onDestroy(() => {
    if (resizeMoveFrame !== undefined) {
      cancelAnimationFrame(resizeMoveFrame);
    }
  });
</script>

<svelte:window onmousemove={handleResizeMouseMove} onmouseup={handleResizeMouseUp} />

<RuntimeProviders runtime={core}>
  <!--
    NOTE: the `desktop.isDesktop` (assistantHost === "desktop") branches below are surprising in a
    file named DesktopPanel. This panel is meant for Desktop only, but the Visual Studio extension
    (not VS Code) currently mounts it too — it has no panel-based experience yet. These non-desktop
    branches (chrome and settings sections) are temporary and should be removed once VS gets
    dedicated panels.
  -->
  <!-- On non-desktop (VS) hosts, connectors renders inside the settings frame
       (it is still an IDE settings section); on desktop it is its own
       destination, handled below. -->
  {#if (isSettingsView(desktop.view) || desktop.view === "connectors") && !desktop.isDesktop}
    <div class="h-screen min-w-0 bg-psx-panel">
      <DesktopSettingsView
        section={activeSettingsSection(desktop.view, desktop.isDesktop)}
        availableSections={desktop.isDesktop ? DESKTOP_SETTINGS_SECTIONS : IDE_SETTINGS_SECTIONS}
        onSectionChange={showSettingsSection}
        onDone={desktop.showChat}
      />
    </div>
  {:else}
    <!-- `desktop-app-surface` is a styling hook: on macOS the desktop app clears this
         background (app.css, `.platform-macos`) so native window vibrancy shows through
         the sidebar band; elsewhere `bg-psx-panel` keeps it opaque. -->
    <div
      class={["flex h-screen min-w-0", desktop.isDesktop ? "desktop-app-surface bg-psx-panel" : ""]}
    >
      <!-- VS borrows this panel: desktop sidebar chrome vs the IDE sidebar (temporary; see note above) -->
      {#if desktop.isDesktop}
        <DesktopSideBar
          bind:this={desktopSidebar}
          collapsed={desktop.sidebarCollapsed}
          currentView={desktop.view}
          width={desktop.desktopSidebarWidth}
          minWidth={desktop.DESKTOP_SIDEBAR_MIN_WIDTH}
          maxWidth={desktop.DESKTOP_SIDEBAR_MAX_WIDTH}
          resizing={desktop.desktopSidebarResizing}
          collapseDisabled={isSettingsSidebarView(desktop.view)}
          showCollapsedActions={desktop.view === "agents" ||
            desktop.view === "settings" ||
            desktop.view === "shortcuts" ||
            desktop.view === "voice" ||
            desktop.view === "connectors" ||
            desktop.view === "hosts" ||
            desktop.view === "github" ||
            desktop.view === "archived" ||
            desktop.view === "remote" ||
            desktop.view === "chat" ||
            desktop.view === "project-settings" ||
            desktop.isBlockingSessionLoading}
          onCollapsedChange={desktop.setSidebarCollapsed}
          onResizeStart={desktop.startDesktopSidebarResize}
          onWidthChange={desktop.setDesktopSidebarWidth}
          onNewConversation={(cwd) =>
            cwd ? desktop.handleNewConversation(cwd) : newWorkspaceConversation()}
          onNewChat={newChat}
          onWorkspaceCreation={beginWorkspaceCreation}
          onSelectWorkspace={selectWorkspace}
          onCloseConversationForRemoval={closeConversationForRemoval}
          federation={federation && {
            projects: federation.projects,
            model: federation,
            onAddHost: openAddHost,
            chooseWorkspace: (workspace, hostId) =>
              hostId ? chooseTarget({ hostId, workspace }) : chooseWorkspace(workspace),
            createWorktree,
            showProjectSettings: (hostId, path) => {
              desktop.showProjectSettings(path);
              projectHostId = hostId;
            },
            activeRemote: remoteSelection,
            fileHostId: visibleHost ?? draft?.target.hostId,
            fileCwd:
              visibleHost && (!draft || draft.target.workspace?.host.id === visibleHost)
                ? desktop.visibleWorkspace.terminalWorktreePath
                : undefined,
            openConversation: openRemoteConversation,
          }}
          onShowSettings={desktop.showSettings}
          onShowShortcuts={desktop.showShortcuts}
          onShowVoice={desktop.showVoice}
          onShowConnectors={desktop.showConnectors}
          onShowHosts={remoteHosts ? desktop.showHosts : undefined}
          onShowGithub={desktop.showGithub}
          onShowAgents={() => showAgentsForHost()}
          onShowArchived={desktop.showArchived}
          onShowRemote={desktop.showRemote}
          onShowProjectSettings={(path) => {
            projectHostId = undefined;
            desktop.showProjectSettings(path);
          }}
          onShowChat={desktop.showChat}
          {newConversationSelected}
          activeWorkspace={sidebarWorkspace}
          activeConversationId={remoteSelection ? null : desktop.activeConversationId}
          activeSession={desktop.activeSession}
          newTabAvailability={desktopNewTabAvailability}
          onActiveConversationIdChange={(id) => {
            restoreWorkspace = undefined;
            if (id) desktop.conversationFocusToken++;
            return desktop.handleActiveConversationIdChange(id);
          }}
        />
      {:else if !desktop.isDesktop}
        <IDESideBar
          collapsed={desktop.sidebarCollapsed}
          showCollapsedActions={desktop.isBlockingSessionLoading}
          currentWorkspaceFolders={desktop.currentACPWorkspaceFolders}
          onCollapsedChange={desktop.setSidebarCollapsed}
          onNewConversation={() => desktop.handleNewConversation()}
          onShowAgents={() => showAgentsForHost()}
          onShowChat={desktop.showChat}
          activeConversationId={desktop.activeConversationId}
          activeSession={desktop.activeSession}
          onActiveConversationIdChange={desktop.handleActiveConversationIdChange}
        />
      {/if}

      {#snippet settings(view: DesktopRuntime)}
        <DesktopSettingsView
          desktopFrame
          archiveHost={federation && {
            federation,
            hostId: visibleArchiveHost,
            onAddHost: openAddHost,
            onChange: (id) => {
              archiveHostId = id;
              scheduleDesktopNavigationRecord();
            },
          }}
          section={activeSettingsSection(desktop.view, desktop.isDesktop)}
          availableSections={DESKTOP_SETTINGS_SECTIONS}
          onSectionChange={showSettingsSection}
          onShowChat={desktop.showChat}
          activeConversationId={view.activeConversationId}
          onActiveConversationIdChange={view.handleActiveConversationIdChange}
        />
      {/snippet}
      {#snippet workspace(view: DesktopRuntime, cache: DesktopSplitsCache)}
        <AcpDesktopSplitsPane
          bind:this={workspacePane}
          layoutKey={view.workspaceLayoutKey}
          workspaceActions={(id, path) => desktopSidebar?.workspaceActions(id, path)}
          splitsCache={cache}
          terminalWorktreePath={view.terminalWorktreePath}
          sidebarCollapsed={desktop.sidebarCollapsed}
          desktopSidebarWidth={desktop.desktopSidebarWidth}
          rightSidebarVisible={desktop.desktopRightSidebarVisible}
          rightSidebarWidth={desktop.desktopRightSidebarWidth}
          rightSidebarMinWidth={desktop.DESKTOP_RIGHT_SIDEBAR_MIN_WIDTH}
          rightSidebarMaxWidth={desktop.DESKTOP_RIGHT_SIDEBAR_MAX_WIDTH}
          rightSidebarResizing={desktop.desktopRightSidebarResizing}
          bottomPanelVisible={desktop.desktopBottomPanelVisible}
          bottomPanelHeight={desktop.desktopBottomPanelHeight}
          bottomPanelMinHeight={desktop.DESKTOP_BOTTOM_PANEL_MIN_HEIGHT}
          bottomPanelMaxHeight={desktop.DESKTOP_BOTTOM_PANEL_MAX_HEIGHT}
          bottomPanelResizing={desktop.desktopBottomPanelResizing}
          {desktopFileViewerPanel}
          activeConversationId={view.activeConversationId}
          conversationFocusToken={view.conversationFocusToken}
          restoreWorkspace={restoreWorkspace === view.workspaceLayoutKey}
          onNewWorkspaceDraft={() => {
            restoreWorkspace = undefined;
            if (view !== desktop && draft) return chooseTarget(draft.target);
            return view.newWorkspaceDraft();
          }}
          onActiveConversationIdChange={(id) => {
            restoreWorkspace = undefined;
            if (view !== desktop && draft && id && id !== draft.id) {
              void openWorkspace(draft.target.hostId, {
                workspacePath: view.workspacePath,
                conversationId: id,
              }).catch((error) => {
                desktop.workspaceTargetError = extractErrorMessage(
                  error,
                  "Could not open conversation.",
                );
              });
              return;
            }
            return view.handleActiveConversationIdChange(id);
          }}
          onNewTabAvailabilityChange={handleDesktopNewTabAvailabilityChange}
          navigationRequest={splitNavigationRequest}
          onNavigationChange={handleSplitNavigationChange}
          onExpandSidebar={desktop.expandSidebar}
          onRightSidebarVisibleChange={desktop.setDesktopRightSidebarVisible}
          onRightSidebarResizeStart={desktop.startDesktopRightSidebarResize}
          onRightSidebarWidthChange={desktop.setDesktopRightSidebarWidth}
          onBottomPanelVisibleChange={desktop.setDesktopBottomPanelVisible}
          onBottomPanelResizeStart={desktop.startDesktopBottomPanelResize}
          onBottomPanelHeightChange={desktop.setDesktopBottomPanelHeight}
          onNewConversation={newWorkspaceConversation}
          pickerDraftTargets={federation?.draftTargets}
          workspaceComposer={(view === desktop || draft) && federation
            ? {
                federation,
                onAddHost: openAddHost,
                submitLocal: desktop.submitWorkspacePrompt,
              }
            : undefined}
          onAddProject={view.handleAddProject}
          onShowAgentSettings={(id) => showAgentsForHost(id ?? visibleHost, true)}
        >
          {#snippet promptBanners()}
            <AssistantConfigErrorBanner />
            <ACPAgentUpdateBanner />
          {/snippet}
        </AcpDesktopSplitsPane>
      {/snippet}

      {#if federation}
        {@const model = federation}
        {#each mountedHosts as id (id)}
          <HostProvider
            hostId={id}
            reconnect
            onStoreChanged={async (retry) => {
              // The old transport is gone. Only the mirrored buffers are recoverable.
              for (const edit of fileEditSessions(id)) {
                edit.expired = true;
                delete edit.neovimID;
                delete edit.closeBackend;
                edit.detachEditor?.();
              }
              if (!(await confirmFileEdits(id))) {
                pendingReconnects.set(id, retry);
                desktop.workspaceTargetError =
                  "The remote store changed. Resolve unsaved files and retry the connection in Hosts.";
                return false;
              }
              // The old target can include a first prompt. Never replay it
              // against a replacement conversation store.
              if (request?.hostId === id) closeWorkspace();
              void model.refreshCatalog(id, { force: true });
              return true;
            }}
            onConnect={(connection) => {
              connectionErrors.delete(id);
              // Only the authenticated attach can replace a pinned store after a cold start.
              if (model.catalogs.some((c) => c.host.id === id && c.status === "storeChanged")) {
                void model.refreshCatalog(id, { force: true });
              }
              if (connection.dropFiles) dropRemoteFiles.set(id, connection.dropFiles);
              return () => {
                pendingReconnects.delete(id);
                dropRemoteFiles.delete(id);
                connectionErrors.delete(id);
              };
            }}
            onError={(error) => connectionErrors.set(id, error.message)}
          >
            <HostedChat
              shell={desktop}
              {model}
              {caches}
              {views}
              ready={desktop.view === "chat" && visibleHost === id}
              target={request?.hostId === id ? request.target : undefined}
              draft={draft?.target.hostId === id ? draft : undefined}
              onDraftReady={(value) => {
                if (value) preparedDrafts.set(id, value);
                else preparedDrafts.delete(id);
              }}
              onNavigate={(conversationId, path) => hostedNavigation(id, conversationId, path)}
            >
              {#snippet children(view, cache)}{@render workspace(view, cache)}{/snippet}
            </HostedChat>
            {#if visibleArchiveHost === id && views.get(id)}
              {@render settings(views.get(id)!)}
            {/if}
          </HostProvider>
        {/each}
      {/if}
      {#if desktop.isDesktop && desktop.view === "agents" && federation}
        <HostedAgentSettings
          {federation}
          hostId={agentSettingsHost}
          onAddHost={openAddHost}
          onHostChange={(id) => showAgentsForHost(id, returnToDraft)}
          onReturnToDraft={returnToDraft ? desktop.showChat : undefined}
        />
      {:else if desktop.isDesktop && isSettingsView(desktop.view)}
        {#if visibleArchiveHost === "local"}
          {@render settings(desktop)}
        {/if}
      {:else if desktop.view === "connectors" && desktop.isDesktop}
        <AcpConnectorsView
          desktopFrame
          sidebarCollapsed={desktop.sidebarCollapsed}
          onDone={desktop.showChat}
        />
      {:else if desktop.view === "hosts" && desktop.isDesktop && remoteHosts}
        <AcpHostsView
          bind:this={hostsView}
          api={remoteHosts}
          catalogs={federation?.catalogs}
          {pendingReconnects}
          onRetryConnection={(id) => {
            const retry = pendingReconnects.get(id);
            if (retry) retry();
            else void federation?.refreshCatalog(id, { force: true });
          }}
          sidebarCollapsed={desktop.sidebarCollapsed}
          confirmForget={async (id) => {
            if (!(await confirmFileEdits(id))) return false;
            // Forgetting retires the session needed to close the remote backends.
            await releaseFileEditors(id);
            return true;
          }}
          onProfilesChange={federation?.profilesChanged}
        />
      {:else if desktop.view === "project-settings" && desktop.isDesktop}
        <DesktopProjectSettingsView
          {projectHostId}
          projectPath={desktop.projectSettingsPath}
          federatedProjects={federation?.projects}
        />
      {:else if desktop.view === "project-settings" && desktop.projectSettingsPath}
        <div class="min-w-0 flex-1">
          <ProjectSettingsView
            projectPath={desktop.projectSettingsPath}
            projectName={desktop.projectSettingsProject?.name}
            centerHeader={desktop.sidebarCollapsed}
            sidebarWidth={desktop.desktopSidebarWidth}
            onDone={desktop.showChat}
            desktopFrame={desktop.isDesktop}
          />
        </div>
      {:else if workspaceCreation}
        {#key workspaceCreation.id}
          <!-- The destination has no path yet. Keep its tab out of saved workspace layouts. -->
          {@const creationCache = new DesktopSplitsCache()}
          {@const creation = untrack(() => workspaceCreation!)}
          <AcpDesktopSplitsPane
            workspaceCreation={creation}
            layoutKey={creation.id}
            splitsCache={creationCache}
            terminalWorktreePath=""
            sidebarCollapsed={desktop.sidebarCollapsed}
            desktopSidebarWidth={desktop.desktopSidebarWidth}
            onExpandSidebar={desktop.expandSidebar}
            onNewConversation={newWorkspaceConversation}
            onAddProject={desktop.handleAddProject}
            onShowAgentSettings={(id) => showAgentsForHost(id, true)}
          />
        {/key}
      {:else if desktop.isDesktop}
        {#if !visibleHost}
          {@render workspace(desktop, desktopSplitsCache)}
        {/if}
      {:else}
        <AcpChatPane
          chrome={{
            sidebar: {
              collapsed: desktop.sidebarCollapsed,
              width: desktop.desktopSidebarWidth,
              onExpand: desktop.expandSidebar,
            },
          }}
          activeConversationId={desktop.activeConversationId}
          onActiveConversationIdChange={desktop.handleActiveConversationIdChange}
          onNewConversation={desktop.handleNewConversation}
          onAddProject={desktop.handleAddProject}
          onShowAgentSettings={(id) => showAgentsForHost(id, true)}
        >
          {#snippet promptBanners()}
            <AssistantConfigErrorBanner />
            <ACPAgentUpdateBanner />
          {/snippet}
        </AcpChatPane>
      {/if}
    </div>
  {/if}
</RuntimeProviders>

{#if desktop.workspaceTargetError}
  <div
    class="fixed inset-x-4 bottom-4 z-50 mx-auto flex max-w-xl items-start gap-3 rounded-lg border border-psx-error-foreground/30 bg-psx-panel p-3 shadow-lg"
  >
    <div role="alert" class="min-w-0 flex-1 text-xs break-words">
      <p class="font-medium text-psx-error-foreground">Couldn’t open the remote target</p>
      <p>{desktop.workspaceTargetError}</p>
      <p>Try opening it again from the main window’s project list.</p>
    </div>
    <Button appearance="ghost" size="small" onclick={() => (desktop.workspaceTargetError = null)}>
      Dismiss
    </Button>
  </div>
{/if}

<style lang="postcss">
  :global(body.desktop-sidebar-resizing),
  :global(body.desktop-right-sidebar-resizing) {
    cursor: col-resize !important;
    user-select: none;
  }

  :global(body.desktop-sidebar-resizing *),
  :global(body.desktop-right-sidebar-resizing *) {
    cursor: col-resize !important;
  }

  :global(body.desktop-bottom-panel-resizing) {
    cursor: row-resize !important;
    user-select: none;
  }

  :global(body.desktop-bottom-panel-resizing *) {
    cursor: row-resize !important;
  }
</style>
