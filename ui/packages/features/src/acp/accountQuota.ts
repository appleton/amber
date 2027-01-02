import { camberAcpQuotaRead } from "@camber/helperapi";
import type { ACPReadQuotaOutput } from "@camber/helperapi/schemas";
import { writable } from "svelte/store";
import { normalizeAgentServerName } from "./agentServers";
import type { ACPConnectionPoolHandle } from "./connectionPoolContext";

const refreshIntervalMs = 10_000;
type QuotaConnection = Pick<ACPConnectionPoolHandle, "ensureReady">;
const quotasByPool = new WeakMap<
  QuotaConnection,
  WeakMap<typeof camberAcpQuotaRead, Map<string, ReturnType<typeof createAccountQuota>>>
>();

/** All composers on one host connection share quota results for an agent. */
export function getAccountQuota(
  agentServer: string,
  connectionPool?: QuotaConnection,
  readQuota = camberAcpQuotaRead,
) {
  const server = normalizeAgentServerName(agentServer);
  const create = () =>
    createAccountQuota(async () => {
      await connectionPool?.ensureReady(server);
      return await readQuota({ agentServer: server });
    });

  if (!connectionPool) return create();
  let quotasByReader = quotasByPool.get(connectionPool);
  if (!quotasByReader) {
    quotasByReader = new WeakMap();
    quotasByPool.set(connectionPool, quotasByReader);
  }
  let quotas = quotasByReader.get(readQuota);
  if (!quotas) {
    quotas = new Map();
    quotasByReader.set(readQuota, quotas);
  }
  let quota = quotas.get(server);
  if (!quota) {
    quota = create();
    quotas.set(server, quota);
  }
  return quota;
}

export function createAccountQuota(read: () => Promise<ACPReadQuotaOutput>) {
  let snapshot: ACPReadQuotaOutput = { buckets: [] };
  let updatedAt: number | undefined;
  let reading = false;
  let refreshPending = false;
  let lastFinishedAt = -Infinity;
  let timer: ReturnType<typeof setTimeout> | undefined;
  const state = writable({ ...snapshot, updatedAt, loading: false, unavailable: false });

  function refresh(): void {
    if (reading) {
      refreshPending = true;
      return;
    }
    const delay = lastFinishedAt + refreshIntervalMs - Date.now();
    if (delay > 0) {
      if (timer === undefined) {
        timer = setTimeout(() => {
          timer = undefined;
          refresh();
        }, delay);
      }
      return;
    }
    clearTimeout(timer);
    timer = undefined;
    void load();
  }

  async function load(): Promise<void> {
    reading = true;
    state.set({ ...snapshot, updatedAt, loading: true, unavailable: false });
    try {
      snapshot = await read();
      updatedAt = Date.now();
      state.set({ ...snapshot, updatedAt, loading: false, unavailable: false });
    } catch {
      state.set({ ...snapshot, updatedAt, loading: false, unavailable: true });
    } finally {
      reading = false;
      lastFinishedAt = Date.now();
      if (refreshPending) {
        refreshPending = false;
        refresh();
      }
    }
  }

  return { subscribe: state.subscribe, refresh };
}
