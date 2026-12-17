<script lang="ts">
  import type { ComponentProps } from "svelte";
  import ACPContextDecorator from "../../../.storybook/ACPContextDecorator.svelte";
  import type { ACPNavConversation, ACPNavProject } from "../navTypes";
  import type { getACPConversationRepo } from "../features/ConversationRepository.svelte";
  import DesktopSideBar from "./DesktopSideBar.svelte";
  import SidebarStoryHarness from "./SidebarStoryHarness.svelte";

  interface Props {
    federation?: ComponentProps<typeof DesktopSideBar>["federation"];
    projects: ACPNavProject[];
    conversations: ACPNavConversation[];
    activeConversationId?: string | null;
    onActiveConversationIdChange?: ComponentProps<
      typeof DesktopSideBar
    >["onActiveConversationIdChange"];
    collapsed?: boolean;
    onCollapsedChange?: (collapsed: boolean) => void;
    expandedSubAgents?: string[];
    archiveSession?: (...args: unknown[]) => Promise<unknown>;
    onConversationRepo?: (repo: ReturnType<typeof getACPConversationRepo>) => void;
  }

  let {
    federation,
    projects,
    conversations,
    activeConversationId = null,
    onActiveConversationIdChange,
    collapsed = false,
    onCollapsedChange,
    expandedSubAgents = [],
    archiveSession,
    onConversationRepo,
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
  >
    <DesktopSideBar
      {federation}
      {collapsed}
      currentView="chat"
      currentWorkspaceFolders={[]}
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
