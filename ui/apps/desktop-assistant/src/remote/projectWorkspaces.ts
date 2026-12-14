import type { RemoteHostsApi } from "@camber/features/acp";
import { invoke } from "@tauri-apps/api/core";

import {
  openRemoteAgentSettings,
  openRemoteWorkspace,
  signInRemoteAgent,
} from "./workspacePromptSurface";

type WorkspaceApi = NonNullable<RemoteHostsApi["workspaces"]>;
type Catalog = Awaited<ReturnType<WorkspaceApi["list"]>>;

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
  return {
    projects: state.projects ?? [],
    conversations: state.conversations ?? [],
    homeDirectory: state.homeDirectory,
  };
}

export const projectWorkspaces: WorkspaceApi = {
  list,
  worktreeStatuses(hostId, paths) {
    return invoke("project_host_call", {
      hostId,
      method: "camber/github/worktreeStatuses",
      params: { paths },
    });
  },
  prDetail(hostId, path) {
    return invoke("project_host_call", {
      hostId,
      method: "camber/github/prDetail",
      params: { path },
    });
  },
  prUrl(hostId, path) {
    return invoke("project_host_call", { hostId, method: "camber/github/prUrl", params: { path } });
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
  open: openRemoteWorkspace,
  signInAgent: signInRemoteAgent,
  openAgentSettings: openRemoteAgentSettings,
  async transfer(
    {
      sourceHostId,
      sourcePath,
      sourceWorkspaceId,
      expectedCommit,
      destinationHostId,
      destinationProjectId,
      requestId,
    },
    onSourceChecked,
  ) {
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

    onSourceChecked?.();
    return invoke<{ workspacePath: string }>("transfer_git_workspace", {
      sourceHostId,
      sourceWorkspaceId: source.workspaceId,
      destinationHostId,
      destinationProjectId,
      expectedCommit,
      requestId,
    });
  },
};
