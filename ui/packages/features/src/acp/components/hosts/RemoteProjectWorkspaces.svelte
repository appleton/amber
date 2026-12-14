<script lang="ts">
  import { SvelteSet } from "svelte/reactivity";
  import { extractErrorMessage } from "../../errors";
  import { navToConversationSummary } from "../../navTypes";
  import WorkspaceRow from "../sidebar/WorkspaceRow.svelte";
  import type { FederatedWorkspaces } from "./FederatedWorkspaces.svelte";
  import type { HostedWorkspace } from "./federatedProjects";

  interface Props {
    workspaces: HostedWorkspace[];
    visibleLimit: number;
    model: FederatedWorkspaces;
    onContextMenu: (workspace: HostedWorkspace, event: MouseEvent) => void;
    onRemoveWorktree: (workspace: HostedWorkspace) => void;
    activeRemote?: { hostId: string; conversationId: string };
    onNewConversation: (workspace: HostedWorkspace) => void;
    onOpenConversation: (workspace: HostedWorkspace, conversationId: string) => Promise<void>;
  }

  let {
    workspaces,
    model,
    onContextMenu,
    onRemoveWorktree,
    visibleLimit,
    activeRemote,
    onNewConversation,
    onOpenConversation,
  }: Props = $props();
  const collapsed = new SvelteSet<string>();
  const expanded = new SvelteSet<string>();

  function toggle(set: SvelteSet<string>, key: string) {
    if (set.has(key)) set.delete(key);
    else set.add(key);
  }

  let opening = $state(false);
  let error = $state<{ key: string; message: string }>();

  async function openConversation(workspace: HostedWorkspace, conversationId: string) {
    if (opening) return;
    opening = true;
    error = undefined;
    try {
      await onOpenConversation(workspace, conversationId);
    } catch (cause) {
      error = {
        key: workspace.key,
        message: extractErrorMessage(
          cause,
          `Could not open the conversation on ${workspace.host.name}.`,
        ),
      };
    } finally {
      opening = false;
    }
  }
</script>

<div class="ml-[11.5px] min-w-0 pl-[14px]">
  {#each workspaces as workspace, index (workspace.key)}
    {@const { project, host, conversations } = workspace}
    {@const activeId = activeRemote?.hostId === host.id ? activeRemote.conversationId : undefined}
    {@const visible = !collapsed.has(workspace.key)}
    <div
      role="group"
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
        onToggle={() => toggle(collapsed, workspace.key)}
        onNewConversation={() => onNewConversation(workspace)}
        oncontextmenu={(event) => onContextMenu(workspace, event)}
        onRemoveWorktree={() => onRemoveWorktree(workspace)}
        conversations={{
          sessions: conversations.map(navToConversationSummary),
          searchQuery: "",
          expanded: expanded.has(workspace.key),
          visibleLimit,
          onToggleExpanded: () => toggle(expanded, workspace.key),
          remote: {
            activeId,
            disabled: !host.online || opening,
            onOpen: (id) => openConversation(workspace, id),
          },
        }}
      />
      {#if error?.key === workspace.key}
        <p role="alert" class="text-psx-error-foreground break-words px-1 text-xs">
          {error.message}
        </p>
      {/if}
    </div>
  {/each}
</div>
