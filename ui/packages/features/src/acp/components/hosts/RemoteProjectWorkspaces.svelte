<script lang="ts">
  import type { ComponentProps } from "svelte";
  import { fly } from "svelte/transition";
  import {
    handleWorktreeOutroEnd,
    handleWorktreeOutroStart,
    worktreeExit,
  } from "../sidebar/rowExitAnimation.svelte";
  import WorkspaceRow from "../sidebar/WorkspaceRow.svelte";
  import type { FederatedWorkspaces } from "./FederatedWorkspaces.svelte";
  import type { HostedWorkspace } from "./federatedProjects";

  interface Props {
    workspaces: HostedWorkspace[];
    conversationsFor: (
      workspace: HostedWorkspace,
    ) => ComponentProps<typeof WorkspaceRow>["conversations"];
    isVisible: (workspace: HostedWorkspace) => boolean;
    isExiting: (workspace: HostedWorkspace) => boolean;
    onToggle: (workspace: HostedWorkspace) => void;
    model: FederatedWorkspaces;
    onContextMenu: (workspace: HostedWorkspace, event: MouseEvent) => void;
    onRemoveWorktree: (workspace: HostedWorkspace) => void;
    activeRemote?: { hostId: string; conversationId: string };
    onNewConversation: (workspace: HostedWorkspace) => void;
  }

  let {
    workspaces,
    model,
    onContextMenu,
    onRemoveWorktree,
    conversationsFor,
    isVisible,
    isExiting,
    onToggle,
    activeRemote,
    onNewConversation,
  }: Props = $props();
</script>

<div class="ml-[11.5px] min-w-0 pl-[14px]">
  {#each workspaces as workspace, index (workspace.key)}
    {@const { project, host, conversations } = workspace}
    {@const activeId = activeRemote?.hostId === host.id ? activeRemote.conversationId : undefined}
    {@const visible = isVisible(workspace)}
    <div
      role="group"
      out:fly|global={worktreeExit(isExiting(workspace))}
      onoutrostart={(event) => isExiting(workspace) && handleWorktreeOutroStart(event)}
      onoutroend={handleWorktreeOutroEnd}
      aria-label={`${host.name} · ${project.path}`}
      class={[
        "desktop-conversation-connector before:border-psx-border relative before:pointer-events-none before:absolute before:-left-[14px] before:top-0 before:content-['']",
        index === workspaces.length - 1
          ? "before:h-[14px] before:w-[10px] before:rounded-bl-[5px] before:border-b before:border-l"
          : "before:bottom-0 before:border-l",
      ]}
    >
      <WorkspaceRow
        worktree={project}
        {host}
        {model}
        {visible}
        active={conversations.some((conversation) => conversation.id === activeId)}
        onToggle={() => onToggle(workspace)}
        onNewConversation={() => onNewConversation(workspace)}
        oncontextmenu={(event) => onContextMenu(workspace, event)}
        onRemoveWorktree={() => onRemoveWorktree(workspace)}
        conversations={conversationsFor(workspace)}
      />
    </div>
  {/each}
</div>
