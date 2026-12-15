<script lang="ts">
  import AuthRequiredPanel from "../AuthRequiredPanel.svelte";
  import { getACPAgentRegistryRepo } from "../../features/AgentRegistryRepository.svelte";
  import { agentPickerIconProps } from "../chat/menus/config/agentConfig";
  import { extractErrorMessage } from "../../errors";
  import { getHostView } from "../../hostScope";
  import RemoteAgentActions from "../settings/RemoteAgentActions.svelte";
  const HostView = getHostView();
  let {
    hostId,
    agentServer,
    onSignedIn,
  }: {
    hostId: string;
    agentServer: string;
    onSignedIn: () => void;
  } = $props();
  const registry = getACPAgentRegistryRepo();
  let ready = $state(false);
  let expanded = $state(false);
  let retry = $state(0);
  let error = $state("");
</script>

<AuthRequiredPanel
  layout={expanded && !error ? "frame" : "card"}
  {agentServer}
  agent={registry.getAgent(agentServer) ?? null}
  iconClass={agentPickerIconProps(registry, agentServer).class || "text-psx-icon"}
  inProgress={false}
  pendingTerminalAuthMethodId={null}
>
  {#snippet actionSlot()}
    <div class={expanded || error ? "w-full" : "w-40 max-w-full self-center"}>
      {#if error}
        <p role="alert">{error}</p>
        <button
          type="button"
          onclick={() => {
            error = "";
            ready = false;
            expanded = false;
            retry++;
          }}>Try again</button
        >
      {:else if !ready}
        <span role="status" class="text-psx-foreground-secondary block py-1.5 text-right text-xs">
          Getting sign-in options…
        </span>
      {/if}
      {#if HostView && !error}
        {#key retry}
          <HostView
            {hostId}
            onError={(cause) => (error = extractErrorMessage(cause, "Could not open sign-in."))}
          >
            <RemoteAgentActions
              {agentServer}
              onSignedIn={async () => onSignedIn()}
              onState={(fullWidth) => {
                ready = true;
                expanded = fullWidth;
              }}
            />
          </HostView>
        {/key}
      {/if}
    </div>
  {/snippet}
</AuthRequiredPanel>
