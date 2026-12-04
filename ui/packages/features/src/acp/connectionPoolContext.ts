import { createContext } from "svelte";
import type { ACPDebugAPI } from "./debugDump";

export interface ACPConnectionPoolHandle {
  readonly debug: ACPDebugAPI;
  ensureReady(agentServer: string): Promise<void>;
}

const [getACPConnectionPoolContext, setACPConnectionPoolContext] =
  createContext<ACPConnectionPoolHandle>();

function getOptionalACPConnectionPoolContext(): ACPConnectionPoolHandle | undefined {
  try {
    return getACPConnectionPoolContext();
  } catch {
    return undefined;
  }
}

export {
  setACPConnectionPoolContext as _setACPConnectionPoolContextForTests,
  getACPConnectionPoolContext,
  getOptionalACPConnectionPoolContext,
  setACPConnectionPoolContext,
};
