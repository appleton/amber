import type { RemoteHostsApi, WorkspaceProgressEvent } from "@amber/features/acp";
import { removeStoredItem, storedItem } from "@amber/lib/storage";
import { Channel, invoke } from "@tauri-apps/api/core";

type WorkspaceApi = NonNullable<RemoteHostsApi["workspaces"]>;
type Catalog = Awaited<ReturnType<WorkspaceApi["list"]>>;

function call<T>(hostId: string, operation: string, params: Record<string, unknown>): Promise<T> {
  return invoke<T>("project_host_call", { hostId, method: `amber/acpNav/${operation}`, params });
}

async function list(
  hostId: string,
  options?: { requestKeychainAccess?: boolean },
): Promise<Catalog> {
  const state = await invoke<Catalog>("project_host_call", {
    hostId,
    method: "amber/acpNav/list",
    params: {},
    ...(options?.requestKeychainAccess && { requestKeychainAccess: true }),
  });
  return {
    projects: state.projects ?? [],
    conversations: state.conversations ?? [],
    homeDirectory: state.homeDirectory,
  };
}

// The source lookup is read-only. Let Cancel return to the draft even if
// that host hasn't answered yet, without starting a transfer on a late reply.
async function readSource<T>(read: () => Promise<T>, signal?: AbortSignal) {
  if (!signal) return read();
  signal.throwIfAborted();
  return new Promise<T>((resolve, reject) => {
    const cancel = () => reject(signal.reason);
    signal.addEventListener("abort", cancel, { once: true });
    void read()
      .then(resolve, reject)
      .finally(() => signal.removeEventListener("abort", cancel));
  });
}

export const projectWorkspaces: WorkspaceApi = {
  list,
  async listFolders(hostId, root) {
    const { entries } = await invoke<{
      entries: { kind: string; path: string; relativePath: string }[];
    }>("project_host_call", {
      hostId,
      method: "amber/workspaceFiles/list",
      params: { root, path: ".", includeGitIgnored: true },
    });
    return entries
      .filter((entry) => entry.kind === "directory")
      .map((entry) => ({ path: entry.path, name: entry.relativePath }));
  },
  worktreeStatuses(hostId, paths) {
    return invoke("project_host_call", {
      hostId,
      method: "amber/github/worktreeStatuses",
      params: { paths },
    });
  },
  prDetail(hostId, path) {
    return invoke("project_host_call", {
      hostId,
      method: "amber/github/prDetail",
      params: { path },
    });
  },
  prUrl(hostId, path) {
    return invoke("project_host_call", { hostId, method: "amber/github/prUrl", params: { path } });
  },
  async renameProject(hostId, path, name) {
    await call(hostId, "renameProject", { path, name });
  },
  async removeWorktree(hostId, path) {
    await call(hostId, "removeWorktree", { path });
  },
  listAgents(hostId) {
    return call(hostId, "listAgents", {});
  },
  async verifyAgent(hostId, agentServer) {
    await call(hostId, "verifyAgent", { agentServer });
  },
  revision(hostId, workspaceId) {
    return call(hostId, "workspaceRevision", { workspaceId });
  },
  async transfer(
    {
      sourceHostId,
      sourcePath,
      sourceWorkspaceId,
      expectedCommit,
      destinationHostId,
      destinationProjectId,
      checkoutPath,
      requestId,
    },
    onProgress,
    signal,
  ) {
    if (sourceHostId === destinationHostId) throw new Error("Choose another destination host.");
    const catalog = await readSource(() => list(sourceHostId), signal);
    signal?.throwIfAborted();
    const source = catalog.projects.find((project) =>
      sourceWorkspaceId ? project.workspaceId === sourceWorkspaceId : project.path === sourcePath,
    );
    if (!source?.workspaceId || !source.projectId) {
      throw new Error(
        "Refresh the project list and check that the source helper supports workspace transfers.",
      );
    }

    if (source.isWorktree) throw new Error("Choose the main checkout to transfer this project.");
    if (source.busy || source.deleteRequested)
      throw new Error("The source workspace is unavailable.");

    // An interrupted import may have published its checkout before registering
    // it. Only the original request can resume that directory. Keep the receipt
    // across app restarts, scoped to the exact source revision and destination.
    let receipt: string | undefined;
    if (checkoutPath && !destinationProjectId) {
      const workspaceId = source.workspaceId;
      expectedCommit ??= (
        await readSource(
          () => call<{ commit: string }>(sourceHostId, "workspaceRevision", { workspaceId }),
          signal,
        )
      ).commit;
      signal?.throwIfAborted();
      if (!expectedCommit) throw new Error("Could not determine the source commit.");
      receipt =
        "amber:pending-push:" +
        JSON.stringify([
          sourceHostId,
          workspaceId,
          source.projectId,
          expectedCommit,
          destinationHostId,
          checkoutPath,
        ]);
      requestId = storedItem(localStorage, receipt) ?? crypto.randomUUID();
      localStorage.setItem(receipt, requestId);
    }

    const channel = new Channel<WorkspaceProgressEvent>();
    const cancel = () => {
      void invoke("cancel_git_workspace_transfer", { requestId }).catch((error) => {
        console.warn("Could not cancel the workspace transfer", error);
      });
    };
    // Native progress begins once the request is registered. An earlier
    // cancellation must wait for that acknowledgement to avoid racing it.
    let registered = false;
    channel.onmessage = (event) => {
      if (!registered && signal) {
        registered = true;
        if (signal.aborted) cancel();
        else signal.addEventListener("abort", cancel, { once: true });
      }
      onProgress?.(event);
    };
    try {
      const result = await invoke<{ workspacePath: string; workspaceId: string } | null>(
        "transfer_git_workspace",
        {
          onProgress: channel,
          sourceHostId,
          sourceWorkspaceId: source.workspaceId,
          destinationHostId,
          destinationProjectId,
          checkoutPath,
          expectedCommit,
          requestId,
        },
      );
      // A successful checkout can finish just before cancellation wins the race.
      if (!result) throw signal?.reason ?? new Error("Workspace transfer cancelled.");
      // Only the adapter knows the effective ID after recovering a stored receipt.
      const verify = async () => {
        const { valid } = await call<{ valid: boolean }>(
          destinationHostId,
          "verifyWorkspaceImport",
          {
            requestId,
            workspaceId: result.workspaceId,
            workspacePath: result.workspacePath,
          },
        );
        return valid;
      };
      if (!receipt) return { ...result, verify };
      // A catalog refresh can fail after import. Keep the same request ID until
      // the caller has adopted the workspace, even across a desktop restart.
      const key = receipt;
      return {
        ...result,
        verify,
        acknowledge() {
          if (storedItem(localStorage, key) === requestId) removeStoredItem(localStorage, key);
        },
      };
    } catch (error) {
      // Only a definitive rejection invalidates the receipt. A lost reply
      // must still retry the original request, even across app restarts.
      const data = error && typeof error === "object" && "data" in error ? error.data : null;
      if (
        receipt &&
        data &&
        typeof data === "object" &&
        "reason" in data &&
        data.reason === "staleImport" &&
        storedItem(localStorage, receipt) === requestId
      ) {
        removeStoredItem(localStorage, receipt);
      }
      throw error;
    } finally {
      signal?.removeEventListener("abort", cancel);
      // Late channel deliveries must not restore a dismissed progress panel.
      channel.onmessage = () => {};
    }
  },
};
