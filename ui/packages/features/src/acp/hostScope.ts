import * as api from "@camber/helperapi";
import { getContext, setContext, type Component, type Snippet } from "svelte";
import { appState, type AppStore } from "./hostAdapter";
import { rpc, type HostMessageSender, type RPCClient } from "./hostRpc";

const scopeKey = Symbol("ACP workspace host");
const local = { hostId: "local", api, rpc, appState };
export type HostScope = typeof local & {
  events?: EventTarget;
  retainWorkspace?: (root: string) => () => void;
};
export interface HostViewProps {
  hostId: string;
  children: Snippet;
  onError: (error: Error) => void;
}
const hostView = Symbol("workspace host provider");
export const getHostView = () => getContext<Component<HostViewProps> | undefined>(hostView);
export const setHostView = (view: Component<HostViewProps>) => setContext(hostView, view);

// Capture when constructing a component or repository. An in-flight callback
// retains its original destination even if the sidebar selects another host.
export function getHostScope(): HostScope {
  try {
    return getContext<HostScope>(scopeKey) ?? local;
  } catch (error) {
    // Headless consumers also construct repositories outside Svelte.
    if (error instanceof Error && error.message.includes("lifecycle_outside_component"))
      return local;
    throw error;
  }
}

export function provideHostScope(
  hostId: string,
  appState: AppStore,
  send: HostMessageSender,
  events: EventTarget,
  retainWorkspace?: HostScope["retainWorkspace"],
) {
  const client = {
    jsonrpcCall: (method: string, params: object) => send("jsonrpc", [method, params]),
    jsonrpcNotify: (method: string, params: object) => send("jsonrpcNotify", [method, params]),
  };
  const scoped = {
    hostId,
    appState,
    events,
    retainWorkspace,
    rpc: new Proxy({} as RPCClient, {
      get:
        (_, method) =>
        (...args: unknown[]) =>
          send(String(method), args),
    }),
    api: api.bindMethods(client, api),
  };
  setContext(scopeKey, scoped);
  return { ...scoped, client };
}
