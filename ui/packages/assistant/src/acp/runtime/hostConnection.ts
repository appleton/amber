import { getContext, setContext } from "svelte";
import type { CoreRuntime } from "./CoreRuntime.svelte";
import type { RuntimeProps } from "./shared/types";

export interface HostConnection
  extends Pick<
    RuntimeProps,
    "conversationCapability" | "rpcHostRequestHandler" | "rpcWebViewResponseHandler"
  > {
  webviewRpcListener: EventTarget;
  dropFiles?: (target: EventTarget) => void;
  storeChanged?: AbortSignal;
  homeDirectory: string;
  composite: { retain(root: string): () => void };
  dispose(): void;
}
export type ConnectHost = (hostId: string) => Promise<HostConnection>;
const connector = Symbol("connect host");
const runtime = Symbol("host runtime");
export const getConnector = () => getContext<ConnectHost>(connector);
export const setConnector = (connect: ConnectHost) => setContext(connector, connect);
export const getHostRuntime = () => getContext<CoreRuntime>(runtime);
export const setHostRuntime = (core: CoreRuntime) => setContext(runtime, core);
