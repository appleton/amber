import { getThemeContext, setThemeContext } from "@camber/components/providers";
import { initializeACPHostRpc } from "@camber/features/acp";
import { onDestroy, onMount } from "svelte";

import {
  initializeStatefulModule as initializeHostRpc,
  rpc as localRpc,
} from "../../../lib/rpc/client";
import { WebviewRPCServer } from "../../../lib/rpc/server";
import { appState, type CamberInitialState } from "../../../lib/store";
import type { Repositories } from "./Repositories.svelte";
import type { RuntimeProps } from "./types";

interface RegisterRpcServerOptions {
  props: RuntimeProps;
  repositories: Repositories;
  getActiveConversationId(): string | null;
}

// Initializes host/backend RPC and the theme context, then mounts the shared WebviewRPCServer.
export function registerRpcServer({
  props,
  repositories,
  getActiveConversationId,
}: RegisterRpcServerOptions) {
  const rpc = props.host?.rpc ?? localRpc;
  const initialState: CamberInitialState = props.initialState ?? window.CAMBER_INITIAL_STATE;
  const theme = props.host
    ? getThemeContext()
    : setThemeContext({
        colorTheme: initialState?.colorTheme,
        fileIconTheme: initialState?.fileIconTheme,
        getFileIconDefinition: (iconName) => rpc.getFileIconDefinition(iconName),
      });

  if (!props.host) {
    initializeHostRpc(props.rpcHostRequestHandler);
    initializeACPHostRpc(props.rpcHostRequestHandler);
  }

  let rpcServer: WebviewRPCServer | undefined;

  onMount(() => {
    rpcServer = new WebviewRPCServer(
      props.webviewRpcListener ?? window,
      props.rpcWebViewResponseHandler,
      props.host?.store ?? appState,
      repositories.acpContextRepo,
      repositories.assistantTerminals,
      repositories.acpRepo,
      () => repositories.acpRepo.getSessionByConversationId(getActiveConversationId()),
      theme,
      repositories.acpProjectRepo,
      repositories.acpConversationRepo,
      repositories.acpWorktreeRepo,
      repositories.ownedEndpoint,
      {
        reloadMCPServers: () => void repositories.userMCPServers.load(),
        reloadAgentServers: () => void repositories.acpAgentServers.handleDidChange(),
      },
    );

    rpc.ready();
    if (!props.host) rpc.setWebviewFocus(document.hasFocus());
  });

  onDestroy(() => {
    rpcServer?.dispose();
  });
}
