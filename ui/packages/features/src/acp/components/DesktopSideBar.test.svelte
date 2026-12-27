<script lang="ts">
  import type { ComponentProps } from "svelte";
  import ACPContextDecorator from "../../../.storybook/ACPContextDecorator.svelte";
  import type { ACPNavConversation, ACPNavProject } from "../navTypes";
  import type { getACPConversationRepo } from "../features/ConversationRepository.svelte";
  import DesktopSideBar from "./DesktopSideBar.svelte";
  import SidebarStoryHarness from "./SidebarStoryHarness.svelte";

  interface Props {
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

  function noop() {}
</script>

<ACPContextDecorator>
  <SidebarStoryHarness
    {projects}
    {conversations}
    {expandedSubAgents}
    {archiveSession}
    {onConversationRepo}
    {onProjectRepo}
  >
    <DesktopSideBar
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
  </SidebarStoryHarness>
</ACPContextDecorator>
