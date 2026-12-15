<script lang="ts">
  import MCPProvider from "../lib/mcp/MCPProvider.svelte";
  import { provideHostScope } from "@camber/features/acp";
  import { untrack, type Snippet } from "svelte";
  import { writable, get } from "svelte/store";
  import { appState } from "../lib/store";
  import { CoreRuntime } from "./runtime/CoreRuntime.svelte";
  import { setHostRuntime, type HostConnection } from "./runtime/hostConnection";

  const {
    hostId,
    connection,
    children,
  }: { hostId: string; connection: HostConnection; children: Snippet } = $props();
  const core = untrack(() => {
    const local = get(appState);
    const { homeDirectory } = connection;
    const initialState = {
      ...local,
      environment: { ...local.environment, isRemote: true, desktopInstance: undefined },
      userSettings: { ...local.userSettings, acpAgentServers: undefined },
      homeDirectory,
      defaultCwd: homeDirectory,
      workspaces: [],
    };
    const store = writable(initialState);
    const scope = provideHostScope(
      hostId,
      store,
      connection.rpcHostRequestHandler,
      connection.webviewRpcListener,
      (root) => connection.composite.retain(root),
    );
    return new CoreRuntime({
      target: "desktop",
      ...connection,
      initialState,
      host: { ...scope, store },
    });
  });
  core.initialize();
  setHostRuntime(core);
</script>

<MCPProvider acp={core.acpRepo} activeConversationId={core.activeConversationId}
  >{@render children()}</MCPProvider
>
