<script lang="ts">
  import PromptConfigControls from "../chat/menus/config/PromptConfigControls.svelte";
  import type { RemoteAgentList, RemoteComposerAgent } from "./RemoteComposerAgents.svelte";

  interface Props {
    list: RemoteAgentList;
    agent?: RemoteComposerAgent;
    hostStatus?: string;
    disabled: boolean;
    onSelect: (id: string) => void;
    onRetry: () => void;
  }

  let { list, agent, hostStatus, disabled, onSelect, onRetry }: Props = $props();
  const status = $derived(
    hostStatus ?? (list.status === "error" ? "Couldn’t load agents" : undefined),
  );
  const actionClass =
    "text-psx-foreground-secondary hover:bg-psx-chrome-hover focus-visible:outline-psx-focus rounded-md px-2 py-1 text-sm cursor-default focus-visible:outline-2";
</script>

{#if !hostStatus && list.status === "loaded" && list.agents.length > 0}
  <PromptConfigControls
    emptyStateDesktop
    placement="bottom"
    hostAgents={{ options: list.agents, selectedId: agent?.id, disabled, onSelect }}
  />
{:else if status}
  <span role="status" class="text-psx-foreground-secondary text-sm">{status}</span>
{/if}
{#if hostStatus || list.status === "error"}
  <button type="button" class={actionClass} {disabled} onclick={onRetry}>Try again</button>
{/if}
