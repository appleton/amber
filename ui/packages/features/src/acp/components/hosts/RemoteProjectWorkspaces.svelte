<script lang="ts">
  import Icon from "@camber/components/icon";
  import { extractErrorMessage } from "../../errors";
  import { navToConversationSummary } from "../../navTypes";
  import DesktopConversationRow from "../sidebar/DesktopConversationRow.svelte";
  import SidebarIconButton from "../sidebar/SidebarIconButton.svelte";
  import { hostStatusLabel, type HostedWorkspace } from "./federatedProjects";

  interface Props {
    workspaces: HostedWorkspace[];
    activeRemote?: { hostId: string; conversationId: string };
    onNewConversation: (workspace: HostedWorkspace) => void;
    onOpenConversation: (workspace: HostedWorkspace, conversationId: string) => Promise<void>;
  }

  let { workspaces, activeRemote, onNewConversation, onOpenConversation }: Props = $props();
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

<div class="min-w-0 pl-3">
  {#each workspaces as workspace (workspace.key)}
    {@const { project, host, conversations } = workspace}
    <div role="group" aria-label={`${host.name} · ${project.path}`} class="min-w-0 pb-1">
      <div class="flex min-w-0 items-center gap-2 px-1 py-1">
        <Icon
          name={project.isWorktree ? "git-branch" : "desktop"}
          class="text-psx-foreground-secondary shrink-0"
          size={14}
        />
        <div class="min-w-0 flex-1">
          <div class="truncate text-[13px]/[16px]">
            {host.name}{#if project.isWorktree}
              · {project.nickname || project.name}{/if}
            {#if !host.online}
              <span class="text-psx-foreground-secondary"> · {hostStatusLabel(host)}</span>
            {/if}
          </div>
          <div class="text-psx-foreground-secondary truncate text-xs" title={project.path}>
            {project.path}
          </div>
        </div>
        <SidebarIconButton
          icon="new"
          label={`New conversation in ${project.nickname || project.name} on ${host.name}`}
          size={14}
          disabled={!host.online || !!project.busy}
          class="cursor-default"
          onclick={() => onNewConversation(workspace)}
        />
      </div>
      {#each conversations as conversation (conversation.id)}
        <DesktopConversationRow
          session={navToConversationSummary(conversation)}
          compact
          remote
          class={`hover:bg-psx-menu-hover-background rounded-[6px] [&_button]:cursor-default ${activeRemote?.hostId === host.id && activeRemote.conversationId === conversation.id ? "bg-psx-menu-hover-background" : ""}`}
          disabled={!host.online || opening}
          selectTitle={`Open on ${host.name}`}
          onSelect={() => openConversation(workspace, conversation.id)}
        />
      {/each}
      {#if error?.key === workspace.key}
        <p role="alert" class="text-psx-error-foreground break-words px-1 text-xs">
          {error.message}
        </p>
      {/if}
    </div>
  {/each}
</div>
