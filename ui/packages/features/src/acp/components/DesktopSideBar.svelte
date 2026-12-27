<script lang="ts">
  import { SvelteMap, SvelteSet } from "svelte/reactivity";
  import { conversationProjectLabel } from "./sidebar/conversationProjectLabel";
  import {
    remoteConversationKey,
    remoteNeedsAttention,
    type RemoteConversationTarget,
    type RemoteSearchItem,
  } from "./sidebar/remoteConversations";
  import Icon from "@camber/components/icon";
  import { formatError } from "@camber/lib/errors";
  import { InfoMessageType } from "@camber/rpc";
  import { onDestroy, onMount, tick, type Snippet } from "svelte";
  import { appState } from "../hostAdapter";
  import { camberRemoteAccessStatus } from "@camber/helperapi";
  import { rpc } from "../hostRpc";
  import { getHostScope, type HostScope } from "../hostScope";
  import { desktopHostEvents } from "./chat/desktopHostEvents";
  import { DESKTOP_GIT_CHANGED_EVENT } from "../features/DesktopGitChangesState.svelte";
  import {
    activeBinding,
    defaultChord,
    shortcutHint,
    withShortcut,
    type CommandId,
  } from "../../keybindings";
  import { chordToNativeAccelerator } from "../../keybindings/nativeAccelerator";
  import { moveItem, reorderable } from "@camber/dnd";
  import {
    ACP_DESKTOP_CONVERSATIONS_EVENT,
    ACP_DESKTOP_PROJECTS_EVENT,
    compareWorktreesByDisplayOrder,
    dedupeConversationSummaries,
    isACPChatConversation,
    remoteConversationWorkspace,
    navToConversationSummary,
    sortConversationSummaries,
    type ACPNavConversation,
    type ACPConversationSummary,
    type ACPConversationsState,
    type ACPNavProject,
    type ACPProjectsState,
  } from "../navTypes";
  import { getACPConversationRepo } from "../features/ConversationRepository.svelte";
  import { getACPAgentUpdateRepo } from "../features/AgentUpdateRepository.svelte";
  import { getACPGithubRepo } from "../features/GithubRepository.svelte";
  import { getACPProjectRepo } from "../features/ProjectRepository.svelte";
  import { getACPWorktreeRepo } from "../features/WorktreeRepository";
  import {
    isWorktreeConversation,
    registerConversationActions,
  } from "../conversationActions.svelte";
  import { removeProjectFromApp } from "../features/removeProject";
  import type { ACPSession } from "../features/Session.svelte";
  import { ACP_CHAT_WORKSPACE_PATH } from "../workspaceScope";
  import { githubPRActionLabel } from "../github/githubStatus";
  import { setAcpSidebarController } from "./sidebar/SidebarController.svelte";
  import {
    CONVERSATION_SHORTCUT_LIMIT,
    conversationShortcutIndexFromKeyboardEvent,
    conversationShortcutLabel,
  } from "./sidebar/conversationShortcuts";
  import { HeldModifierHint } from "./sidebar/heldModifierHint";
  import { UNDO_COUNTDOWN_SECONDS, UndoCountdown } from "./sidebar/undoCountdown";
  import { rowExitAnimation } from "./sidebar/rowExitAnimation.svelte";
  import DesktopConversationSearch from "./sidebar/DesktopConversationSearch.svelte";
  import DesktopSidebarChrome from "./sidebar/DesktopSidebarChrome.svelte";
  import DesktopSidebarViewSlider from "./sidebar/DesktopSidebarViewSlider.svelte";
  import DesktopProjectSection from "./sidebar/DesktopProjectSection.svelte";
  import { WorkspaceCreation } from "./hosts/WorkspaceCreation.svelte";
  import type { FederatedWorkspaces } from "./hosts/FederatedWorkspaces.svelte";
  import ProjectLinkDialog from "./hosts/ProjectLinkDialog.svelte";
  import { projectLinkOptions } from "./hosts/projectLinks";
  import HostPicker from "./hosts/HostPicker.svelte";
  import { checkoutPath } from "./hosts/checkoutPath";
  import { hostSettings } from "./hosts/remoteHosts";
  import {
    orderedWorkspaces,
    workspaceBlocked,
    workspaceTitle,
    type SidebarWorkspace,
    workspaceHeading,
  } from "./sidebar/workspaceOrder";
  import WorkspaceList from "./sidebar/WorkspaceList.svelte";
  import WorkspaceRow from "./sidebar/WorkspaceRow.svelte";
  import {
    LOCAL_WORKSPACE_HOST,
    type FederatedProject,
    type HostedWorkspace,
    type WorkspaceHost,
  } from "./hosts/federatedProjects";
  import { suppressContextMenu } from "./sidebar/contextMenuHelpers";
  import ConversationGroup from "./sidebar/ConversationGroup.svelte";
  import SidebarEmptyState from "./sidebar/SidebarEmptyState.svelte";
  import { needsAttention, sliceVisibleSessions } from "./sidebar/conversationTree";
  import ConversationPreview from "./sidebar/ConversationPreview.svelte";
  import ReorderDragPreview from "./sidebar/ReorderDragPreview.svelte";
  import { ReorderMotion } from "./sidebar/ReorderMotion.svelte";
  import ReorderMotionItem from "./sidebar/ReorderMotionItem.svelte";
  import { type ContextMenuAction, type ContextMenuItem } from "./sidebar/ContextMenu.svelte";
  import {
    showDesktopSystemContextMenu,
    type DesktopSystemContextMenuItem,
  } from "./chat/desktopSystemContextMenu";
  import ConfirmationDialog from "./ui/ConfirmationDialog.svelte";
  import ProjectIcon from "./ui/ProjectIcon.svelte";
  import { getOptionalACPConnectionPoolContext } from "../connectionPoolContext";
  import { collectSubAgentDescendants } from "../conversationDescendants";
  import ACPLogCaptureConfirmation from "./sidebar/ACPLogCaptureConfirmation.svelte";
  import { acpLogCaptureMenuAction, type ACPLogCaptureTarget } from "./sidebar/acpLogCapture";
  import SidebarNavButton from "./sidebar/SidebarNavButton.svelte";
  import SidebarIconButton from "./sidebar/SidebarIconButton.svelte";
  import SidebarToasts from "./sidebar/SidebarToasts.svelte";
  import { sidebarToasts } from "./sidebar/sidebarToastsState.svelte";
  import { sidebarInlineRenameLabel, sidebarOpensViewLabel } from "./sidebar/menuLabels";
  import {
    activeConversationSidebarSection,
    sidebarSectionToggleLabel,
    type DesktopSidebarSection,
  } from "./sidebar/sidebarSection";
  import { shouldCreateConversationAfterWorktreeCreation } from "./sidebar/worktreeConversation";
  import {
    DESKTOP_SETTINGS_NAV_SECTIONS,
    SETTINGS_NAV_ITEMS,
    type DesktopSettingsNavSection,
  } from "./settings/settingsSections";
  import {
    DESKTOP_OPEN_CONVERSATION_SEARCH_EVENT,
    type DesktopNewTabAvailability,
    type DesktopOpenConversationSearchEventDetail,
  } from "./chat/desktopCommandPicker";

  interface Props {
    collapsed: boolean;
    currentView:
      | "chat"
      | "agents"
      | "settings"
      | "shortcuts"
      | "voice"
      | "connectors"
      | "hosts"
      | "github"
      | "archived"
      | "remote"
      | "project-settings";
    width?: number;
    minWidth?: number;
    maxWidth?: number;
    resizing?: boolean;
    showCollapsedActions?: boolean;
    collapseDisabled?: boolean;
    onCollapsedChange: (collapsed: boolean) => void;
    onResizeStart?: (event: MouseEvent) => void;
    onWidthChange?: (width: number) => void;
    onNewConversation: (cwd?: string) => string | null | void | Promise<string | null | void>;
    federation?: {
      projects: FederatedProject[];
      model: FederatedWorkspaces;
      onAddHost?: () => void;
      showProjectSettings?: (hostId: string, path: string) => void;
      createWorktree?: (
        hostId: string,
        path: string,
        creation: WorkspaceCreation,
      ) => void | Promise<void>;
      chooseWorkspace: (
        workspace: HostedWorkspace,
        destinationHostId?: string,
      ) => void | Promise<void>;
      fileHostId?: string;
      fileCwd?: string;
      activeRemote?: { hostId: string; conversationId: string };
      openConversation: (workspace: HostedWorkspace, conversationId: string) => Promise<void>;
    };
    onWorkspaceCreation?: (creation: WorkspaceCreation) => void;
    onSelectWorkspace?: (
      hostId: string,
      path: string,
      conversationIds: string[],
    ) => void | Promise<void>;
    onNewChat?: (hostId: string) => string | null | void | Promise<string | null | void>;
    onShowSettings: () => void;
    onShowShortcuts?: () => void;
    onShowVoice?: () => void;
    onShowConnectors?: () => void;
    /** Opens the remote Hosts panel; omitted on hosts that cannot enrol remote hosts. */
    onShowHosts?: () => void;
    onShowGithub?: () => void;
    onShowAgents?: () => void;
    onShowArchived?: () => void;
    onShowRemote?: () => void;
    onShowProjectSettings: (path?: string | null) => void;
    onShowChat: () => void;
    newConversationSelected?: boolean;
    activeWorkspace?: { hostId: string; workspacePath: string };
    activeConversationId?: string | null;
    activeSession?: ACPSession | null;
    newTabAvailability?: DesktopNewTabAvailability;
    onActiveConversationIdChange?: (id: string | null) => string | null | void;
  }

  type DesktopSidebarView = "main" | "settings";

  const DESKTOP_SIDEBAR_SECTION_ORDER_STORAGE_KEY = "camber.desktop.sidebarSectionOrder.v1";
  const DEFAULT_DESKTOP_SIDEBAR_SECTION_ORDER: DesktopSidebarSection[] = ["chats", "projects"];

  function loadDesktopSidebarSectionOrder(): DesktopSidebarSection[] {
    try {
      const raw = globalThis.localStorage?.getItem(DESKTOP_SIDEBAR_SECTION_ORDER_STORAGE_KEY);
      if (!raw) return [...DEFAULT_DESKTOP_SIDEBAR_SECTION_ORDER];
      const parsed: unknown = JSON.parse(raw);
      if (!Array.isArray(parsed)) return [...DEFAULT_DESKTOP_SIDEBAR_SECTION_ORDER];

      const saved = parsed.filter(
        (section): section is DesktopSidebarSection =>
          section === "chats" || section === "projects",
      );
      return [
        ...new Set([...saved, ...DEFAULT_DESKTOP_SIDEBAR_SECTION_ORDER]),
      ] as DesktopSidebarSection[];
    } catch {
      return [...DEFAULT_DESKTOP_SIDEBAR_SECTION_ORDER];
    }
  }

  let {
    collapsed,
    currentView,
    width = 260,
    minWidth = 220,
    maxWidth = 420,
    resizing = false,
    showCollapsedActions = false,
    collapseDisabled = false,
    onCollapsedChange,
    onResizeStart,
    onWidthChange,
    onNewConversation,
    federation,
    onNewChat,
    onShowSettings,
    onShowShortcuts,
    onShowVoice,
    onShowConnectors,
    onShowHosts,
    onShowGithub,
    onShowAgents,
    onShowArchived,
    onShowRemote,
    onShowProjectSettings,
    onWorkspaceCreation,
    onSelectWorkspace,
    onShowChat,
    newConversationSelected = false,
    activeWorkspace,
    activeConversationId = null,
    activeSession = null,
    newTabAvailability,
    onActiveConversationIdChange,
  }: Props = $props();

  const conversations = getACPConversationRepo();
  const agentUpdates = getACPAgentUpdateRepo();
  const acpConnectionPool = getOptionalACPConnectionPoolContext();
  const projects = getACPProjectRepo();
  const localHost = getHostScope();
  const github = getACPGithubRepo();
  const worktrees = getACPWorktreeRepo();
  const abortControllers = new Map<string, AbortController>();
  const sidebar = setAcpSidebarController({
    onShowChat,
    onNewConversation: async (cwd?: string) => {
      await expandCollapsedWorkspace(cwd);
      return await onNewConversation(cwd);
    },
    getActiveConversationId: () => activeConversationId,
    getActiveSession: () => activeSession,
    setActiveConversationId: (id) => onActiveConversationIdChange?.(id),
    // Don't highlight the active conversation while a non-chat destination (e.g.
    // Connectors) is open — otherwise the sidebar shows two active items.
    isChatActive: () => currentView === "chat" && !federation?.activeRemote,
  });

  let searchQuery = $state("");
  let addingProject = $state(false);
  let sidebarScrollElement = $state<HTMLDivElement | undefined>(undefined);
  let pinnedHeaderHeight = $state(0);
  let hasSidebarTopOverflow = $state(false);
  let hasSidebarBottomOverflow = $state(false);
  let navProjects = $state<ACPNavProject[]>([]);
  let storedSessions = $state<ACPConversationSummary[]>([]);
  let navSessions = $derived(
    $appState.environment.isRemote
      ? storedSessions.map((session) => {
          const workspacePath = remoteConversationWorkspace(
            session,
            navProjects,
            $appState.homeDirectory || $appState.defaultCwd,
          );
          return workspacePath === session.workspacePath ? session : { ...session, workspacePath };
        })
      : storedSessions,
  );
  let rootProjects = $state<ACPNavProject[]>([]);
  // Only the local roots belong to the local helper's order. Save the slots
  // occupied by remote groups separately so local order still follows the helper.
  const remoteOrderKey = "camber.desktop.remoteProjectSlots.v1";
  const workspaceOrderKey = "camber.desktop.workspaceSlots.v1";
  function readSlots(storageKey: string): Map<string, number> {
    try {
      const entries: unknown = JSON.parse(localStorage.getItem(storageKey) ?? "[]");
      const slots = new Map<string, number>();
      if (Array.isArray(entries)) {
        for (const entry of entries) {
          if (!Array.isArray(entry)) continue;
          const [key, index] = entry;
          if (
            typeof key === "string" &&
            typeof index === "number" &&
            Number.isInteger(index) &&
            index >= 0
          )
            slots.set(key, index);
        }
      }
      return slots;
    } catch {
      return new Map();
    }
  }
  let remoteSlots = $state.raw(readSlots(remoteOrderKey));
  let workspaceSlots = $state.raw(readSlots(workspaceOrderKey));
  interface ProjectRow {
    key: string;
    project: ACPNavProject;
    roots: ACPNavProject[];
    group?: FederatedProject;
    remoteRoot?: HostedWorkspace;
  }
  const projectRows = $derived.by(() => {
    const groupByRoot = new Map<string, FederatedProject>();
    for (const group of federation?.projects ?? []) {
      for (const { host, project } of group.workspaces) {
        if (host.id === LOCAL_WORKSPACE_HOST && !project.isWorktree) {
          groupByRoot.set(project.path, group);
        }
      }
    }

    const rows: ProjectRow[] = [];
    const rootsByGroup = new Map<FederatedProject, ACPNavProject[]>();
    for (const root of rootProjects) {
      const group = groupByRoot.get(root.path);
      const groupedRoots = group && rootsByGroup.get(group);
      if (groupedRoots) {
        groupedRoots.push(root);
      } else {
        const roots = [root];
        rows.push({ key: root.path, project: root, roots, group });
        if (group) rootsByGroup.set(group, roots);
      }
    }
    const remoteGroups = (federation?.projects ?? []).filter((group) => !group.localRootPath);
    const slot = (group: FederatedProject) => remoteSlots.get(group.key) ?? Infinity;
    for (const group of remoteGroups.sort((a, b) => slot(a) - slot(b))) {
      const remoteRoot = remoteWorkspacesFor(group).find(
        (workspace) => !workspace.project.isWorktree,
      );
      if (!remoteRoot) continue;
      rows.splice(slot(group), 0, {
        key: group.key,
        project: remoteRoot.project,
        remoteRoot,
        roots: [],
        group,
      });
    }
    return rows;
  });
  let sidebarSectionOrder = $state<DesktopSidebarSection[]>(loadDesktopSidebarSectionOrder());
  const sidebarSectionReorderMotion = new ReorderMotion(
    () => sidebarSectionOrder,
    (section) => section,
    24,
    180,
    true,
  );
  const projectReorderMotion = new ReorderMotion(
    () => projectRows,
    (row) => row.key,
    30,
  );
  let conversationSearchOpen = $state(false);
  let conversationSearchInitialQuery = $state("");
  let conversationSearchOpenToken = $state(0);
  // True while a worktree drag is in progress (in any project section).
  let worktreeDragActive = $state(false);
  let chatsSectionCollapsed = $state(false);
  let projectsSectionCollapsed = $state(false);
  let expandedSessionGroups = $state(new Set<string>());
  let acpLogCaptureTarget = $state<ACPLogCaptureTarget | null>(null);
  let linkGroupKey = $state<string>();
  const linkGroup = $derived(federation?.projects.find((group) => group.key === linkGroupKey));
  let removeProjectTarget = $state<{ path: string; name: string; remote?: HostedWorkspace } | null>(
    null,
  );
  let deleteWorktreeTarget = $state<{
    path: string;
    name: string;
    remote?: HostedWorkspace;
  } | null>(null);
  let deleteConversationTarget = $state<{
    session: ACPConversationSummary;
    host?: WorkspaceHost;
    name: string;
  } | null>(null);
  let exitingConversationIds = $state(new Set<string>());
  let exitingWorktreePaths = $state(new Set<string>());
  let rowExitAnimating = $derived(rowExitAnimation.animating);
  const conversationArchiveCountdown = new UndoCountdown(() => {});
  const worktreeRemovalCountdown = new UndoCountdown(() => {});
  type SelectionRollback = {
    replacementConversationId: string | null | Promise<string | null>;
    replacementWorkspaceKey?: string;
    remote?: HostedWorkspace;
  } & ({ conversationId: string } | { workspacePath: string });
  const conversationSelectionRollbacks = new Map<string, SelectionRollback>();
  const worktreeSelectionRollbacks = new Map<string, SelectionRollback>();
  const SESSION_VISIBLE_LIMIT = 5;
  let canOpenWorkspace = $derived(Boolean($appState.environment.capabilities.openWorkspace));
  let canAddFolderToWorkspace = $derived(
    Boolean($appState.environment.capabilities.addFolderToWorkspace),
  );
  let isLoading = $derived(sidebar.isLoading);
  let hasAgentUpdate = $derived(agentUpdates.updates.some((update) => update.kind !== "install"));
  const CHATS_GROUP_KEY = ACP_CHAT_WORKSPACE_PATH;
  let chatsSectionContentVisible = $derived(!chatsSectionCollapsed);
  let projectsSectionContentVisible = $derived(!projectsSectionCollapsed);
  let searching = $derived(searchQuery.trim() !== "");
  let localChatSessions = $derived(
    navSessions.filter(
      (session) =>
        !exitingConversationIds.has(session.id) &&
        isACPChatConversation(session) &&
        sessionMatchesSearch(session),
    ),
  );
  const collapsedRemote = new SvelteMap<string, boolean>();
  const exitingRemote = new SvelteSet<string>();
  const exitingRemoteWorktrees = new SvelteSet<string>();
  const openingRemote = new Set<string>();

  function remoteVisible(workspace: HostedWorkspace) {
    return searching || !(collapsedRemote.get(workspace.key) ?? workspace.project.collapsed);
  }

  function setRemoteCollapsed(workspace: HostedWorkspace, collapsed: boolean) {
    const { host, project, key } = workspace;
    if ((collapsedRemote.get(key) ?? project.collapsed) === collapsed) return;
    collapsedRemote.set(key, collapsed);
    const model = federation?.model;
    if (!model || !host.online || !model.runtimes?.has(host.id)) return;
    void model
      .withHost(host.id, async ({ acpProjectRepo }) => {
        await acpProjectRepo.setProjectCollapsed(project.path, collapsed);
        await model.refreshCatalog(host.id, { force: true });
        if (collapsedRemote.get(key) === collapsed) collapsedRemote.delete(key);
      })
      .catch((error) => console.debug("Could not save workspace expansion", error));
  }

  // Unsent prompts live in the editor, outside the host's saved catalog.
  const remoteDrafts = $derived.by(() => {
    const drafts = new Map<string, ACPConversationSummary>();
    for (const [hostId, runtime] of federation?.model.runtimes ?? []) {
      for (const session of runtime.acpConversationRepo.sessions) {
        if (session.draftPromptPresent !== undefined) {
          drafts.set(remoteConversationKey(hostId, session.id), session);
        }
      }
    }
    return drafts;
  });

  function remoteGroup(
    host: WorkspaceHost,
    key: string,
    conversations: ACPNavConversation[],
    workspace?: HostedWorkspace,
  ) {
    const active = federation?.activeRemote;
    const activeId = active?.hostId === host.id ? active.conversationId : undefined;
    const idFor = (session: ACPConversationSummary) => remoteConversationKey(host.id, session.id);
    const sessions = conversations
      .map((row) => {
        const summary = navToConversationSummary(row);
        const draft = remoteDrafts.get(idFor(summary));
        if (!draft) return summary;
        return {
          ...summary,
          title: row.sessionId || row.nickname || draft.sessionId ? summary.title : draft.title,
          draftPromptPresent: draft.draftPromptPresent,
        };
      })
      .filter((session) => !exitingRemote.has(idFor(session)) && sessionMatchesSearch(session))
      .sort(sortConversationSummaries);
    const remote: RemoteConversationTarget = {
      host,
      activeId,
      onOpen: (conversationId) =>
        runRemoteAction(async () => {
          if (!federation || !host.online || openingRemote.has(key)) return;
          openingRemote.add(key);
          try {
            if (workspace) await federation.openConversation(workspace, conversationId);
            else
              await federation.model.api.open(host.id, {
                workspacePath: CHATS_GROUP_KEY,
                conversationId,
              });
          } finally {
            openingRemote.delete(key);
          }
        }),
    };
    return {
      key,
      workspace,
      remote,
      sessions,
      expanded: searching || isSessionGroupExpanded(key),
    };
  }

  function startChat(hostId: string) {
    chatsSectionCollapsed = false;
    void onNewChat?.(hostId);
  }

  function openLocalWorkspace(path: string) {
    const ids = navSessions
      .filter(
        (s) =>
          !exitingConversationIds.has(s.id) &&
          (isACPChatConversation(s) ? CHATS_GROUP_KEY : s.workspacePath || s.cwd) === path,
      )
      .sort(sortConversationSummaries)
      .map((s) => s.id);
    return onSelectWorkspace?.("local", path, ids);
  }

  function openRemoteWorkspace({ host, project, conversations }: HostedWorkspace) {
    return onSelectWorkspace?.(
      host.id,
      project.path,
      conversations
        .map(navToConversationSummary)
        .sort(sortConversationSummaries)
        .map((s) => s.id),
    );
  }

  function canSelectWorkspace({ project, remote }: SidebarWorkspace) {
    return !workspaceBlocked(project) && (!remote || remote.host.online);
  }

  function selectWorkspace({ project, remote }: SidebarWorkspace) {
    return remote ? openRemoteWorkspace(remote) : openLocalWorkspace(project.path);
  }

  const remoteChatGroups = $derived(
    (federation?.model.catalogs ?? []).map(({ host, online, state }) => {
      const chats = (state?.conversations ?? []).filter(
        (session) =>
          session.active &&
          !session.archived &&
          remoteConversationWorkspace(session, state?.projects ?? [], state?.homeDirectory) ===
            ACP_CHAT_WORKSPACE_PATH,
      );
      return remoteGroup(
        { id: host.id, ...hostSettings(host), online },
        JSON.stringify([CHATS_GROUP_KEY, host.id]),
        chats,
      );
    }),
  );
  // Helpers may use the same IDs. Keep actions bound to each row during its exit.
  const remoteChatRows = new WeakMap<
    ACPConversationSummary,
    ReturnType<typeof remoteConversationProps>
  >();
  const chatSessions = $derived.by(() => {
    const sessions = [...localChatSessions];
    for (const group of remoteChatGroups) {
      const props = remoteConversationProps(group);
      for (const session of group.sessions) remoteChatRows.set(session, props);
      sessions.push(...group.sessions);
    }
    return sessions.sort(sortConversationSummaries);
  });
  const chatsExpanded = $derived(searching || isSessionGroupExpanded(CHATS_GROUP_KEY));

  // Keep the group available to the outgoing row until its animation finishes.
  // Only visible rows, shortcuts and search exclude pending deletions.
  const remoteWorkspaceGroups = $derived(
    new Map(
      (federation?.projects ?? []).flatMap((group) =>
        remoteWorkspacesFor(group).map(
          (workspace) =>
            [
              workspace.key,
              remoteGroup(workspace.host, workspace.key, workspace.conversations, workspace),
            ] as const,
        ),
      ),
    ),
  );
  const remoteItems = $derived(
    [...remoteChatGroups, ...remoteWorkspaceGroups.values()]
      .filter(({ workspace }) => !workspace || !exitingRemoteWorktrees.has(workspace.key))
      .flatMap(({ sessions, remote, workspace }) =>
        sessions.map((session) => ({
          session,
          remote,
          project: workspace && projectDisplayName(workspace.project),
        })),
      ),
  );

  const remoteArchive = $derived.by((): RemoteSearchItem[] => {
    if (!conversationSearchOpen) return [];
    return (federation?.model.catalogs ?? []).flatMap(({ host, online, state }) => {
      if (!online || !state) return [];
      const owner = { id: host.id, name: host.name, online };
      return state.conversations
        .filter((item) => item.archived)
        .map((item) => {
          const session = navToConversationSummary(item);
          return {
            session,
            project: conversationProjectLabel(session, state.projects) ?? undefined,
            remote: {
              host: owner,
              onOpen: () =>
                mutateRemote(owner, async (core) => {
                  await core.acpConversationRepo.restoreConversation(
                    item.workspacePath || item.cwd,
                    session,
                  );
                }),
            },
          };
        });
    });
  });

  function remoteConversationProps(group: ReturnType<typeof remoteGroup>) {
    const { key, remote, sessions, expanded } = group;
    const { host } = remote;
    const idFor = (session: ACPConversationSummary) => remoteConversationKey(host.id, session.id);
    return {
      sessions,
      remote,
      expanded,
      searchQuery,
      visibleLimit: SESSION_VISIBLE_LIMIT,
      sessionShortcutHint: group.workspace ? undefined : sidebarShortcutHint,
      onToggleExpanded: () => toggleSessionsExpanded(key),
      onSessionContextMenu: (session: ACPConversationSummary, event: MouseEvent) =>
        openSessionContextMenu(session, event, host),
      onArchiveSession: (session: ACPConversationSummary, event: MouseEvent) =>
        archiveRemote(host, session, event),
      onArchiveSessionNow: (session: ACPConversationSummary, event: MouseEvent) =>
        archiveRemote(host, session, event, true),
      isSessionExiting: (session: ACPConversationSummary) => exitingRemote.has(idFor(session)),
    };
  }

  // A draft or terminal may own the visible workspace before any chat appears in the catalog.
  const activeWorkspaceKey = $derived(
    currentView === "chat" && activeWorkspace
      ? JSON.stringify([activeWorkspace.hostId, activeWorkspace.workspacePath])
      : undefined,
  );
  let activeConversationSection = $derived.by<DesktopSidebarSection | null>(() => {
    if (federation?.activeRemote)
      return remoteChatGroups.some(({ sessions, remote }) =>
        sessions.some((s) => s.id === remote.activeId),
      )
        ? "chats"
        : "projects";
    return activeConversationSidebarSection(
      navSessions,
      (session) => sidebar.rowState(session).selected,
      (session) =>
        activeSession?.conversationId === session.id ? activeSession.isChat : undefined,
    );
  });
  // A reserved path doesn't exist yet. Polling it would cache a non-repo
  // result until the next focus or timer tick. Setup starts after checkout.
  let githubPathsKey = $derived(
    navProjects
      .filter((project) => project.busy !== "creating")
      .map((project) => project.path)
      .sort()
      .join("\n"),
  );
  $effect(() => {
    if (githubPathsKey) void github.refresh();
  });

  let activeWorkspaceLabel = $derived.by(() => {
    const desktopWorktreeName = $appState.environment.desktopInstance?.worktreeName?.trim();
    if (!desktopWorktreeName) return null;
    const activeProject = camberqaWorktreeProject(desktopWorktreeName);
    return activeProject ? projectDisplayName(activeProject) : desktopWorktreeName;
  });
  let activeWorkspaceColor = $derived(
    $appState.environment.desktopInstance?.color?.trim() || undefined,
  );

  function updatePinnedHeaders(element: HTMLDivElement) {
    // WebKit lacks scroll-state(stuck). Walk the visible stack from the top
    // so a project can take over the fade from its section when it pins.
    const pinned: HTMLElement[] = [];
    const start = element.getBoundingClientRect().top;
    let edge = start;
    if (element.scrollTop > 0 && element.dataset.reordering !== "true") {
      const headers = element.querySelectorAll<HTMLElement>(
        "[data-sidebar-section-header], [data-sidebar-project-header]",
      );
      for (const header of headers) {
        const { top, bottom } = header.getBoundingClientRect();
        if (top > edge + 0.5) break;
        if (bottom <= edge) continue;
        pinned.push(header);
        edge = bottom;
      }
    }
    for (const header of element.querySelectorAll<HTMLElement>("[data-sidebar-pinned]")) {
      if (!pinned.includes(header)) delete header.dataset.sidebarPinned;
    }
    for (const header of pinned) header.toggleAttribute("data-sidebar-pinned", true);
    pinnedHeaderHeight = edge - start;
  }

  function updateSidebarOverflow(element = sidebarScrollElement): void {
    if (!element) {
      hasSidebarTopOverflow = false;
      hasSidebarBottomOverflow = false;
      return;
    }

    const nextTopOverflow = element.scrollTop > 1;
    const nextBottomOverflow = element.scrollHeight - element.scrollTop - element.clientHeight > 1;
    updatePinnedHeaders(element);
    if (hasSidebarTopOverflow !== nextTopOverflow) hasSidebarTopOverflow = nextTopOverflow;
    if (hasSidebarBottomOverflow !== nextBottomOverflow) {
      hasSidebarBottomOverflow = nextBottomOverflow;
    }
  }

  function observeSidebarOverflow(element: HTMLDivElement) {
    updateSidebarOverflow(element);

    const onScroll = () => updateSidebarOverflow(element);
    element.addEventListener("scroll", onScroll);
    let animationFrame: number | undefined;
    const scheduleOverflowUpdate = () => {
      if (animationFrame !== undefined) return;
      animationFrame = requestAnimationFrame(() => {
        animationFrame = undefined;
        updateSidebarOverflow(element);
      });
    };
    const resizeObserver = new ResizeObserver(scheduleOverflowUpdate);
    resizeObserver.observe(element);

    const observedChildren = new Set<Element>();
    const syncObservedChildren = () => {
      const nextChildren = new Set(Array.from(element.children));
      for (const child of observedChildren) {
        if (!nextChildren.has(child)) {
          resizeObserver.unobserve(child);
          observedChildren.delete(child);
        }
      }
      for (const child of nextChildren) {
        if (!observedChildren.has(child)) {
          resizeObserver.observe(child);
          observedChildren.add(child);
        }
      }
    };
    syncObservedChildren();

    const mutationObserver = new MutationObserver(() => {
      syncObservedChildren();
      scheduleOverflowUpdate();
    });
    mutationObserver.observe(element, {
      childList: true,
      subtree: true,
      characterData: true,
      attributeFilter: ["data-reordering"],
    });

    return {
      destroy() {
        if (animationFrame !== undefined) cancelAnimationFrame(animationFrame);
        element.removeEventListener("scroll", onScroll);
        mutationObserver.disconnect();
        resizeObserver.disconnect();
      },
    };
  }

  // True while ⌘ is the only modifier held with the window focused;
  // chats and workspace headings show ⌘1–9 hints and the nav buttons
  // show their shortcut pills. Delay the reveal so typed chords like ⌘V
  // don't flash hints. A second modifier hides them until only ⌘ is held.
  let conversationShortcutHintsVisible = $state(false);
  const heldModifierHint = new HeldModifierHint((visible) => {
    conversationShortcutHintsVisible = visible;
  });

  // A standalone chat and a workspace each take one slot in sidebar order.
  // Chat objects distinguish identical conversation IDs on different hosts.
  const sidebarShortcuts = $derived.by(() => {
    const ordered: { key: ACPConversationSummary | string; open: () => void }[] = [];

    function appendChats() {
      const visible = chatsExpanded
        ? chatSessions
        : sliceVisibleSessions(chatSessions, SESSION_VISIBLE_LIMIT, (session) => {
            const remote = remoteChatRows.get(session)?.remote;
            return remote
              ? remoteNeedsAttention(session, remote.activeId)
              : needsAttention(sidebar.rowState(session));
          });
      for (const session of visible) {
        if (ordered.length >= CONVERSATION_SHORTCUT_LIMIT) break;
        const remote = remoteChatRows.get(session)?.remote;
        if (remote && !remote.host.online) continue;
        ordered.push({
          key: session,
          open: () => (remote ? remote.onOpen(session.id) : sidebar.openSession(session)),
        });
      }
    }

    function appendWorkspaces(rows: SidebarWorkspace[]) {
      for (const row of rows) {
        if (ordered.length >= CONVERSATION_SHORTCUT_LIMIT) break;
        if (canSelectWorkspace(row))
          ordered.push({ key: row.key, open: () => selectWorkspace(row) });
      }
    }

    for (const section of sidebarSectionOrder) {
      if (ordered.length >= CONVERSATION_SHORTCUT_LIMIT) break;
      if (section === "chats") {
        if (chatsSectionContentVisible) appendChats();
      } else if (projectsSectionContentVisible) {
        for (const rows of workspaceLists()) {
          appendWorkspaces(rows);
          if (ordered.length >= CONVERSATION_SHORTCUT_LIMIT) break;
        }
      }
    }
    return ordered;
  });

  function sidebarShortcutHint(key: ACPConversationSummary | string): string | undefined {
    // The ⌘K search owns the numbering while open.
    if (!conversationShortcutHintsVisible || conversationSearchOpen) return undefined;
    const index = sidebarShortcuts.findIndex((target) => target.key === key);
    return index < 0 ? undefined : conversationShortcutLabel(index + 1);
  }

  function handleWindowKeyDown(event: KeyboardEvent) {
    heldModifierHint.handleKeyDown(event);

    // The ⌘K search handles its own ⌘1–9 selection while it is open.
    if (
      !conversationSearchOpen &&
      event.metaKey &&
      !event.ctrlKey &&
      !event.altKey &&
      !event.shiftKey
    ) {
      const shortcutIndex = conversationShortcutIndexFromKeyboardEvent(event);
      const target = shortcutIndex === undefined ? undefined : sidebarShortcuts[shortcutIndex - 1];
      if (target) {
        event.preventDefault();
        event.stopPropagation();
        target.open();
        return;
      }
    }

    // Command-based application shortcuts still belong to the app while the
    // terminal is focused. Preserve Ctrl+P/Ctrl+T for shell line editing.
    if (
      isNewTabSearchShortcut(event) &&
      (!isTerminalKeyboardTarget(event.target) || event.metaKey)
    ) {
      event.preventDefault();
      openConversationSearch("+");
      return;
    }
  }

  function handleWindowKeyUp(event: KeyboardEvent) {
    heldModifierHint.handleKeyUp(event);
  }

  function hideConversationShortcutHints() {
    heldModifierHint.reset();
  }

  function handleWindowPointerEvent(event: PointerEvent) {
    heldModifierHint.handlePointerEvent(event);
  }

  function handleDocumentVisibilityChange() {
    if (document.hidden) hideConversationShortcutHints();
  }

  function isNewTabSearchShortcut(event: KeyboardEvent): boolean {
    const key = event.key.toLowerCase();
    return (
      (key === "p" || key === "t") &&
      (event.metaKey || event.ctrlKey) &&
      !event.altKey &&
      !event.shiftKey
    );
  }

  function isTerminalKeyboardTarget(target: EventTarget | null): boolean {
    return (
      target instanceof Element &&
      Boolean(target.closest(".xterm, .xterm-helper-textarea, .xterm-screen"))
    );
  }

  const settingsSections = DESKTOP_SETTINGS_NAV_SECTIONS;
  // "connectors" is intentionally excluded: it renders as its own destination in
  // the main content pane, so the sidebar stays on the conversation list rather
  // than switching into the settings nav.
  const settingsViewActive = $derived(
    currentView === "settings" ||
      currentView === "shortcuts" ||
      currentView === "voice" ||
      currentView === "github" ||
      currentView === "agents" ||
      currentView === "archived" ||
      currentView === "remote" ||
      currentView === "project-settings",
  );
  let sidebarView: DesktopSidebarView = $derived(settingsViewActive ? "settings" : "main");

  // Poll the helper for connected remote-access devices so the sidebar can
  // surface active phone connections. The status call is cheap; any failure
  // (e.g. remote access unavailable) just keeps the indicator hidden.
  let connectedRemoteDevices = $state(0);
  $effect(() => {
    if ($appState.environment.isRemote) return;
    let cancelled = false;
    const poll = async () => {
      try {
        const status = await camberRemoteAccessStatus();
        if (!cancelled) {
          connectedRemoteDevices = (status.devices ?? []).filter((d) => d.connected).length;
        }
      } catch {
        if (!cancelled) connectedRemoteDevices = 0;
      }
    };
    void poll();
    const timer = setInterval(() => void poll(), 10_000);
    return () => {
      cancelled = true;
      clearInterval(timer);
    };
  });

  function sidebarToggleTitle(): string {
    const label = collapsed ? "Show sidebar" : "Hide sidebar";
    const hint = shortcutHint("toggleLeftPanel");
    return hint ? `${label} ${hint}` : label;
  }

  function applyProjectState(state: ACPProjectsState) {
    const livePaths = new Set(state.projects.map((project) => project.path));
    const nextExitingWorktreePaths = new Set(
      [...exitingWorktreePaths].filter((path) => livePaths.has(path)),
    );
    if (nextExitingWorktreePaths.size !== exitingWorktreePaths.size) {
      exitingWorktreePaths = nextExitingWorktreePaths;
    }

    // A worktree drag derives its (frozen) list from `navProjects` via
    // worktreesFor(); rebuilding navProjects mid-drag would shift rows under the
    // pointer while createReorderable holds the drag's start index, persisting
    // the wrong order. Freeze the whole snapshot until the drag ends — the
    // optimistic reorder + server notification reconcile afterwards.
    if (worktreeDragActive) return;
    navProjects = [...state.projects];
    // While a project drag is in progress, `rootProjects` reflects the live
    // (optimistic) order. Rebuilding it from a background state event mid-drag
    // would reset that order; handleReorderProjects reconciles on drop.
    if (projectReorderMotion.active) return;
    rootProjects = rootProjectsFromNav();
  }

  function rootProjectsFromNav(): ACPNavProject[] {
    return navProjects.filter((project) => !project.isWorktree);
  }

  function applyConversationState(state: ACPConversationsState) {
    storedSessions = dedupeConversationSummaries(state.sessions);
  }

  onMount(() => {
    const handleProjectState = (event: Event) => {
      applyProjectState((event as CustomEvent<ACPProjectsState>).detail);
    };
    const handleConversationState = (event: Event) => {
      applyConversationState((event as CustomEvent<ACPConversationsState>).detail);
    };
    const handleOpenConversationSearch = (event: Event) => {
      const detail = (event as CustomEvent<DesktopOpenConversationSearchEventDetail>).detail;
      openConversationSearch(detail?.initialQuery ?? "");
    };
    projects.emitter.addEventListener(ACP_DESKTOP_PROJECTS_EVENT, handleProjectState);
    conversations.emitter.addEventListener(
      ACP_DESKTOP_CONVERSATIONS_EVENT,
      handleConversationState,
    );
    window.addEventListener(DESKTOP_OPEN_CONVERSATION_SEARCH_EVENT, handleOpenConversationSearch);
    applyProjectState({ projects: projects.projects ?? [] });
    applyConversationState({ sessions: conversations.sessions ?? [] });
    if (navProjects.length === 0) {
      void projects.refresh();
      void conversations.refresh();
    }
    github.start(() => (githubPathsKey ? githubPathsKey.split("\n") : []));
    return () => {
      github.stop();
      projects.emitter.removeEventListener(ACP_DESKTOP_PROJECTS_EVENT, handleProjectState);
      conversations.emitter.removeEventListener(
        ACP_DESKTOP_CONVERSATIONS_EVENT,
        handleConversationState,
      );
      window.removeEventListener(
        DESKTOP_OPEN_CONVERSATION_SEARCH_EVENT,
        handleOpenConversationSearch,
      );
    };
  });

  onDestroy(() => {
    sidebar.destroy();
    heldModifierHint.destroy();
    conversationArchiveCountdown.destroy();
    for (const key of exitingRemote) sidebarToasts.dismiss(conversationArchiveToastId(key));
    worktreeRemovalCountdown.destroy();
    for (const key of exitingRemoteWorktrees) sidebarToasts.dismiss(worktreeDeleteToastId(key));
    for (const conversationId of exitingConversationIds) {
      sidebarToasts.dismiss(conversationArchiveToastId(conversationId));
    }
    for (const path of exitingWorktreePaths) {
      sidebarToasts.dismiss(worktreeDeleteToastId(path));
    }
  });

  function getSessionAgentServer(session: { agentServer?: string }): string {
    return sidebar.getSessionAgentServer(session);
  }

  function getAgentName(agentServer: string): string {
    return sidebar.getAgentName(agentServer);
  }

  function activeSessionWorkspaceCwd(session: ACPSession | null): string | null {
    return session?.sessionInfo?.cwd ?? session?.pendingCwd ?? session?.cwd ?? null;
  }

  function isProjectCollapsed(project: ACPNavProject): boolean {
    return project.collapsed;
  }

  function worktreesFor(projectPath: string) {
    return navProjects
      .filter(
        (project) => project.parentPath === projectPath && !exitingWorktreePaths.has(project.path),
      )
      .sort(compareWorktreesByDisplayOrder);
  }

  function projectDisplayName(project: ACPNavProject): string {
    return project.nickname || project.name;
  }

  function camberqaWorktreeProject(worktreeName: string): ACPNavProject | null {
    let match: ACPNavProject | null = null;
    for (const project of navProjects) {
      if (!project.isWorktree || project.name !== worktreeName) continue;
      if (!match || project.path.length > match.path.length) {
        match = project;
      }
    }
    return match;
  }

  function shouldShowProjectContent(project: ACPNavProject): boolean {
    return searchQuery.trim() !== "" || !isProjectCollapsed(project);
  }

  function sessionsFor(workspacePath: string) {
    return navSessions.filter((session) => {
      if (exitingConversationIds.has(session.id)) return false;
      if (
        (session.workspacePath || session.cwd) !== workspacePath ||
        isACPChatConversation(session)
      )
        return false;
      return sessionMatchesSearch(session);
    });
  }

  function sessionMatchesSearch(session: ACPConversationSummary): boolean {
    const query = searchQuery.trim().toLowerCase();
    if (!query) return true;
    return (
      (session.title || "Untitled Conversation").toLowerCase().includes(query) ||
      getAgentName(getSessionAgentServer(session)).toLowerCase().includes(query)
    );
  }

  function hasSearchResults(): boolean {
    return (
      chatSessions.length > 0 ||
      remoteItems.length > 0 ||
      rootProjects.some((project) => {
        if (sessionsFor(project.path).length > 0) return true;
        return worktreesFor(project.path).some((worktree) => sessionsFor(worktree.path).length > 0);
      })
    );
  }

  async function handleNewSession(cwd?: string, event?: Event): Promise<string | null> {
    projectsSectionCollapsed = false;
    return await sidebar.newConversation(cwd, event);
  }

  function remoteWorkspacesFor(project: FederatedProject) {
    return project.workspaces.filter(({ host }) => host.id !== LOCAL_WORKSPACE_HOST);
  }

  function visibleRemoteWorkspacesFor(project: FederatedProject) {
    return remoteWorkspacesFor(project).filter(({ key }) => !exitingRemoteWorktrees.has(key));
  }

  function shouldInterruptSelectedSession(sessionId: string | null, agentServer: string): boolean {
    return sidebar.shouldInterruptSelectedSession(sessionId, agentServer);
  }

  function nextSessionInGroup(
    workspacePath: string,
    conversationId: string,
  ): ACPConversationSummary | undefined {
    const currentSession = navSessions.find((session) => session.id === conversationId);
    const candidateSessions =
      currentSession && isACPChatConversation(currentSession)
        ? navSessions.filter(
            (session) =>
              (session.id === conversationId || !exitingConversationIds.has(session.id)) &&
              isACPChatConversation(session) &&
              sessionMatchesSearch(session),
          )
        : navSessions.filter(
            (session) =>
              (session.id === conversationId || !exitingConversationIds.has(session.id)) &&
              session.cwd === workspacePath &&
              sessionMatchesSearch(session),
          );
    const archivedIndex = candidateSessions.findIndex((session) => session.id === conversationId);
    const remainingSessions = candidateSessions.filter((session) => session.id !== conversationId);
    return remainingSessions[archivedIndex] ?? remainingSessions[archivedIndex - 1];
  }

  async function handleRemoveProject(path: string) {
    await removeProjectFromApp({ projects, worktrees, conversations }, path);
  }

  async function handleRenameProject(path: string, name: string) {
    try {
      await projects.renameProject(path, name);
    } catch (error) {
      rpc.showInfoMessage(
        formatError(error, { prefix: "Failed to rename" }),
        InfoMessageType.error,
      );
    }
  }

  function handleProjectSettings(path: string) {
    onShowProjectSettings(path);
  }

  function conversationArchiveToastId(conversationId: string): string {
    return `conversation-archive:${conversationId}`;
  }

  function worktreeDeleteToastId(path: string): string {
    return `worktree-delete:${path}`;
  }

  function isSessionExiting(session: ACPConversationSummary): boolean {
    return exitingConversationIds.has(session.id);
  }

  function setConversationExiting(conversationId: string, exiting: boolean) {
    if (exitingConversationIds.has(conversationId) === exiting) return;
    const next = new Set(exitingConversationIds);
    if (exiting) next.add(conversationId);
    else next.delete(conversationId);
    exitingConversationIds = next;
    if (exiting) rowExitAnimation.hold();
  }

  function setWorktreeExiting(path: string, exiting: boolean) {
    if (exitingWorktreePaths.has(path) === exiting) return;
    const next = new Set(exitingWorktreePaths);
    if (exiting) next.add(path);
    else next.delete(path);
    exitingWorktreePaths = next;
    if (exiting) rowExitAnimation.hold();
  }

  function isConversationSelected(session: ACPConversationSummary): boolean {
    const agentServer = getSessionAgentServer(session);
    return (
      activeConversationId === session.id ||
      sidebar.isSelectedSession(session.sessionId, session.id, agentServer) ||
      shouldInterruptSelectedSession(session.sessionId, agentServer)
    );
  }

  function selectedSessionInWorkspace(path: string): ACPConversationSummary | undefined {
    return navSessions.find((session) => session.cwd === path && isConversationSelected(session));
  }

  async function restoreSelectionIfUnchanged(rollback: SelectionRollback | undefined) {
    if (!rollback) return;
    // A workspace switch waits for the selected tab. A fresh draft only needs a render.
    let replacementId = rollback.replacementConversationId;
    if (replacementId instanceof Promise) replacementId = await replacementId;
    else await tick();
    const active = federation?.activeRemote;
    if (rollback.replacementWorkspaceKey) {
      if (activeWorkspaceKey !== rollback.replacementWorkspaceKey) return;
    } else if (active) return;
    if ((active?.conversationId ?? activeConversationId) !== replacementId) return;
    if ("workspacePath" in rollback) {
      if (rollback.remote) openRemoteWorkspace(rollback.remote);
      else openLocalWorkspace(rollback.workspacePath);
    } else if (rollback.remote) {
      if (currentView !== "chat") return;
      const workspace = rollback.remote;
      await runRemoteAction(async () => {
        await federation?.openConversation(workspace, rollback.conversationId);
      });
    } else onActiveConversationIdChange?.(rollback.conversationId);
  }

  async function performRemoveWorktree(
    path: string,
    sessionToCancel: ACPSession | null = null,
    selectionRollback?: SelectionRollback,
  ) {
    setWorktreeExiting(path, true);
    const busy = projects.getWorktreeBusy(path);
    if (busy === "creating" || busy === "running_setup") {
      projects.requestDelete(path);
      abortControllers.get(path)?.abort();
      // handleAddWorktree owns the in-flight operation and reveals the row
      // again if its cleanup fails.
      return;
    }
    const worktreeSessions = navSessions.filter((session) => session.cwd === path);
    const activeWorktreeSession = selectedSessionInWorkspace(path);
    try {
      if (sessionToCancel) {
        await sessionToCancel.cancel();
      }
      if (
        activeWorktreeSession &&
        activeSession !== sessionToCancel &&
        shouldInterruptSelectedSession(
          activeWorktreeSession.sessionId,
          getSessionAgentServer(activeWorktreeSession),
        )
      ) {
        await sidebar.cancelActiveSession();
      }
      await worktrees.removeWorktree(path);
    } catch (error) {
      console.error("Failed to delete workspace", error);
      setWorktreeExiting(path, false);
      sidebarToasts.showProgressError(worktreeDeleteToastId(path), "Error running teardown script");
      worktreeSelectionRollbacks.delete(path);
      await restoreSelectionIfUnchanged(selectionRollback);
      return;
    }

    worktreeSelectionRollbacks.delete(path);
    sidebarToasts.dismiss(worktreeDeleteToastId(path));
    // Teardown can outlive a sidebar navigation; only clear if this worktree is still active.
    const activeConversationStillBelongsToWorktree = worktreeSessions.some((session) =>
      isConversationSelected(session),
    );
    if (activeConversationStillBelongsToWorktree) {
      onActiveConversationIdChange?.(null);
    }
    try {
      await projects.refresh();
      await conversations.refresh();
    } catch (error) {
      // The worktree is already gone, so keep its optimistic row hidden and
      // let the next project notification reconcile the stale sidebar data.
      console.error("Failed to refresh after deleting workspace", error);
    }
  }

  function adjacentWorkspace(key: string) {
    // A slash command can delete a workspace even when its project is collapsed.
    for (const rows of workspaceLists({ includeCollapsed: true })) {
      const index = rows.findIndex((row) => row.key === key);
      if (index < 0) continue;
      return (
        rows.slice(0, index).findLast(canSelectWorkspace) ??
        rows.slice(index + 1).find(canSelectWorkspace)
      );
    }
  }

  async function selectReplacementWorkspace(neighbor: SidebarWorkspace) {
    const opening = selectWorkspace(neighbor);
    // Remember the first selected tab, even if its conversation is still loading.
    await tick();
    if (activeWorkspaceKey !== neighbor.key) await opening;
    return federation?.activeRemote?.conversationId ?? activeConversationId;
  }

  function handleRemoveWorktree(path: string, remote?: HostedWorkspace) {
    const key = remote?.key ?? path;
    // Resolve the neighbor before the optimistic removal changes the saved row positions.
    const workspaceKey = remote?.key ?? JSON.stringify([LOCAL_WORKSPACE_HOST, path]);
    const selected = activeWorkspaceKey === workspaceKey;
    const neighbor = selected && onSelectWorkspace ? adjacentWorkspace(workspaceKey) : undefined;
    if (remote) {
      if (
        !remote.host.online ||
        !remote.project.isWorktree ||
        !canDeleteWorktree(remote.project) ||
        exitingRemoteWorktrees.has(key)
      )
        return;
      exitingRemoteWorktrees.add(key);
      rowExitAnimation.hold();
    } else {
      if (exitingWorktreePaths.has(path)) return;
      setWorktreeExiting(path, true);
    }
    const active = federation?.activeRemote;
    const localSession = remote ? undefined : selectedSessionInWorkspace(path);
    const activeWorktreeSession = remote
      ? remote.conversations.find(
          (session) => active?.hostId === remote.host.id && active.conversationId === session.id,
        )
      : localSession;
    const sessionToCancel =
      localSession &&
      shouldInterruptSelectedSession(localSession.sessionId, getSessionAgentServer(localSession))
        ? activeSession
        : null;
    if (neighbor) {
      const conversationId = remote ? active?.conversationId : activeConversationId;
      worktreeSelectionRollbacks.set(key, {
        ...(conversationId ? { conversationId } : { workspacePath: path }),
        replacementWorkspaceKey: neighbor.key,
        replacementConversationId: selectReplacementWorkspace(neighbor),
        remote,
      });
    } else if (activeWorktreeSession && (!activeWorkspaceKey || selected)) {
      const replacementConversationId = onActiveConversationIdChange?.(null);
      if (replacementConversationId !== undefined) {
        worktreeSelectionRollbacks.set(key, {
          conversationId: activeWorktreeSession.id,
          replacementConversationId,
          remote,
        });
      }
    }
    sidebarToasts.addProgressToast(
      worktreeDeleteToastId(key),
      "Deleting workspace...",
      { kind: "countdown", durationMs: UNDO_COUNTDOWN_SECONDS * 1000 },
      { label: "Cancel", onClick: () => undoRemoveWorktree(key, remote) },
    );
    worktreeRemovalCountdown.start(key, () => {
      sidebarToasts.updateProgressToast(worktreeDeleteToastId(key), "Running teardown script", {
        kind: "indeterminate",
      });
      const rollback = worktreeSelectionRollbacks.get(key);
      if (remote) void performRemoteWorktreeRemoval(remote, rollback);
      else void performRemoveWorktree(path, sessionToCancel, rollback);
    });
  }

  async function performRemoteWorktreeRemoval(
    workspace: HostedWorkspace,
    rollback?: SelectionRollback,
  ) {
    const { key, host, conversations } = workspace;
    const toastId = worktreeDeleteToastId(key);
    try {
      if (!federation) throw new Error("Remote host unavailable.");
      await federation.model.editWorkspace(workspace, { remove: true });
      sidebarToasts.dismiss(toastId);
      leaveRemoteIfSelected(
        host,
        conversations.map((session) => session.id),
      );
    } catch (error) {
      sidebarToasts.showProgressError(
        toastId,
        formatError(error, { prefix: "Could not delete workspace" }),
      );
      void restoreSelectionIfUnchanged(rollback);
    } finally {
      exitingRemoteWorktrees.delete(key);
      worktreeSelectionRollbacks.delete(key);
    }
  }

  function undoRemoveWorktree(key: string, remote?: HostedWorkspace) {
    worktreeRemovalCountdown.cancel(key);
    sidebarToasts.dismiss(worktreeDeleteToastId(key));
    if (remote) exitingRemoteWorktrees.delete(key);
    else setWorktreeExiting(key, false);
    const selectionRollback = worktreeSelectionRollbacks.get(key);
    worktreeSelectionRollbacks.delete(key);
    void restoreSelectionIfUnchanged(selectionRollback);
  }

  async function handleAddWorktree(project: { path: string }, creation: WorkspaceCreation) {
    let pendingPath = "";
    let controller: AbortController | undefined;
    let firstConversationId: string | null = null;
    let firstConversationPath: string | null = null;
    let deleteCleanupFailed = false;
    try {
      await expandCollapsedWorkspace(project.path);
      const prepared = await worktrees.prepareWorktree(project.path);
      if (!prepared) return;
      pendingPath = projects.addPendingWorktree(prepared, "creating", creation);
      controller = new AbortController();
      abortControllers.set(pendingPath, controller);
      if (!isLoading && !creation.dismissed) {
        firstConversationId = await handleNewSession(prepared.path);
        const firstConversation = firstConversationId
          ? conversations.sessions.find((session) => session.id === firstConversationId)
          : null;
        if (firstConversationId) {
          firstConversationPath = firstConversation?.cwd ?? prepared.path;
        }
      }
      if (controller.signal.aborted) {
        await worktrees.discardPreparedWorktree(pendingPath);
        await projects.refresh();
        await conversations.refresh();
        return;
      }
      const created = await worktrees.createWorktree(
        project.path,
        prepared,
        (kind) => projects.setWorktreeBusy(prepared.path, kind),
        controller.signal,
        { onProgress: creation.report },
      );
      await projects.refresh();
      await conversations.refresh();
      const createdPath = created?.path;
      if (createdPath && (controller.signal.aborted || projects.isDeleteRequested(pendingPath))) {
        await worktrees.removeWorktree(createdPath, (kind) =>
          projects.setWorktreeBusy(pendingPath, kind),
        );
        await projects.refresh();
        await conversations.refresh();
        return;
      }
      if (
        createdPath &&
        (!creation.dismissed ||
          (firstConversationId && activeConversationId === firstConversationId)) &&
        shouldCreateConversationAfterWorktreeCreation({
          createdPath,
          firstConversationPath,
          isLoading,
        })
      ) {
        firstConversationId = (await onNewConversation(createdPath)) ?? null;
      }
      if (createdPath && firstConversationId) {
        projects.draftWorkspaceProgress.set(
          firstConversationId,
          creation.completedProgress(createdPath),
        );
      }
    } catch (error) {
      console.error("Failed to create ACP workspace", error);
      const deletionRequested = Boolean(pendingPath && projects.isDeleteRequested(pendingPath));
      if (pendingPath) {
        try {
          await worktrees.discardPreparedWorktree(pendingPath);
        } catch (discardError) {
          console.error("Failed to discard prepared workspace", discardError);
        }
        await projects.refresh();
        await conversations.refresh();
      }
      if (deletionRequested) {
        deleteCleanupFailed = true;
        sidebarToasts.showProgressError(
          worktreeDeleteToastId(pendingPath),
          "Error running teardown script",
        );
      } else {
        if (
          firstConversationId &&
          activeConversationId === firstConversationId &&
          currentView === "chat" &&
          !federation?.activeRemote
        ) {
          creation.dismissed = false;
          onWorkspaceCreation?.(creation);
        }
        throw error;
      }
    } finally {
      if (pendingPath) {
        const deletionRequested = projects.isDeleteRequested(pendingPath);
        abortControllers.delete(pendingPath);
        projects.clearWorktreeBusy(pendingPath);
        setWorktreeExiting(pendingPath, false);
        if (deletionRequested && !deleteCleanupFailed) {
          sidebarToasts.dismiss(worktreeDeleteToastId(pendingPath));
        }
        if (deletionRequested) {
          const selectionRollback = worktreeSelectionRollbacks.get(pendingPath);
          worktreeSelectionRollbacks.delete(pendingPath);
          if (deleteCleanupFailed) {
            await restoreSelectionIfUnchanged(selectionRollback);
          }
        }
      }
    }
  }

  async function handleAddProject() {
    if (addingProject) return;
    projectsSectionCollapsed = false;
    addingProject = true;
    try {
      const project = await rpc.selectProjectFolder();
      if (!project?.path) return;
      await projects.upsertProject({
        path: project.path,
        name: project.name || project.path,
      });
      await conversations.refresh();
      // Land in a ready-to-type conversation for the new project instead of
      // leaving the user to click "New conversation" themselves.
      await handleNewSession(project.path);
    } finally {
      addingProject = false;
    }
  }

  function toggleSessionsExpanded(workspacePath: string) {
    const updated = new Set(expandedSessionGroups);
    if (updated.has(workspacePath)) updated.delete(workspacePath);
    else updated.add(workspacePath);
    expandedSessionGroups = updated;
  }

  function isSessionGroupExpanded(workspacePath: string): boolean {
    return expandedSessionGroups.has(workspacePath);
  }

  function toggleChatsSectionCollapsed() {
    chatsSectionCollapsed = !chatsSectionCollapsed;
  }

  function toggleProjectsSectionCollapsed() {
    projectsSectionCollapsed = !projectsSectionCollapsed;
  }

  async function handleReorderSidebarSections(from: number, to: number) {
    if (!(await sidebarSectionReorderMotion.settleDrop())) return;
    sidebarSectionOrder = moveItem(sidebarSectionOrder, from, to);
    try {
      globalThis.localStorage?.setItem(
        DESKTOP_SIDEBAR_SECTION_ORDER_STORAGE_KEY,
        JSON.stringify(sidebarSectionOrder),
      );
    } catch {
      // Persistence is best-effort; the reordered sections still remain in place for this window.
    }
  }

  function sidebarSectionLabel(section: DesktopSidebarSection): string {
    return section === "chats" ? "Chats" : "Projects";
  }

  async function toggleProjectCollapsed(project: ACPNavProject) {
    await projects.setProjectCollapsed(project.path, !project.collapsed);
  }

  // Creating a conversation or worktree inside a collapsed project/worktree
  // would otherwise leave the new row invisible; expand the target node first.
  // Best-effort: expansion is cosmetic, so a failed collapse update must not
  // block the creation itself.
  async function expandCollapsedWorkspace(path?: string) {
    if (!path) return;
    projectsSectionCollapsed = false;
    const node = navProjects.find((project) => project.path === path);
    if (!node?.collapsed) return;
    try {
      await projects.setProjectCollapsed(path, false);
    } catch (error) {
      console.error("Failed to expand workspace before creation", error);
    }
  }

  async function handleReorderProjects(from: number, to: number) {
    // `previous` is the pre-drop order; it doubles as the revert target and as
    // the source for reconciling any background changes that arrived mid-drag.
    const previous = rootProjectsFromNav();
    const rows = moveItem(projectRows, from, to);
    const next = rows.flatMap(({ roots }) => roots);
    const previousSlots = remoteSlots;
    remoteSlots = new Map(
      rows.flatMap(({ remoteRoot, key }, index) => (remoteRoot ? [[key, index] as const] : [])),
    );
    rootProjects = next;
    try {
      if (next.some((project, index) => project.path !== previous[index]?.path))
        await projects.reorderProjects(next.map((project) => project.path));
      try {
        localStorage.setItem(remoteOrderKey, JSON.stringify([...remoteSlots]));
      } catch {
        // The order remains available in this window.
      }
    } catch (error) {
      rootProjects = previous;
      remoteSlots = previousSlots;
      rpc.showInfoMessage(
        formatError(error, {
          prefix: "Failed to reorder projects",
        }),
        InfoMessageType.error,
      );
    }
  }

  function workspaceLabel(project: ACPNavProject, remote?: HostedWorkspace) {
    const status = remote
      ? federation?.model.statusFor(remote.host.id, project.path)
      : github.worktreeStatusFor(project.path);
    return (
      sidebar.branchChange(project.path, remote?.host.id)?.name ?? workspaceTitle(project, status)
    );
  }

  function* workspaceLists({ includeCollapsed = false } = {}) {
    for (const { roots, group, remoteRoot } of projectRows) {
      if (!includeCollapsed && remoteRoot && !remoteVisible(remoteRoot)) continue;
      const remotes = group ? visibleRemoteWorkspacesFor(group) : [];
      for (const project of remoteRoot ? [remoteRoot.project] : roots) {
        if (!includeCollapsed && !remoteRoot && !shouldShowProjectContent(project)) continue;
        yield workspacesFor(project, roots.length > 1 ? [] : remotes, remoteRoot);
      }
      if (roots.length > 1) yield workspacesFor(undefined, remotes);
    }
  }

  function workspacesFor(
    project: ACPNavProject | undefined,
    remotes: HostedWorkspace[],
    remoteRoot?: HostedWorkspace,
  ): SidebarWorkspace[] {
    return orderedWorkspaces(
      project && !remoteRoot ? [project, ...worktreesFor(project.path)] : [],
      remotes,
      workspaceSlots,
    );
  }

  function workspacePreviewTitle({ project, remote }: SidebarWorkspace) {
    return workspaceHeading(workspaceLabel(project, remote), remote?.host.name);
  }

  async function handleReorderWorktrees(rows: SidebarWorkspace[], from: number, to: number) {
    const moved = moveItem(rows, from, to);
    const previousSlots = workspaceSlots;
    const slots = new Map(previousSlots);
    moved.forEach((row, index) => {
      if (row.remote || !row.project.isWorktree) slots.set(row.key, index);
    });
    workspaceSlots = slots;
    const next = moved.flatMap(({ project, remote }) =>
      !remote && project.isWorktree ? [project] : [],
    );
    const parentPath = next[0]?.parentPath;
    const previousWorktrees = parentPath ? worktreesFor(parentPath) : [];
    const changed = next.some((row, index) => row.path !== previousWorktrees[index]?.path);
    const previous = navProjects;
    // Optimistically apply the new order by stamping display_order; worktreesFor
    // re-sorts by it. The server notification reconciles the canonical state.
    const orderByPath = new Map(next.map((worktree, index) => [worktree.path, index]));
    if (changed)
      navProjects = navProjects.map((project) =>
        orderByPath.has(project.path)
          ? { ...project, displayOrder: orderByPath.get(project.path) ?? project.displayOrder }
          : project,
      );
    try {
      if (changed && parentPath)
        await projects.reorderWorktrees(
          parentPath,
          next.map((worktree) => worktree.path),
        );
      try {
        localStorage.setItem(workspaceOrderKey, JSON.stringify([...slots]));
      } catch {
        // The order remains available in this window.
      }
    } catch (error) {
      workspaceSlots = previousSlots;
      navProjects = previous;
      rpc.showInfoMessage(
        formatError(error, {
          prefix: "Failed to reorder workspaces",
        }),
        InfoMessageType.error,
      );
    }
  }

  async function handleOpenWorkspace(path: string) {
    await rpc.openWorkspace(path);
  }

  async function handleOpenGithubPullRequest(path: string) {
    const links = await github.links(path);
    if (links.prUrl) rpc.openExternalURL(links.prUrl);
  }

  async function handleOpenGithubRepository(path: string) {
    const links = await github.links(path);
    if (links.repoUrl) rpc.openExternalURL(links.repoUrl);
  }

  async function handleAddFolderToWorkspace(path: string) {
    await rpc.addFolderToWorkspace(path);
  }

  async function performArchiveSession(
    workspacePath: string,
    sessionId: string | null,
    agentServer: string,
    conversationId: string,
    sessionToCancel: ACPSession | null = null,
    selectionRollback?: SelectionRollback,
  ): Promise<Set<string> | undefined> {
    conversationArchiveCountdown.cancel(conversationId);
    sidebarToasts.dismiss(conversationArchiveToastId(conversationId));
    setConversationExiting(conversationId, true);
    try {
      if (sessionToCancel) {
        await sessionToCancel.cancel();
      }
      return new Set(
        await conversations.archiveSession(workspacePath, sessionId, agentServer, conversationId),
      );
    } catch (error) {
      rpc.showInfoMessage(
        formatError(error, {
          prefix: "Failed to archive conversation",
        }),
        InfoMessageType.error,
      );
      await restoreSelectionIfUnchanged(selectionRollback);
      return undefined;
    } finally {
      conversationSelectionRollbacks.delete(conversationId);
      setConversationExiting(conversationId, false);
    }
  }

  function switchToFreshDraftIfSelected(
    session: ACPConversationSummary,
  ): SelectionRollback | undefined {
    if (!isConversationSelected(session)) return;
    const replacementConversationId = onActiveConversationIdChange?.(null);
    if (replacementConversationId === undefined) return;
    return { conversationId: session.id, replacementConversationId };
  }

  // Sub-agents archived together with their parent, kept until the archive
  // fires (or is undone) so undo can reveal them again.
  const cascadedArchives = new Map<string, ACPConversationSummary[]>();

  function beginCascade(session: ACPConversationSummary): ACPConversationSummary[] {
    // Archive linked conversations in the same workspace even when search hides them.
    const descendants = collectSubAgentDescendants(
      navSessions.filter((item) => !exitingConversationIds.has(item.id)),
      session.id,
    );
    if (descendants.length === 0) return descendants;
    cascadedArchives.set(session.id, descendants);
    for (const child of descendants) setConversationExiting(child.id, true);
    return descendants;
  }

  async function archiveCascadedDescendants(descendants: ACPConversationSummary[]) {
    await Promise.all(
      descendants.map((child) => {
        const agentServer = getSessionAgentServer(child);
        const sessionToCancel = shouldInterruptSelectedSession(child.sessionId, agentServer)
          ? activeSession
          : null;
        return performArchiveSession(
          child.cwd,
          child.sessionId,
          agentServer,
          child.id,
          sessionToCancel,
          switchToFreshDraftIfSelected(child),
        );
      }),
    );
  }

  // Archives the parent first; its sub-agents follow only once that succeeded.
  // On failure the parent is restored by performArchiveSession and the
  // sub-agents are revealed again, so nothing is archived without an undo.
  async function archiveWithDescendants(
    session: ACPConversationSummary,
    agentServer: string,
    sessionToCancel: ACPSession | null,
    selectionRollback: SelectionRollback | undefined,
    cascaded: ACPConversationSummary[],
  ) {
    const archived = await performArchiveSession(
      session.cwd,
      session.sessionId,
      agentServer,
      session.id,
      sessionToCancel,
      selectionRollback,
    );
    if (archived) {
      // The tree kept running during the undo countdown and the parent archive:
      // pick up sub-agents spawned since the snapshot was taken.
      const known = new Set(cascaded.map((child) => child.id));
      const spawned = collectSubAgentDescendants(navSessions, session.id).filter(
        (child) => !known.has(child.id) && !exitingConversationIds.has(child.id),
      );
      for (const child of spawned) setConversationExiting(child.id, true);
      const remaining = [...cascaded, ...spawned].filter((child) => {
        if (!archived.has(child.id)) return true;
        setConversationExiting(child.id, false);
        switchToFreshDraftIfSelected(child);
        return false;
      });
      await archiveCascadedDescendants(remaining);
    } else {
      for (const child of cascaded) setConversationExiting(child.id, false);
    }
  }

  function handleArchiveSession(session: ACPConversationSummary, event?: MouseEvent) {
    event?.preventDefault();
    event?.stopPropagation();
    const agentServer = getSessionAgentServer(session);
    const sessionToCancel = shouldInterruptSelectedSession(session.sessionId, agentServer)
      ? activeSession
      : null;
    // Before the parent starts exiting: an exiting parent no longer hosts nested rows.
    const cascaded = beginCascade(session);
    setConversationExiting(session.id, true);
    const selectionRollback = switchToFreshDraftIfSelected(session);
    if (selectionRollback) {
      conversationSelectionRollbacks.set(session.id, selectionRollback);
    }
    sidebarToasts.addProgressToast(
      conversationArchiveToastId(session.id),
      cascaded.length > 0
        ? `Archiving ${cascaded.length + 1} conversations...`
        : "Archiving conversation...",
      { kind: "countdown", durationMs: UNDO_COUNTDOWN_SECONDS * 1000 },
      { label: "Cancel", onClick: () => undoArchiveSession(session.id) },
    );
    conversationArchiveCountdown.start(session.id, () => {
      cascadedArchives.delete(session.id);
      void archiveWithDescendants(
        session,
        agentServer,
        sessionToCancel,
        selectionRollback,
        cascaded,
      );
    });
  }

  function handleArchiveSessionNow(session: ACPConversationSummary, event: MouseEvent) {
    event.preventDefault();
    event.stopPropagation();
    const agentServer = getSessionAgentServer(session);
    const sessionToCancel = shouldInterruptSelectedSession(session.sessionId, agentServer)
      ? activeSession
      : null;
    const cascaded = beginCascade(session);
    cascadedArchives.delete(session.id);
    const selectionRollback = switchToFreshDraftIfSelected(session);
    void archiveWithDescendants(session, agentServer, sessionToCancel, selectionRollback, cascaded);
  }

  function undoArchiveSession(conversationId: string) {
    conversationArchiveCountdown.cancel(conversationId);
    sidebarToasts.dismiss(conversationArchiveToastId(conversationId));
    setConversationExiting(conversationId, false);
    for (const child of cascadedArchives.get(conversationId) ?? []) {
      setConversationExiting(child.id, false);
    }
    cascadedArchives.delete(conversationId);
    const selectionRollback = conversationSelectionRollbacks.get(conversationId);
    conversationSelectionRollbacks.delete(conversationId);
    void restoreSelectionIfUnchanged(selectionRollback);
  }

  async function handleDeleteSession(session: ACPConversationSummary, event?: Event) {
    event?.preventDefault();
    event?.stopPropagation();
    const agentServer = getSessionAgentServer(session);
    const selectedByKey = activeConversationId === session.id;
    const shouldInterrupt = shouldInterruptSelectedSession(session.sessionId, agentServer);
    const shouldSelectReplacement =
      Boolean(selectedByKey) ||
      sidebar.isSelectedSession(session.sessionId, session.id, agentServer) ||
      shouldInterrupt;
    const replacementSession = shouldSelectReplacement
      ? nextSessionInGroup(session.cwd, session.id)
      : undefined;
    // Marked exiting so the row plays the same slide-out as an archive; the
    // finally re-reveals it if the delete failed.
    setConversationExiting(session.id, true);
    try {
      if (shouldInterrupt) {
        await sidebar.cancelActiveSession();
      }
      await conversations.deleteConversation(session.id, session.sessionId, agentServer);
      if (!shouldSelectReplacement) return;

      if (replacementSession) {
        await sidebar.openSession(replacementSession, replacementSession.cwd);
        return;
      }
      onActiveConversationIdChange?.(null);
    } finally {
      setConversationExiting(session.id, false);
    }
  }

  type SidebarMenuItem =
    | ContextMenuItem
    | {
        kind: "submenu";
        name: string;
        disabled: boolean;
        items: ContextMenuItem[];
      };

  function actionsToSystemMenu(actions: SidebarMenuItem[]) {
    const callbacks = new Map<string, () => void | Promise<void>>();
    function convert(action: SidebarMenuItem): DesktopSystemContextMenuItem {
      if (action.kind === "separator") return { kind: "separator" };
      if (action.kind === "submenu") {
        return {
          kind: "submenu",
          label: action.name,
          enabled: !action.disabled,
          items: action.items.map(convert),
        };
      }
      const id = String(callbacks.size);
      callbacks.set(id, action.callback);
      return {
        kind: "action",
        id,
        label: action.name,
        enabled: !action.disabled,
        accelerator: action.accelerator,
      };
    }
    return { items: actions.map(convert), callbacks };
  }

  function nativeMenuAccelerator(commandId: CommandId): string | undefined {
    // Prefer the user-override-aware chord from the service; fall back to the
    // registry default so the menu is still wired before the service initialises.
    const chord = activeBinding(commandId) ?? defaultChord(commandId, "desktop");
    return chord ? chordToNativeAccelerator(chord) : undefined;
  }

  let menuRequest = 0;
  function openContextMenu(event: MouseEvent, actions: SidebarMenuItem[]) {
    menuRequest++;
    event.preventDefault();
    event.stopPropagation();
    window.getSelection()?.removeAllRanges();
    const position = { x: event.clientX, y: event.clientY };
    const { items, callbacks } = actionsToSystemMenu(actions);
    void showDesktopSystemContextMenu(items, position).then((id) => {
      if (id === undefined) return;
      callbacks.get(id)?.();
    });
  }

  function projectLinkActions(group?: FederatedProject): ContextMenuAction[] {
    if (!group || !federation) return [];
    const { model } = federation;
    const { eligibleSources, groupLinks } = projectLinkOptions(
      group,
      model.projects,
      model.projectLinks,
    );
    if (!eligibleSources.length && !groupLinks.length) return [];
    return [
      {
        name: sidebarOpensViewLabel("Manage Clone Links"),
        icon: "link",
        callback: () => {
          linkGroupKey = group.key;
        },
      },
    ];
  }

  function openProjectLinkMenu(group: FederatedProject, event: MouseEvent) {
    const actions = projectLinkActions(group);
    if (actions.length) openContextMenu(event, actions);
  }

  function chooseRemote(workspace: HostedWorkspace) {
    setRemoteCollapsed(workspace, false);
    return federation?.chooseWorkspace(workspace);
  }

  async function addWorktreeOnHost(
    project: ACPNavProject,
    hostId: string,
    remote?: HostedWorkspace,
  ) {
    const sourceId = remote?.host.id ?? LOCAL_WORKSPACE_HOST;
    const target = federation;
    const local = hostId === LOCAL_WORKSPACE_HOST;
    const catalog = target?.model.catalogs.find((c) => c.host.id === hostId);
    const group = target?.projects.find((group) =>
      group.workspaces.some((w) => w.host.id === sourceId && w.project.path === project.path),
    );
    const destination =
      sourceId === hostId
        ? remote
        : group?.workspaces.find((w) => w.host.id === hostId && !w.project.isWorktree);
    const source = group?.workspaces.find(
      (w) => w.host.id === sourceId && w.project.path === project.path,
    );
    // A first push belongs to the ordinary editable draft, including its pickers.
    if (!local && !destination && source && target && catalog?.online) {
      await target.chooseWorkspace(source, hostId);
      return;
    }
    const creation = new WorkspaceCreation(
      projectDisplayName(project),
      local ? (target?.model.catalogs.length ? "This Mac" : undefined) : catalog?.host.name,
    );
    onWorkspaceCreation?.(creation);
    try {
      if (!local && !catalog?.online) throw new Error("The selected host is offline.");
      const checkout = destination?.project ?? project;
      const transferring = sourceId !== hostId && !destination;
      creation.prepare(
        checkout.path,
        !transferring && !!checkout.setupScript?.trim(),
        transferring ? "pull" : undefined,
      );
      if (remote) setRemoteCollapsed(remote, false);
      if (
        destination &&
        (!destination.host.online ||
          destination.project.busy ||
          destination.project.deleteRequested)
      )
        throw new Error("The selected checkout is unavailable.");
      if (local && (sourceId === hostId || destination)) {
        await handleAddWorktree(destination?.project ?? project, creation);
        return;
      }
      if (!target) throw new Error("The selected host is unavailable.");
      if (destination) {
        if (!remote) await expandCollapsedWorkspace(project.path);
        if (creation.dismissed) return;
        if (!target.createWorktree) throw new Error("Could not create the workspace.");
        setRemoteCollapsed(destination, false);
        await target.createWorktree(hostId, destination.project.path, creation);
        return;
      }

      // Only a pull into this Mac still needs a temporary creation tab.
      if (
        !local ||
        !source?.host.online ||
        source.project.isWorktree ||
        source.project.busy ||
        source.project.deleteRequested
      )
        throw new Error("The main checkout is unavailable.");
      const { model } = target;
      const path = checkoutPath({ hostId, workspace: source });
      const { workspacePath, workspaceId, acknowledge } = await model.api.transfer(
        {
          sourceHostId: sourceId,
          sourcePath: source.project.path,
          sourceWorkspaceId: source.project.workspaceId,
          destinationHostId: hostId,
          checkoutPath: path,
          requestId: creation.id,
        },
        creation.report,
      );
      if (!workspacePath?.trim()) throw new Error("The import returned no workspace path.");
      creation.report({
        stage: creation.progress.stage === "setup" ? "setup" : "create",
        output: "\nRefreshing projects…\n",
      });
      await projects.refresh();
      if (
        !workspaceId ||
        !projects.projects?.some(
          (item) =>
            item.path === workspacePath &&
            item.workspaceId === workspaceId &&
            !item.busy &&
            !item.deleteRequested,
        )
      ) {
        throw new Error("Could not open the imported workspace.");
      }
      if (!creation.dismissed) {
        const id = await handleNewSession(workspacePath);
        if (id) projects.draftWorkspaceProgress.set(id, creation.completedProgress(workspacePath));
      }
      acknowledge?.();
    } catch (error) {
      creation.error = formatError(error, { prefix: "Failed to create workspace" });
    } finally {
      if (!creation.error) creation.dismissed = true;
    }
  }

  function projectMenuActions(project: ACPNavProject, remote?: HostedWorkspace): ContextMenuItem[] {
    const offline = !!remote && !remote.host.online;
    const openActions: ContextMenuAction[] = [];
    if (!remote && canOpenWorkspace) {
      openActions.push({
        name: "Open Project",
        icon: "export",
        accelerator: nativeMenuAccelerator("openInIde"),
        callback: () => handleOpenWorkspace(project.path),
      });
    }

    if (!remote && canAddFolderToWorkspace) {
      openActions.push({
        name: "Add Project to Workspace",
        icon: "files",
        callback: () => handleAddFolderToWorkspace(project.path),
      });
    }

    if (!remote && github.supportedFor(project.path)) {
      openActions.push({
        name: "View GitHub Repository",
        icon: "github",
        callback: () => handleOpenGithubRepository(project.path),
      });
    }

    const group = remote
      ? federation?.projects.find((group) => group.workspaces.some((w) => w.key === remote.key))
      : projectRows.find(({ roots }) => roots.some((root) => root.path === project.path))?.group;
    return [
      {
        name: "New Conversation",
        icon: "new",
        accelerator: nativeMenuAccelerator("newConversation"),
        disabled: remote ? offline : sidebar.isLoading,
        callback: async () => {
          if (remote) chooseRemote(remote);
          else await handleNewSession(project.path);
        },
      },
      {
        name: "New Workspace",
        icon: "git-branch",
        accelerator: nativeMenuAccelerator("newWorktree"),
        disabled: remote
          ? offline || !federation?.createWorktree
          : github.isRepoFor(project.path) === false,
        callback: () => addWorktreeOnHost(project, remote?.host.id ?? LOCAL_WORKSPACE_HOST, remote),
      },
      { kind: "separator" },
      ...openActions,
      ...(openActions.length > 0 ? ([{ kind: "separator" }] satisfies ContextMenuItem[]) : []),
      {
        name: "Copy Project Path",
        icon: "copy",
        callback: () => rpc.writeToClipboard(project.path),
      },
      {
        name: "Copy Project Name",
        icon: "copy",
        callback: () => rpc.writeToClipboard(projectDisplayName(project)),
      },
      { kind: "separator" },
      {
        name: sidebarInlineRenameLabel("Project"),
        icon: "pencil",
        disabled: offline,
        callback: () => {
          sidebar.beginRename(
            { kind: "project", path: project.path, hostId: remote?.host.id },
            (name) =>
              remote
                ? mutateRemote(remote.host, (core) =>
                    core.acpProjectRepo.renameProject(project.path, name),
                  )
                : handleRenameProject(project.path, name),
          );
        },
      },
      ...projectLinkActions(group),
      {
        name: sidebarOpensViewLabel("Project Settings"),
        icon: "gear",
        disabled: remote ? offline || !federation?.showProjectSettings : false,
        callback: () =>
          remote
            ? federation?.showProjectSettings?.(remote.host.id, project.path)
            : handleProjectSettings(project.path),
      },
      { kind: "separator" },
      {
        name: sidebarOpensViewLabel("Delete Project"),
        icon: "trash",
        disabled: offline,
        callback: () => {
          removeProjectTarget = { remote, path: project.path, name: projectDisplayName(project) };
        },
      },
    ];
  }

  function openProjectContextMenu(
    project: ACPNavProject,
    event: MouseEvent,
    remote?: HostedWorkspace,
  ) {
    openContextMenu(event, projectMenuActions(project, remote));
  }

  function canDeleteWorktree(worktree: ACPNavProject): boolean {
    return (
      worktree.deleteRequested !== true &&
      (worktree.busy === undefined ||
        worktree.busy === "creating" ||
        worktree.busy === "running_setup")
    );
  }

  function requestDeleteWorktree(worktree: ACPNavProject, remote?: HostedWorkspace) {
    deleteWorktreeTarget = { path: worktree.path, name: workspaceLabel(worktree, remote), remote };
  }

  function archivableSession(conversationId: string): ACPConversationSummary | undefined {
    if (exitingConversationIds.has(conversationId)) return undefined;
    return navSessions.find((candidate) => candidate.id === conversationId);
  }

  // The chat composer's /archive and /delete-workspace run these same flows.
  // The progress toasts (including the archive's undo) live in the sidebar, so
  // it opens first if it was collapsed.
  $effect(() => {
    // The composer defers dispatch until after clearing its draft. Capture the
    // host here so switching tabs cannot redirect the deferred command.
    const active = federation?.activeRemote;
    if (active) {
      const item = remoteItems.find(
        ({ remote, session }) =>
          remote.host.id === active.hostId &&
          session.id === active.conversationId &&
          remote.host.online,
      );
      const workspace =
        item && isWorktreeConversation(item.session)
          ? federation?.projects
              .flatMap((group) => group.workspaces)
              .find(
                (w) =>
                  w.host.id === active.hostId &&
                  w.project.isWorktree &&
                  w.project.path === item.session.cwd &&
                  canDeleteWorktree(w.project),
              )
          : undefined;
      return registerConversationActions({
        canArchive: (id) => item?.session.id === id,
        archiveConversation: (id) => {
          if (!item || item.session.id !== id) return false;
          if (collapsed) onCollapsedChange(false);
          archiveRemote(item.remote.host, item.session);
          return true;
        },
        worktreeFor: (id) =>
          workspace && active.conversationId === id
            ? { path: workspace.project.path, name: workspaceLabel(workspace.project, workspace) }
            : null,
        deleteWorktree: (path) => {
          if (workspace?.project.path !== path || exitingRemoteWorktrees.has(workspace.key)) return;
          if (collapsed) onCollapsedChange(false);
          requestDeleteWorktree(workspace.project, workspace);
        },
      });
    }
    return registerConversationActions({
      canArchive: (conversationId) => archivableSession(conversationId) !== undefined,
      archiveConversation: (conversationId) => {
        const session = archivableSession(conversationId);
        if (!session) return false;
        if (collapsed) onCollapsedChange(false);
        handleArchiveSession(session);
        return true;
      },
      worktreeFor: (conversationId) => {
        const session = navSessions.find((candidate) => candidate.id === conversationId);
        if (!session) return null;
        if (!isWorktreeConversation(session)) return null;
        const worktree = navProjects.find(
          (project) => project.isWorktree && project.path === session.cwd,
        );
        if (!worktree || exitingWorktreePaths.has(worktree.path)) return null;
        if (!canDeleteWorktree(worktree)) return null;
        return { path: worktree.path, name: workspaceLabel(worktree) };
      },
      deleteWorktree: (path) => {
        const worktree = navProjects.find((project) => project.isWorktree && project.path === path);
        if (!worktree || exitingWorktreePaths.has(path) || !canDeleteWorktree(worktree)) return;
        if (collapsed) onCollapsedChange(false);
        requestDeleteWorktree(worktree);
      },
    });
  });

  async function runRemoteAction(action: () => Promise<void>) {
    try {
      await action();
    } catch (error) {
      rpc.showInfoMessage(
        formatError(error, { prefix: "Workspace action failed" }),
        InfoMessageType.error,
      );
    }
  }

  // Keep the confirmed name until the status poll catches up, including on
  // remote hosts where the catalog and Git status arrive separately.
  $effect(() => {
    for (const [key, change] of sidebar.branchChanges) {
      if (!("confirmedAgainst" in change)) continue;
      const status = change.hostId
        ? federation?.model.statusFor(change.hostId, change.path)
        : github.worktreeStatusFor(change.path);
      if (status && status !== change.confirmedAgainst) sidebar.branchChanges.delete(key);
    }
  });

  async function changeBranch(
    path: string,
    name: string | undefined,
    remote: HostedWorkspace | undefined,
    change: (host: HostScope) => Promise<void | { branch: string }>,
  ) {
    const hostId = remote?.host.id;
    const key = JSON.stringify([hostId, path]);
    const pending = name ? { path, hostId, name } : undefined;
    if (pending) sidebar.branchChanges.set(key, pending);

    function rollback() {
      if (pending && sidebar.branchChanges.get(key) === pending) sidebar.branchChanges.delete(key);
    }

    async function apply(host: HostScope) {
      try {
        const result = await change(host);
        const branch = result?.branch ?? name;
        if (branch) {
          const confirmedAgainst = hostId
            ? federation?.model.statusFor(hostId, path)
            : github.worktreeStatusFor(path);
          sidebar.branchChanges.set(key, { path, hostId, name: branch, confirmedAgainst });
        }
        desktopHostEvents(host).dispatchEvent(new CustomEvent(DESKTOP_GIT_CHANGED_EVENT));
      } catch (error) {
        rollback();
        throw error;
      }
    }
    if (remote) {
      // The connection can fail before apply is called.
      return mutateRemote(remote.host, (core) => apply(core.host)).finally(rollback);
    }
    try {
      await apply(localHost);
    } catch (error) {
      rpc.showInfoMessage(
        formatError(error, { prefix: "Failed to change branch" }),
        InfoMessageType.error,
      );
    } finally {
      await github.refresh(undefined, { force: true });
    }
  }

  function beginBranchRename(
    path: string,
    branch: string,
    prefix?: string,
    remote?: HostedWorkspace,
  ) {
    sidebar.closeConversationPreview();
    const selectionStart = prefix && branch.startsWith(prefix) ? prefix.length : 0;
    sidebar.beginRename(
      { kind: "branch", path, branch, selectionStart, hostId: remote?.host.id },
      (newBranch) =>
        changeBranch(path, newBranch, remote, (host) =>
          host.api.camberGitRenameBranch({ path, branch, newBranch }),
        ),
    );
  }

  async function branchMenuItems(
    path: string,
    prefix?: string,
    remote?: HostedWorkspace,
  ): Promise<ContextMenuItem[]> {
    const items: ContextMenuItem[] = [];
    let suggestedBranch: string | undefined;
    try {
      const result = remote
        ? await federation?.model.withHost(remote.host.id, (core) =>
            core.host.api.camberGitBranches({ path, createPrefix: prefix }),
          )
        : await localHost.api.camberGitBranches({ path, createPrefix: prefix });
      suggestedBranch = result?.suggestedBranch;
      for (const { name, inUse } of result?.branches ?? []) {
        items.push({
          name: inUse ? `${name} (checked out in another workspace)` : name,
          icon: "git-branch",
          disabled: inUse,
          callback: () =>
            changeBranch(path, name, remote, (host) =>
              host.api.camberGitSwitchBranch({ path, branch: name }),
            ),
        });
      }
    } catch (error) {
      console.debug("Unable to list workspace branches", error);
      items.push({
        name: "Unable to load branches",
        icon: "git-branch",
        disabled: true,
        callback: () => {},
      });
    }
    if (items.length) items.push({ kind: "separator" });
    items.push({
      name: "New Branch…",
      icon: "new",
      callback: () =>
        changeBranch(path, suggestedBranch, remote, async (host) => {
          if (suggestedBranch)
            return host.api.camberGitSwitchBranch({ path, createBranch: suggestedBranch });
          // Older helpers generate the name during checkout.
          const createPrefix =
            prefix ?? (await localHost.api.camberAcpNavGetWorktreeBranchPrefix()).prefix;
          return host.api.camberGitSwitchBranch({ path, createPrefix });
        }),
    });
    return items;
  }

  async function openWorktreeContextMenu(
    worktree: ACPNavProject,
    event: MouseEvent,
    remote?: HostedWorkspace,
  ) {
    event.preventDefault();
    event.stopPropagation();
    const request = ++menuRequest;
    const model = federation?.model;
    const offline = !!remote && !remote.host.online;
    const status = remote
      ? model?.statusFor(remote.host.id, worktree.path)
      : github.worktreeStatusFor(worktree.path);
    const change = sidebar.branchChange(worktree.path, remote?.host.id);
    const pending = change && !("confirmedAgainst" in change);
    const currentBranch = change?.name ?? status?.branch ?? worktree.branch;
    const blocked = offline || workspaceBlocked(worktree);
    const canDelete = !offline && worktree.isWorktree && canDeleteWorktree(worktree);
    const canChangeBranch = !pending && !blocked && !worktree.busy;
    const canSwitch = canChangeBranch && status?.isRepo !== false;
    const canRename = canChangeBranch && !!currentBranch;
    const prefix =
      canSwitch || canRename
        ? (await localHost.api.camberAcpNavGetWorktreeBranchPrefix().catch(() => undefined))?.prefix
        : undefined;
    const branches = canSwitch ? await branchMenuItems(worktree.path, prefix, remote) : [];
    if (request !== menuRequest) return;
    const actions: SidebarMenuItem[] = [
      {
        name: "New Conversation",
        icon: "new",
        accelerator: nativeMenuAccelerator("newConversation"),
        disabled: sidebar.isLoading || blocked,
        callback: async () => {
          if (remote) chooseRemote(remote);
          else await handleNewSession(worktree.path);
        },
      },
    ];

    if (!change && status?.supported) {
      actions.push({
        name: githubPRActionLabel(status.status),
        icon: "git-branch",
        disabled: blocked,
        callback: () => {
          if (!remote) return handleOpenGithubPullRequest(worktree.path);
          return runRemoteAction(async () => {
            const result = await model?.api.prUrl?.(remote.host.id, worktree.path);
            if (result?.url && /^https?:\/\//i.test(result.url)) rpc.openExternalURL(result.url);
          });
        },
      });
    }

    actions.push(
      { kind: "separator" },
      {
        name: "Copy Workspace Path",
        icon: "copy",
        // The directory does not exist yet while the worktree is being created.
        disabled: worktree.busy === "creating",
        callback: () => rpc.writeToClipboard(worktree.path),
      },
      {
        name: "Copy Branch Name",
        icon: "copy",
        disabled: blocked,
        callback: async () => {
          if (remote) {
            return runRemoteAction(async () => {
              const branch =
                currentBranch ||
                (
                  await model?.api.worktreeStatuses?.(remote.host.id, [worktree.path])
                )?.statuses.find((item) => item.path === worktree.path)?.branch;
              if (branch) rpc.writeToClipboard(branch);
            });
          }
          let branch = currentBranch || github.branchFor(worktree.path);
          if (!branch) {
            await github.refresh(undefined, { force: true });
            branch = github.branchFor(worktree.path);
          }
          if (branch) rpc.writeToClipboard(branch);
        },
      },
      { kind: "separator" },
      {
        name: sidebarInlineRenameLabel("Branch"),
        icon: "pencil",
        disabled: !canRename,
        callback: () => {
          if (currentBranch) beginBranchRename(worktree.path, currentBranch, prefix, remote);
        },
      },
      { kind: "submenu", name: "Switch Branch", disabled: !canSwitch, items: branches },
      { kind: "separator" },
      {
        name: sidebarOpensViewLabel("Delete Workspace"),
        icon: "trash",
        disabled: !canDelete,
        callback: () => {
          requestDeleteWorktree(worktree, remote);
        },
      },
    );

    openContextMenu(event, actions);
  }

  type RemoteMutation = Parameters<FederatedWorkspaces["withHost"]>[1];

  function mutateRemote(host: WorkspaceHost, change: RemoteMutation) {
    const model = federation?.model;
    return runRemoteAction(async () => {
      if (!model || host.id === LOCAL_WORKSPACE_HOST) throw new Error("Remote host unavailable.");
      await model.withHost(host.id, async (core) => {
        if (core.host.hostId !== host.id) throw new Error("Remote host mismatch.");
        try {
          await change(core);
        } finally {
          await model.refreshCatalog(host.id, { force: true });
        }
      });
    });
  }

  function leaveRemoteIfSelected(host: WorkspaceHost, ids: string[]) {
    const active = federation?.activeRemote;
    if (active?.hostId === host.id && ids.includes(active.conversationId)) onShowChat();
  }

  function archiveRemote(
    host: WorkspaceHost,
    session: ACPConversationSummary,
    event?: MouseEvent,
    immediate = false,
  ) {
    event?.preventDefault();
    event?.stopPropagation();
    const key = remoteConversationKey(host.id, session.id);
    if (!host.online || exitingRemote.has(key)) return;
    const visible = remoteItems
      .filter((item) => item.remote.host.id === host.id)
      .map((item) => item.session);
    const children = collectSubAgentDescendants(visible, session.id);
    const keys = [key, ...children.map((child) => remoteConversationKey(host.id, child.id))];
    for (const id of keys) exitingRemote.add(id);
    const toastId = conversationArchiveToastId(key);
    function cancel() {
      conversationArchiveCountdown.cancel(key);
      sidebarToasts.dismiss(toastId);
      for (const id of keys) exitingRemote.delete(id);
    }
    function archive() {
      sidebarToasts.dismiss(toastId);
      void mutateRemote(host, async (core) => {
        const ids = await core.acpConversationRepo.archiveSession(
          session.workspacePath || session.cwd,
          session.sessionId,
          session.agentServer,
          session.id,
        );
        leaveRemoteIfSelected(host, ids);
      }).finally(cancel);
    }
    if (immediate) return archive();
    sidebarToasts.addProgressToast(
      toastId,
      children.length
        ? `Archiving ${children.length + 1} conversations...`
        : "Archiving conversation...",
      { kind: "countdown", durationMs: UNDO_COUNTDOWN_SECONDS * 1000 },
      { label: "Cancel", onClick: cancel },
    );
    conversationArchiveCountdown.start(key, archive);
  }

  function openSessionContextMenu(
    session: ACPConversationSummary,
    event: MouseEvent,
    host?: WorkspaceHost,
  ) {
    const canDelete = host ? host.online : !session.sessionId || sidebar.canDeleteSession(session);
    openContextMenu(event, [
      {
        name: sidebarInlineRenameLabel("Conversation"),
        icon: "pencil",
        disabled: host && !host.online,
        callback: () => {
          sidebar.beginRename(
            { kind: "conversation", id: session.id, hostId: host?.id },
            async (name) => {
              if (host)
                return mutateRemote(host, async (core) => {
                  await core.acpConversationRepo.renameConversation(session.id, name);
                });
              await conversations.renameConversation(session.id, name);
            },
          );
        },
      },
      ...(host
        ? []
        : [
            acpLogCaptureMenuAction(
              acpConnectionPool?.debug?.capture,
              {
                agentServer: getSessionAgentServer(session),
                conversationId: session.id,
                sessionId: session.sessionId,
              },
              (target) => (acpLogCaptureTarget = target),
            ),
          ]),
      { kind: "separator" },
      {
        name: "Copy Session ID",
        icon: "copy",
        disabled: !session.sessionId,
        callback: () => {
          if (session.sessionId) rpc.writeToClipboard(session.sessionId);
        },
      },
      { kind: "separator" },
      {
        name: "Archive Conversation",
        icon: "archive",
        disabled: host && !host.online,
        callback: () =>
          host ? archiveRemote(host, session, event) : handleArchiveSession(session, event),
      },
      {
        name: sidebarOpensViewLabel("Delete Conversation"),
        icon: "trash",
        disabled: !canDelete,
        callback: () => {
          deleteConversationTarget = {
            host,
            session,
            name: session.title || "Untitled Conversation",
          };
        },
      },
    ]);
  }

  function openConversationSearch(initialQuery = "") {
    conversationSearchInitialQuery = initialQuery;
    conversationSearchOpenToken += 1;
    conversationSearchOpen = true;
  }

  function showSettingsSection(section: DesktopSettingsNavSection) {
    switch (section) {
      case "preferences":
        onShowSettings();
        break;
      case "project-settings":
        onShowProjectSettings();
        break;
      case "shortcuts":
        onShowShortcuts?.();
        break;
      case "voice":
        onShowVoice?.();
        break;
      case "connectors":
        onShowConnectors?.();
        break;
      case "github":
        onShowGithub?.();
        break;
      case "agents":
        onShowAgents?.();
        break;
      case "archived":
        onShowArchived?.();
        break;
      case "remote":
        onShowRemote?.();
        break;
    }
  }

  function setCollapsed(nextCollapsed: boolean) {
    onCollapsedChange(nextCollapsed);
  }

  function handleResizeKeydown(event: KeyboardEvent) {
    if (!onWidthChange) return;

    if (event.key === "ArrowLeft") {
      onWidthChange(width - 16);
    } else if (event.key === "ArrowRight") {
      onWidthChange(width + 16);
    } else if (event.key === "Home") {
      onWidthChange(minWidth);
    } else if (event.key === "End") {
      onWidthChange(maxWidth);
    } else {
      return;
    }

    event.preventDefault();
  }
</script>

{#snippet remoteRow(workspace: HostedWorkspace)}
  {#if federation}
    {@const { project, host } = workspace}
    <div role="group" aria-label={`${host.name} · ${project.path}`}>
      <WorkspaceRow
        worktree={project}
        {host}
        model={federation.model}
        active={workspace.key === activeWorkspaceKey}
        shortcutHint={sidebarShortcutHint(workspace.key)}
        onOpenWorkspace={() => openRemoteWorkspace(workspace)}
        onNewConversation={() => chooseRemote(workspace)}
        oncontextmenu={(event) => openWorktreeContextMenu(project, event, workspace)}
        onRemoveWorktree={() => handleRemoveWorktree(project.path, workspace)}
        conversations={remoteConversationProps(remoteWorkspaceGroups.get(workspace.key)!)}
      />
    </div>
  {/if}
{/snippet}

{#snippet checkout(
  project: ACPNavProject,
  nestedCheckout: boolean,
  remotes: HostedWorkspace[] = [],
  remote?: HostedWorkspace,
)}
  <DesktopProjectSection
    {project}
    host={remote?.host}
    canCreateRemoteWorktree={!!federation?.createWorktree}
    {activeWorkspaceKey}
    projectSessions={remote ? [] : sessionsFor(project.path)}
    workspaces={workspacesFor(project, remotes, remote)}
    {workspacePreviewTitle}
    {searchQuery}
    sessionVisibleLimit={SESSION_VISIBLE_LIMIT}
    projectContentVisible={remote ? remoteVisible(remote) : shouldShowProjectContent(project)}
    projectCollapsed={remote ? !remoteVisible(remote) : isProjectCollapsed(project)}
    projectSessionsExpanded={searchQuery.trim() !== "" || isSessionGroupExpanded(project.path)}
    {sessionsFor}
    {isSessionGroupExpanded}
    onToggleProjectCollapsed={remote
      ? () => setRemoteCollapsed(remote, remoteVisible(remote))
      : toggleProjectCollapsed}
    onToggleSessionsExpanded={toggleSessionsExpanded}
    worktreeHosts={federation?.model.catalogs}
    onAddHost={federation?.onAddHost}
    onAddWorktree={(root, hostId) => addWorktreeOnHost(root, hostId, remote)}
    onNewConversation={remote ? () => chooseRemote(remote) : handleNewSession}
    remoteWorkspace={remoteRow}
    isWorkspaceExiting={(row) =>
      row.remote ? exitingRemoteWorktrees.has(row.key) : exitingWorktreePaths.has(row.project.path)}
    {nestedCheckout}
    onOpenWorkspace={openLocalWorkspace}
    onRemoveWorktree={handleRemoveWorktree}
    onArchiveSession={handleArchiveSession}
    onArchiveSessionNow={handleArchiveSessionNow}
    onProjectContextMenu={(project, event) => openProjectContextMenu(project, event, remote)}
    onWorktreeContextMenu={openWorktreeContextMenu}
    onSessionContextMenu={openSessionContextMenu}
    {isSessionExiting}
    {rowExitAnimating}
    workspaceShortcutHint={sidebarShortcutHint}
    onReorderWorktrees={handleReorderWorktrees}
    onWorktreeDragActiveChange={(active) => (worktreeDragActive = active)}
  />
{/snippet}

<svelte:window
  onkeydowncapture={handleWindowKeyDown}
  onkeyupcapture={handleWindowKeyUp}
  onblur={hideConversationShortcutHints}
  onfocus={hideConversationShortcutHints}
  onpointerdowncapture={handleWindowPointerEvent}
  onpointermove={handleWindowPointerEvent}
/>
<svelte:document onvisibilitychange={handleDocumentVisibilityChange} />

<DesktopConversationSearch
  bind:open={conversationSearchOpen}
  initialQuery={conversationSearchInitialQuery}
  openToken={conversationSearchOpenToken}
  shortcutHintsVisible={conversationShortcutHintsVisible}
  sessions={navSessions}
  {remoteItems}
  {remoteArchive}
  projects={navProjects}
  excludedConversationIds={[...exitingConversationIds]}
  {activeConversationId}
  fileHost={federation?.fileHostId
    ? (federation.model.runtimes.get(federation.fileHostId)?.host ?? null)
    : undefined}
  activeWorkspaceCwd={federation?.fileHostId
    ? federation.fileCwd
    : activeSessionWorkspaceCwd(activeSession)}
  {newTabAvailability}
/>

<DesktopSidebarChrome
  {collapsed}
  {width}
  {minWidth}
  {maxWidth}
  {resizing}
  {showCollapsedActions}
  {collapseDisabled}
  ariaLabel="ACP conversations"
  toggleTitle={sidebarToggleTitle()}
  toggleShortcutHint={conversationShortcutHintsVisible
    ? (shortcutHint("toggleLeftPanel") ?? undefined)
    : undefined}
  onCollapsedChange={setCollapsed}
  {onResizeStart}
  onResizeKeydown={handleResizeKeydown}
  children={sidebarContent}
/>

{#snippet sidebarContent(updateControls: Snippet<[boolean]>)}
  <DesktopSidebarViewSlider view={sidebarView}>
    {#snippet main()}
      <div
        class="desktop-sidebar-header flex h-12 shrink-0 items-center gap-1 border-b border-transparent pr-2"
        data-tauri-drag-region="deep"
      >
        {#if activeWorkspaceLabel}
          <div
            class={[
              "flex h-[22px] min-w-0 items-center rounded-[7px] text-[13px]/[16px]",
              activeWorkspaceColor ? "px-2 font-normal text-white" : "text-psx-foreground-primary",
            ]}
            style:background-color={activeWorkspaceColor}
            title={activeWorkspaceLabel}
          >
            <span class="min-w-0 truncate">{activeWorkspaceLabel}</span>
          </div>
        {/if}
      </div>

      <div class="flex shrink-0 flex-col gap-0.5 pb-2 pl-1.5 pt-0.5">
        <SidebarNavButton
          icon="new"
          label="New conversation"
          selected={newConversationSelected}
          title={withShortcut("New conversation", "newConversation")}
          shortcutHint={conversationShortcutHintsVisible
            ? (shortcutHint("newConversation") ?? undefined)
            : undefined}
          disabled={isLoading}
          onclick={() => {
            void handleNewSession();
          }}
        />

        {#if onShowHosts}
          <SidebarNavButton
            icon="globe"
            systemSymbol="globe"
            label="Hosts"
            selected={currentView === "hosts"}
            onclick={() => onShowHosts()}
          />
        {/if}

        {#if connectedRemoteDevices > 0}
          <SidebarNavButton
            icon="remote-access"
            statusDot="connected"
            label={connectedRemoteDevices === 1
              ? "1 device connected"
              : `${connectedRemoteDevices} devices connected`}
            title="Open Remote Access Settings"
            selected={currentView === "remote"}
            onclick={() => onShowRemote?.()}
          />
        {/if}

        <SidebarNavButton
          icon="mcp"
          label="Connectors"
          selected={currentView === "connectors"}
          onclick={() => onShowConnectors?.()}
        />

        <SidebarNavButton
          icon="search"
          label="Search"
          title={withShortcut("Search conversations", "searchConversations")}
          shortcutHint={conversationShortcutHintsVisible
            ? (shortcutHint("searchConversations") ?? undefined)
            : undefined}
          selected={conversationSearchOpen}
          onclick={() => openConversationSearch()}
        />
      </div>

      <div
        class="desktop-sidebar-scroll-frame min-h-0 flex-1"
        style:--sidebar-pinned-height={`${pinnedHeaderHeight}px`}
        data-pinned={pinnedHeaderHeight > 0}
        data-overflow-top={hasSidebarTopOverflow}
        data-overflow-bottom={hasSidebarBottomOverflow}
      >
        <div
          use:observeSidebarOverflow
          bind:this={sidebarScrollElement}
          class="desktop-sidebar-scroll h-full overflow-y-auto pb-1.5 pl-1.5"
          data-reordering={sidebarSectionReorderMotion.active || projectReorderMotion.active}
          data-overflow-bottom={hasSidebarBottomOverflow}
        >
          <div
            class="pt-1"
            use:reorderable={{
              handleSelector: "[data-sidebar-section-reorder-handle]",
              itemSelector: "[data-sidebar-section-reorder-item]",
              getScrollContainer: () => sidebarScrollElement ?? null,
              onReorder: handleReorderSidebarSections,
              onDragStart: (index) => sidebarSectionReorderMotion.handleDragStart(index),
              onDragMove: (detail) => sidebarSectionReorderMotion.handleDragMove(detail),
              onDragEnd: () => sidebarSectionReorderMotion.handleDragEnd(),
              onTargetChange: (target) => sidebarSectionReorderMotion.handleTargetChange(target),
            }}
          >
            {#each sidebarSectionOrder as section (section)}
              {@const sectionMotionStyle = sidebarSectionReorderMotion.contentStyle(section)}
              <div data-sidebar-section-reorder-item class="relative mb-2 last:mb-0">
                <ReorderMotionItem
                  active={sidebarSectionReorderMotion.active}
                  source={sidebarSectionReorderMotion.isSource(section)}
                  style={section === "chats" ? sectionMotionStyle : undefined}
                  motion="section"
                >
                  {#if section === "chats"}
                    <div
                      data-sidebar-section-header
                      class="group/section flex h-[var(--sidebar-section-height)] items-center gap-1 px-1 pr-1 pt-0.5"
                    >
                      <button
                        type="button"
                        data-sidebar-section-reorder-handle
                        class="text-psx-foreground-tertiary hover:text-psx-foreground-primary outline-hidden focus-visible:outline-psx-focus flex min-w-0 flex-1 cursor-grab items-center gap-1 rounded-[6px] px-1 py-0.5 text-left transition-colors duration-200 focus-visible:outline-2 active:cursor-grabbing"
                        aria-label={sidebarSectionToggleLabel(
                          "chats",
                          chatsSectionCollapsed,
                          activeConversationSection,
                        )}
                        aria-expanded={chatsSectionContentVisible}
                        onclick={toggleChatsSectionCollapsed}
                        oncontextmenu={suppressContextMenu}
                      >
                        <span class="text-[12px] font-medium">Chats</span>
                        <span
                          class={[
                            "inline-flex size-3.5 shrink-0 items-center justify-center transition-transform",
                            chatsSectionCollapsed ? "-rotate-90" : "",
                          ]}
                          aria-hidden="true"
                        >
                          <Icon name="chevron" size={12} />
                        </span>
                      </button>
                      {#if federation?.model.catalogs.length && federation.onAddHost}
                        <HostPicker
                          catalogs={federation.model.catalogs}
                          value={LOCAL_WORKSPACE_HOST}
                          label="New chat"
                          actionButton={{
                            icon: "new",
                            title: "New chat",
                            class:
                              "text-psx-icon outline-hidden hover:bg-psx-menu-hover-background focus-visible:outline-psx-focus ml-auto flex size-5 shrink-0 cursor-default items-center justify-center rounded-[6px] focus-visible:outline-2 disabled:opacity-50",
                          }}
                          disabled={isLoading || !onNewChat}
                          onAddHost={federation.onAddHost}
                          onchange={startChat}
                        />
                      {:else}
                        <SidebarIconButton
                          icon="new"
                          label="New chat"
                          size={13}
                          buttonSize="size-5"
                          class="ml-auto"
                          disabled={isLoading || !onNewChat}
                          onclick={() => startChat(LOCAL_WORKSPACE_HOST)}
                        />
                      {/if}
                    </div>

                    <div
                      role="group"
                      aria-label="Chats"
                      class={[
                        "grid transition-[grid-template-rows] duration-200 ease-out",
                        chatsSectionContentVisible ? "grid-rows-[1fr]" : "grid-rows-[0fr]",
                      ]}
                      inert={!chatsSectionContentVisible}
                      aria-hidden={!chatsSectionContentVisible}
                    >
                      <div class="min-h-0 overflow-hidden">
                        {#if chatSessions.length === 0 && !searching && conversations.refreshState.status === "success"}
                          <SidebarEmptyState {rowExitAnimating}>
                            <div class="pb-1 pl-1 pt-0.5">
                              <div
                                class="text-psx-foreground-tertiary flex min-w-0 select-none items-center py-1.5 pl-7 pr-2 text-[13px]/[16px]"
                              >
                                No chats
                              </div>
                            </div>
                          </SidebarEmptyState>
                        {:else if chatSessions.length > 0}
                          <div class="pb-1 pl-1 pt-0.5">
                            <ConversationGroup
                              remoteRows={remoteChatRows}
                              sessions={chatSessions}
                              workspacePath={CHATS_GROUP_KEY}
                              {searchQuery}
                              expanded={chatsExpanded}
                              visibleLimit={SESSION_VISIBLE_LIMIT}
                              rowIconSlotSize={16}
                              rowLeadingPaddingClass="pl-1"
                              desktop
                              onToggleExpanded={toggleSessionsExpanded}
                              onArchiveSession={handleArchiveSession}
                              onArchiveSessionNow={handleArchiveSessionNow}
                              onSessionContextMenu={openSessionContextMenu}
                              {isSessionExiting}
                              sessionShortcutHint={sidebarShortcutHint}
                            />
                          </div>
                        {/if}
                      </div>
                    </div>
                  {:else}
                    <div data-sidebar-section-header data-sidebar-section-motion-piece>
                      <ReorderMotionItem
                        active={sidebarSectionReorderMotion.active}
                        source={false}
                        style={sectionMotionStyle}
                        motion="section"
                      >
                        <div
                          class="group/section flex h-[var(--sidebar-section-height)] items-center gap-1 px-1 pr-1 pt-0.5"
                        >
                          <button
                            type="button"
                            data-sidebar-section-reorder-handle
                            class="text-psx-foreground-tertiary hover:text-psx-foreground-primary outline-hidden focus-visible:outline-psx-focus flex min-w-0 flex-1 cursor-grab items-center gap-1 rounded-[6px] px-1 py-0.5 text-left transition-colors duration-200 focus-visible:outline-2 active:cursor-grabbing"
                            aria-label={sidebarSectionToggleLabel(
                              "projects",
                              projectsSectionCollapsed,
                              activeConversationSection,
                            )}
                            aria-expanded={projectsSectionContentVisible}
                            onclick={toggleProjectsSectionCollapsed}
                            oncontextmenu={suppressContextMenu}
                          >
                            <span class="text-[12px] font-medium">Projects</span>
                            <span
                              class={[
                                "inline-flex size-3.5 shrink-0 items-center justify-center transition-transform",
                                projectsSectionCollapsed ? "-rotate-90" : "",
                              ]}
                              aria-hidden="true"
                            >
                              <Icon name="chevron" size={12} />
                            </span>
                          </button>
                          <SidebarIconButton
                            icon="folder-plus"
                            label="Add project"
                            title={withShortcut("Add project", "newProject")}
                            size={13}
                            buttonSize="size-5"
                            class="ml-auto"
                            disabled={addingProject}
                            onclick={handleAddProject}
                          />
                        </div>
                      </ReorderMotionItem>
                    </div>

                    <div
                      role="group"
                      aria-label="Projects"
                      class={[
                        "grid transition-[grid-template-rows] duration-200 ease-out",
                        projectsSectionContentVisible ? "grid-rows-[1fr]" : "grid-rows-[0fr]",
                      ]}
                      inert={!projectsSectionContentVisible}
                      aria-hidden={!projectsSectionContentVisible}
                    >
                      <div
                        class={[
                          "min-h-0",
                          sidebarSectionReorderMotion.active
                            ? "overflow-visible"
                            : "overflow-y-clip",
                        ]}
                      >
                        {#if projects.refreshState.status === "failure"}
                          <div data-sidebar-section-motion-piece>
                            <ReorderMotionItem
                              active={sidebarSectionReorderMotion.active}
                              source={false}
                              style={sectionMotionStyle}
                              motion="section"
                            >
                              <div
                                class="text-psx-foreground-secondary px-2 py-4 text-center text-[13px]/[16px]"
                              >
                                {formatError(projects.refreshState.error, {
                                  prefix: "Failed to load projects",
                                })}
                              </div>
                            </ReorderMotionItem>
                          </div>
                        {:else}
                          {#if rootProjects.length === 0 && !federation?.projects.length && !isLoading}
                            <div data-sidebar-section-motion-piece>
                              <ReorderMotionItem
                                active={sidebarSectionReorderMotion.active}
                                source={false}
                                style={sectionMotionStyle}
                                motion="section"
                              >
                                <div class="px-2 py-2">
                                  <button
                                    type="button"
                                    aria-label="Open Project"
                                    class="sidebar-project-dropzone border-psx-foreground-tertiary/30 text-psx-foreground-secondary/75 outline-hidden hover:border-psx-foreground-tertiary/50 hover:bg-psx-foreground-tertiary/5 focus-visible:border-psx-input-border focus-visible:bg-psx-editor-background/60 focus-visible:outline-psx-focus flex w-full flex-col items-center justify-center gap-1 rounded-[10px] border border-dashed px-4 py-4 text-sm transition-[transform,border-color,background-color] duration-200 focus-visible:outline-2 disabled:cursor-not-allowed disabled:opacity-60"
                                    disabled={addingProject}
                                    onclick={handleAddProject}
                                  >
                                    <span
                                      class="folder-glyph t-icon-swap h-6 w-6"
                                      aria-hidden="true"
                                    >
                                      <span class="t-icon" data-icon="folder">
                                        <Icon
                                          name="folder"
                                          size={20}
                                          weight={0.85}
                                          class="folder-icon text-current"
                                        />
                                      </span>
                                      <span class="t-icon" data-icon="folder-plus">
                                        <Icon
                                          name="folder-plus"
                                          size={20}
                                          weight={0.85}
                                          class="folder-icon text-current"
                                        />
                                      </span>
                                    </span>
                                    <span class="text-sm">
                                      {addingProject ? "Fetching..." : "Add a Project"}
                                    </span>
                                  </button>
                                </div>
                              </ReorderMotionItem>
                            </div>
                          {/if}

                          <div
                            use:reorderable={{
                              handleSelector: "[data-reorderable-handle]",
                              getScrollContainer: () => sidebarScrollElement ?? null,
                              onReorder: handleReorderProjects,
                              onDragStart: (index) => projectReorderMotion.handleDragStart(index),
                              onDragMove: (detail) => projectReorderMotion.handleDragMove(detail),
                              onDragEnd: () => projectReorderMotion.handleDragEnd(),
                              onTargetChange: (target) =>
                                projectReorderMotion.handleTargetChange(target),
                            }}
                          >
                            {#each projectRows as row (row.key)}
                              {@const { project, roots, group: federatedProject, remoteRoot } = row}
                              {@const remoteWorkspaces = federatedProject
                                ? visibleRemoteWorkspacesFor(federatedProject)
                                : []}
                              <div
                                data-reorderable-item
                                aria-label={projectDisplayName(project)}
                                class="relative mb-1 last:mb-0"
                              >
                                <ReorderMotionItem
                                  active={projectReorderMotion.active}
                                  source={projectReorderMotion.isSource(row)}
                                  style={projectReorderMotion.contentStyle(row)}
                                >
                                  <div data-sidebar-section-motion-piece>
                                    <ReorderMotionItem
                                      active={sidebarSectionReorderMotion.active}
                                      source={false}
                                      style={sectionMotionStyle}
                                      motion="section"
                                    >
                                      {#if remoteRoot}
                                        {@render checkout(
                                          project,
                                          false,
                                          remoteWorkspaces,
                                          remoteRoot,
                                        )}
                                      {:else if roots.length === 1}
                                        {@render checkout(project, false, remoteWorkspaces)}
                                      {:else}
                                        <section
                                          role="group"
                                          aria-label={`Linked project ${projectDisplayName(project)}`}
                                        >
                                          <div
                                            role="presentation"
                                            data-reorderable-handle
                                            data-sidebar-project-header
                                            oncontextmenu={(event) =>
                                              federatedProject &&
                                              openProjectLinkMenu(federatedProject, event)}
                                            class="flex min-w-0 cursor-grab items-center gap-2 px-2 py-1 text-[13px]/[16px] active:cursor-grabbing"
                                          >
                                            <span
                                              class="text-psx-foreground-secondary flex size-4 shrink-0 items-center justify-center"
                                            >
                                              <ProjectIcon dataUrl={project.icon?.dataUrl} />
                                            </span>
                                            <span class="truncate"
                                              >{projectDisplayName(project)}</span
                                            >
                                          </div>
                                          {#each roots as root (root.path)}
                                            {@render checkout(root, true)}
                                          {/each}
                                          {#if remoteWorkspaces.length}
                                            <WorkspaceList
                                              workspaces={workspacesFor(
                                                undefined,
                                                remoteWorkspaces,
                                              )}
                                              previewTitle={workspacePreviewTitle}
                                              onReorderWorktrees={handleReorderWorktrees}
                                              onWorktreeDragActiveChange={(active) =>
                                                (worktreeDragActive = active)}
                                              isExiting={(row) =>
                                                exitingRemoteWorktrees.has(row.key)}
                                            >
                                              {#snippet children(row)}
                                                {#if row.remote}{@render remoteRow(row.remote)}{/if}
                                              {/snippet}
                                            </WorkspaceList>
                                          {/if}
                                        </section>
                                      {/if}
                                    </ReorderMotionItem>
                                  </div>
                                </ReorderMotionItem>
                              </div>
                            {/each}
                          </div>

                          {#if searchQuery && conversations.sessions.length > 0 && !hasSearchResults() && !rowExitAnimating}
                            <div data-sidebar-section-motion-piece>
                              <ReorderMotionItem
                                active={sidebarSectionReorderMotion.active}
                                source={false}
                                style={sectionMotionStyle}
                                motion="section"
                              >
                                <div
                                  class="text-psx-foreground-secondary px-2 py-4 text-center text-[13px]/[16px]"
                                >
                                  No conversations found
                                </div>
                              </ReorderMotionItem>
                            </div>
                          {/if}
                        {/if}
                      </div>
                    </div>
                  {/if}
                </ReorderMotionItem>
              </div>
            {/each}
          </div>
        </div>
      </div>

      {#if sidebarSectionReorderMotion.preview}
        {@const preview = sidebarSectionReorderMotion.preview}
        <ReorderDragPreview style={sidebarSectionReorderMotion.previewStyle()}>
          <span class="min-w-0 truncate">{sidebarSectionLabel(preview.item)}</span>
        </ReorderDragPreview>
      {/if}

      {#if projectReorderMotion.preview}
        {@const preview = projectReorderMotion.preview}
        <ReorderDragPreview style={projectReorderMotion.previewStyle()}>
          <span
            class="text-psx-foreground-secondary inline-flex size-4 shrink-0 items-center justify-center"
          >
            <ProjectIcon
              dataUrl={preview.item.project.icon?.dataUrl}
              expanded={!preview.item.project.collapsed}
            />
          </span>
          <span class="min-w-0 truncate">{projectDisplayName(preview.item.project)}</span>
        </ReorderDragPreview>
      {/if}

      <!-- Both views mount SidebarToasts; the instances render one shared
           list (sidebarToastsState) so a toast stays visible across the
           view slide instead of living in a single view that the slider can
           translate off-screen. -->
      <SidebarToasts class="flex shrink-0 flex-col px-1.5 pb-1" />

      <div class="flex shrink-0 flex-col items-start gap-1 p-1.5">
        {#if !settingsViewActive}
          <div class="empty:hidden">
            {@render updateControls(false)}
          </div>
        {/if}
        <SidebarNavButton
          icon="gear"
          label="Settings"
          ariaLabel="Settings"
          onclick={onShowSettings}
        />
      </div>
    {/snippet}

    {#snippet settings()}
      {#if settingsViewActive}
        <nav
          class="flex shrink-0 flex-col gap-0.5 pb-1.5 pl-1.5 pt-12"
          aria-label="Settings sections"
          data-tauri-drag-region="deep"
        >
          <SidebarNavButton icon="arrow-left" label="Back" onclick={onShowChat} />
          <span class="desktop-sidebar-divider my-0.5 -ml-1.5 block w-[calc(100%+0.375rem)]"></span>
          {#each settingsSections as section (section)}
            {@const item = SETTINGS_NAV_ITEMS[section]}
            <SidebarNavButton
              icon={item.icon}
              badge={item.badge}
              label={item.label}
              pill={section === "agents" && hasAgentUpdate ? "Update" : item.pill}
              pillAppearance={section === "agents" && hasAgentUpdate ? "vibrant" : "default"}
              selected={currentView === section ||
                (section === "preferences" && currentView === "settings")}
              onclick={() => showSettingsSection(section)}
            />
          {/each}
        </nav>
        <div class="mt-auto flex shrink-0 flex-col">
          <SidebarToasts class="flex shrink-0 flex-col px-1.5 pb-1" />
          <div class="self-start p-1.5 empty:hidden">
            {@render updateControls(false)}
          </div>
        </div>
      {/if}
    {/snippet}
  </DesktopSidebarViewSlider>
{/snippet}

<ConversationPreview model={federation?.model} />

{#if acpLogCaptureTarget}
  <ACPLogCaptureConfirmation
    target={acpLogCaptureTarget}
    onClose={() => (acpLogCaptureTarget = null)}
  />
{/if}

{#if linkGroup && federation}
  <ProjectLinkDialog
    group={linkGroup}
    model={federation.model}
    onClose={() => (linkGroupKey = undefined)}
  />
{/if}

{#if removeProjectTarget}
  <ConfirmationDialog
    destructive
    title="Delete project?"
    description={`Delete ${removeProjectTarget.name}${removeProjectTarget.remote ? " on " + removeProjectTarget.remote.host.name : ""} from Amber. Existing files on disk will not be deleted.`}
    confirmLabel="Delete Project"
    onCancel={() => (removeProjectTarget = null)}
    onConfirm={async () => {
      const target = removeProjectTarget;
      if (!target) return;
      if (target.remote) {
        await mutateRemote(target.remote.host, async (core) => {
          await removeProjectFromApp(
            {
              projects: core.acpProjectRepo,
              worktrees: core.acpWorktreeRepo,
              conversations: core.acpConversationRepo,
            },
            target.path,
          );
        });
      } else await handleRemoveProject(target.path);
      removeProjectTarget = null;
    }}
  />
{/if}

{#if deleteWorktreeTarget}
  <ConfirmationDialog
    destructive
    title="Delete workspace?"
    description={`Delete ${deleteWorktreeTarget.name}${deleteWorktreeTarget.remote ? " on " + deleteWorktreeTarget.remote.host.name : ""}. This removes the workspace from disk and cannot be undone.`}
    confirmLabel="Delete Workspace"
    onCancel={() => (deleteWorktreeTarget = null)}
    onConfirm={() => {
      const target = deleteWorktreeTarget;
      if (!target) return;
      handleRemoveWorktree(target.path, target.remote);
      deleteWorktreeTarget = null;
    }}
  />
{/if}

{#if deleteConversationTarget}
  <ConfirmationDialog
    destructive
    title="Delete Conversation?"
    description={deleteConversationTarget.host
      ? `Delete ${deleteConversationTarget.name} on ${deleteConversationTarget.host.name}. This cannot be undone.`
      : isACPChatConversation(deleteConversationTarget.session)
        ? "This removes the conversation and any associated files and cannot be undone."
        : "This removes the conversation and cannot be undone."}
    confirmLabel="Delete Conversation"
    onCancel={() => (deleteConversationTarget = null)}
    onConfirm={async () => {
      const target = deleteConversationTarget;
      if (!target) return;
      const { host, session } = target;
      if (host) {
        await mutateRemote(host, async ({ acpConversationRepo: repo }) => {
          await repo.deleteConversation(session.id, session.sessionId, session.agentServer);
          if (repo.deleteState.status === "failure") throw repo.deleteState.error;
          leaveRemoteIfSelected(host, [session.id]);
        });
      } else await handleDeleteSession(session);
      deleteConversationTarget = null;
    }}
  />
{/if}

<style lang="postcss">
  @reference "#tailwind.css";

  .desktop-sidebar-header {
    box-sizing: border-box;
    align-items: flex-start;
    padding-left: calc(var(--desktop-window-controls-space, 88px) + 22px + 8px);
    padding-top: var(--desktop-title-bar-control-top, 12px);
  }

  :global(body.desktop-window-fullscreen) .desktop-sidebar-header {
    padding-left: calc(0.375rem + var(--desktop-fullscreen-sidebar-icon-offset, 5px) + 22px + 8px);
  }

  .sidebar-project-dropzone:active {
    transform: translateY(1px);
  }

  .desktop-sidebar-scroll {
    /* Offset the native thumb within the clipped sidebar without moving the rows. */
    --scrollbar-offset: 1px;
    margin-inline-end: calc(-1 * var(--scrollbar-offset));
    padding-inline-end: calc(var(--sidebar-content-end) + var(--scrollbar-offset));
    --sidebar-section-height: 1.5rem;
    scroll-padding-top: calc(var(--sidebar-section-height) + 2rem);
    --desktop-sidebar-overflow-mask-bottom: #000;

    -webkit-mask-image: linear-gradient(
      to bottom,
      #000 calc(100% - var(--desktop-sidebar-overflow-fade-height)),
      var(--desktop-sidebar-overflow-mask-bottom) 100%
    );
    mask-image: linear-gradient(
      to bottom,
      #000 calc(100% - var(--desktop-sidebar-overflow-fade-height)),
      var(--desktop-sidebar-overflow-mask-bottom) 100%
    );
    -webkit-mask-mode: alpha;
    mask-mode: alpha;
  }

  /* Paint the entire pinned stack through both gutters. */
  .desktop-sidebar-scroll-frame {
    --desktop-sidebar-overflow-fade-height: 20px;
    --sidebar-header-fade: linear-gradient(to bottom, var(--psx-panel), transparent);
    position: relative;
    margin-inline: calc(-1 * var(--sidebar-content-start)) calc(-1 * var(--sidebar-content-end));
    padding-inline-start: var(--sidebar-content-start);
  }

  .desktop-sidebar-scroll-frame[data-pinned="true"] {
    /* Paint the fade behind the scrollbar and in the outer gutters. */
    background:
      linear-gradient(var(--psx-panel) 0 0) top / 100% var(--sidebar-pinned-height) no-repeat,
      var(--sidebar-header-fade) left 0 top var(--sidebar-pinned-height) /
        var(--sidebar-content-start) var(--desktop-sidebar-overflow-fade-height) no-repeat,
      var(--sidebar-header-fade) right 0 top var(--sidebar-pinned-height) /
        var(--sidebar-content-end) var(--desktop-sidebar-overflow-fade-height) no-repeat;
  }

  .desktop-sidebar-scroll-frame::before,
  .desktop-sidebar-scroll-frame::after {
    position: absolute;
    right: 0;
    left: 0;
    z-index: 1;
    content: "";
    opacity: 0;
    pointer-events: none;
  }

  .desktop-sidebar-scroll-frame::before,
  .desktop-sidebar-scroll-frame::after,
  .desktop-sidebar-divider {
    height: var(--psx-hairline, 1px);
    background: color-mix(in srgb, var(--psx-border) 64%, transparent);
  }

  .desktop-sidebar-scroll-frame::before {
    top: 0;
  }

  .desktop-sidebar-scroll-frame::after {
    bottom: 0;
  }

  .desktop-sidebar-scroll-frame[data-overflow-top="true"]::before,
  .desktop-sidebar-scroll-frame[data-overflow-bottom="true"]::after {
    opacity: 1;
  }

  /* Each sticky title is bounded by its own section or project. Let the
     reorder animation position the whole group during a drag. */
  .desktop-sidebar-scroll:not([data-reordering="true"]) [data-sidebar-section-header] {
    --sidebar-pin-top: 0px;
    position: sticky;
    top: var(--sidebar-pin-top);
    z-index: 30;
  }

  .desktop-sidebar-scroll:not([data-reordering="true"]) :global([data-sidebar-project-header]) {
    --sidebar-pin-top: var(--sidebar-section-height);
    position: sticky;
    top: var(--sidebar-pin-top);
    z-index: 20;
  }

  .desktop-sidebar-scroll:not([data-reordering="true"]) :global([data-sidebar-pinned])::before {
    position: absolute;
    inset: 0 0 0 -6px;
    z-index: -1;
    content: "";
    pointer-events: none;
    background: var(--psx-panel);
  }

  /* As the next title pushes this one up, the pinned stack shrinks. Grow
     the fade down from the clipping edge by the distance already hidden. */
  .desktop-sidebar-scroll:not([data-reordering="true"]) :global([data-sidebar-pinned])::after {
    --hidden: max(0px, 100% + var(--sidebar-pin-top) - var(--sidebar-pinned-height));
    content: "";
    position: absolute;
    inset: 0;
    pointer-events: none;
    background: linear-gradient(
      to bottom,
      var(--psx-panel) var(--hidden),
      transparent calc(2 * var(--hidden))
    );
  }

  /* Keep the fade inside the scrollport so the native thumb paints above it. */
  .desktop-sidebar-scroll-frame[data-pinned="true"] .desktop-sidebar-scroll::before {
    content: "";
    display: block;
    position: sticky;
    top: var(--sidebar-pinned-height);
    z-index: 31;
    height: var(--desktop-sidebar-overflow-fade-height);
    margin: 0 0 calc(-1 * var(--desktop-sidebar-overflow-fade-height)) -6px;
    pointer-events: none;
    background: var(--sidebar-header-fade);
  }

  .desktop-sidebar-scroll[data-overflow-bottom="true"] {
    --desktop-sidebar-overflow-mask-bottom: transparent;
  }

  .t-icon-swap {
    --icon-swap-dur: 200ms;
    --icon-swap-blur: 0;
    --icon-swap-start-scale: 0.82;
    --icon-swap-ease: ease-in-out;

    position: relative;
    display: inline-grid;
    place-items: center;
  }

  .t-icon-swap .t-icon {
    grid-area: 1 / 1;
    display: inline-flex;
    transition:
      opacity var(--icon-swap-dur) var(--icon-swap-ease),
      filter var(--icon-swap-dur) var(--icon-swap-ease),
      transform var(--icon-swap-dur) var(--icon-swap-ease);
    will-change: opacity, filter, transform;
  }

  .sidebar-project-dropzone .t-icon-swap .t-icon[data-icon="folder"],
  .sidebar-project-dropzone:not(:disabled):is(:hover, :focus-visible)
    .t-icon-swap
    .t-icon[data-icon="folder-plus"] {
    opacity: 1;
    filter: blur(0);
    transform: scale(1);
  }

  .sidebar-project-dropzone .t-icon-swap .t-icon[data-icon="folder-plus"],
  .sidebar-project-dropzone:not(:disabled):is(:hover, :focus-visible)
    .t-icon-swap
    .t-icon[data-icon="folder"] {
    opacity: 0;
    filter: blur(var(--icon-swap-blur));
    transform: scale(var(--icon-swap-start-scale));
  }

  @media (prefers-reduced-motion: reduce) {
    .t-icon-swap .t-icon {
      transition: none !important;
    }
  }
</style>
