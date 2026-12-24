<script lang="ts">
  import type { ACPConversationSummary } from "../../navTypes";
  import { DEFAULT_AGENT_SERVER } from "../../agentServers";
  import { needsAttention, sliceVisibleSessions } from "./conversationTree";
  import ConversationRowPopover from "./ConversationRowPopover.svelte";
  import { getAcpSidebarController } from "./SidebarController.svelte";

  import SidebarEmptyState from "./SidebarEmptyState.svelte";
  import {
    remoteConversationKey,
    remoteNeedsAttention,
    remoteRowState,
    type RemoteConversationTarget,
  } from "./remoteConversations";

  interface RowOptions {
    remote?: RemoteConversationTarget;
    onArchiveSession?: (session: ACPConversationSummary, event: MouseEvent) => void | Promise<void>;
    onArchiveSessionNow?: (
      session: ACPConversationSummary,
      event: MouseEvent,
    ) => void | Promise<void>;
    onSessionContextMenu?: (session: ACPConversationSummary, event: MouseEvent) => void;
    sessionShortcutHint?: (session: ACPConversationSummary) => string | undefined;
    isSessionExiting?: (session: ACPConversationSummary) => boolean;
  }

  interface Props extends RowOptions {
    workspace?: boolean;
    collapsed?: boolean;
    remoteRows?: WeakMap<ACPConversationSummary, RowOptions>;
    showEmpty?: boolean;
    rowExitAnimating?: boolean;
    sessions: ACPConversationSummary[];
    workspacePath: string;
    searchQuery: string;
    expanded: boolean;
    visibleLimit: number;
    indent?: boolean;
    desktop?: boolean;
    rowIconSlotSize?: number;
    rowLeadingPaddingClass?: string;
    onToggleExpanded: (workspacePath: string) => void;
  }

  let {
    sessions,
    remoteRows,
    workspace = false,
    collapsed = false,
    showEmpty = false,
    rowExitAnimating = false,
    workspacePath,
    searchQuery,
    expanded,
    visibleLimit,
    indent = false,
    desktop = false,
    rowIconSlotSize,
    rowLeadingPaddingClass = "pl-2",
    onToggleExpanded,
    ...defaultRows
  }: Props = $props();

  const sidebar = getAcpSidebarController();

  function rowsFor(session: ACPConversationSummary) {
    return remoteRows?.get(session) ?? defaultRows;
  }

  function rowKey(session: ACPConversationSummary) {
    const host = rowsFor(session).remote?.host;
    return host
      ? remoteConversationKey(host.id, session.id)
      : `${sidebar.getSessionAgentServer(session)}:${session.id}`;
  }

  const visibleSessions = $derived(
    workspace || expanded
      ? sessions
      : sliceVisibleSessions(sessions, visibleLimit, (session) => {
          const { remote } = rowsFor(session);
          return remote
            ? remoteNeedsAttention(session, remote.activeId)
            : needsAttention(sidebar.rowState(session));
        }),
  );
  const hiddenSessionCount = $derived(sessions.length - visibleSessions.length);
  const showMoreVisible = $derived(
    !workspace &&
      searchQuery.trim() === "" &&
      (expanded ? sessions.length > visibleLimit : hiddenSessionCount > 0),
  );

  function desktopAgentIconSize(agentServer: string): number {
    return agentServer === DEFAULT_AGENT_SERVER ? 14 : 13;
  }
</script>

{#snippet sessionRow(session: ACPConversationSummary)}
  {@const {
    remote,
    sessionShortcutHint,
    isSessionExiting,
    onArchiveSession,
    onArchiveSessionNow,
    onSessionContextMenu,
  } = rowsFor(session)}
  {@const row = remote
    ? {
        ...remoteRowState(session, remote.activeId),
        agentServer: session.agentServer,
        agentName: sidebar.getAgentName(session.agentServer),
        iconUrl: sidebar.getAgentIconUrl(session.agentServer),
        iconClass: "",
        titleClass: "",
      }
    : sidebar.rowState(session)}
  <ConversationRowPopover
    {session}
    agentName={row.agentName}
    iconUrl={row.iconUrl}
    selected={row.selected}
    iconClass={desktop ? "text-psx-foreground-secondary" : row.iconClass}
    titleClass={row.titleClass}
    iconSize={desktop ? desktopAgentIconSize(row.agentServer) : undefined}
    iconSlotSize={desktop ? (rowIconSlotSize ?? 14) : rowIconSlotSize}
    compact={workspace}
    leadingPaddingClass={workspace ? "pl-0" : desktop ? "pl-3" : rowLeadingPaddingClass}
    working={!collapsed && row.working}
    waitingForUser={!collapsed && row.waitingForUser}
    unread={!collapsed && row.unread}
    shortcutHint={sessionShortcutHint?.(session)}
    {desktop}
    isExiting={() => isSessionExiting?.(session) === true}
    host={remote?.host}
    showHostIcon={!!remoteRows && !!remote}
    disabled={remote && !remote.host.online}
    onOpen={() => {
      if (workspace) sidebar.closeConversationPreview();
      return remote ? remote.onOpen(session.id) : sidebar.openSession(session);
    }}
    onArchive={remote && !remote.host.online
      ? undefined
      : (event) => onArchiveSession?.(session, event)}
    onArchiveNow={remote && !remote.host.online
      ? undefined
      : (event) => onArchiveSessionNow?.(session, event)}
    onContextMenu={(event) => onSessionContextMenu?.(session, event)}
  />
{/snippet}

{#if sessions.length > 0}
  <div
    class={indent
      ? "desktop-conversation-connector before:border-psx-border relative ml-[11.5px] pl-[14px] before:pointer-events-none before:absolute before:bottom-[14px] before:left-0 before:top-0 before:w-[10px] before:rounded-bl-[5px] before:border-b before:border-l before:content-['']"
      : ""}
  >
    {#if workspace}
      <ul
        class="desktop-conversation-connector before:border-psx-border relative ml-2 mt-0.5 pl-4 before:pointer-events-none before:absolute before:-left-[0.5px] before:bottom-3 before:top-0 before:w-[10px] before:rounded-bl-[5px] before:border-b before:border-l before:content-['']"
      >
        {#each visibleSessions as session (rowKey(session))}
          <li class="py-0.5">{@render sessionRow(session)}</li>
        {/each}
      </ul>
    {:else}
      {#each visibleSessions as session (rowKey(session))}
        {@render sessionRow(session)}
      {/each}
    {/if}

    {#if showMoreVisible}
      <button
        type="button"
        class="text-psx-foreground-tertiary outline-hidden hover:bg-psx-menu-hover-background hover:text-psx-foreground-secondary focus-visible:outline-psx-focus flex w-full items-center gap-1 rounded-[6px] px-2 py-1.5 text-left text-[13px]/[16px] focus-visible:outline-2"
        onclick={() => onToggleExpanded(workspacePath)}
      >
        {expanded ? "Show less" : `Show ${hiddenSessionCount} more`}
      </button>
    {/if}
  </div>
{:else if showEmpty}
  <SidebarEmptyState {rowExitAnimating}>
    <div
      class="desktop-conversation-connector before:border-psx-border relative ml-[11.5px] pl-[14px] before:pointer-events-none before:absolute before:bottom-[14px] before:left-0 before:top-0 before:w-[10px] before:rounded-bl-[5px] before:border-b before:border-l before:content-['']"
    >
      <div
        class="text-psx-foreground-tertiary flex min-w-0 select-none items-center rounded-[6px] py-1.5 pl-7 pr-2 text-[13px]/[16px]"
      >
        No conversations
      </div>
    </div>
  </SidebarEmptyState>
{/if}
