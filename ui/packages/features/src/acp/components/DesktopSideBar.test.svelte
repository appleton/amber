<script lang="ts">
  import type { ComponentProps } from "svelte";
  import ACPContextDecorator from "../../../.storybook/ACPContextDecorator.svelte";
  import type { ACPNavConversation, ACPNavProject } from "../navTypes";
  import type { getACPConversationRepo } from "../features/ConversationRepository.svelte";
  import WorkspaceHome from "./chat/WorkspaceHome.svelte";
  import DesktopSideBar from "./DesktopSideBar.svelte";
  import SidebarStoryHarness from "./SidebarStoryHarness.svelte";

  interface Props {
    openSubagent?: ComponentProps<typeof WorkspaceHome>["openSubagent"];
    home?: { hostId: string; path: string };
    onCloseConversationForRemoval?: ComponentProps<
      typeof DesktopSideBar
    >["onCloseConversationForRemoval"];
    onSelectWorkspace?: ComponentProps<typeof DesktopSideBar>["onSelectWorkspace"];
    onWorkspaceCreation?: ComponentProps<typeof DesktopSideBar>["onWorkspaceCreation"];
    onNewChat?: ComponentProps<typeof DesktopSideBar>["onNewChat"];
    federation?: ComponentProps<typeof DesktopSideBar>["federation"];
    projects: ACPNavProject[];
    conversations: ACPNavConversation[];
    activeWorkspace?: ComponentProps<typeof DesktopSideBar>["activeWorkspace"];
    activeConversationId?: string | null;
    onActiveConversationIdChange?: ComponentProps<
      typeof DesktopSideBar
    >["onActiveConversationIdChange"];
    collapsed?: boolean;
    onCollapsedChange?: (collapsed: boolean) => void;
    expandedSubAgents?: string[];
    archiveSession?: (...args: unknown[]) => Promise<unknown>;
    onConversationRepo?: (repo: ReturnType<typeof getACPConversationRepo>) => void;
    onProjectRepo?: ComponentProps<typeof SidebarStoryHarness>["onProjectRepo"];
  }

  let {
    home,
    openSubagent = noop,
    onCloseConversationForRemoval,
    onSelectWorkspace,
    onWorkspaceCreation,
    onNewChat,
    federation,
    projects,
    conversations,
    activeWorkspace,
    activeConversationId = null,
    onActiveConversationIdChange,
    collapsed = false,
    onCollapsedChange,
    expandedSubAgents = [],
    archiveSession,
    onConversationRepo,
    onProjectRepo,
  }: Props = $props();

  let sidebar = $state<ReturnType<typeof DesktopSideBar>>();
  let localRepo = $state<ReturnType<typeof getACPConversationRepo>>();
  const actions = $derived(home && sidebar?.workspaceActions(home.hostId, home.path));
  const repo = $derived(
    home && home.hostId !== "local"
      ? federation?.model.runtimes.get(home.hostId)?.acpConversationRepo
      : localRepo,
  );
  function noop() {}
</script>

<ACPContextDecorator>
  <SidebarStoryHarness
    {projects}
    {conversations}
    {expandedSubAgents}
    {archiveSession}
    onConversationRepo={(value) => {
      localRepo = value;
      onConversationRepo?.(value);
    }}
    {onProjectRepo}
  >
    <DesktopSideBar
      bind:this={sidebar}
      {onCloseConversationForRemoval}
      {onSelectWorkspace}
      {onWorkspaceCreation}
      {onNewChat}
      {federation}
      {collapsed}
      currentView="chat"
      {activeWorkspace}
      {activeConversationId}
      {onActiveConversationIdChange}
      onCollapsedChange={onCollapsedChange ?? noop}
      onNewConversation={noop}
      onShowSettings={noop}
      onShowProjectSettings={noop}
      onShowChat={noop}
      onResizeStart={noop}
      onWidthChange={noop}
    />
    {#if home && actions && repo}
      <WorkspaceHome
        name={home.path}
        path={home.path}
        openFiles={noop}
        openTerminal={noop}
        reviewDiff={noop}
        archive={[]}
        restore={async () => undefined}
        {actions}
        sessions={repo.sessions.filter((s) => (s.workspacePath || s.cwd) === home?.path)}
        open={noop}
        {openSubagent}
        create={noop}
      />
    {/if}
  </SidebarStoryHarness>
</ACPContextDecorator>
