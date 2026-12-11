import { SvelteMap } from "svelte/reactivity";
import type { RemoteAgentCatalog } from "./remoteHosts";

export type RemoteComposerAgent = RemoteAgentCatalog["agents"][number];

export type RemoteAgentList =
  | { status: "loading" }
  | { status: "error" }
  | ({ status: "loaded" } & RemoteAgentCatalog);

const loading = { status: "loading" } as const;

export class RemoteComposerAgents {
  private lists = new SvelteMap<string, RemoteAgentList>();
  private requests = new Map<string, symbol>();

  listFor(hostId?: string): RemoteAgentList {
    return (hostId && this.lists.get(hostId)) || loading;
  }

  async load(hostId: string, listAgents: () => Promise<RemoteAgentCatalog>) {
    if (this.requests.has(hostId)) return;
    const request = Symbol();
    this.requests.set(hostId, request);
    const previous = this.listFor(hostId);
    if (previous.status !== "loaded") this.lists.set(hostId, loading);
    try {
      const catalog = await listAgents();
      if (this.requests.get(hostId) === request)
        this.lists.set(hostId, { ...catalog, status: "loaded" });
    } catch {
      if (this.requests.get(hostId) === request && previous.status !== "loaded")
        this.lists.set(hostId, { status: "error" });
    } finally {
      if (this.requests.get(hostId) === request) this.requests.delete(hostId);
    }
  }

  setAuthenticated(hostId: string, id: string, authenticated: boolean) {
    const list = this.listFor(hostId);
    if (list.status !== "loaded") return;
    this.requests.delete(hostId);
    this.lists.set(hostId, {
      ...list,
      agents: list.agents.map((agent) => (agent.id === id ? { ...agent, authenticated } : agent)),
    });
  }

  forget(hostId: string) {
    this.requests.delete(hostId);
    this.lists.delete(hostId);
  }
}

export function selectedRemoteAgent(list: RemoteAgentList, selection: string | undefined) {
  if (list.status !== "loaded") return undefined;
  const { agents, defaultAgentServer } = list;
  if (selection !== undefined) return agents.find(({ id }) => id === selection);
  return (
    agents.find(({ id }) => id === defaultAgentServer) ??
    agents.find(({ authenticated }) => authenticated !== false) ??
    agents[0]
  );
}
