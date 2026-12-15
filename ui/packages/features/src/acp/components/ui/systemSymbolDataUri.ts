import { get } from "svelte/store";
import { appState } from "../../hostAdapter";
import { rpc, type RPCClient } from "../../hostRpc";

type SystemSymbolRPC = RPCClient & {
  systemSymbolDataUri(name: string): Promise<string | undefined>;
};

// Keyed by symbol name. The host renders each symbol once at a fixed size, so
// a settled `undefined` (non-macOS host, unknown symbol) is deterministic and
// stays cached; a rejected call is evicted so a later render retries.
let cacheByRPC = new WeakMap<RPCClient, Map<string, Promise<string | undefined>>>();

/**
 * An SF Symbol rendered by the desktop host as a black-on-transparent PNG data
 * URI, for use as an alpha mask (CSS `mask-image`, or a native menu `{ url }`
 * icon). Resolves `undefined` off the desktop host or when the OS has no such
 * symbol; never rejects.
 */
export function systemSymbolDataUri(
  name: string,
  host = { appState, rpc },
): Promise<string | undefined> {
  if (get(host.appState).environment.assistantHost !== "desktop") return Promise.resolve(undefined);
  let symbolCache = cacheByRPC.get(host.rpc);
  if (!symbolCache) {
    symbolCache = new Map();
    cacheByRPC.set(host.rpc, symbolCache);
  }
  let entry = symbolCache.get(name);
  if (!entry) {
    const request: Promise<string | undefined> = Promise.resolve()
      .then(() => (host.rpc as SystemSymbolRPC).systemSymbolDataUri(name))
      .then(
        // The RPC bridge may surface a missing symbol as null; normalize it.
        (uri) => uri ?? undefined,
        () => {
          if (symbolCache.get(name) === request) symbolCache.delete(name);
          return undefined;
        },
      );
    entry = request;
    symbolCache.set(name, entry);
  }
  return entry;
}

/** Test-only: clears the per-symbol cache between test cases. */
export function _resetSystemSymbolDataUriCacheForTests(): void {
  cacheByRPC = new WeakMap();
}
