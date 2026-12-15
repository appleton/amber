<script lang="ts">
  import {
    AcpChatPane,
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
    DesktopSplitsCache,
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
    extractErrorMessage,
  } from "@camber/features/acp";
  import { onDestroy, onMount, tick, untrack, type Component } from "svelte";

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
  let dropRemoteFiles: (() => void) | undefined;
  let remoteReady = $state(false);
  let remoteActive = $state(false);
  let remoteSelection = $state<DesktopNavigationEntry["remote"]>();
  function closeWorkspace() {
    request?.cancel();
    request = undefined;
    dropRemoteFiles = undefined;
    remoteReady = false;
    remoteActive = false;
    remoteSelection = undefined;
  }
  onDestroy(closeWorkspace);
  const core = new CoreRuntime({ target: "desktop", ...runtimeProps });
  core.initialize();
  $effect(() =>
    onConversationActivityChange?.(core.acpRepo.hasActiveConversations || remoteActive),
  );
  const desktop = new DesktopRuntime(core, {
    tauriDragDropSubscriber:
      tauriDragDropSubscriber &&
      ((callbacks) =>
        tauriDragDropSubscriber!({
          ...callbacks,
          onDrop(paths) {
            if (remoteReady) dropRemoteFiles?.();
            else callbacks.onDrop(paths);
          },
        })),
    onNavigationChange: () => {
      closeWorkspace();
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
  $effect(() => federation?.start());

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

  async function chooseWorkspace(workspace: HostedWorkspace) {
    if (!federation) return;
    const id = newConversationID();
    federation.draftTargets.set(id, { hostId: workspace.host.id, workspace });
    if (
      workspace.host.id !== "local" &&
      !core.acpRepo.agents.agentServerNames.length &&
      (core.acpAgentServers.state.status === "success" ||
        core.acpAgentServers.state.status === "failure")
    ) {
      federation.unboundDraftId = id;
      desktop.showChat();
      desktop.handleActiveConversationIdChange(null);
      return;
    }
    if (!(await desktop.createHostedDraft(id))) federation.draftTargets.delete(id);
  }

  async function newWorkspaceConversation(cwd?: string) {
    const current = remoteSelection;
    if (current) {
      const workspace = federation?.projects
        .flatMap((project) => project.workspaces)
        .find(
          ({ host, project }) =>
            host.id === current.hostId && project.path === (cwd ?? current.workspacePath),
        );
      if (workspace) return chooseWorkspace(workspace);
    }
    return desktop.handleNewConversation(current ? undefined : cwd);
  }

  async function openRemoteConversation(workspace: HostedWorkspace, conversationId: string) {
    await federation?.api.open(workspace.host.id, {
      workspacePath: workspace.project.path,
      conversationId,
    });
  }

  function openWorkspace(hostId: string, target: RemoteWorkspaceTarget): Promise<void> {
    if (!connectHost || !target.conversationId)
      return Promise.reject(new Error("The workspace is unavailable."));
    desktop.showChat();
    closeWorkspace();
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
  onDestroy(installPinchZoomBlocker());

  function currentDesktopNavigationEntry(): DesktopNavigationEntry {
    const split =
      desktop.view === "chat" && activeSplitNavigation?.layoutKey === desktop.desktopChatLayoutKey
        ? activeSplitNavigation
        : undefined;
    return {
      view: desktop.view,
      projectSettingsPath: desktop.projectSettingsPath,
      conversationId: desktop.activeConversationId,
      split: remoteSelection ? undefined : split,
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
    agentSettingsHost = entry.agentSettingsHost ?? "local";
    returnToDraft = entry.returnToDraft ?? false;
    if (entry.remote && federation) {
      const { hostId, workspacePath, conversationId } = entry.remote;
      void federation.api.open(hostId, { workspacePath, conversationId }).catch((error) => {
        desktop.workspaceTargetError = extractErrorMessage(
          error,
          "Could not open the remote conversation.",
        );
      });
      return;
    }
    activeSplitNavigation = entry.split;
    splitNavigationRequest = entry.split
      ? { location: entry.split, token: ++splitNavigationRequestToken }
      : undefined;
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
      "terminal",
      "files",
      "diff",
      "review",
      "trajectory",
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
      releaseFileEditors,
    );
  }

  function fileEditSessions() {
    return desktopSplitsCache
      .keys()
      .flatMap((key) => [...(desktopSplitsCache.get(key)?.fileEdits?.values() ?? [])]);
  }

  async function confirmFileEdits(): Promise<boolean> {
    for (const edit of fileEditSessions()) {
      if ((edit.draft || edit.pendingSave || edit.neovimID) && !(await edit.confirmClose?.())) {
        return false;
      }
    }
    return true;
  }

  async function releaseFileEditors() {
    await Promise.allSettled(
      fileEditSessions().map(async (edit) => {
        edit.closingWindow = true;
        await edit.pendingBackend?.catch(() => {});
        await edit.closeBackend?.();
      }),
    );
  }

  function handleNewConversationEvent(event: Event) {
    if (!desktop.isDesktop) return;
    void desktop.handleNewConversation();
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
          currentWorkspaceFolders={desktop.currentACPWorkspaceFolders}
          onCollapsedChange={desktop.setSidebarCollapsed}
          onResizeStart={desktop.startDesktopSidebarResize}
          onWidthChange={desktop.setDesktopSidebarWidth}
          onNewConversation={desktop.handleNewConversation}
          onNewChat={desktop.handleNewChat}
          federation={federation && {
            projects: federation.projects,
            model: federation,
            chooseWorkspace,
            activeRemote: remoteSelection,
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
          onShowProjectSettings={desktop.showProjectSettings}
          onShowChat={desktop.showChat}
          activeConversationId={remoteSelection ? null : desktop.activeConversationId}
          activeSession={desktop.activeSession}
          newTabAvailability={desktopNewTabAvailability}
          onActiveConversationIdChange={desktop.handleActiveConversationIdChange}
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

      {#if desktop.isDesktop && desktop.view === "agents" && federation}
        <HostedAgentSettings
          {federation}
          hostId={agentSettingsHost}
          onAddHost={openAddHost}
          onHostChange={(id) => showAgentsForHost(id, returnToDraft)}
          onReturnToDraft={returnToDraft ? desktop.showChat : undefined}
        />
      {:else if desktop.isDesktop && isSettingsView(desktop.view)}
        <DesktopSettingsView
          desktopFrame
          section={activeSettingsSection(desktop.view, desktop.isDesktop)}
          availableSections={DESKTOP_SETTINGS_SECTIONS}
          onSectionChange={showSettingsSection}
          onShowChat={desktop.showChat}
          activeConversationId={desktop.activeConversationId}
          onActiveConversationIdChange={desktop.handleActiveConversationIdChange}
        />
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
          onRetryConnection={(id) => federation?.refreshCatalog(id, { force: true })}
          sidebarCollapsed={desktop.sidebarCollapsed}
          onProfilesChange={federation?.profilesChanged}
        />
      {:else if desktop.view === "project-settings" && desktop.isDesktop}
        <DesktopProjectSettingsView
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
      {:else if desktop.isDesktop}
        {#snippet workspace(view: DesktopRuntime, cache: DesktopSplitsCache)}
          <AcpDesktopSplitsPane
            layoutKey={view.desktopChatLayoutKey}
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
            onActiveConversationIdChange={view.handleActiveConversationIdChange}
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
            workspaceComposer={view === desktop && federation
              ? {
                  federation,
                  onAddHost: openAddHost,
                  submitLocal: desktop.submitWorkspacePrompt,
                }
              : undefined}
            onAddProject={view.handleAddProject}
            onShowAgentSettings={(id) => showAgentsForHost(id ?? remoteSelection?.hostId, true)}
          >
            {#snippet promptBanners()}
              <AssistantConfigErrorBanner />
              <ACPAgentUpdateBanner />
            {/snippet}
          </AcpDesktopSplitsPane>
        {/snippet}
        {#if !remoteReady}
          {@render workspace(desktop, desktopSplitsCache)}
        {/if}
        {#if request}
          {@const current = request}
          {#key current}
            <HostProvider
              hostId={current.hostId}
              onConnect={(connection) => {
                dropRemoteFiles = connection.dropFiles;
              }}
              onError={(error) => void current.target.acknowledge?.(error.message)}
            >
              <HostedChat
                shell={desktop}
                target={current.target}
                ready={remoteReady}
                onActivity={(active) => (remoteActive = active)}
              >
                {#snippet children(view, cache)}{@render workspace(view, cache)}{/snippet}
              </HostedChat>
            </HostProvider>
          {/key}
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
