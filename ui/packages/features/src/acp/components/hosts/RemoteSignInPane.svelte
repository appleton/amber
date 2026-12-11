<script lang="ts">
  import AuthRequiredPanel from "../AuthRequiredPanel.svelte";
  import { getACPAgentRegistryRepo } from "../../features/AgentRegistryRepository.svelte";
  import { agentPickerIconProps } from "../chat/menus/config/agentConfig";
  import { extractErrorMessage } from "../../errors";
  import type { RemoteWorkspacesApi } from "./remoteHosts";
  let {
    api,
    hostId,
    agentServer,
    onSignedIn,
  }: {
    api: RemoteWorkspacesApi;
    hostId: string;
    agentServer: string;
    onSignedIn: () => void;
  } = $props();
  const registry = getACPAgentRegistryRepo();
  let anchor: HTMLDivElement;
  let height = $state<number>();
  let expanded = $state(false);
  let retry = $state(0);
  let error = $state("");
  $effect(() => {
    retry;
    let current = true;
    error = "";
    height = undefined;
    expanded = false;
    void api
      .signInAgent(hostId, agentServer, anchor, (measured, needsFullWidth) => {
        if (current) {
          height = measured;
          expanded = needsFullWidth;
        }
      })
      .then(
        () => {
          if (current) onSignedIn();
        },
        (cause) => {
          if (current) error = extractErrorMessage(cause, "Could not open sign-in.");
        },
      );
    return () => {
      current = false;
    };
  });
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
        <button type="button" onclick={() => retry++}>Try again</button>
      {:else if !height}
        <span role="status" class="text-psx-foreground-secondary block py-1.5 text-right text-xs">
          Getting sign-in options…
        </span>
      {/if}
      <!-- Keep this anchor mounted as the native view grows from the buttons to the full sign-in content. -->
      <div
        class={height && !error ? "max-h-[35vh] w-full" : "absolute bottom-[100dvh] h-px w-40"}
        style:height={height && !error ? `${height}px` : undefined}
        bind:this={anchor}
        data-remote-sign-in-pane
      ></div>
    </div>
  {/snippet}
</AuthRequiredPanel>
