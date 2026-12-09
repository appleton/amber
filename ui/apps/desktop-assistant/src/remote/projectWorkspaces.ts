import type { RemoteHostsApi } from "@camber/features/acp";
import { invoke } from "@tauri-apps/api/core";

import { openRemoteWorkspace } from "./workspacePromptSurface";

type WorkspaceApi = NonNullable<RemoteHostsApi["workspaces"]>;
type Catalog = Awaited<ReturnType<WorkspaceApi["list"]>>;

interface WorkspaceExport {
  projectId: string;
  commit: string;
  projectName: string;
  maxChunkBytes?: number;
  size: number;
}

function call<T>(hostId: string, operation: string, params: Record<string, unknown>): Promise<T> {
  return invoke<T>("project_host_call", { hostId, method: `camber/acpNav/${operation}`, params });
}

async function list(
  hostId: string,
  options?: { requestKeychainAccess?: boolean },
): Promise<Catalog> {
  const state = await invoke<Catalog>("project_host_call", {
    hostId,
    method: "camber/acpNav/list",
    params: {},
    ...(options?.requestKeychainAccess && { requestKeychainAccess: true }),
  });
  return { projects: state.projects ?? [], conversations: state.conversations ?? [] };
}

export const projectWorkspaces: WorkspaceApi = {
  list,
  revision(hostId, workspaceId) {
    return call(hostId, "workspaceRevision", { workspaceId });
  },
  open: openRemoteWorkspace,
  async transfer({
    sourceHostId,
    sourcePath,
    sourceWorkspaceId,
    expectedCommit,
    destinationHostId,
    destinationProjectId,
    requestId,
  }) {
    if (sourceHostId === destinationHostId) throw new Error("Choose another destination host.");
    const catalog = await list(sourceHostId);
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

    const { commit: baseCommit, maxChunkBytes } = await call<{
      commit?: string;
      maxChunkBytes?: number;
    }>(destinationHostId, "workspaceBundleBase", {
      projectId: destinationProjectId ?? source.projectId,
    });
    const snapshot = await call<WorkspaceExport>(sourceHostId, "exportWorkspace", {
      requestId,
      workspaceId: source.workspaceId,
      baseCommit,
      ...(expectedCommit === undefined ? {} : { expectedCommit }),
    });
    if (expectedCommit !== undefined && snapshot.commit !== expectedCommit) {
      throw new Error("The exported commit differs from the source revision shown.");
    }
    if (!Number.isSafeInteger(snapshot.size) || snapshot.size < 0) {
      throw new Error("The source returned an invalid workspace export size.");
    }
    const chunkSize = Math.min(snapshot.maxChunkBytes ?? 0, maxChunkBytes ?? 0, 3 * 1024 * 1024);
    let offset = 0;
    while (offset < snapshot.size) {
      const { data } = await call<{ data: string }>(sourceHostId, "readWorkspaceBundle", {
        requestId,
        offset,
        ...(Number.isSafeInteger(chunkSize) &&
          chunkSize > 0 && { maxBytes: Math.min(chunkSize, snapshot.size - offset) }),
      });
      const { nextOffset } = await call<{ nextOffset: number }>(
        destinationHostId,
        "writeWorkspaceBundle",
        {
          requestId,
          offset,
          data,
        },
      );
      if (!Number.isSafeInteger(nextOffset) || nextOffset <= offset || nextOffset > snapshot.size) {
        throw new Error("The destination returned an invalid transfer offset.");
      }
      offset = nextOffset;
    }

    const { path } = await call<{ path: string }>(destinationHostId, "importWorkspace", {
      requestId,
      projectId: destinationProjectId ?? snapshot.projectId,
      projectName: snapshot.projectName,
      commit: snapshot.commit,
      size: snapshot.size,
    });
    // Keep interrupted transfers available for retry. The helpers expire abandoned bundles.
    await Promise.allSettled(
      [sourceHostId, destinationHostId].map((hostId) =>
        call(hostId, "releaseWorkspaceBundle", { requestId }),
      ),
    );
    return { workspacePath: path };
  },
};
