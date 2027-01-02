import { invoke } from "@tauri-apps/api/core";

import { clipboardFiles, importDroppedFiles } from "./clientFileImports";
import { CompositeHost } from "./compositeHost";
import {
  createWebviewResponseSender,
  HELPER_NOTIFICATION_WEBVIEW_TIMEOUT_MS,
  HelperBridge,
  type ConversationCapability,
  type RemoteSession,
  type WebviewResponseSender,
} from "./helperBridge";
import type { DesktopHost } from "./host";

export interface RemoteHostConnection {
  homeDirectory: string;
  storeChanged: AbortSignal;
  conversationCapability: ConversationCapability;
  rpcHostRequestHandler: (method: string, args: unknown[]) => Promise<unknown>;
  webviewRpcListener: EventTarget;
  rpcWebViewResponseHandler: WebviewResponseSender;
  dispose: () => void;
  dropFiles: (target?: EventTarget) => void;
  composite: CompositeHost;
}

/**
 * Opens a remote helper session for a workspace in the current webview.
 * Register the WebviewRPCServer before sending the host's `ready` request.
 */
export async function connectRemoteHost(
  local: DesktopHost,
  id: string,
): Promise<RemoteHostConnection> {
  const remoteSession: RemoteSession = { id, paneId: crypto.randomUUID() };
  const homeDirectory = await invoke<string>("open_remote_session", remoteSession);
  const events = new EventTarget();
  const storeChanged = new AbortController();
  const helper: HelperBridge = new HelperBridge(
    (data) => events.dispatchEvent(new MessageEvent("message", { data })),
    {
      remoteSession,
      responseTarget: events,
      onNotification: (method, params) =>
        method === "camber/mcpOAuthURL" || composite.handleNotification(method, params),
      onReconnect: () => void composite.reattach().catch((error) => local.reportError(error)),
      onStoreChanged: () => {
        storeChanged.abort();
        void close();
      },
    },
  );
  const composite = new CompositeHost(local, {
    homeDirectory,
    request: (method, params) => helper.request(method, params),
    notify: (method, params) => helper.notify(method, params),
    capability: () => helper.capability(),
    emit: (command, args) =>
      void helper
        .callWebview(command, args, HELPER_NOTIFICATION_WEBVIEW_TIMEOUT_MS)
        .catch(() => {}),
    clipboardFiles: () => clipboardFiles(remoteSession),
    webview: { events, remoteSession, ready: () => helper.ready() },
  });

  let closing: Promise<void> | undefined;
  function close(): Promise<void> {
    if (!closing) {
      window.removeEventListener("pagehide", dispose);
      composite.dispose();
      helper.dispose();
      closing = invoke<void>("close_remote_session", remoteSession).catch((error) =>
        local.reportError(error),
      );
    }
    return closing;
  }
  function dispose(): void {
    void close();
  }

  window.addEventListener("pagehide", dispose, { once: true });
  try {
    return {
      homeDirectory,
      storeChanged: storeChanged.signal,
      conversationCapability: await helper.attach(),
      rpcHostRequestHandler: (method, args) => composite.handleHostRequest(method, args),
      webviewRpcListener: events,
      rpcWebViewResponseHandler: createWebviewResponseSender(events),
      dispose,
      dropFiles: (target = events) => void importDroppedFiles(remoteSession, target),
      composite,
    };
  } catch (error) {
    await close();
    throw error;
  }
}
