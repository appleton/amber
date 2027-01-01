<script lang="ts">
  import { getPaneContext } from "./PaneProvider.svelte";
  import type { FederatedComposer } from "../hosts/FederatedWorkspaces.svelte";
  import { resolveSessionCwd } from "../../hostAdapter";
  import { toolActivityFrom } from "../SessionEventsState.svelte";
  import AnnotationPopover from "./annotations/AnnotationPopover.svelte";
  import { createAnnotations } from "./annotations/createAnnotations.svelte";
  import Prompt from "./Prompt.svelte";
  import { getACPContext } from "../../features/SessionRepository.svelte";
  import { setACPChatSessionScope } from "../../features/ChatSessionScope.svelte";
  import { getACPAgentServersRepo } from "../../features/AgentServersRepository.svelte";
  import { getACPConversationRepo } from "../../features/ConversationRepository.svelte";
  import { getACPProjectRepo } from "../../features/ProjectRepository.svelte";
  import { refreshACPNavState } from "../../features/refreshACPNavState";
  import { getCurrentAssistantTerminalRepo } from "../../features/AssistantTerminalRepository.svelte";
  import type { ChatPaneChrome } from "./chatPaneChrome";
  import {
    getACPSetupScriptOutputRepo,
    type AcpSetupScriptOutput,
  } from "../../features/SetupScriptOutputRepository.svelte";
  import { isWindowsOperatingSystem } from "../../prompt/menus/files/pathRewrites";
  import SessionPlan from "../events/SessionPlan.svelte";
  import SessionEventsRenderer from "../SessionEventsRenderer.svelte";
  import {
    restoreViewport,
    matchesViewport,
    captureViewport,
    snapshotViewport,
    readViewport,
    paintViewport,
    type ViewportPreview,
  } from "../../owned/viewportPreview";
  import { ScrollManager } from "./ScrollManager";
  import { OVERSCAN_PX } from "./threadVirtualization";
  import { cubicInOut } from "svelte/easing";
  import { slide } from "svelte/transition";
  import { Boundary } from "@camber/components/boundary";
  import { Spinner } from "@camber/components/spinner";
  import ChatEmptyState from "./ChatEmptyState.svelte";
  import { onDestroy, onMount, tick, untrack, type Snippet } from "svelte";
  import { getKeybindingService } from "../../../keybindings";
  import AcpAuthRequiredPanel from "../AuthRequiredPanel.svelte";
  import { getACPAgentRegistryRepo } from "../../features/AgentRegistryRepository.svelte";
  import { getWorkspaceActions } from "../hosts/workspaceActions.svelte";
  import type { WorkspaceCreation } from "../hosts/WorkspaceCreation.svelte";
  import WorkspaceTransferStatus from "../hosts/WorkspaceTransferStatus.svelte";
  import CheckoutDestination from "../hosts/CheckoutDestination.svelte";
  import FederatedConversationPickers from "../hosts/FederatedConversationPickers.svelte";
  import { isRecord } from "../../owned/wire";
  import RemoteSignInPane from "../hosts/RemoteSignInPane.svelte";
  import RemoteComposerAgentPicker from "../hosts/RemoteComposerAgentPicker.svelte";
  import { selectedRemoteAgent } from "../hosts/RemoteComposerAgents.svelte";
  import {
    LOCAL_WORKSPACE_HOST,
    hostStatusLabel,
    needsWorkspacePush,
  } from "../hosts/federatedProjects";
  import type { FirstPromptSubmission } from "../hosts/firstPromptRouter";
  import AcpEmptyStateProjectSelector from "./EmptyStateProjectSelector.svelte";
  import AcpAddProjectDropzone from "./AddProjectDropzone.svelte";
  import AcpSetupAgentDropzone from "./SetupAgentDropzone.svelte";
  import AcpConversationHeader from "./ConversationHeader.svelte";
  import AcpPromptConfigControls from "./menus/config/PromptConfigControls.svelte";
  import AcpPlanModeBanner from "./PlanModeBanner.svelte";
  import CompactionBanner from "./CompactionBanner.svelte";
  import AcpEnqueuedInput from "./EnqueuedInput.svelte";
  import AcpPromptError from "./PromptError.svelte";
  import AcpHistoryUnavailableNotice from "./HistoryUnavailableNotice.svelte";
  import PermissionRequest from "../events/PermissionRequest.svelte";
  import { isToolCall, type ToolCall } from "../../types";
  import StreamingIndicator from "../ui/StreamingIndicator.svelte";
  import AssistantLiveRegion from "../ui/AssistantLiveRegion.svelte";
  import {
    agentBrand,
    agentBrandTint,
    agentIconUrl,
    agentPickerIconProps,
  } from "./menus/config/agentConfig";
  import ElicitationPrompt from "./elicitation/ElicitationPrompt.svelte";
  import { SvelteSet } from "svelte/reactivity";
  import { isCodexServer } from "../../codexNotice";
  import {
    codexQuestionDraft,
    codexQuestionReply,
    displayUserContent,
    pendingCodexQuestions,
  } from "../../codexQuestions";
  import { getElicitationContext } from "../../../elicitation";
  import AssistantTerminalPanel from "../AssistantTerminalPanel.svelte";
  import {
    acpProtocolCwd,
    acpWorkspaceProjectFolders,
    acpWorkspaceFolders,
  } from "../../workspaceScope";
  import { resolveAgentServers } from "../../agentServers";
  import { agentConfigKey } from "../../nativeProviders";
  import Icon from "@camber/components/icon";
  import { InfoMessageType } from "@camber/rpc";
  import type { ACPAuthMethodTerminal } from "../../authMethods";
  import {
    DESKTOP_FILE_TREE_CHANGED_EVENT,
    DESKTOP_GIT_CHANGED_EVENT,
    DesktopGitChangesState,
    type DesktopFileTreeChangedEventDetail,
  } from "../../features/DesktopGitChangesState.svelte";
  import { requestDesktopChangesView } from "./desktopChangesViewRequest";
  import {
    DESKTOP_OPEN_DIFF_TAB_EVENT,
    type DesktopOpenDiffTabEventDetail,
  } from "./desktopCommandPicker";
  import DesktopGitChangesSummary from "./DesktopGitChangesSummary.svelte";
  import { getOptionalACPConnectionPoolContext } from "../../connectionPoolContext";
  import { scopeTrajectoryToConversation } from "../../trajectory";
  import { saveACPTrajectory } from "../../dumpACPConversation";
  import AcpTrajectoryViewer from "./TrajectoryViewer.svelte";
  import SetupScriptToolCall from "./SetupScriptToolCall.svelte";
  import {
    imageFromContextMenuEvent,
    showDesktopRenderedImageContextMenu,
  } from "./desktopRenderedImageContextMenu";
  import { getOptionalSubagentTranscriptNavigation } from "./subagentTranscriptNavigation";
  import { getHostScope } from "../../hostScope";
  import { desktopHostEvents } from "./desktopHostEvents";

  const host = getHostScope();
  const hostEvents = desktopHostEvents(host);
  const { appState, rpc, hostId } = host;

  interface Props {
    /** Affordances the host surface supplies around the pane; see ChatPaneChrome. */
    chrome?: ChatPaneChrome;
    workspaceComposer?: FederatedComposer;
    pickerDraftTargets?: FederatedComposer["federation"]["draftTargets"];
    workspaceCreation?: WorkspaceCreation;
    onNewConversation: (cwd?: string) => string | null | void | Promise<string | null | void>;
    onAddProject: () => Promise<void> | void;
    onShowAgentSettings: (hostId?: string) => void;
    editorSurface?: boolean;
    promptBanners?: Snippet;
    promptCommandItems?: Snippet;
    promptMenus?: Snippet;
    promptFooterLeading?: Snippet;
    activeConversationId?: string | null;
    onActiveConversationIdChange?: (key: string | null) => void;
    /** Focus the composer when the pane opens (mobile new-conversation flow). */
    autofocusPrompt?: boolean;
    /** Transcript-only presentation for modal inspection of archived conversations. */
    readOnlyPreview?: boolean;
  }

  const pane = getPaneContext();
  let {
    chrome,
    onNewConversation,
    workspaceComposer,
    pickerDraftTargets,
    workspaceCreation,
    onAddProject,
    onShowAgentSettings,
    editorSurface = false,
    promptBanners,
    promptCommandItems,
    promptMenus,
    promptFooterLeading,
    activeConversationId = null,
    onActiveConversationIdChange,
    autofocusPrompt = false,
    readOnlyPreview = false,
  }: Props = $props();

  let hostSidebar = $derived(chrome?.sidebar);
  let sidebarCollapsed = $derived(hostSidebar?.collapsed ?? false);
  let desktopSidebarWidth = $derived(hostSidebar?.width ?? 260);
  let showConversationHeader = $derived((chrome?.header ?? "conversation") === "conversation");
  let terminalSurface = $derived(chrome?.terminal?.surface ?? "legacy-panel");
  let openExternalTerminal = $derived(
    chrome?.terminal?.surface === "external" ? chrome.terminal.open : undefined,
  );
  let desktopPanelFrame = $derived((chrome?.frame ?? "desktop-panel") === "desktop-panel");

  const acp = getACPContext();
  const agentServers = getACPAgentServersRepo();
  const conversations = getACPConversationRepo();
  const useSubagentTranscriptTabs = getOptionalSubagentTranscriptNavigation() !== undefined;
  const chatSession = setACPChatSessionScope(
    acp,
    () => activeConversationId,
    (id) => onActiveConversationIdChange?.(id),
    conversations,
    () => toolActivityFrom($appState),
    useSubagentTranscriptTabs,
  );
  const projects = getACPProjectRepo();
  const registry = getACPAgentRegistryRepo();
  const assistantTerminals = getCurrentAssistantTerminalRepo();
  const setupScriptOutputs = getACPSetupScriptOutputRepo();
  const elicitation = getElicitationContext();

  const DESKTOP_TERMINAL_WIDTH_STORAGE_KEY = "camber.desktop.terminalWidth";
  const DESKTOP_TERMINAL_DEFAULT_WIDTH = 420;
  const DESKTOP_TERMINAL_MIN_WIDTH = 280;
  const DESKTOP_TERMINAL_MAX_WIDTH = 900;
  const CHAT_CONTENT_MAX_WIDTH = "48rem";
  const TERMINAL_AUTH_POLL_INTERVAL_MS = 1_000;

  let hasPendingPermissionRequests = $derived(chatSession.pendingPermissionRequests.length > 0);
  // Elicitations are keyed to the session that raised them; other chats'
  // pending elicitations must not surface (or block the composer) here.
  let hasPendingElicitation = $derived(
    elicitation.hasPendingForChat(chatSession.sessionId, chatSession.sessionAgentServer),
  );
  const dismissedQuestions = new SvelteSet<string>();
  const questions = $derived.by(() => {
    const sessionId = chatSession.sessionId;
    if (
      !sessionId ||
      !openingSession ||
      !isCodexServer(chatSession.sessionAgentServer ?? undefined) ||
      readOnlyPreview ||
      chatSession.isReadOnly ||
      hasPendingElicitation ||
      hasPendingPermissionRequests ||
      isSessionSetupPending ||
      noAuthenticatedAgentAvailable ||
      remoteDisconnected ||
      (isTurnActive && !chatSession.canEnqueuePrompt)
    )
      return;
    const request = pendingCodexQuestions(
      chatSession.timelineEvents,
      sessionId,
      chatSession.queuedPrompts,
      dismissedQuestions,
    );
    if (!request) return;
    return {
      ...request,
      draft: codexQuestionDraft(openingSession, request.id),
      dismiss: () => {
        dismissedQuestions.add(request.id);
      },
      submit: async (values: Record<string, unknown>) => {
        if (questions?.id !== request.id) return;
        const { text, content } = codexQuestionReply(request, values);
        onSubmit();
        if (chatSession.canSteerPrompt) await chatSession.steerPrompt(text, content);
        else if (isTurnActive)
          chatSession.enqueuePrompt({ text, content, cwd: currentConversationCwd });
        else await chatSession.send(text, undefined, undefined, currentConversationCwd, content);
      },
    };
  });

  const showingForm = $derived(hasPendingElicitation || !!questions);

  // Event-driven git working-tree tracking for the desktop/VS Code conversation
  // footer. The footer is purely git-based — no task/version system: the branch,
  // file state, and +/− line counts come straight from `git status`, and the
  // branch opens "Stage and Commit...". No polling:
  // refreshes are driven by the host file watcher, in-app git mutations,
  // turn completion, and window focus (see DesktopGitChangesState).
  const gitChanges = new DesktopGitChangesState(acp);
  onMount(() => () => gitChanges.dispose());
  // $derived.by so the supportsReviewBar reference (declared later) resolves
  // lazily.
  let desktopConversationOverlaysHeight = $state(0);
  const selectedSummary = $derived.by(() =>
    isDesktop && activeConversationId
      ? conversations.sessions.find((row) => row.id === activeConversationId)
      : undefined,
  );
  // An open failure may be the only row in a conversation. Keep it in
  // the transcript, without treating an unrelated agent exit as a failed draft.
  const hasTranscriptError = $derived.by(
    () =>
      !readOnlyPreview &&
      (!!chatSession.promptError || chatSession.sessionLoadState.status === "failure"),
  );
  // A bound sidebar entry can be selected before its first slice arrives.
  // Paint its worktree footer during that interval as well as during replay.
  const hasReviewTranscript = $derived.by(
    () =>
      chatSession.events.length > 0 ||
      !!preview ||
      (!hasTranscriptError &&
        !!selectedSummary?.sessionId &&
        !openingSession?.initialWindowPublished),
  );
  let showGitChangesSummary = $derived.by(
    () => supportsReviewBar && hasReviewTranscript && gitChanges.isRepo,
  );
  // Keep the desktop review row in the layout while git status resolves,
  // including for workspaces outside a repository.
  let reserveReviewRow = $derived.by(
    () => isDesktop && supportsReviewBar && !!terminalScopePath && hasReviewTranscript,
  );
  let showConversationOverlays = $derived(
    !readOnlyPreview &&
      !hasPendingPermissionRequests &&
      ((chatSession.plan && chatSession.plan.entries.length > 0) ||
        reserveReviewRow ||
        showGitChangesSummary),
  );
  let showConversationOverlayStack = $derived(
    !readOnlyPreview && (showConversationOverlays || chatSession.queuedPrompts.length > 0),
  );
  let desktopConversationOverlaysInset = $derived(
    showConversationOverlayStack
      ? Math.max(
          desktopConversationOverlaysHeight,
          reserveReviewRow && !hasPendingPermissionRequests && !showingForm ? 32 : 0,
        )
      : 0,
  );
  // Keep the "Working…" indicator visible for the entire turn the agent is
  // running — including while a tool call is in flight (e.g. a long, blocking
  // command). It used to be hidden whenever the last event was an active tool,
  // so it vanished for the tool's whole duration and the transcript looked
  // idle. It still hides while a permission request is pending: there the agent
  // is blocked on the user rather than working, and the prompt already says so.
  // A turn is "live" whether it was started here (isPrompting) or on another
  // connected surface (isRemoteWorking, e.g. the phone prompting this
  // conversation while the desktop watches).
  let isTurnActive = $derived(chatSession.isPrompting || chatSession.isRemoteWorking);
  let scrollManager = $state<ScrollManager>();
  let scrollEl = $state<HTMLElement>();
  let viewportHeight = $state(0);
  /** True when auto-scroll has let go of the bottom (user scrolled up). */
  let scrollDetached = $state(false);

  let hasTranscriptTopOverflow = $state(false);
  let hasTranscriptBottomOverflow = $state(false);
  /**
   * The viewport moved up off the bottom without auto-scroll detaching (a
   * programmatic or otherwise intent-less scroll). Only upward scroll
   * movement sets it: content growing under a pinned reader leaves scrollTop
   * alone, and pins only move it down, so neither can flip it.
   */
  let transcriptLeftBottom = $state(false);
  let lastTranscriptScrollTop = 0;
  let terminalCollapsed = $state(true);
  let desktopTerminalWidth = $state(DESKTOP_TERMINAL_DEFAULT_WIDTH);

  // The "right panel" keyboard shortcut toggles the terminal panel (which this pane owns).
  // No-op on hosts without a terminal panel or without dispatch (VS Code delegates).
  const keybindings = getKeybindingService();
  let desktopTerminalResizeStartX = $state(0);
  let desktopTerminalResizeStartWidth = $state(DESKTOP_TERMINAL_DEFAULT_WIDTH);
  let desktopTerminalResizing = $state(false);
  let hasLoadedProjectsOnce = $state(false);
  let dismissedReadOnlySessionId = $state<string | null>(null);
  let pendingTerminalAuthMethodByAgent = $state<Record<string, string>>({});
  // Auth methods the user has launched (terminal or external browser flow).
  // While set, the auth panel swaps the login buttons for "I'm logged in" /
  // "Try again": external flows finish outside the app, so the user confirms
  // completion manually and we re-verify with a fresh config probe.
  let attemptedAuthMethodByAgent = $state<Record<string, string>>({});
  let authConfirmInProgressFor = $state<Record<string, true>>({});
  const terminalAuthPollControllers = new Map<string, AbortController>();
  let autoCollapsedSetupOutputKeys = $state<Record<string, true>>({});

  onMount(() => () => {
    for (const controller of terminalAuthPollControllers.values()) {
      controller.abort();
    }
    terminalAuthPollControllers.clear();
  });

  const acpConnectionPool = getOptionalACPConnectionPoolContext();
  let trajectoryViewerOpen = $state(false);

  async function saveTrajectory() {
    if (!acpConnectionPool) {
      rpc.showInfoMessage("ACP Events is unavailable", InfoMessageType.error);
      return;
    }
    const server = chatSession.sessionAgentServer ?? chatSession.activeAgentServer;
    const entries = scopeTrajectoryToConversation(
      acpConnectionPool.debug.dump(server),
      chatSession.sessionId,
    );
    if (entries.length === 0) {
      rpc.showInfoMessage("No ACP events recorded yet", InfoMessageType.info);
      return;
    }
    await saveACPTrajectory(
      entries,
      chatSession.sessionId,
      $appState.environment.assistantHost,
      rpc,
    );
  }
  let isSessionLoading = $derived(
    chatSession.sessionLoadState.status === "loading" ||
      (activeConversationId != null && chatSession.conversationId == null),
  );
  let isBlockingSessionLoading = $derived(isSessionLoading && chatSession.events.length === 0);
  const sessionLoadFailed = $derived(chatSession.sessionLoadState.status === "failure");
  let isSessionSetupPending = $derived(
    isSessionLoading ||
      agentServers.state.status !== "success" ||
      chatSession.isConfigCacheLoading ||
      acp.agents.authInProgressForAgent(chatSession.activeAgentServer),
  );
  let readOnlySessionId = $derived(chatSession.conversationId ?? "read-only");
  let showReadOnlyBanner = $derived(
    readOnlyPreview || (chatSession.isReadOnly && dismissedReadOnlySessionId !== readOnlySessionId),
  );
  let isDesktop = $derived($appState.environment.assistantHost === "desktop");
  // Phone-sized layout: tighter transcript/composer spacing, safe-area bottom
  // padding, compact empty state.
  let isMobile = $derived($appState.environment.assistantHost === "mobile");
  // The IDE hosts have no in-webview changes view; the conversation "Review"
  // bar there opens the editor's native git UI instead (VS Code's Source
  // Control panel, Visual Studio's Git Changes window).
  let isVscode = $derived($appState.environment.assistantHost === "vscode");
  let isVs = $derived($appState.environment.assistantHost === "vs");
  // Hosts that show the git "Review" bar at the bottom of a conversation:
  // desktop (opens the custom changes view) and the IDE hosts (open native
  // SCM via revealSourceControl). Mobile is intentionally excluded until it
  // gets its own review surface — TODO(mobile-review): show the bar and wire
  // a mobile changes view in a follow-up.
  let supportsReviewBar = $derived(!readOnlyPreview && (isDesktop || isVscode || isVs));

  function showRenderedImageContextMenu(event: MouseEvent): void {
    if (!isDesktop) return;
    const image = imageFromContextMenuEvent(event);
    if (!image) return;

    event.preventDefault();
    void showDesktopRenderedImageContextMenu(
      image,
      { x: event.clientX, y: event.clientY },
      { appState, rpc, hostId },
    );
  }

  function transcriptImageContextMenu(node: HTMLElement): () => void {
    node.addEventListener("contextmenu", showRenderedImageContextMenu);
    return () => node.removeEventListener("contextmenu", showRenderedImageContextMenu);
  }

  // Opens the review surface appropriate to the host: the desktop app's
  // custom changes view, or VS Code's native Source Control panel.
  function openReview(): void {
    if (isDesktop) {
      requestDesktopChangesView(terminalScopePath || undefined, hostId);
    } else if (isVscode || isVs) {
      rpc.revealSourceControl();
    }
  }

  // Opens the singleton Diff tab (all changed files) on desktop; VS Code has
  // no in-webview diff tab, so fall back to the review surface there.
  function openDiff(): void {
    if (isDesktop) {
      window.dispatchEvent(
        new CustomEvent<DesktopOpenDiffTabEventDetail>(DESKTOP_OPEN_DIFF_TAB_EVENT, {
          detail: { hostId, worktreePath: terminalScopePath || undefined },
        }),
      );
    } else {
      openReview();
    }
  }
  let usesEditorSurface = $derived(isDesktop || editorSurface);
  let supportsTerminalPanel = $derived(Boolean($appState.environment.capabilities.terminalPanel));
  let usesLegacyTerminalPanel = $derived(
    !workspaceCreation &&
      !readOnlyPreview &&
      supportsTerminalPanel &&
      terminalSurface === "legacy-panel",
  );
  let firstProject = $derived(
    projects.projects.find((project) => !project.isWorktree) ?? projects.projects[0],
  );
  let desktopLaunchWorktreeProject = $derived.by(() => {
    const worktreeName = $appState.environment.desktopInstance?.worktreeName;
    if (!isDesktop || !worktreeName) return undefined;
    return projects.projects.find(
      (project) =>
        project.isWorktree &&
        (project.name === worktreeName || pathBasename(project.path) === worktreeName),
    );
  });
  let currentConversationCwd = $derived(
    chatSession.activeWorkspaceCwd ?? selectedSummary?.cwd ?? pendingConversationCwd(),
  );
  let setupScriptOutput = $derived(setupScriptOutputs.outputFor(currentConversationCwd));
  let inlineSetupScriptOutput = $derived(
    setupScriptOutput?.surface === "terminal" ? null : setupScriptOutput,
  );
  let hasUserPrompted = $derived(
    chatSession.events.some((event) => event.eventKind === "user_message"),
  );
  let currentACPWorkspaceFolders = $derived(
    acpWorkspaceFolders($appState, resolveDesktopWorkspaceRoot(currentConversationCwd)),
  );
  let currentWorkspaceProjects = $derived(
    acpWorkspaceProjectFolders(projects.projects, currentACPWorkspaceFolders),
  );
  let terminalScopePath = $derived(resolveTerminalScopePath(currentConversationCwd));
  let desktopOpenTargetKind = $derived(desktopTargetKind(terminalScopePath));
  let desktopInstanceWorktreeName = $derived(
    projectDisplayName(desktopLaunchWorktreeProject) ??
      projectDisplayNameForPath(terminalScopePath || currentConversationCwd),
  );
  let shouldWaitForInitialProject = $derived(isDesktop && !hasLoadedProjectsOnce);
  let retryingInitialLoad = $state(false);
  async function retryInitialLoad() {
    if (retryingInitialLoad) return;
    retryingInitialLoad = true;
    try {
      await Promise.allSettled([
        refreshACPNavState(projects, conversations),
        agentServers.refresh(),
      ]);
    } finally {
      retryingInitialLoad = false;
    }
  }
  // The centered new-conversation header offers a project picker ("...in <project>")
  // only when there is a project to anchor to (mirrors AcpEmptyStateProjectSelector's
  // own gate). With none — e.g. the standalone launch chat — it reads "...using <config>".
  let showHeaderProjectSelector = $derived((isDesktop || isMobile) && projects.projects.length > 0);
  // On desktop with no projects the user is in the standalone launch chat; offer opening a
  // folder or setting up another agent, styled like the old empty-state dropzone.
  let showLaunchChatActions = $derived(isDesktop && projects.projects.length === 0);
  let claudeSetupIconUrl = $derived(agentIconUrl(registry, "claude-acp"));
  let codexSetupIconUrl = $derived(agentIconUrl(registry, "codex-acp"));
  // Stop nudging users who have already set agents up: hide the "set up another agent"
  // action once more than one registry or custom agent is configured.
  let configuredExtraAgentCount = $derived(acp.agents.agentServerNames.length);
  let showSetupAgentAction = $derived(configuredExtraAgentCount <= 1);
  let noConfiguredAgents = $derived(
    agentServers.state.status === "success" && acp.agents.agentServerNames.length === 0,
  );
  // A pending conversation submits through its selected agent. Until that agent
  // is authenticated there is no usable conversation target, so the composer
  // itself is disabled (read-only editor, blocked submit) and the
  // authentication panel owns the next action. Only the composer: the banners
  // above it stay interactive, because recovering from a failed sign-in often
  // means updating or reinstalling the very agent that cannot authenticate.
  let noAuthenticatedAgentAvailable = $derived(
    acp.agents.authRequiredForAgent(chatSession.activeAgentServer),
  );
  // The prompt-draft key identifies the conversation the user is composing
  // in, not the agent they happen to have selected — switching agent on an
  // empty draft must not throw away the in-progress text.
  // Wait only until the automatic local draft has a stable ID. A short-lived
  // `new:cwd` editor would otherwise remount and discard attachments/undo when
  // bootstrap assigns the ID. Config probing continues with the editor mounted.
  let shouldWaitForLocalDraft = $derived(
    isDesktop &&
      !workspaceCreation &&
      activeConversationId == null &&
      chatSession.conversationId == null &&
      !noConfiguredAgents &&
      !noAuthenticatedAgentAvailable &&
      agentServers.state.status !== "failure" &&
      !chatSession.error,
  );
  let editingCheckout = $state(false);
  let workspaceUnavailableFor = $state<string | null>(null);
  const federation = $derived(workspaceComposer?.federation);
  // Without local agents the desktop has no ACP session to hold this draft.
  const unboundDraftId = $derived(
    isDesktop &&
      activeConversationId === null &&
      chatSession.conversationId === null &&
      federation &&
      (noConfiguredAgents || agentServers.state.status === "failure") &&
      (federation.catalogs.length > 0 ||
        federation.draftWorkspaceSelections.has(federation.unboundDraftId))
      ? federation.unboundDraftId
      : null,
  );
  const draftId = $derived(chatSession.pendingConversationId ?? unboundDraftId);
  let promptDraftKey = $derived(
    JSON.stringify([
      // A new-conversation picker draft follows the user across hosts until
      // submission. Persisted conversations belong to their own host.
      draftId && (pickerDraftTargets ?? federation?.draftTargets)?.get(draftId)?.hostId === hostId
        ? LOCAL_WORKSPACE_HOST
        : hostId,
      workspaceCreation?.id ??
        chatSession.conversationId ??
        activeConversationId ??
        unboundDraftId ??
        `new:${currentConversationCwd}`,
    ]),
  );
  const draftPush = $derived(draftId ? federation?.workspacePushes.get(draftId) : undefined);
  const workspaceActions = getWorkspaceActions();
  const draftCreation = $derived(draftId ? workspaceActions?.creations.get(draftId) : undefined);
  const creationStatus = $derived(workspaceCreation ?? draftCreation ?? draftPush);
  const transferProgress = $derived(
    creationStatus?.progress ??
      projects.workspaceCreations?.get(currentConversationCwd)?.progress ??
      (draftId && !hasUserPrompted
        ? (federation?.transferProgress.get(draftId) ??
          projects.draftWorkspaceProgress?.get(draftId))
        : undefined),
  );
  const workspaceTarget = $derived(draftId ? federation?.draftTargets.get(draftId) : undefined);
  const needsPush = $derived(needsWorkspacePush(workspaceTarget));
  const workspaceSetupPending = $derived(needsPush || !!creationStatus);
  const pushProgress = $derived(transferProgress?.pushPath ? transferProgress : undefined);
  const submission = $derived(draftId ? federation?.submittingDrafts.get(draftId) : undefined);
  const submittingDraft = $derived(submission !== undefined);
  const showWorkspacePickers = $derived(!!federation && !!draftId && chatSession.canChangeAgent);
  const selectedHostId = $derived(
    draftId
      ? (federation?.draftWorkspaceSelections.get(draftId)?.hostId ?? workspaceTarget?.hostId)
      : undefined,
  );
  const remoteHost = $derived(
    showWorkspacePickers && selectedHostId !== LOCAL_WORKSPACE_HOST ? selectedHostId : undefined,
  );
  const remoteDestination = $derived(remoteHost !== hostId ? remoteHost : undefined);
  // A cross-host transfer has no destination checkout yet. Never persist the
  // draft on the source host while waiting for its first submission.
  const ownsDraftWorkspace = $derived(
    !remoteDestination &&
      (!workspaceTarget?.workspace || workspaceTarget.workspace.host.id === hostId),
  );
  // The destination owns the real session. Render the first message here while
  // it connects, without writing to the local draft or its conversation log.
  // Keep the transfer steps centered until the checkout is ready.
  const pendingRemotePrompt = $derived(
    remoteHost &&
      !chatSession.events.length &&
      (workspaceTarget?.chat ||
        workspaceTarget?.workspace?.host.id === remoteHost ||
        transferProgress?.stage === "open")
      ? submission
      : undefined,
  );
  // The optimistic prompt is visible before the helper publishes its turn.
  let mountWorkingIndicator = $derived(
    !!pendingRemotePrompt || chatSession.isSending || isTurnActive,
  );
  let showWorkingIndicator = $derived(mountWorkingIndicator && !hasPendingPermissionRequests);
  const workingAgent = $derived(
    pendingRemotePrompt?.agentServer ??
      chatSession.sessionAgentServer ??
      chatSession.activeAgentServer,
  );
  const streamingIndicatorIconUrl = $derived(
    workingAgent ? agentIconUrl(registry, workingAgent) : undefined,
  );
  const streamingIndicatorTint = $derived(
    workingAgent ? agentBrandTint(registry, workingAgent) : undefined,
  );
  const initialLoadError = $derived(
    isDesktop && shouldWaitForInitialProject && projects.refreshState.status === "failure"
      ? "Couldn’t load your conversations."
      : isDesktop &&
          !workspaceCreation &&
          !remoteDestination &&
          agentServers.state.status === "failure" &&
          chatSession.events.length === 0
        ? "Couldn’t load your agents."
        : null,
  );
  const remoteCatalog = $derived(
    federation?.catalogs.find(({ host }) => host.id === remoteDestination),
  );
  const remoteOnline = $derived(remoteCatalog?.online === true && !remoteCatalog.status);
  const remoteSelectionKey = $derived(JSON.stringify([draftId, remoteDestination]));
  const remoteAgentList = $derived(
    federation?.agents.listFor(remoteDestination) ?? { status: "loading" as const },
  );
  const destinationHasNoAgents = $derived(
    remoteDestination
      ? remoteOnline && remoteAgentList.status === "loaded" && remoteAgentList.agents.length === 0
      : noConfiguredAgents,
  );
  const remoteAgent = $derived(
    selectedRemoteAgent(remoteAgentList, federation?.draftAgentSelections.get(remoteSelectionKey)),
  );
  const readyRemoteAgent = $derived(
    remoteOnline && remoteAgent?.authenticated !== false ? remoteAgent : undefined,
  );
  const remoteRouteReady = $derived(
    !!remoteDestination &&
      !!readyRemoteAgent &&
      workspaceTarget?.hostId === remoteDestination &&
      workspaceUnavailableFor !== draftId,
  );

  $effect(() => {
    const model = federation;
    const hostId = remoteDestination;
    if (model && hostId && remoteOnline) {
      untrack(() => model.agents.load(hostId, () => model.api.listAgents(hostId)));
    }
  });

  function retryRemoteAgents() {
    const model = federation;
    const hostId = remoteDestination;
    if (!hostId || !model) return;
    if (remoteOnline) void model.agents.load(hostId, () => model.api.listAgents(hostId));
    else if (remoteCatalog) {
      void model.refreshCatalog(hostId, { force: true });
    } else void model.refresh();
  }

  let paneDestroyed = false;
  onDestroy(() => {
    paneDestroyed = true;
  });

  async function routeFirstPrompt(submission: FirstPromptSubmission) {
    if (
      editingCheckout ||
      workspaceSetupPending ||
      !workspaceComposer ||
      !draftId ||
      !workspaceTarget ||
      workspaceUnavailableFor === draftId
    ) {
      throw new Error("Choose an available workspace for this conversation.");
    }
    if (
      remoteDestination &&
      (!remoteRouteReady || submission.agentServer !== readyRemoteAgent?.id)
    ) {
      throw new Error("Choose an available agent on the destination host.");
    }
    if (workspaceTarget.hostId !== (remoteDestination ?? host.hostId)) {
      throw new Error("The destination changed before the prompt could be sent.");
    }
    const { federation: model, submitLocal } = workspaceComposer;
    const id = draftId;
    const hostId = remoteDestination;
    try {
      await model.submitDraft(
        id,
        submission,
        submitLocal,
        () =>
          !paneDestroyed &&
          federation === model &&
          draftId === id &&
          remoteDestination === hostId &&
          (remoteDestination
            ? remoteRouteReady && readyRemoteAgent?.id === submission.agentServer
            : chatSession.activeAgentServer === submission.agentServer),
      );
      projects.draftWorkspaceProgress?.delete(id);
    } catch (error) {
      if (
        hostId &&
        isRecord(error) &&
        isRecord(error.data) &&
        error.data.reason === "authenticationRequired"
      ) {
        model.agents.setAuthenticated(hostId, submission.agentServer, false);
        return false as const;
      }
      throw error;
    }
  }
  // A conversation whose history the agent could not restore is empty but is
  // not new: it keeps the ordinary conversation layout, with the notice in
  // place of the transcript, rather than the "Start a new conversation" hero.
  // Neither is a running conversation whose history reloads when its turn
  // ends (historyReloadPending): it simply shows its live updates.
  let isNewConversation = $derived(
    !isBlockingSessionLoading &&
      !hasTranscriptError &&
      !pendingRemotePrompt &&
      chatSession.events.length === 0 &&
      chatSession.pendingPermissionRequests.length === 0 &&
      !chatSession.compacting &&
      !chatSession.historyUnavailable &&
      !chatSession.historyReloadPending,
  );
  let centerNewConversationComposer = $state(true);
  let previousComposerDraftKey = $state<string | null>(null);
  let previouslyNewConversation = $state(false);
  let shouldCenterComposer = $derived(
    !readOnlyPreview &&
      !shouldWaitForInitialProject &&
      !shouldWaitForLocalDraft &&
      (!initialLoadError || showWorkspacePickers) &&
      isNewConversation &&
      centerNewConversationComposer,
  );
  // On a short pane the centered stack (header + launch actions + a grown
  // prompt editor) can outgrow the viewport; when it does, the caret-reveal
  // scroll pushes the "Start a new conversation" header out of view. Constrain
  // the composer to the pane instead: the roundel collapses first (the
  // transcript scroller's shrink), then the prompt editor gives up height and
  // scrolls internally (see the centered-composer-constrained CSS below).
  // Mobile keeps its own single-line pill composer and is left alone.
  let constrainCenteredComposer = $derived(shouldCenterComposer && !isMobile);

  // Text size for the controls in the composer column. The prompt and the
  // elicitation form are siblings that read as one input surface, so they must
  // not disagree about it; both take their size from this. Desktop draws the
  // composer a notch larger than the 14px every other host uses.
  let composerFontSize = $derived(isDesktop ? "15px" : "14px");
  let lastScrolledConversationId = $state<string | null>(null);

  let conversationAreaEl = $state<HTMLElement>();

  // The conversation area is the pane's definite, shrinkable height. The
  // composer (and the elicitation form inside it) is shrink-0 / auto-height, so
  // it has no ancestor with a resolvable height to bound against — a tall
  // elicitation form would otherwise overflow the top of this overflow-clip box
  // and clip its Submit row when a terminal/split shrinks the pane (PE-2475).
  // Publish the measured height as a CSS var so the form can cap itself to the
  // pane and scroll its fields internally.
  let conversationAreaHeight = $state(0);
  $effect(() => {
    const area = conversationAreaEl;
    if (!area) return;
    const measure = () => {
      conversationAreaHeight = area.clientHeight;
    };
    measure();
    const observer = new ResizeObserver(measure);
    observer.observe(area);
    return () => observer.disconnect();
  });

  onMount(() => {
    desktopTerminalWidth = getSavedDesktopTerminalWidth();
  });

  onMount(() =>
    keybindings?.register("toggleRightPanel", () => {
      if (usesLegacyTerminalPanel) terminalCollapsed = !terminalCollapsed;
    }),
  );

  $effect(() => {
    if (projects.refreshState.status === "success") {
      hasLoadedProjectsOnce = true;
    }
  });

  $effect(() => {
    const draftKey = promptDraftKey;
    const newConversation = isNewConversation;

    if (
      newConversation &&
      (!previouslyNewConversation ||
        (draftKey !== previousComposerDraftKey && !chatSession.isSending))
    ) {
      centerNewConversationComposer = true;
    }

    previousComposerDraftKey = draftKey;
    previouslyNewConversation = newConversation;
  });

  $effect(() => {
    const next = { ...pendingTerminalAuthMethodByAgent };
    const nextAttempted = { ...attemptedAuthMethodByAgent };
    let changed = false;
    let attemptedChanged = false;
    for (const agentServer of Object.keys(next)) {
      if (!acp.agents.authRequiredForAgent(agentServer)) {
        delete next[agentServer];
        changed = true;
      }
    }
    for (const agentServer of Object.keys(nextAttempted)) {
      if (!acp.agents.authRequiredForAgent(agentServer)) {
        delete nextAttempted[agentServer];
        attemptedChanged = true;
      }
    }
    if (changed) {
      pendingTerminalAuthMethodByAgent = next;
    }
    if (attemptedChanged) {
      attemptedAuthMethodByAgent = nextAttempted;
    }
  });

  $effect(() => {
    if (!chatSession.isReadOnly) {
      dismissedReadOnlySessionId = null;
    }
  });

  $effect(() => {
    if (!inlineSetupScriptOutput || inlineSetupScriptOutput.collapsed) return;
    const reason =
      inlineSetupScriptOutput.status === "completed"
        ? "completed"
        : hasUserPrompted
          ? "prompted"
          : null;
    if (!reason) return;
    const key = `${setupOutputKey(inlineSetupScriptOutput)}:${reason}`;
    if (autoCollapsedSetupOutputKeys[key]) return;
    autoCollapsedSetupOutputKeys = { ...autoCollapsedSetupOutputKeys, [key]: true };
    setupScriptOutputs.collapse(inlineSetupScriptOutput.path);
  });

  $effect(() => {
    const sessionId = chatSession.sessionId;
    const agentServer = chatSession.sessionAgentServer;
    if (!sessionId || !agentServer) return;
    if (!pane.markReadWhenVisible) return;
    if (!$appState.isEditorFocused) return;
    if (acp.getConversationStatus(sessionId, agentServer).unread) {
      acp.clearUnread(sessionId, agentServer);
    }
  });

  // While this pane is the visible chat surface (pane.markReadWhenVisible mirrors
  // the desktop chat tab's selection), keep the active conversation's session
  // on the responsive visible transcript flush cadence. Sessions no pane displays —
  // background conversations streaming from other surfaces, or everything
  // while the chat tab is hidden — drop to the slow hidden cadence and flush
  // once on their way back on screen.
  $effect(() => {
    const conversationId = activeConversationId;
    if (!conversationId || !pane.markReadWhenVisible) return;
    // untrack: claiming can synchronously flush a pending hidden-cadence
    // publish, whose deep reads of session.events/metadata would otherwise
    // become dependencies of this effect and re-run it on every later flush.
    return untrack(() => acp.claimVisibleConversation(conversationId));
  });

  const annotations = createAnnotations({ draftKey: () => promptDraftKey });
  let transcriptContent = $state<HTMLElement>();
  let promptContainer = $state<HTMLElement>();

  // Animate from the editor's actual position, including for multiline drafts.
  // Only a first send moves the composer. Opening history never replays it.
  $effect.pre(() => {
    if (!isDesktop || !(pendingRemotePrompt || chatSession.isSending)) return;
    const editor = promptContainer;
    if (
      !editor?.closest('[data-new-conversation-centered="true"]') ||
      window.matchMedia?.("(prefers-reduced-motion: reduce)").matches
    )
      return;
    const start = editor.getBoundingClientRect().top;
    void tick().then(() => {
      if (!editor.isConnected || editor !== promptContainer || !transcriptContent) return;
      for (const element of [transcriptContent, editor]) {
        const distance = start - element.getBoundingClientRect().top;
        if (!distance) continue;
        element.animate(
          [{ transform: `translateY(${distance}px)` }, { transform: "translateY(0)" }],
          { duration: 220, easing: "cubic-bezier(0.22, 1, 0.36, 1)" },
        );
      }
    });
  });

  let renderer = $state<SessionEventsRenderer>();
  let preview = $state.raw<ViewportPreview>();
  let buildLive = $state(true);
  let pendingAnchor = $state.raw<ViewportPreview>();

  function hasLiveDesktopTranscript(id: string | null) {
    return (
      isDesktop &&
      !!id &&
      !!renderer &&
      transcriptContent?.dataset.viewId === id &&
      !preparingTranscript &&
      !preview &&
      !pendingAnchor
    );
  }

  function readTranscript() {
    return {
      events: pendingRemotePrompt
        ? [
            {
              eventKind: "user_message" as const,
              messageId: null,
              content: pendingRemotePrompt.content,
            },
          ]
        : chatSession.timelineEvents,
      // While the composer shows the question, don't repeat its fallback prose.
      items: pendingRemotePrompt
        ? undefined
        : questions
          ? chatSession.timelineItems.filter(
              (item) =>
                item.kind !== "event" ||
                item.event.eventKind !== "agent_message" ||
                item.event.messageId !== questions?.messageId,
            )
          : chatSession.timelineItems,
      expansion: chatSession.timelineExpansion,
      turns: chatSession.timelineTurns,
      isPrompting: !!pendingRemotePrompt || isTurnActive,
      toolActivity: chatSession.toolActivity,
      workspaceFolders: currentWorkspaceProjects,
      prependedEvents: chatSession.timelinePrependCount,
      // Not hasTranscriptBottomOverflow: that flag reads geometry, so every
      // streamed row that grew the tail set it until the pin caught up,
      // flipping the virtual window between bottom- and scrollTop-anchored and
      // remounting rows at the window's top edge on each step.
      followTail:
        isDesktop &&
        !scrollDetached &&
        pendingAnchor?.bottom !== false &&
        (presentedConversation !== activeConversationId || !transcriptLeftBottom),
      preserveScrollAnchor: scrollDetached,
    };
  }

  // Keep desktop virtual rows, their measurements, and their scroll container
  // across tab switches. Freeze their inputs while the pane skips layout/paint.
  let hiddenTranscript = $state.raw<ReturnType<typeof readTranscript>>();
  const transcript = $derived(hiddenTranscript ?? readTranscript());
  $effect.pre(() => {
    const id = activeConversationId;
    hiddenTranscript =
      !pane.markReadWhenVisible && untrack(() => hasLiveDesktopTranscript(id))
        ? untrack(readTranscript)
        : undefined;
  });

  $effect.pre(() => {
    const id = activeConversationId;
    const visible = pane.markReadWhenVisible;
    if (untrack(() => hasLiveDesktopTranscript(id))) return;
    const identity = isDesktop && visible && id && untrack(() => acp.previewIdentity?.(id));
    const host = scrollEl;
    preview = undefined;
    pendingAnchor = undefined;
    buildLive = true;
    if (!host || !identity || !id) return;
    let active = true;
    let frame = 0;
    let fallback: ReturnType<typeof setTimeout> | undefined;
    const mountLiveRows = () => {
      clearTimeout(fallback);
      cancelAnimationFrame(frame);
      if (active) buildLive = true;
    };
    const show = (view?: ViewportPreview) => {
      const current = acp.previewIdentity?.(id);
      if (
        !active ||
        !view ||
        !matchesViewport(view, current) ||
        Math.abs(host.clientWidth - view.width) > 1
      )
        return;
      pendingAnchor = view;
      if (view.anchorOnly) return;
      preview = view;
      buildLive = false;
      // WebKit can suspend animation frames in an occluded window. The
      // retained transcript is inert, so never gate live links on paint alone.
      fallback = setTimeout(mountLiveRows, 250);
      frame = requestAnimationFrame(() => {
        frame = requestAnimationFrame(() => {
          // Let WebKit present this frame before mounting the live row tree.
          setTimeout(mountLiveRows, 0);
        });
      });
    };
    const result = untrack(() => readViewport(identity));
    if (result instanceof Promise)
      void result.then((view) => {
        if (!host.querySelector(`[data-view-id="${CSS.escape(id)}"] .virtual-list__row`))
          show(view);
      });
    else untrack(() => show(result));
    return () => {
      active = false;
      clearTimeout(fallback);
      cancelAnimationFrame(frame);
    };
  });

  // Keep an idle checkpoint as well. WebKit may suspend IndexedDB as soon as
  // a native window closes, before a pagehide write gets a chance to commit.
  $effect.pre(() => {
    const id = activeConversationId;
    const host = scrollEl;
    if (!isDesktop || !pane.markReadWhenVisible || !id || !host) return;
    const session = acp.getSessionByConversationId(id);
    const seq = session?.appliedSeq;
    if (!session || !seq) return;
    let dirty = true;
    const save = () => {
      if (
        !dirty ||
        !host.isConnected ||
        preview?.conversation === id ||
        presentedConversation !== id ||
        seq !== session.appliedSeq ||
        host.querySelector("[data-chat-transcript-content]")?.getAttribute("data-view-id") !== id
      )
        return;
      const identity = acp.previewIdentity?.(id);
      if (
        !identity ||
        identity.seq !== seq ||
        identity.at !== session.appliedAt ||
        identity.binding !==
          JSON.stringify([session.agentServer, session.sessionId, session.appliedLeg])
      )
        return;
      captureViewport(host, identity, scrollManager?.attached ?? true, session.historyStart ?? 1);
      dirty = false;
    };
    let timer = setTimeout(save, 250);
    const schedule = () => {
      dirty = true;
      clearTimeout(timer);
      timer = setTimeout(save, 250);
    };
    const observer = new MutationObserver(schedule);
    observer.observe(host, { childList: true, subtree: true, characterData: true });
    host.addEventListener("scroll", schedule);
    window.addEventListener("pagehide", save);
    return () => {
      clearTimeout(timer);
      observer.disconnect();
      host.removeEventListener("scroll", schedule);
      window.removeEventListener("pagehide", save);
      save();
    };
  });

  // The first slice can be shorter than the viewport. Its final position is
  // unknowable until the prepend determines whether the transcript scrolls.
  // Lay it out underneath the retained view (or before the first reveal).
  let presentedConversation = $state<string | null>(null);
  $effect.pre(() => {
    void activeConversationId;
    presentedConversation = null;
  });
  const openingSession = $derived(acp.getSessionByConversationId(activeConversationId));
  // The virtual window can show an earlier turn. Identify the prompt by
  // timeline key and keep it through steers and completion.
  const promptKey = $derived.by(() => {
    // Keep the previous anchor until a remote turn publishes its first row.
    // The first draft's turn boundary comes just after its initial bubble.
    const start = openingSession?.activeTurnStartIndex;
    if (
      start != null &&
      start > 1 &&
      start < chatSession.events.length &&
      chatSession.events.findLastIndex(
        (event) => event.eventKind === "user_message" && !event.steer,
      ) < start
    )
      return;
    return transcript.items?.findLast(
      (item) =>
        item.kind === "event" && item.event.eventKind === "user_message" && !item.event.steer,
    )?.id;
  });

  $effect(() => {
    const content = transcriptContent;
    const manager = scrollManager;
    const key = promptKey;
    if (!content || !manager || !key || !renderer) return;
    return manager.trackPrompt(
      content,
      key,
      untrack(() => ({
        live: isTurnActive || chatSession.isSending,
        animate: chatSession.isSending && !isTurnActive,
      })),
    );
  });

  const preparingTranscript = $derived(
    isDesktop &&
      activeConversationId &&
      presentedConversation !== activeConversationId &&
      openingSession?.appliedSeq !== undefined &&
      openingSession.sessionId &&
      // During cold catch-up the facade exposes only the display excerpt.
      // Start measuring the authoritative rows when the head is published.
      (openingSession.initialWindowPublished ?? openingSession.appliedSeq) &&
      chatSession.events.length > 0 &&
      !sessionLoadFailed,
  );
  // Keep the already-visible excerpt through the first layout of the full
  // window. Capture it before Svelte replaces the old rows, only on publish.
  let excerpt = $state.raw<ReturnType<typeof snapshotViewport>>();
  $effect.pre(() => {
    const host = scrollEl;
    if (
      preparingTranscript &&
      host &&
      transcriptContent?.dataset.viewId === activeConversationId &&
      transcriptContent?.hasAttribute("data-tail-excerpt")
    ) {
      excerpt = untrack(() => snapshotViewport(host, scrollManager?.attached ?? true));
    } else excerpt = undefined;
  });
  const paintedView = $derived(
    preview ?? (preparingTranscript && !excerpt?.anchorOnly ? excerpt : undefined),
  );
  const transcriptInert = $derived(
    !!paintedView || (!!pendingAnchor?.anchorOnly && !!transcriptContent),
  );
  $effect(() => {
    const host = scrollEl;
    if (!preparingTranscript || !host || !buildLive || !pane.markReadWhenVisible) return;
    const id = activeConversationId;
    const filling = openingSession?.fillingInitialWindow;
    const manager = scrollManager;
    const generation = manager?.inputGeneration;
    const following = pendingAnchor?.bottom !== false && !scrollDetached;
    let cancelled = false;
    let frame = 0;
    let observer: MutationObserver | undefined;
    const content = transcriptContent;
    if (!id || !content || content.dataset.viewId !== id) return;
    function reveal() {
      if (cancelled) return;
      if (
        following &&
        manager?.attached &&
        generation === manager.inputGeneration &&
        !(manager.scrollingUp && generation !== 0)
      )
        manager.scrollToBottom("instant");
      presentedConversation = id;
    }
    const deadline = setTimeout(reveal, 750);
    function settle() {
      if (cancelled || !host || !content) return;
      if (filling && host.scrollHeight <= host.clientHeight) return;
      if (content.querySelector(".markdown[data-markdown-pending]")) {
        if (!observer) {
          observer = new MutationObserver(() => void tick().then(settle));
          observer.observe(content, {
            subtree: true,
            childList: true,
            attributes: true,
            attributeFilter: ["data-markdown-pending"],
          });
        }
        return;
      }
      observer?.disconnect();
      const images = Array.from(content.querySelectorAll("img")).filter(
        (image) => !image.complete && /^(data:|blob:)/.test(image.currentSrc || image.src),
      );
      if (images.length) {
        void Promise.allSettled(images.map((image) => image.decode())).then(() => {
          if (!cancelled) frame = requestAnimationFrame(settle);
        });
        return;
      }
      reveal();
    }
    void tick().then(settle);
    return () => {
      cancelled = true;
      clearTimeout(deadline);
      observer?.disconnect();
      cancelAnimationFrame(frame);
    };
  });

  const anchorStatus = $derived.by(() => {
    const view = pendingAnchor;
    if (!view) return "waiting";
    const current = acp.previewIdentity?.(view.conversation);
    // Mark-read can temporarily invalidate the overview during replay.
    const refreshing = !current && acp.revalidatingOverview;
    if (
      initialLoadError ||
      openingSession?.loadState.status === "failure" ||
      (openingSession?.appliedSeq ?? 0) > view.seq ||
      (!refreshing && !matchesViewport(view, current))
    )
      return "retired";
    if (refreshing || !buildLive || isSessionLoading || openingSession?.appliedSeq !== view.seq)
      return "waiting";
    if (!chatSession.events.length) return "retired";
    return presentedConversation === view.conversation ? "ready" : "waiting";
  });
  $effect(() => {
    const view = pendingAnchor;
    const host = scrollEl;
    if (!view || !host) return;
    if (anchorStatus === "retired") {
      preview = undefined;
      pendingAnchor = undefined;
      buildLive = true;
      if (scrollManager?.attached) void scrollSessionToBottom(view.conversation, scrollManager);
      return;
    }
    const session = openingSession;
    if (anchorStatus !== "ready" || !session) return;
    let active = true;
    const manager = scrollManager;
    if (!manager) return;
    const list = renderer;
    if (!list) return;
    const uninterrupted = () => manager.inputGeneration === 0;
    const timeout = setTimeout(() => {
      if (!active || pendingAnchor !== view) return;
      active = false;
      if (manager.attached && uninterrupted()) manager.scrollToBottom("instant");
      preview = undefined;
      pendingAnchor = undefined;
    }, 1500);
    const frame = requestAnimationFrame(() => {
      void restoreViewport(
        host,
        manager,
        session,
        view,
        () => active && uninterrupted() && pendingAnchor === view,
        (key, offset) => list.scrollToKey(key, offset),
      ).then(() => {
        if (active && pendingAnchor === view) {
          preview = undefined;
          pendingAnchor = undefined;
        }
      });
    });
    return () => {
      active = false;
      clearTimeout(timeout);
      cancelAnimationFrame(frame);
    };
  });

  // ResizeObserver fires after layout. Reconcile the pinned edge in the
  // prepend flush so even the first frame with older rows keeps its place.
  $effect(() => {
    if (!chatSession.timelinePrependCount || !pane.markReadWhenVisible) return;
    const manager = scrollManager;
    const id = activeConversationId;
    void tick().then(() => {
      if (manager === scrollManager && id === activeConversationId) manager?.reconcileContentSize();
    });
  });

  type HiddenScroll = {
    top: number;
    row?: { key: string; offset: number };
    attached: boolean;
    conversationId: string | null;
  };
  let hiddenScroll: HiddenScroll | null = null;
  $effect.pre(() => {
    if (pane.markReadWhenVisible) return;
    if (untrack(() => hasLiveDesktopTranscript(activeConversationId))) return;
    const el = scrollEl;
    if (!el) return;
    hiddenScroll = {
      top: el.scrollTop,
      row: untrack(() => renderer?.visibleRow()),
      attached: scrollManager?.attached ?? true,
      conversationId: untrack(() => activeConversationId),
    };
  });
  $effect(() => {
    if (!pane.markReadWhenVisible) return;
    const saved = hiddenScroll;
    if (!saved) return;
    hiddenScroll = null;
    if (untrack(() => pendingAnchor)) return;
    const el = scrollEl;
    if (!el) return;
    const keepPlace =
      !saved.attached && saved.conversationId === untrack(() => activeConversationId);
    void restoreScrollAfterRemount(el, keepPlace ? saved : null);
  });

  /**
   * Reapplies scroll position after the transcript remounts. Remounting a long
   * virtualized thread re-measures rows over several frames (each pass can
   * grow scrollHeight), so a fixed number of attempts undershoots — keep
   * applying until the height is stable across two frames. `saved === null`
   * means "pin to bottom" (the reader was following the stream).
   */
  async function restoreScrollAfterRemount(el: HTMLElement, saved: HiddenScroll | null) {
    const id = activeConversationId;
    const manager = scrollManager;
    const generation = manager?.inputGeneration;
    await tick();
    let lastHeight = -1;
    for (let attempt = 0; attempt < 30; attempt++) {
      if (
        scrollEl !== el ||
        id !== activeConversationId ||
        pendingAnchor?.conversation === id ||
        manager?.inputGeneration !== generation ||
        manager?.scrollingUp ||
        (!saved && !manager?.attached)
      )
        return;
      if (saved) {
        if (saved.row && (await renderer?.scrollToKey(saved.row.key, saved.row.offset))) return;
        if (generation === manager?.inputGeneration) manager?.restoreDetached(saved.top);
        return;
      }
      el.scrollTop = el.scrollHeight;
      if (el.scrollHeight === lastHeight) return;
      lastHeight = el.scrollHeight;
      await new Promise(requestAnimationFrame);
    }
  }

  $effect(() => {
    if (
      !activeConversationId ||
      activeConversationId === lastScrolledConversationId ||
      chatSession.conversationId !== activeConversationId ||
      chatSession.events.length === 0 ||
      !scrollManager
    ) {
      return;
    }
    const conversationId = activeConversationId;
    const manager = scrollManager;
    lastScrolledConversationId = conversationId;
    if (!pendingAnchor || pendingAnchor.bottom) void scrollSessionToBottom(conversationId, manager);
  });

  // Point the git working-tree tracker at the active conversation's worktree
  // on hosts that show the review bar (desktop + VS Code).
  $effect.pre(() => {
    const path = supportsReviewBar ? terminalScopePath : undefined;
    gitChanges.setWorktreePath(path);
    if (path && hostId !== "local") return host.retainWorkspace?.(path);
  });

  // Refresh git status when files change (debounced — agent edits arrive in
  // bursts), after in-app git mutations, and on window focus as a safety net
  // for changes made while the app was unfocused. The desktop file-watcher
  // events never fire off desktop; VS Code relies on window focus and
  // turn-completion refreshes.
  $effect(() => {
    if (!supportsReviewBar) return;

    const onFileTreeChanged = (event: Event) => {
      const detail = (event as CustomEvent<DesktopFileTreeChangedEventDetail>).detail;
      if (!gitChanges.affectsWorktree(detail)) return;
      gitChanges.scheduleRefresh();
    };
    const onGitChanged = () => gitChanges.refreshNow();
    const onWindowFocus = () => gitChanges.scheduleRefresh();

    hostEvents.addEventListener(DESKTOP_FILE_TREE_CHANGED_EVENT, onFileTreeChanged);
    hostEvents.addEventListener(DESKTOP_GIT_CHANGED_EVENT, onGitChanged);
    window.addEventListener("focus", onWindowFocus);
    return () => {
      hostEvents.removeEventListener(DESKTOP_FILE_TREE_CHANGED_EVENT, onFileTreeChanged);
      hostEvents.removeEventListener(DESKTOP_GIT_CHANGED_EVENT, onGitChanged);
      window.removeEventListener("focus", onWindowFocus);
    };
  });

  // Refresh when a turn finishes: the file watcher usually catches edits
  // mid-turn, but a final refresh guarantees the summary reflects the turn's
  // end state (and catches gitignored-path edge cases the watcher may skip).
  let wasTurnActive = false;
  $effect(() => {
    const active = isTurnActive;
    if (wasTurnActive && !active && supportsReviewBar) {
      gitChanges.scheduleRefresh();
    }
    wasTurnActive = active;
  });

  function updateTranscriptOverflow(element = scrollEl): void {
    if (!element) {
      hasTranscriptTopOverflow = false;
      hasTranscriptBottomOverflow = false;
      return;
    }
    hasTranscriptTopOverflow = element.scrollTop > 1;
    hasTranscriptBottomOverflow =
      element.scrollHeight - element.scrollTop - element.clientHeight > 1;
  }

  function trackTranscriptLeftBottom(element = scrollEl): void {
    if (!element) return;
    const top = element.scrollTop;
    // Upward only: a pin moves scrollTop down, and its scroll event can land
    // after more rows have grown the distance again.
    const movedUp = top < lastTranscriptScrollTop - 0.5;
    lastTranscriptScrollTop = top;
    if (transcriptAtBottom(element)) transcriptLeftBottom = false;
    else if (movedUp) transcriptLeftBottom = true;
  }

  function transcriptAtBottom(element: HTMLElement): boolean {
    return element.scrollHeight - element.scrollTop - element.clientHeight <= 1;
  }

  let olderRequest: { session: typeof openingSession; request: Promise<void> } | undefined;
  let failedPage:
    | { session: typeof openingSession; seq: number | undefined; until: number }
    | undefined;
  function loadEarlierAtTop() {
    const session = openingSession;
    if (
      !scrollEl ||
      scrollEl.scrollTop >= 320 ||
      !session?.appliedSeq ||
      !session.hasOlder ||
      pendingAnchor ||
      (failedPage?.session === session &&
        failedPage.seq === session.historyStart &&
        performance.now() < failedPage.until)
    )
      return;
    if (olderRequest?.session === session) return;
    const request = session.loadOlder?.();
    if (!request) return;
    olderRequest = { session, request };
    void request
      .catch((error) => {
        failedPage = { session, seq: session.historyStart, until: performance.now() + 1000 };
        console.warn("Loading earlier turns failed", error);
      })
      .finally(async () => {
        await tick();
        if (olderRequest?.request === request) olderRequest = undefined;
      });
  }

  function scroller(el: HTMLDivElement) {
    // The DOM node survives selection changes. Give each transcript its own
    // follow state, gesture generation and pending layout reconciliations.
    void activeConversationId;
    // A short first window may have no scroll range. Backward intent at its
    // upper edge still needs to reach history on a trackpad or touchscreen.
    const wheel = (event: WheelEvent) => {
      if (event.deltaY < 0) loadEarlierAtTop();
    };
    let touchY = 0;
    const touchStart = (event: TouchEvent) => {
      touchY = event.touches[0]?.clientY ?? 0;
    };
    const touchMove = (event: TouchEvent) => {
      const y = event.touches[0]?.clientY ?? touchY;
      if (y > touchY) loadEarlierAtTop();
      touchY = y;
    };
    el.addEventListener("wheel", wheel, { passive: true });
    el.addEventListener("touchstart", touchStart, { passive: true });
    el.addEventListener("touchmove", touchMove, { passive: true });
    scrollEl = el;
    const manager = new ScrollManager(el, (attached) => (scrollDetached = !attached));
    scrollManager = manager;
    scrollDetached = false;
    transcriptLeftBottom = false;
    lastTranscriptScrollTop = el.scrollTop;
    updateTranscriptOverflow(el);

    let animationFrame = 0;
    const scheduleOverflowUpdate = () => {
      cancelAnimationFrame(animationFrame);
      animationFrame = requestAnimationFrame(() => updateTranscriptOverflow(el));
    };
    const resizeObserver = new ResizeObserver(() => {
      // Resize delivery precedes paint. Updating only the scroll offset here
      // keeps late markdown and image layout pinned in that same paint.
      manager.reconcileContentSize();
      // A pin, or content shrinking up to the reader, can reach the bottom
      // without a scroll event at the bottom. Clear the flag in this frame.
      if (transcriptAtBottom(el)) transcriptLeftBottom = false;
      // A pin paused by wheel intent over a nested scroller moves nothing, so
      // no scroll event reports the gap. Past the overscan, a tail-anchored
      // window would unmount the rows the reader is looking at.
      else if (el.scrollHeight - el.scrollTop - el.clientHeight > OVERSCAN_PX)
        transcriptLeftBottom = true;
      scheduleOverflowUpdate();
    });
    resizeObserver.observe(el);
    // The desktop review inset changes padding without resizing the content box.
    let observedContent = el.firstElementChild;
    if (observedContent) resizeObserver.observe(observedContent, { box: "border-box" });

    const mutationObserver = new MutationObserver(() => {
      const nextContent = el.firstElementChild;
      if (nextContent !== observedContent) {
        if (observedContent) resizeObserver.unobserve(observedContent);
        observedContent = nextContent;
        if (observedContent) resizeObserver.observe(observedContent, { box: "border-box" });
      }
      scheduleOverflowUpdate();
    });
    mutationObserver.observe(el, { childList: true });

    return () => {
      cancelAnimationFrame(animationFrame);
      el.removeEventListener("wheel", wheel);
      el.removeEventListener("touchstart", touchStart);
      el.removeEventListener("touchmove", touchMove);
      mutationObserver.disconnect();
      resizeObserver.disconnect();
      manager.disconnect();
      if (scrollManager === manager) scrollManager = undefined;
      if (scrollEl === el) scrollEl = undefined;
    };
  }

  let remoteDisconnected = $derived(Boolean($appState.environment.isRemote && acp.disconnected));

  async function scrollToRow(key: string, offsetPx: number) {
    // Stop following new messages, which would pull the reader back down.
    if (scrollEl) scrollManager?.restoreDetached(scrollEl.scrollTop);
    return (await renderer?.scrollToKey(key, offsetPx)) ?? false;
  }

  function onSubmit() {
    if (draftId) projects.draftWorkspaceProgress?.delete(draftId);
    // A routed submission opens its conversation on the destination. The
    // source pane still holds an empty draft when the user comes back.
    if (isNewConversation && !workspaceTarget) centerNewConversationComposer = false;
    scrollManager?.scrollToBottom();
  }

  async function scrollSessionToBottom(conversationId: string, manager: ScrollManager) {
    const generation = manager.inputGeneration;
    await tick();
    if (
      !scrollDetached &&
      !(manager.scrollingUp && generation !== 0) &&
      generation === manager.inputGeneration &&
      activeConversationId === conversationId &&
      scrollManager === manager &&
      !(pendingAnchor?.conversation === conversationId && !pendingAnchor.bottom)
    )
      manager.scrollToBottom("instant");
  }

  function defaultConversationCwd(): string {
    if (isDesktop) {
      return (
        desktopLaunchWorktreeProject?.path ?? firstProject?.path ?? resolveSessionCwd($appState)
      );
    }
    return acpProtocolCwd(acpWorkspaceFolders($appState), resolveSessionCwd($appState));
  }

  function pendingConversationCwd(): string {
    return chatSession.pendingConversationId && chatSession.pendingSessionCwd
      ? chatSession.pendingSessionCwd
      : defaultConversationCwd();
  }

  function resolveTerminalScopePath(cwd: string): string {
    return resolveDesktopWorkspaceRoot(cwd);
  }

  function desktopTargetKind(path: string): "project" | "workspace" {
    const target = projects.projects.find(
      (project) => normalizeWorkspacePath(project.path) === normalizeWorkspacePath(path),
    );
    return target?.isWorktree ? "workspace" : "project";
  }

  function resolveDesktopWorkspaceRoot(cwd: string): string {
    const normalizedCwd = normalizeWorkspacePath(cwd);
    const project = projects.projects
      .filter((candidate) => pathContains(candidate.path, normalizedCwd))
      .sort(
        (left, right) =>
          normalizeWorkspacePath(right.path).length - normalizeWorkspacePath(left.path).length,
      )
      .at(0);

    return project?.path ?? cwd;
  }

  function pathContains(parentPath: string, path: string): boolean {
    const parent = normalizeWorkspacePath(parentPath);
    if (!parent || !path) return false;
    return path === parent || path.startsWith(`${parent}/`);
  }

  function normalizeWorkspacePath(path: string): string {
    let normalized = path.trim().replace(/\\/g, "/").replace(/\/+/g, "/");
    if (normalized.length > 1) {
      normalized = normalized.replace(/\/+$/g, "");
    }
    if (/^[A-Z]:\//.test(normalized)) {
      normalized = normalized[0].toLowerCase() + normalized.slice(1);
    }
    return normalized;
  }

  function setupOutputKey(output: AcpSetupScriptOutput): string {
    return `${normalizeWorkspacePath(output.path)}:${output.startedAt}`;
  }

  function pathBasename(path: string): string {
    return normalizeWorkspacePath(path).split("/").at(-1) || path;
  }

  function onInterrupt() {
    const declines = elicitation.declineAllForChat(
      chatSession.sessionId,
      chatSession.sessionAgentServer,
    );
    void chatSession.cancel({ sendQueuedPrompt: true }, declines);
  }

  function onSendQueuedNow(id?: string) {
    if (chatSession.canSteerPrompt) {
      void chatSession.steerQueuedPrompt(id);
      return;
    }
    if (!isTurnActive) {
      chatSession.sendQueuedPrompt(id);
      return;
    }
    if (!chatSession.canEnqueuePrompt) return;
    chatSession.prioritizeQueuedPrompt(id);
    onInterrupt();
  }

  function clampDesktopTerminalWidth(width: number): number {
    return Math.min(Math.max(width, DESKTOP_TERMINAL_MIN_WIDTH), DESKTOP_TERMINAL_MAX_WIDTH);
  }

  function getSavedDesktopTerminalWidth(): number {
    const value = window.localStorage.getItem(DESKTOP_TERMINAL_WIDTH_STORAGE_KEY);
    if (!value) return DESKTOP_TERMINAL_DEFAULT_WIDTH;

    const parsed = Number.parseInt(value, 10);
    if (Number.isNaN(parsed)) return DESKTOP_TERMINAL_DEFAULT_WIDTH;

    return clampDesktopTerminalWidth(parsed);
  }

  function setDesktopTerminalWidth(width: number) {
    desktopTerminalWidth = clampDesktopTerminalWidth(width);
    window.localStorage.setItem(
      DESKTOP_TERMINAL_WIDTH_STORAGE_KEY,
      desktopTerminalWidth.toString(),
    );
  }

  function startDesktopTerminalResize(event: MouseEvent) {
    if (!usesLegacyTerminalPanel) return;

    desktopTerminalResizeStartX = event.clientX;
    desktopTerminalResizeStartWidth = desktopTerminalWidth;
    desktopTerminalResizing = true;
    document.body.classList.add("desktop-terminal-resizing");
    event.preventDefault();
  }

  function moveDesktopTerminalResize(event: MouseEvent) {
    if (!desktopTerminalResizing) return;

    setDesktopTerminalWidth(
      desktopTerminalResizeStartWidth - event.clientX + desktopTerminalResizeStartX,
    );
  }

  function stopDesktopTerminalResize() {
    if (!desktopTerminalResizing) return;

    desktopTerminalResizing = false;
    document.body.classList.remove("desktop-terminal-resizing");
  }

  function toolCallForPermission(toolCallId: string): ToolCall | undefined {
    return chatSession.events.find(
      (event): event is ToolCall => isToolCall(event) && event.toolCallId === toolCallId,
    );
  }

  async function handleAuthenticate(methodId: string) {
    const agentServer = chatSession.activeAgentServer;
    const method = acp.agents
      .authMethodsForAgent(agentServer)
      .find((candidate) => candidate.id === methodId);
    if ($appState.environment.isRemote) {
      const identity = acp.agents.getInitializeResponse?.(agentServer)?.agentInfo?.name;
      const codex = identity === "@agentclientprotocol/codex-acp" || agentServer === "codex-acp";
      const device = codex && (methodId === "chat-gpt" || methodId === "chat-gpt-device-code");
      if (!(device || methodId === "camber-codex-device" || methodId === "camber-claude-account")) {
        attemptedAuthMethodByAgent = { ...attemptedAuthMethodByAgent, [agentServer]: methodId };
        return;
      }
      try {
        const launched = await handleTerminalAuthenticate(
          {
            type: "terminal",
            id: device ? "camber-codex-device" : methodId,
            name: method?.name ?? methodId,
          },
          agentServer,
        );
        if (!launched) throw new Error("The server did not open a login terminal.");
        attemptedAuthMethodByAgent = { ...attemptedAuthMethodByAgent, [agentServer]: methodId };
      } catch (error) {
        rpc.showInfoMessage(
          error instanceof Error ? error.message : String(error),
          InfoMessageType.error,
        );
      }
      return;
    }
    if (method?.type === "terminal") {
      // Only record the attempt once the login terminal actually launched:
      // the launch can fail (no command, no tab) and the panel must not
      // offer "I'm logged in" for a flow that never started.
      if (await handleTerminalAuthenticate(method, agentServer)) {
        attemptedAuthMethodByAgent = { ...attemptedAuthMethodByAgent, [agentServer]: methodId };
      }
      return;
    }

    // Non-terminal flows resolve outside the app (browser); mark the attempt
    // up front so the confirmation UI is available while authenticate blocks.
    attemptedAuthMethodByAgent = { ...attemptedAuthMethodByAgent, [agentServer]: methodId };
    await acp.agents.authenticate(methodId, agentServer);
    await continueAfterAuthenticated(agentServer);
  }

  // "I'm logged in": the user says they completed the login that runs outside
  // this panel (terminal TUI, browser). Verify with a fresh config probe — an
  // agent that still lacks credentials fails it and re-marks auth required
  // (for Claude the helper checks `--cli auth status` during the probe), so a
  // premature click keeps the panel and an honest one dismisses it.
  async function handleConfirmLoggedIn() {
    const agentServer = chatSession.activeAgentServer;
    if (authConfirmInProgressFor[agentServer]) return;
    authConfirmInProgressFor = { ...authConfirmInProgressFor, [agentServer]: true };
    try {
      await acp.agents.refreshCachedConfig(
        agentServer,
        chatSession.pendingSessionCwd ??
          acpProtocolCwd(currentACPWorkspaceFolders, resolveSessionCwd($appState)),
        { fresh: true },
      );
      if (!acp.agents.authRequiredForAgent(agentServer)) {
        // The verification probe above already refreshed the config cache;
        // a second refresh here would only prolong the confirmation spinner.
        await continueAfterAuthenticated(agentServer, { skipConfigRefresh: true });
      }
    } finally {
      const next = { ...authConfirmInProgressFor };
      delete next[agentServer];
      authConfirmInProgressFor = next;
    }
  }

  // "Try again": abandon the attempted method and reshow the login buttons.
  function handleAuthTryAgain() {
    const agentServer = chatSession.activeAgentServer;
    stopTerminalAuthPolling(agentServer);
    const pending = { ...pendingTerminalAuthMethodByAgent };
    delete pending[agentServer];
    pendingTerminalAuthMethodByAgent = pending;
    const attempted = { ...attemptedAuthMethodByAgent };
    delete attempted[agentServer];
    attemptedAuthMethodByAgent = attempted;
    acp.agents.clearNonSessionError(agentServer);
  }

  async function handleRetryAuthentication(methodId: string) {
    if ($appState.environment.isRemote) return handleAuthenticate(methodId);
    const agentServer = chatSession.activeAgentServer;
    const method = acp.agents
      .authMethodsForAgent(agentServer)
      .find((candidate) => candidate.id === methodId);
    if (method?.type === "terminal") {
      await handleTerminalAuthenticate(method, agentServer);
      return;
    }

    const authUri = acp.agents.authUriForAgent(agentServer);
    if (authUri) {
      rpc.openExternalURL(authUri);
      return;
    }

    await handleAuthenticate(methodId);
  }

  async function continueAfterAuthenticated(
    agentServer: string,
    options: { skipConfigRefresh?: boolean } = {},
  ) {
    if (acp.agents.authRequiredForAgent(agentServer)) return;
    stopTerminalAuthPolling(agentServer);
    const next = { ...pendingTerminalAuthMethodByAgent };
    delete next[agentServer];
    pendingTerminalAuthMethodByAgent = next;
    const attempted = { ...attemptedAuthMethodByAgent };
    delete attempted[agentServer];
    attemptedAuthMethodByAgent = attempted;
    if (options.skipConfigRefresh) return;
    await acp.agents.refreshCachedConfig(
      agentServer,
      chatSession.pendingSessionCwd ??
        acpProtocolCwd(currentACPWorkspaceFolders, resolveSessionCwd($appState)),
    );
  }

  function projectDisplayNameForPath(path: string | null | undefined): string | undefined {
    if (!path) return undefined;
    const normalizedPath = normalizeWorkspacePath(path);
    const project = projects.projects.find(
      (candidate) => normalizeWorkspacePath(candidate.path) === normalizedPath,
    );
    return projectDisplayName(project);
  }

  function projectDisplayName(
    project: (typeof projects.projects)[number] | undefined,
  ): string | undefined {
    return project ? project.nickname || project.name : undefined;
  }

  /** Returns whether the login terminal was actually launched. */
  async function handleTerminalAuthenticate(
    method: ACPAuthMethodTerminal,
    agentServer: string,
  ): Promise<boolean> {
    const remoteLogin =
      $appState.environment.isRemote &&
      (method.id === "camber-claude-account" || method.id === "camber-codex-device");
    // Login PTYs resolve the configured provider and its environment on the daemon.
    const command = remoteLogin
      ? { command: agentServer, env: undefined }
      : terminalAuthCommand(method, agentServer);
    if (!command) {
      rpc.showInfoMessage(
        `Unable to run ${method.name}: the agent did not provide a CLI command and no configured agent command was found.`,
        InfoMessageType.error,
      );
      return false;
    }

    const worktreePath =
      terminalScopePath || currentConversationCwd || resolveSessionCwd($appState);
    // Auth commands open in the bottom panel rather than a main split tab, so
    // the login shell sits alongside the chat instead of replacing it.
    const launch = remoteLogin
      ? { command: command.command, commandMode: "agentLogin" as const }
      : {};
    const tab =
      terminalSurface === "external" && openExternalTerminal
        ? await openExternalTerminal(worktreePath, {
            ...launch,
            env: command.env,
            placement: "bottomPanel",
          })
        : await assistantTerminals.createTab(
            worktreePath,
            launch.command,
            command.env,
            launch.commandMode,
          );
    if (usesLegacyTerminalPanel) {
      terminalCollapsed = false;
    }
    if (!tab) return false;

    if (!remoteLogin) {
      await delay(100);
      await assistantTerminals.write(tab.id, `${command.command.trim()}\n`);
    }
    pendingTerminalAuthMethodByAgent = {
      ...pendingTerminalAuthMethodByAgent,
      [agentServer]: method.id,
    };
    if (!remoteLogin) startTerminalAuthPolling(method.id, agentServer);
    return true;
  }

  function startTerminalAuthPolling(methodId: string, agentServer: string): void {
    stopTerminalAuthPolling(agentServer);
    const controller = new AbortController();
    terminalAuthPollControllers.set(agentServer, controller);
    void pollTerminalAuthentication(methodId, agentServer, controller);
  }

  function stopTerminalAuthPolling(agentServer: string): void {
    terminalAuthPollControllers.get(agentServer)?.abort();
    terminalAuthPollControllers.delete(agentServer);
  }

  async function pollTerminalAuthentication(
    methodId: string,
    agentServer: string,
    controller: AbortController,
  ): Promise<void> {
    try {
      while (!controller.signal.aborted) {
        await delay(TERMINAL_AUTH_POLL_INTERVAL_MS);
        if (controller.signal.aborted) return;

        if (!acp.agents.authRequiredForAgent(agentServer)) {
          await continueAfterAuthenticated(agentServer);
          return;
        }
        if (pendingTerminalAuthMethodByAgent[agentServer] !== methodId) return;

        const result = await acp.agents.probeAuthentication(methodId, agentServer);
        if (controller.signal.aborted) return;
        if (result === "authenticated") {
          await continueAfterAuthenticated(agentServer);
          return;
        }
        if (result === "failed") {
          const next = { ...pendingTerminalAuthMethodByAgent };
          delete next[agentServer];
          pendingTerminalAuthMethodByAgent = next;
          return;
        }
      }
    } finally {
      if (terminalAuthPollControllers.get(agentServer) === controller) {
        terminalAuthPollControllers.delete(agentServer);
      }
    }
  }

  function terminalAuthCommand(
    method: ACPAuthMethodTerminal,
    agentServer: string,
  ): { command: string; env?: Record<string, string> } | null {
    const servers = resolveAgentServers($appState.userSettings.acpAgentServers);
    const configured = servers[agentConfigKey(agentServer, servers)];
    const command =
      configured?.type === "native" ? method.command : configured?.command || method.command;
    if (!command) return null;

    const args = configured?.command
      ? [...(configured.args ?? []), ...(method.args ?? [])]
      : (method.args ?? []);
    const env = { ...(configured?.env ?? {}), ...(method.env ?? {}) };
    return {
      command: [command, ...args].map(shellQuote).join(" "),
      env: Object.keys(env).length > 0 ? env : undefined,
    };
  }

  function shellQuote(value: string): string {
    // The command string is written to the host's terminal, so it must be quoted for that
    // terminal's shell. The VS host runs it through cmd.exe (see AssistantTerminalManager),
    // which doesn't understand POSIX single-quote quoting - feeding it a single-quoted path
    // makes cmd treat the leading quote as part of the filename. Quote for cmd on Windows and
    // for POSIX shells everywhere else.
    if (isWindowsOperatingSystem($appState.environment.operatingSystem)) {
      return windowsShellQuote(value);
    }
    if (/^[A-Za-z0-9_/:=-]+$/.test(value)) return value;
    return `'${value.replace(/'/g, "'\\''")}'`;
  }

  function windowsShellQuote(value: string): string {
    if (value === "") return '""';
    // Drive-letter paths (backslashes, colon, dots) are valid bare tokens in cmd; only wrap
    // when the value contains a space or a cmd metacharacter, doubling embedded quotes.
    if (/^[A-Za-z0-9_.:/\\=-]+$/.test(value)) return value;
    return `"${value.replace(/"/g, '""')}"`;
  }

  function delay(ms: number): Promise<void> {
    return new Promise((resolve) => window.setTimeout(resolve, ms));
  }
</script>

<svelte:window
  onmousemove={(event) => moveDesktopTerminalResize(event)}
  onmouseup={() => stopDesktopTerminalResize()}
/>

{#snippet chatPaneContent()}
  <div class="relative flex h-full min-w-0 flex-col">
    {#if showConversationHeader}
      <AcpConversationHeader
        showSidebarActions={sidebarCollapsed}
        sidebarWidth={desktopSidebarWidth}
        newConversationDisabled={conversations.refreshState.status === "loading"}
        supportsTerminalPanel={usesLegacyTerminalPanel}
        terminalPanelOpen={!terminalCollapsed}
        {desktopOpenTargetKind}
        desktopOpenTargetPath={terminalScopePath}
        {desktopInstanceWorktreeName}
        {editorSurface}
        onExpandSidebar={() => hostSidebar?.onExpand?.()}
        onNewConversation={() => onNewConversation()}
        onToggleTerminalPanel={() => (terminalCollapsed = !terminalCollapsed)}
        onViewTrajectory={() => (trajectoryViewerOpen = true)}
        onSaveTrajectory={() => void saveTrajectory()}
      />
    {/if}

    <!-- overflow-clip, not hidden: a hidden box is still programmatically
           scrollable, so the editor's caret-reveal could scroll the pane
           itself and push the new-conversation header out the top. -->
    <div
      class="relative min-h-0 flex-1 overflow-clip"
      bind:this={conversationAreaEl}
      style:--acp-conversation-area-height={conversationAreaHeight
        ? `${conversationAreaHeight}px`
        : undefined}
    >
      {#key annotations.draft}
        <AnnotationPopover {annotations} root={transcriptContent} {scrollToRow} />
      {/key}
      <!-- For a fresh draft, the transcript's top auto margin and the composer's
             bottom auto margin split the free pane height around the complete stack.
             When the stack outgrows a short pane, the empty-state scroller's
             shrink-[100] sacrifices the roundel before the composer (shrink 1)
             gives up any height. -->
      <div
        class="relative flex h-full min-w-0 flex-col"
        class:select-none={shouldCenterComposer}
        data-new-conversation-view-centered={shouldCenterComposer}
      >
        {#if paintedView}
          {@const view = paintedView}
          <div
            data-viewport-preview
            inert
            aria-hidden="true"
            class="bg-psx-editor-background pointer-events-none absolute inset-x-0 top-0 z-10 overflow-hidden"
            style:height={(viewportHeight || view.height) + "px"}
            {@attach (el) => {
              paintViewport(el, view);
            }}
          ></div>
        {/if}
        {#if pendingAnchor?.anchorOnly && !(initialLoadError || shouldWaitForInitialProject || shouldWaitForLocalDraft || isBlockingSessionLoading)}
          <div
            class="pointer-events-none absolute inset-x-0 top-0 z-10 flex items-center justify-center"
            style:height={viewportHeight + "px"}
            role="status"
            aria-label="Loading conversation"
          >
            <Spinner size={24} />
          </div>
        {/if}
        <div
          class={[
            shouldCenterComposer
              ? "mt-auto min-h-0 shrink-[100] overflow-y-auto"
              : "flex-1 overflow-y-auto",
            isDesktop && "desktop-transcript-scroller",
          ]}
          data-chat-transcript-scroller
          bind:clientHeight={viewportHeight}
          data-transcript-inert={transcriptInert ? "" : undefined}
          inert={transcriptInert}
          data-overflow-top={hasTranscriptTopOverflow}
          data-overflow-bottom={hasTranscriptBottomOverflow}
          onscroll={() => {
            updateTranscriptOverflow();
            trackTranscriptLeftBottom();
            if (scrollDetached) loadEarlierAtTop();
          }}
          {@attach scroller}
        >
          {#if initialLoadError || shouldWaitForInitialProject || shouldWaitForLocalDraft || isBlockingSessionLoading}
            <div
              class="text-psx-foreground-tertiary flex h-full w-full flex-col items-center justify-center gap-2 text-xs"
              role="status"
              aria-label={initialLoadError ? "Conversation unavailable" : "Loading conversation"}
            >
              {#if initialLoadError}
                <span>{initialLoadError}</span>
                <button
                  type="button"
                  class="text-psx-link cursor-pointer hover:underline"
                  disabled={retryingInitialLoad}
                  onclick={() => void retryInitialLoad()}>Try again</button
                >
              {:else}
                <Spinner size={24} />
                <span>Loading conversation…</span>
              {/if}
            </div>
          {:else if pendingRemotePrompt || chatSession.events.length > 0 || hasTranscriptError || (!readOnlyPreview && (chatSession.compacting || chatSession.pendingPermissionRequests.length > 0))}
            <div
              data-chat-transcript-content
              bind:this={transcriptContent}
              data-tail-excerpt={openingSession?.initialWindowPublished === false ? "" : undefined}
              style:visibility={(preparingTranscript && !excerpt?.anchorOnly) ||
              pendingAnchor?.anchorOnly
                ? "hidden"
                : undefined}
              data-view-id={chatSession.conversationId}
              class={[
                "relative mx-auto flex w-full flex-col gap-2.5",
                hasTranscriptError && !chatSession.events.length && "min-h-full justify-end",
                !promptKey &&
                  !scrollDetached &&
                  acp.getSessionByConversationId(activeConversationId)?.fillingInitialWindow &&
                  "min-h-full justify-end",
                isMobile ? "px-3 py-4" : "px-4 py-10",
              ]}
              style:max-width={CHAT_CONTENT_MAX_WIDTH}
              style:padding-bottom={isDesktop && desktopConversationOverlaysInset > 0
                ? `calc(2.5rem + ${desktopConversationOverlaysInset}px + 0.625rem)`
                : undefined}
              {@attach transcriptImageContextMenu}
            >
              {#if chatSession.loadingOlder}<div
                  class="pointer-events-none absolute inset-x-0 top-1 flex justify-center"
                >
                  <Spinner size={24} />
                </div>{/if}
              <Boundary name="ACPSessionEvents">
                {#snippet failed(_error, _reset)}
                  <div
                    class="border-psx-border bg-psx-editor-background text-psx-foreground-secondary shadow-low dark:shadow-low-dark self-start rounded-lg border px-2.5 py-2 text-xs"
                  >
                    <span>The session transcript could not be rendered.</span>
                  </div>
                {/snippet}

                <!-- Key by conversation so the renderer's expanded-thought pins
                       (kept by index) reset per transcript and cannot bleed across
                       conversations that reuse the same event indices. -->
                {#key chatSession.conversationId}
                  <!-- Wait for the scroll container's element before rendering
                         the transcript: without it the renderer can't window, so
                         opening an already-populated long thread would render every
                         row once before correcting on the next tick. `scrollEl` is
                         set by the scroller attachment above and persists across
                         conversation switches, so this only defers the very first
                         mount by a frame. A hidden mobile transcript can still
                         unmount and restore its scroll position when shown. -->
                  {#if scrollEl && (pane.markReadWhenVisible || hiddenTranscript) && buildLive}
                    <SessionEventsRenderer
                      bind:this={renderer}
                      {...transcript}
                      scrollElement={scrollEl}
                    />
                  {/if}
                {/key}
              </Boundary>
              {#if !readOnlyPreview}
                {#if chatSession.promptError}
                  <AcpPromptError
                    error={chatSession.promptError.error}
                    isStreaming={chatSession.isPrompting}
                    onRetry={() => void chatSession.retryLastPrompt()}
                  />
                {:else if chatSession.error}
                  <div role="status">
                    <AcpPromptError
                      error={chatSession.error}
                      prefix="Error"
                      buttonLabel="Reconnect"
                      isStreaming={chatSession.isPrompting}
                      onRetry={() => void chatSession.retryAfterError()}
                    />
                  </div>
                {/if}
                {#if chatSession.setupStatus}
                  <div class="flex h-7 items-center">
                    <StreamingIndicator label={chatSession.setupStatus} />
                  </div>
                {:else if mountWorkingIndicator}
                  <!-- Stay mounted for the whole turn so the shimmer never restarts.
                         While a permission request is pending we collapse the row to
                         height 0 instead of unmounting, then reveal the still-running
                         animation once it resolves — toggling `showWorkingIndicator`
                         only swaps a class, so the element (and its CSS animation) is
                         never torn down. -->
                  <div
                    class={[
                      "flex items-center gap-2 overflow-hidden",
                      showWorkingIndicator ? "h-7" : "h-0",
                    ]}
                    aria-hidden={!showWorkingIndicator}
                  >
                    <StreamingIndicator
                      iconUrl={streamingIndicatorIconUrl}
                      tint={streamingIndicatorTint}
                    />
                  </div>
                {/if}
                <CompactionBanner />
                {#each chatSession.pendingPermissionRequests as request, index (request.id)}
                  <Boundary name={`ACPPermissionRequest:${request.id}`}>
                    {@const toolCallContext = toolCallForPermission(request.toolCall.toolCallId)}
                    {#snippet failed(_error, _reset)}
                      <div
                        class="border-psx-border bg-psx-editor-background text-psx-foreground-secondary shadow-high dark:shadow-high-dark isolate flex max-w-full shrink-0 flex-col overflow-hidden rounded-xl border p-3 text-xs"
                      >
                        <span>This permission request could not be rendered.</span>
                      </div>
                    {/snippet}

                    <PermissionRequest
                      {request}
                      {toolCallContext}
                      shortcutsActive={pane.shortcutsActive && index === 0}
                    />
                  </Boundary>
                {/each}
                <AssistantLiveRegion {isTurnActive} {hasPendingPermissionRequests} />
              {/if}
            </div>
          {:else if chatSession.historyReloadPending}
            <!-- A running conversation whose history reloads when its turn
                 ends: its live updates render here as they arrive. -->
            <div class="h-full w-full" data-testid="history-reload-pending"></div>
          {:else if chatSession.historyUnavailable}
            <div class="flex h-full w-full flex-col items-center justify-center">
              <!-- canPrompt mirrors the composer's disabled conditions below:
                     the notice must not promise "keep prompting here" over an
                     inert editor. -->
              <AcpHistoryUnavailableNotice
                onRetry={readOnlyPreview || chatSession.isSessionSetupPending
                  ? undefined
                  : () => void chatSession.retryHistoryUnavailable()}
                canPrompt={!readOnlyPreview &&
                  !noAuthenticatedAgentAvailable &&
                  !chatSession.isReadOnly &&
                  !chatSession.isSessionSetupPending &&
                  !hasPendingElicitation}
              />
            </div>
          {:else}
            <div class="flex h-full w-full flex-col items-center">
              <ChatEmptyState
                showConversationControls={false}
                showLeadingControls={false}
                centeredLayout={shouldCenterComposer}
                showHeader={false}
                compact={isMobile}
                hero={isDesktop}
              />
            </div>
          {/if}
        </div>

        {#if !shouldWaitForInitialProject && !shouldWaitForLocalDraft}
          <div
            data-acp-composer
            data-new-conversation-centered={shouldCenterComposer}
            data-centered-composer-constrained={constrainCenteredComposer}
            class={[
              "relative mx-auto flex w-full flex-col",
              // shrink-0 keeps the prompt at its natural height against the
              // transcript, but this column also holds the elicitation form,
              // which can be taller than the whole pane. max-h-full clamps
              // the column to the conversation area so the prompt can never
              // be pushed out the bottom of that overflow-clip box (and off
              // the window); the form's shrink-[100] absorbs the deficit.
              constrainCenteredComposer ? "min-h-0" : "max-h-full shrink-0",
              isDesktop && "z-10",
              shouldCenterComposer ? "mb-auto gap-5" : "gap-2.5",
              isMobile ? "px-4 pb-[calc(env(safe-area-inset-bottom)+16px)] pt-1" : "px-2.5 pb-2.5",
            ]}
            style:max-width={CHAT_CONTENT_MAX_WIDTH}
            style:--desktop-conversation-overlays-height={`${desktopConversationOverlaysInset}px`}
            style:--psx-composer-font-size={composerFontSize}
          >
            {#if shouldCenterComposer}
              <!-- The header stays visible while the selected agent awaits
                     login: the composer is inert then, but the agent picker is
                     how the user reaches an agent they CAN use. -->
              {#if workspaceCreation}
                <div
                  class="text-psx-foreground-secondary mx-auto max-w-full break-words py-2 text-center text-xl leading-tight"
                  data-testid="empty-state-container"
                >
                  Start a new conversation {#if workspaceCreation.hostName}on <span
                      class="text-psx-foreground-primary">{workspaceCreation.hostName}</span
                    >{/if}
                  in
                  <span class="text-psx-foreground-primary">{workspaceCreation.projectName}</span>
                </div>
              {:else if noConfiguredAgents && isMobile}
                <p class="text-psx-foreground-secondary text-center">
                  Set up an agent in Amber on your Mac to start a conversation.
                </p>
              {:else if noConfiguredAgents && !showLaunchChatActions && !showWorkspacePickers}
                <AcpSetupAgentDropzone
                  label="Set up an agent"
                  claudeIconUrl={claudeSetupIconUrl}
                  codexIconUrl={codexSetupIconUrl}
                  onSetup={() => onShowAgentSettings()}
                />
              {:else if isDesktop && (!noConfiguredAgents || showWorkspacePickers)}
                <div
                  class="mx-auto flex w-fit min-w-0 max-w-full flex-row flex-wrap items-baseline justify-center gap-[3px] py-2"
                  data-testid="empty-state-container"
                >
                  <span class="text-psx-foreground-secondary shrink-0 text-xl leading-tight">
                    {showHeaderProjectSelector && !showWorkspacePickers
                      ? "Start a new conversation in"
                      : "Start a new conversation"}
                  </span>
                  {#if showWorkspacePickers && workspaceComposer && federation && draftId}
                    {#key draftId}
                      {@const id = draftId}
                      <FederatedConversationPickers
                        {federation}
                        draftId={id}
                        disabledReason={draftCreation
                          ? "Creating workspace…"
                          : draftPush && !draftPush.error
                            ? "Cancel the push to change the host or project."
                            : submittingDraft
                              ? "Sending your prompt…"
                              : undefined}
                        cwd={chatSession.pendingSessionCwd ?? currentConversationCwd}
                        isChat={chatSession.isChat || (!!unboundDraftId && showLaunchChatActions)}
                        initialTarget={federation.draftTargets.get(id)}
                        {onAddProject}
                        onAddHost={workspaceComposer.onAddHost}
                        onLocalProject={(path) => chatSession.selectPendingProject(path)}
                        onLocalChat={() => chatSession.selectPendingChat()}
                        onPendingTarget={(target) => {
                          if (target) federation.draftTargets.set(id, target);
                          else federation.draftTargets.delete(id);
                        }}
                        onUnavailable={(unavailable) =>
                          (workspaceUnavailableFor = unavailable ? id : null)}
                      />
                    {/key}
                  {:else if showHeaderProjectSelector}
                    <div class="flex min-w-0">
                      <AcpEmptyStateProjectSelector
                        disabled={!!draftCreation}
                        emptyStateDesktop
                        onAddProject={() => onAddProject()}
                      />
                    </div>
                  {/if}
                  {#if !destinationHasNoAgents && !(remoteDestination && remoteOnline && remoteAgentList.status === "loading")}
                    <span class="text-psx-foreground-secondary shrink-0 text-xl leading-tight">
                      using
                    </span>
                    {#if remoteDestination && federation}
                      <RemoteComposerAgentPicker
                        list={remoteAgentList}
                        agent={remoteAgent}
                        hostStatus={remoteOnline
                          ? undefined
                          : remoteCatalog
                            ? hostStatusLabel(remoteCatalog)
                            : "Host unavailable"}
                        disabled={submittingDraft}
                        onSelect={(id) =>
                          federation.draftAgentSelections.set(remoteSelectionKey, id)}
                        onRetry={retryRemoteAgents}
                      />
                    {:else}
                      <div class="flex min-w-0">
                        <AcpPromptConfigControls emptyStateDesktop placement="bottom" />
                      </div>
                    {/if}
                  {/if}
                </div>
                {#if showWorkspacePickers && workspaceTarget?.workspace && federation && draftId && !submittingDraft && !draftCreation && (pushProgress || workspaceTarget.hostId !== workspaceTarget.workspace.host.id)}
                  {@const id = draftId}
                  {#key JSON.stringify([id, workspaceTarget.hostId])}
                    <CheckoutDestination
                      draftId={id}
                      progress={pushProgress}
                      target={workspaceTarget}
                      {federation}
                      onStart={needsPush
                        ? (path) => federation.startWorkspacePush(id, path)
                        : undefined}
                      disabled={workspaceUnavailableFor === id}
                      onChange={(target) => federation.draftTargets.set(id, target)}
                      onEditing={(value) => (editingCheckout = value)}
                    />
                  {/key}
                {/if}
                {#if destinationHasNoAgents && (remoteDestination || !showLaunchChatActions)}
                  <AcpSetupAgentDropzone
                    label="Set up an agent"
                    claudeIconUrl={claudeSetupIconUrl}
                    codexIconUrl={codexSetupIconUrl}
                    onSetup={() => onShowAgentSettings(remoteDestination)}
                  />
                {/if}
              {:else if !noConfiguredAgents}
                <div
                  class="mx-auto flex w-fit min-w-0 max-w-full flex-row flex-wrap items-center justify-center gap-[3px]"
                  data-testid="empty-state-container"
                >
                  <span
                    class="text-psx-foreground-secondary shrink-0 text-lg font-medium leading-tight"
                  >
                    {showHeaderProjectSelector
                      ? "Start a new conversation in"
                      : "Start a new conversation"}
                  </span>
                  {#if showHeaderProjectSelector}
                    <div class="flex min-w-0 translate-y-px">
                      <AcpEmptyStateProjectSelector
                        underlineLabel
                        onAddProject={() => onAddProject()}
                      />
                    </div>
                  {/if}
                  <span
                    class="text-psx-foreground-secondary shrink-0 text-lg font-medium leading-tight"
                  >
                    using
                  </span>
                  <div class="flex min-w-0">
                    <AcpPromptConfigControls underlineLabel placement="bottom" />
                  </div>
                </div>
              {/if}
              {#if !workspaceCreation && !workspaceTarget?.workspace && showLaunchChatActions && !remoteDestination}
                <div class="mx-auto flex w-full max-w-lg flex-row items-stretch gap-3">
                  <div class="flex min-w-0 flex-1">
                    <AcpAddProjectDropzone onAddProject={() => onAddProject()} />
                  </div>
                  {#if showSetupAgentAction}
                    <div class="flex min-w-0 flex-1">
                      <AcpSetupAgentDropzone
                        label={noConfiguredAgents ? "Set up an agent" : undefined}
                        claudeIconUrl={claudeSetupIconUrl}
                        codexIconUrl={codexSetupIconUrl}
                        onSetup={() => onShowAgentSettings()}
                      />
                    </div>
                  {/if}
                </div>
              {/if}
              {#if !workspaceCreation && !transferProgress && inlineSetupScriptOutput}
                <div class="mx-auto w-full max-w-sm">
                  <SetupScriptToolCall
                    output={inlineSetupScriptOutput}
                    onToggle={() => setupScriptOutputs.toggle(inlineSetupScriptOutput.path)}
                  />
                </div>
              {/if}
            {/if}
            {#if transferProgress && !pushProgress && !pendingRemotePrompt && (!creationStatus?.error || transferProgress.output)}
              <WorkspaceTransferStatus
                progress={transferProgress}
                failed={!!creationStatus?.error}
              />
            {/if}
            {#if workspaceCreation?.error}
              {@const creation = workspaceCreation}
              <div class="mx-auto flex max-w-full items-baseline gap-3 text-sm">
                <p
                  role="alert"
                  class="text-psx-error-foreground max-h-28 min-w-0 overflow-y-auto break-words"
                >
                  {creation.error}
                </p>
                <button
                  type="button"
                  class="text-psx-foreground-secondary hover:text-psx-foreground-primary shrink-0 cursor-default"
                  onclick={() => (creation.dismissed = true)}>Dismiss</button
                >
              </div>
            {/if}
            {#if scrollDetached && chatSession.events.length > 0}
              <!-- Instant, not smooth: a smooth animation spends most of its
                     flight >150px from the bottom, where the position-based
                     detach would let go again mid-scroll — and under streaming
                     the click-time target is stale, so it can land short and
                     stay detached. mousedown is prevented so the click doesn't
                     steal focus from the composer. -->
              <button
                type="button"
                class={[
                  "border-psx-border bg-psx-editor-background text-psx-icon shadow-low dark:shadow-low-dark absolute left-1/2 z-20 flex -translate-x-1/2 items-center justify-center rounded-full border transition-colors",
                  isDesktop ? "desktop-jump-to-bottom" : "-top-2 -translate-y-full",
                  isMobile ? "size-10" : "size-7",
                ]}
                aria-label="Jump to bottom"
                onmousedown={(event) => event.preventDefault()}
                onclick={() => scrollManager?.scrollToBottom("instant")}
              >
                <Icon name="chevron" size={isMobile ? 18 : 14} aria-hidden="true" />
              </button>
            {/if}
            {#if !readOnlyPreview && remoteOnline && remoteDestination && federation && remoteAgent?.authenticated === false}
              {#key JSON.stringify([remoteSelectionKey, remoteAgent.id])}
                <RemoteSignInPane
                  hostId={remoteDestination}
                  agentServer={remoteAgent.id}
                  onSignedIn={() => {
                    if (remoteAgent && remoteDestination)
                      federation?.agents.setAuthenticated(remoteDestination, remoteAgent.id, true);
                  }}
                />
              {/key}
            {/if}
            {#if !workspaceCreation && !readOnlyPreview && !noConfiguredAgents && !remoteDestination}
              {#if acp.agents.authRequiredForAgent(chatSession.activeAgentServer)}
                <AcpAuthRequiredPanel
                  agentServer={chatSession.activeAgentServer}
                  agent={agentBrand(registry, chatSession.activeAgentServer) ?? null}
                  methods={acp.agents.authMethodsForAgent(chatSession.activeAgentServer)}
                  inProgress={acp.agents.authInProgressForAgent(chatSession.activeAgentServer)}
                  pendingTerminalAuthMethodId={pendingTerminalAuthMethodByAgent[
                    chatSession.activeAgentServer
                  ] ?? null}
                  attemptedMethodId={attemptedAuthMethodByAgent[chatSession.activeAgentServer] ??
                    null}
                  confirmInProgress={Boolean(
                    authConfirmInProgressFor[chatSession.activeAgentServer],
                  )}
                  iconClass={agentPickerIconProps(registry, chatSession.activeAgentServer).class ||
                    "text-psx-icon"}
                  onAuthenticate={handleAuthenticate}
                  onRetry={handleRetryAuthentication}
                  onConfirmLoggedIn={handleConfirmLoggedIn}
                  onTryAgain={handleAuthTryAgain}
                />
              {/if}

              {#snippet reviewRow()}
                <!-- Git-only repository summary. The branch opens Stage and
                         Commit; diff stats open Review Diff. The legacy
                         task/version status center has been removed. -->
                {#if showGitChangesSummary || reserveReviewRow}
                  <div class={reserveReviewRow ? "h-8" : undefined} data-review-slot>
                    <!-- Only a repository change within a resolved conversation
                           enters the local slide block on its own. -->
                    {#key activeConversationId}
                      {#if gitChanges.status}
                        {#if showGitChangesSummary}
                          <div transition:slide={{ duration: 180, easing: cubicInOut }}>
                            <DesktopGitChangesSummary
                              files={gitChanges.changedFileCount}
                              lineStatsOmitted={gitChanges.status?.lineStatsOmitted}
                              additions={gitChanges.additions}
                              deletions={gitChanges.deletions}
                              branch={gitChanges.branchLabel}
                              upstream={gitChanges.upstreamLabel}
                              desktop={isDesktop}
                              onReview={openReview}
                              onOpenDiff={openDiff}
                            />
                          </div>
                        {/if}
                      {/if}
                    {/key}
                  </div>
                {/if}
              {/snippet}

              {#if showConversationOverlayStack}
                <div
                  bind:clientHeight={desktopConversationOverlaysHeight}
                  data-conversation-overlays
                  class={[
                    "flex flex-col gap-2.5",
                    isDesktop
                      ? "desktop-conversation-overlays absolute inset-x-2.5 z-10"
                      : "relative",
                  ]}
                >
                  {#if chatSession.queuedPrompts.length > 0}
                    <div
                      class="flex max-h-[min(42vh,24rem)] flex-col gap-2.5 overflow-y-auto px-0.5 py-0.5"
                      data-prompt-queue
                    >
                      {#each chatSession.queuedPrompts as queuedPrompt, index}
                        <AcpEnqueuedInput
                          content={displayUserContent(
                            queuedPrompt.content,
                            chatSession.sessionAgentServer,
                          )}
                          position={index + 1}
                          total={chatSession.queuedPrompts.length}
                          turnActive={isTurnActive}
                          steeringAvailable={chatSession.canSteerPrompt}
                          onCancel={() => chatSession.clearQueuedPrompt(queuedPrompt.id)}
                          onSendNow={() => onSendQueuedNow(queuedPrompt.id)}
                        />
                      {/each}
                    </div>
                  {/if}
                  {#if showConversationOverlays && chatSession.plan && chatSession.plan.entries.length > 0}
                    <Boundary name="ACPSessionPlan">
                      {#snippet failed(_error, _reset)}
                        <div
                          class="border-psx-border bg-psx-editor-background text-psx-foreground-secondary rounded-lg border px-2.5 py-2 text-xs"
                        >
                          <span>The plan could not be rendered.</span>
                        </div>
                      {/snippet}

                      <SessionPlan
                        plan={chatSession.plan}
                        isPrompting={isTurnActive}
                        desktop={isDesktop}
                      />
                    </Boundary>
                  {/if}

                  {#if !showingForm}
                    {@render reviewRow()}
                  {/if}
                </div>
              {/if}
              <ElicitationPrompt
                sessionId={chatSession.sessionId}
                agentServer={chatSession.sessionAgentServer}
                {questions}
              />
              <!-- Keep the form and git bar in the height-limited composer while
                   answering. The queue and plan can still float above both. -->
              {#if showingForm && showConversationOverlayStack}
                {@render reviewRow()}
              {/if}
            {/if}
            {#if showReadOnlyBanner}
              <div
                class="border-psx-border bg-psx-editor-background text-psx-foreground-secondary shadow-low dark:shadow-low-dark flex items-start gap-2 rounded-md border px-2.5 py-2 text-xs"
                role="status"
              >
                <Icon
                  name="eye-visible"
                  size={14}
                  class="text-psx-foreground-tertiary mt-0.5 shrink-0"
                />
                <div class="min-w-0">
                  <div class="text-psx-foreground font-medium">Read-only conversation</div>
                  <div>This conversation can be inspected, but new messages cannot be sent.</div>
                </div>
                {#if !readOnlyPreview}
                  <button
                    type="button"
                    class="hover:bg-psx-overlay-hover hover:text-psx-foreground focus-visible:outline-psx-focus-border text-psx-foreground-tertiary -mr-1 -mt-1 ml-auto rounded-sm p-1 focus-visible:outline focus-visible:outline-1"
                    aria-label="Dismiss read-only notice"
                    onclick={() => {
                      dismissedReadOnlySessionId = readOnlySessionId;
                    }}
                  >
                    <Icon name="cross" size={12} />
                  </button>
                {/if}
              </div>
            {/if}
            {#if !readOnlyPreview && (workspaceCreation || !destinationHasNoAgents)}
              {#if !remoteDestination}
                <AcpPlanModeBanner />
              {/if}
              {#key promptDraftKey}
                <!-- Only workspace setup blocks the entire box. Authentication must
                     leave recovery actions in the prompt banners clickable. -->
                <div
                  inert={workspaceSetupPending}
                  class:opacity-50={workspaceSetupPending}
                  title={remoteDisconnected
                    ? "Remote helper disconnected. Reconnect to send."
                    : undefined}
                  data-testid="prompt-interaction-container"
                  bind:this={promptContainer}
                  class={[
                    // Own stacking context so the floating menus deep inside
                    // (e.g. the prompt popup) get compared against other
                    // same-level content (the desktop todo/review stack at
                    // z-10, a transcript tool group's pinned row) as this
                    // whole z-20 box, not one level too shallow.
                    "relative z-20",
                    // Pass the pane's height pressure through to the prompt so
                    // its editor shrinks and scrolls; min-h-16 keeps the footer
                    // plus an editor line when the pane is tiny, and sits just
                    // below the resting one-line form so it adds no dead space.
                    constrainCenteredComposer && "flex min-h-16 flex-col",
                  ]}
                >
                  <!-- In editor-panel hosts /new must open a new panel like the header
                       button; elsewhere the prompt swaps the conversation in place. -->
                  <Prompt
                    {annotations}
                    fileContextAvailable={ownsDraftWorkspace}
                    persistDraftOnInput={ownsDraftWorkspace}
                    previewingSubmission={!!pendingRemotePrompt}
                    draftKey={promptDraftKey}
                    showConfigControls={!shouldCenterComposer}
                    {onSubmit}
                    onRouteFirstSubmit={workspaceTarget ? routeFirstPrompt : undefined}
                    remoteAgent={remoteDestination
                      ? { id: readyRemoteAgent?.id, name: remoteAgent?.name }
                      : undefined}
                    {onInterrupt}
                    onNewConversation={editorSurface
                      ? () => {
                          void onNewConversation();
                        }
                      : undefined}
                    onConfigureAgents={() => onShowAgentSettings()}
                    disabled={workspaceSetupPending ||
                      (!remoteDestination && noAuthenticatedAgentAvailable) ||
                      chatSession.isReadOnly ||
                      submittingDraft}
                    submitDisabled={workspaceSetupPending ||
                      editingCheckout ||
                      submittingDraft ||
                      (!!draftId && workspaceUnavailableFor === draftId) ||
                      remoteDisconnected ||
                      (remoteDestination
                        ? !remoteRouteReady
                        : isSessionSetupPending ||
                          hasPendingElicitation ||
                          noAuthenticatedAgentAvailable) ||
                      chatSession.isReadOnly}
                    {promptBanners}
                    {promptCommandItems}
                    {promptMenus}
                    footerLeading={promptFooterLeading}
                    desktopFilePromptChipTarget={pane.markReadWhenVisible &&
                      pane.promptTarget &&
                      !workspaceSetupPending}
                    autofocus={autofocusPrompt &&
                      !workspaceSetupPending &&
                      (!!remoteDestination || !noAuthenticatedAgentAvailable) &&
                      !chatSession.isReadOnly}
                  />
                </div>
              {/key}
            {/if}
          </div>
        {/if}
      </div>
    </div>

    {#if trajectoryViewerOpen}
      <AcpTrajectoryViewer {sidebarCollapsed} onClose={() => (trajectoryViewerOpen = false)} />
    {/if}
  </div>
{/snippet}

<div
  class={[
    "h-full min-w-0 flex-1",
    usesEditorSurface && !(isDesktop && desktopPanelFrame) ? "chat-editor-surface" : "",
    isDesktop && desktopPanelFrame ? "desktop-main-panel" : "",
    sidebarCollapsed && desktopPanelFrame ? "desktop-main-panel--no-border" : "",
  ]}
>
  {#if isDesktop && desktopPanelFrame}
    <div class="desktop-main-panel-top-drag-region" data-tauri-drag-region="deep"></div>
    <div class="desktop-main-panel-frame">
      {@render chatPaneContent()}
    </div>
  {:else}
    {@render chatPaneContent()}
  {/if}
</div>

{#if usesLegacyTerminalPanel && !terminalCollapsed}
  {#key terminalScopePath}
    <AssistantTerminalPanel
      focusOnOpen
      worktreePath={terminalScopePath}
      width={desktopTerminalWidth}
      resizing={desktopTerminalResizing}
      onClose={() => (terminalCollapsed = true)}
      onResizeStart={startDesktopTerminalResize}
    />
  {/key}
{/if}

<style lang="postcss">
  /* Pointer is reserved for links. Buttons in the prompt box, the chat history,
     and the new-conversation empty state use the native arrow cursor instead of
     the pointer the base reset gives every button. File-open links inside the
     transcript are marked data-cursor="link" and keep their pointer. Disabled
     buttons are left alone so any not-allowed styling survives. The composer
     is anchored by its data-acp-composer attribute (the old
     .acp-composer-position class left with the transform-based centering). */
  [data-acp-composer] :global(button:not(:disabled):not([data-cursor="link"])),
  [data-chat-transcript-content] :global(button:not(:disabled):not([data-cursor="link"])) {
    cursor: default;
  }

  [data-new-conversation-view-centered="true"] :global([contenteditable="true"]) {
    -webkit-user-select: text;
    user-select: text;
  }

  /* Short panes: the centered composer must not outgrow the pane, or the
     "Start a new conversation" header ends up above the clipped top edge.
     The composer is allowed to shrink (min-h-0 above) and these rules thread
     the height pressure down to the ProseMirror editor, which already scrolls
     internally. Every flex hop needs an explicit min-height:0 or the items'
     automatic minimum (their content) blocks the shrink. The shared prompt
     internals are addressed the same way mobile-remote's app.css restyles
     them: via their stable data-* hooks. Not applied on mobile, whose pill
     composer has its own layout. */
  [data-acp-composer][data-centered-composer-constrained="true"] :global([role="application"]) {
    display: flex;
    flex-direction: column;
    min-height: 0;
  }

  [data-acp-composer][data-centered-composer-constrained="true"] :global(form:has([data-editor])) {
    min-height: 0;
  }

  /* Stretch (not center) the field's children so the editor wrapper tracks
     the squeezed field height. */
  [data-acp-composer][data-centered-composer-constrained="true"] :global([data-prompt-field]) {
    align-items: stretch;
  }

  /* The editor keeps its own max-h-[50svh] — a pure length, so the field's
     intrinsic height stays clamped by it. (A percentage clamp on the editor
     would be ignored during intrinsic sizing, so the field would be laid out
     at the editor's unclamped content height and leave a void below the
     clamped editor.) Making the wrapper a flex column is what lets the
     squeezed field bite instead: the editor is a scroll container (automatic
     minimum 0), so it shrinks with the wrapper down to its own one-line
     min-h-6 floor and scrolls the rest. The placeholder <p> in the wrapper is
     position:absolute and unaffected. */
  [data-acp-composer][data-centered-composer-constrained="true"]
    :global([data-prompt-field] > div:has(> [data-editor])) {
    display: flex;
    flex-direction: column;
  }

  .chat-editor-surface {
    background: var(--psx-editor-background);
  }

  .desktop-main-panel {
    position: relative;
    z-index: 10;
    box-sizing: border-box;
    padding: var(--desktop-main-panel-inset, 8px) var(--desktop-main-panel-inset, 8px)
      var(--desktop-main-panel-inset, 8px) var(--desktop-main-panel-sidebar-gap, 8px);
    height: 100%;
    min-height: 0;
    align-self: stretch;
  }

  .desktop-main-panel--no-border {
    padding-left: var(--desktop-main-panel-inset, 8px);
  }

  .desktop-main-panel-top-drag-region {
    position: absolute;
    top: 0;
    right: 0;
    left: 0;
    z-index: 1;
    height: var(--desktop-main-panel-inset, 8px);
  }

  .desktop-main-panel-frame {
    width: 100%;
    height: 100%;
    min-width: 0;
    min-height: 0;
    overflow: hidden;
    border-radius: var(--desktop-main-panel-radius, 10px);
    border: var(--psx-hairline, 1px) solid color-mix(in srgb, var(--psx-border) 80%, transparent);
    background: var(--psx-editor-background);
    box-shadow: 0 0 16px -9px color-mix(in srgb, var(--psx-foreground-primary) 35%, transparent);
  }

  /* Reserve the original stage height for layout. Let the artwork paint below
     it, behind the composer, without a transcript scrollbar or edge fade. */
  .desktop-transcript-scroller:has(:global([data-centered-layout="true"] [data-empty-state-logo])) {
    height: calc(clamp(12rem, 80dvh - 12rem, 32rem) + 0.75rem);
    overflow: visible;
    -webkit-mask-image: none;
    mask-image: none;
  }

  .desktop-transcript-scroller {
    --desktop-transcript-overflow-fade-height: 28px;
    /* The top fade is always on (also while a switch restores the scroll
       position) and stops just short of fully transparent so a hint of the
       content stays visible beneath the header. */
    --desktop-transcript-overflow-mask-top: rgb(0 0 0 / 0.12);
    --desktop-transcript-overflow-mask-bottom: #000;
    /* Transcript content that pins while it scrolls (open tool folds — see
       ToolCallGroup) stops below the top fade rather than inside it, where the
       mask would erase part of it. Derived from the fade height so the two
       cannot drift apart. */
    --acp-transcript-sticky-top: var(--desktop-transcript-overflow-fade-height);

    position: relative;
    z-index: 0;
    -webkit-mask-image: linear-gradient(
      to bottom,
      var(--desktop-transcript-overflow-mask-top) 0,
      #000 var(--desktop-transcript-overflow-fade-height),
      #000 calc(100% - var(--desktop-transcript-overflow-fade-height)),
      var(--desktop-transcript-overflow-mask-bottom) 100%
    );
    mask-image: linear-gradient(
      to bottom,
      var(--desktop-transcript-overflow-mask-top) 0,
      #000 var(--desktop-transcript-overflow-fade-height),
      #000 calc(100% - var(--desktop-transcript-overflow-fade-height)),
      var(--desktop-transcript-overflow-mask-bottom) 100%
    );
    -webkit-mask-mode: alpha;
    mask-mode: alpha;
  }

  /* A trackpad gesture can stay latched to this scroller at the tail.
     Let it reach the last pixel without stretching the transcript past it. */
  .desktop-transcript-scroller[data-overflow-top="true"][data-overflow-bottom="false"] {
    overscroll-behavior-y: none;
  }

  .desktop-transcript-scroller[data-overflow-bottom="true"] {
    --desktop-transcript-overflow-mask-bottom: transparent;
  }

  .desktop-conversation-overlays {
    bottom: calc(100% + 0.625rem);
  }

  .desktop-jump-to-bottom {
    bottom: calc(100% + var(--desktop-conversation-overlays-height) + 1.125rem);
  }

  :global(body.desktop-terminal-resizing) {
    cursor: col-resize !important;
    user-select: none;
  }

  :global(body.desktop-terminal-resizing *) {
    cursor: col-resize !important;
  }
</style>
