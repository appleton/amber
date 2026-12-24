import { normalizeAgentServerName } from "../agentServers";
import type { ACPConnectionPoolHandle } from "../connectionPoolContext";
import type { ACPDebugAPI } from "../debugDump";
import { getHostScope, type HostScope } from "../hostScope";

interface AgentReadinessRequests {
  state: HostScope["api"]["camberConversationAgentState"];
  refresh: HostScope["api"]["camberConversationAgentRefreshConfig"];
}

/** Connection-context compatibility for callers that only need a ready agent. */
export function createOwnedConnectionPoolHandle(
  debug: ACPDebugAPI,
  requests?: AgentReadinessRequests,
): ACPConnectionPoolHandle {
  const { api } = getHostScope();
  const { state: readState, refresh } = requests ?? {
    state: api.camberConversationAgentState,
    refresh: api.camberConversationAgentRefreshConfig,
  };
  const pending = new Map<string, Promise<void>>();

  function ensureReady(agentServer: string): Promise<void> {
    const agent = normalizeAgentServerName(agentServer);
    const existing = pending.get(agent);
    if (existing) return existing;

    const operation = (async () => {
      const params = { agentServer: agent };
      const state = await readState(params);
      if (state.readiness === "ready" || state.readiness === "authenticationRequired") return;
      const refreshed = await refresh(params);
      if (refreshed.readiness !== "ready" && refreshed.readiness !== "authenticationRequired") {
        throw new Error(refreshed.error?.message ?? "ACP agent is unavailable");
      }
    })().finally(() => pending.delete(agent));
    pending.set(agent, operation);
    return operation;
  }

  return { debug, ensureReady };
}
