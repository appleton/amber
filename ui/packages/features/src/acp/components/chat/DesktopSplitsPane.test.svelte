<script lang="ts">
  import {
    ClipboardProvider,
    DisplayProvider,
    EnvironmentProvider,
    LogProvider,
    LanguagesProvider,
    setThemeContext,
  } from "@camber/components/providers";
  import { vi } from "vitest";
  import { _setContextRepoContextForTests } from "../../../context";
  import {
    _setACPAgentRegistryContextForTests,
    type AcpAgentRegistryRepository,
  } from "../../features/AgentRegistryRepository.svelte";
  import { setAssistantTerminalContext } from "../../features/AssistantTerminalRepository.svelte";
  import {
    _setACPConversationContextForTests,
    type ACPConversationRepository,
  } from "../../features/ConversationRepository.svelte";
  import {
    _setACPProjectContextForTests,
    type ACPProjectRepository,
  } from "../../features/ProjectRepository.svelte";
  import { setACPGithubContext } from "../../features/GithubRepository.svelte";
  import {
    _setACPContextForTests,
    type ACPSessionRepository,
  } from "../../features/SessionRepository.svelte";
  import type { ACPRegistryAgent } from "../../agentRegistry";
  import { provideHostScope } from "../../hostScope";
  import type { AppStore } from "../../hostAdapter";
  import type { HostMessageSender } from "../../hostRpc";
  import type { SessionEvent } from "../../types";
  import type { ACPNavConversation } from "../../navTypes";
  import type { WorkspaceActions } from "./WorkspaceHome.svelte";
  import DesktopSplitsPane from "./DesktopSplitsPane.svelte";
  import type { DesktopSplitsCache } from "./desktopSplitsCache";

  import FileViewer from "./DesktopSplitsPane.file.mock.svelte";

  interface Props {
    draftIds?: string[];
    rows?: { id: string; workspacePath: string; title: string }[];
    archived?: ACPNavConversation[];
    restoreConversation?: ACPConversationRepository["restoreConversation"];
    workspace?: { layoutKey: string };
    activeConversationId?: string;
    conversationFocusToken?: number;
    onActiveConversationIdChange?: (id: string | null) => void;
    onNewWorkspaceDraft?: () => void;
    title?: string;
    showFiles?: boolean;
    remote?: { state: AppStore; send: HostMessageSender };
    events: SessionEvent[];
    sendPrompt?: (text: string) => Promise<string | null>;
    enqueuePrompt?: (prompt: { text: string }) => Promise<boolean>;
    loadOlder?: () => Promise<void>;
    archiving?: string[];
    committing?: string[];
    cancelPendingArchive?: (id: string) => void;
    splitsCache: DesktopSplitsCache;
  }

  let {
    events,
    sendPrompt,
    enqueuePrompt,
    loadOlder,
    archiving = [],
    committing = [],
    cancelPendingArchive,
    draftIds = [],
    rows = [],
    archived = [],
    restoreConversation,
    splitsCache,
    title,
    showFiles = false,
    remote,
    workspace = { layoutKey: "conversation-test" },
    activeConversationId = "conversation-test",
    conversationFocusToken,
    onActiveConversationIdChange,
    onNewWorkspaceDraft,
  }: Props = $props();
  if (remote) provideHostScope("remote-test", remote.state, remote.send, new EventTarget());

  let pane: ReturnType<typeof DesktopSplitsPane>;
  export function closeForRemoval(id: string) {
    return pane.closeConversationForRemoval("local", id);
  }

  const session = {
    sessionId: "session-test",
    conversationId: "conversation-test",
    agentServer: "claude-acp",
    cwd: "/workspace",
    pendingCwd: null,
    pendingConversationId: null,
    isChat: false,
    sessionInfo: {
      get title() {
        return title;
      },
      sessionId: "session-test",
      conversationId: "conversation-test",
      cwd: "/",
      readOnly: false,
    },
    loadState: { status: "success", value: undefined },
    setupStatus: null,
    get events() {
      return events;
    },
    turns: [],
    get isPrompting() {
      return events.some(
        (event) => event.eventKind === "tool_call" && event.status === "in_progress",
      );
    },
    get isPromptActive() {
      return this.isPrompting;
    },
    get activeTurnStartIndex() {
      return this.isPrompting ? 0 : null;
    },
    sendFollowUp: async (text: string) => {
      await sendPrompt?.(text);
      return true;
    },
    get canEnqueuePrompt() {
      return !!enqueuePrompt;
    },
    enqueuePrompt: (prompt: { text: string }) => enqueuePrompt?.(prompt),
    get isSending() {
      return this.isPrompting;
    },
    get hasOlder() {
      return !!loadOlder;
    },
    loadOlder: () => loadOlder?.(),
    pendingPermissionRequests: [],
  };
  const claudeAgent = {
    id: "claude-acp",
    name: "Claude",
    version: "test",
    description: "Claude test agent",
    icon: "./claude.svg",
    distribution: {},
  } satisfies ACPRegistryAgent;
  const sessionRepo = {
    clearUnread: vi.fn(),
    clearDescendantUnread: vi.fn(),
    getSessionByConversationId: (id: string) =>
      draftIds.includes(id)
        ? { ...session, conversationId: id, sessionId: null, pendingConversationId: id }
        : id === session.conversationId
          ? session
          : { ...session, conversationId: id },
    getConversationStatus: () => ({
      working: session.isPrompting,
      waitingForUser: false,
      unread: false,
    }),
    agents: { defaultAgentServer: "claude-acp", cachedConfigFor: vi.fn() },
  } as unknown as ACPSessionRepository;

  const workspaceActions = () =>
    ({
      sidebar: {
        rowState: () => ({ working: session.isPrompting, waitingForUser: false, unread: false }),
        isRenamingConversation: () => false,
        getAgentName: () => "Test agent",
        getAgentIconUrl: () => undefined,
      },
      conversationExit: (id: string) =>
        committing.includes(id)
          ? "archiving"
          : archiving.includes(id)
            ? "pending-archive"
            : undefined,
      cancelPendingArchive,
    }) as unknown as WorkspaceActions;

  _setACPContextForTests(sessionRepo);
  _setACPConversationContextForTests({
    get archived() {
      return archived;
    },
    restoreConversation,
    get sessions() {
      return rows;
    },
  } as unknown as ACPConversationRepository);
  _setACPProjectContextForTests({ projects: [] } as unknown as ACPProjectRepository);
  _setACPAgentRegistryContextForTests({
    getAgent: (id: string) => (id === "claude-acp" ? claudeAgent : undefined),
  } as unknown as AcpAgentRegistryRepository);
  setThemeContext();
  setAssistantTerminalContext();
  setACPGithubContext();
  _setContextRepoContextForTests();
</script>

<LanguagesProvider>
  <EnvironmentProvider name="test">
    <LogProvider onError={vi.fn()} onInfo={vi.fn()}>
      <ClipboardProvider onWrite={vi.fn()}>
        <DisplayProvider>
          <DesktopSplitsPane
            bind:this={pane}
            layoutKey={workspace.layoutKey}
            {workspaceActions}
            desktopFileViewerPanel={FileViewer}
            {splitsCache}
            rightSidebarVisible={showFiles}
            onRightSidebarVisibleChange={(visible) => (showFiles = visible)}
            terminalWorktreePath="/workspace"
            {activeConversationId}
            {conversationFocusToken}
            {onActiveConversationIdChange}
            {onNewWorkspaceDraft}
            onNewConversation={vi.fn()}
            onAddProject={vi.fn()}
            onShowAgentSettings={vi.fn()}
          />
        </DisplayProvider>
      </ClipboardProvider>
    </LogProvider>
  </EnvironmentProvider>
</LanguagesProvider>
