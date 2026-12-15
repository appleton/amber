import { rpc, type RPCClient } from "../../hostRpc";

type FileIconRPC = RPCClient & {
  fileIconDataUri(path: string | null): Promise<string | undefined>;
};

// Keyed by absolute path. The OS resolves file icons at native resolution
// (the host renders 2x a 16pt box), so entries never vary by display; a
// settled `undefined` (non-macOS host, or encoding failed) is deterministic
// and stays cached so reopening never re-asks the host.
let cacheByRPC = new WeakMap<RPCClient, Map<string | null, Promise<string | undefined>>>();

/**
 * Pass null for the generic folder icon when there is no local path.
 * The OS's own icon for the file at `path` (e.g. the real macOS folder icon
 * for a project directory) as a PNG data URI, fetched from the desktop host.
 *
 * Resolves `undefined` when the host yields nothing; never rejects. Results
 * are cached per path, but a failed call is evicted so a later open retries.
 */
export function fileIconDataUri(path: string | null, client = rpc): Promise<string | undefined> {
  let fileIconCache = cacheByRPC.get(client);
  if (!fileIconCache) {
    fileIconCache = new Map();
    cacheByRPC.set(client, fileIconCache);
  }
  let entry = fileIconCache.get(path);
  if (!entry) {
    const request: Promise<string | undefined> = (client as FileIconRPC).fileIconDataUri(path).then(
      // The RPC bridge may surface a missing icon as null; normalize it.
      (uri) => uri ?? undefined,
      () => {
        if (fileIconCache.get(path) === request) fileIconCache.delete(path);
        return undefined;
      },
    );
    entry = request;
    fileIconCache.set(path, entry);
  }
  return entry;
}

/** Test-only: clears the per-path cache between test cases. */
export function _resetFileIconDataUriCacheForTests(): void {
  cacheByRPC = new WeakMap();
}
