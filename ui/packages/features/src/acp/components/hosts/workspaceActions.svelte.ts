import { formatError } from "@camber/lib/errors";
import { InfoMessageType } from "@camber/rpc";
import { getContext, setContext } from "svelte";
import { SvelteMap } from "svelte/reactivity";
import { DESKTOP_GIT_CHANGED_EVENT } from "../../features/DesktopGitChangesState.svelte";
import { getACPGithubRepo } from "../../features/GithubRepository.svelte";
import type { GitHubWorktreeStatus } from "../../github/githubStatus";
import { rpc } from "../../hostRpc";
import { getHostScope, type HostScope } from "../../hostScope";
import type { ACPNavProject } from "../../navTypes";
import { desktopHostEvents } from "../chat/desktopHostEvents";
import { LOCAL_WORKSPACE_HOST } from "./federatedProjects";
import type { FederatedWorkspaces } from "./FederatedWorkspaces.svelte";
import { WorkspaceCreation } from "./WorkspaceCreation.svelte";

const key = Symbol("workspace actions");

interface DraftActions {
  refreshProjects: () => Promise<void>;
  createWorktree: (hostId: string, path: string, creation: WorkspaceCreation) => Promise<string>;
}

export function getWorkspaceActions() {
  return getContext<ReturnType<typeof setWorkspaceActions> | undefined>(key);
}

// Capture the viewing Mac's repositories above the host-specific chat panes.
// A picker inside a remote pane can still select a checkout on this Mac.
export function setWorkspaceActions(
  federation: () => FederatedWorkspaces | undefined,
  draft?: DraftActions,
) {
  const localHost = getHostScope();
  const github = getACPGithubRepo();
  const changes = new SvelteMap<
    string,
    {
      name: string;
      path: string;
      hostId?: string;
      confirmedAgainst?: GitHubWorktreeStatus;
    }
  >();

  function statusFor(path: string, hostId?: string) {
    return hostId ? federation()?.statusFor(hostId, path) : github.worktreeStatusFor(path);
  }

  function branchChange(path: string, hostId?: string) {
    return changes.get(JSON.stringify([hostId, path]));
  }

  // Keep the confirmed name until the next status poll, including on remote
  // hosts where the catalog and Git status arrive separately.
  $effect(() => {
    for (const [id, change] of changes) {
      if (!("confirmedAgainst" in change)) continue;
      const status = statusFor(change.path, change.hostId);
      if (status && status !== change.confirmedAgainst) changes.delete(id);
    }
  });

  async function changeBranch(
    path: string,
    name: string | undefined,
    hostId: string | undefined,
    change: (host: HostScope) => Promise<void | { branch: string }>,
  ) {
    const id = JSON.stringify([hostId, path]);
    const pending = name ? { path, hostId, name } : undefined;
    if (pending) changes.set(id, pending);

    async function apply(host: HostScope) {
      const result = await change(host);
      const branch = result?.branch ?? name;
      if (branch) {
        changes.set(id, { path, hostId, name: branch, confirmedAgainst: statusFor(path, hostId) });
      }
      desktopHostEvents(host).dispatchEvent(new CustomEvent(DESKTOP_GIT_CHANGED_EVENT));
    }

    const model = federation();
    try {
      if (hostId) {
        if (!model) throw new Error("Remote host unavailable.");
        await model.withHost(hostId, (core) => apply(core.host));
      } else {
        await apply(localHost);
      }
    } catch (error) {
      if (pending && changes.get(id) === pending) changes.delete(id);
      rpc.showInfoMessage(
        formatError(error, { prefix: "Failed to change branch" }),
        InfoMessageType.error,
      );
    } finally {
      if (hostId) await model?.refreshCatalog(hostId, { force: true });
      else await github.refresh(undefined, { force: true });
    }
  }

  function renameBranch(path: string, branch: string, newBranch: string, hostId?: string) {
    return changeBranch(path, newBranch, hostId, (host) =>
      host.api.camberGitRenameBranch({ path, branch, newBranch }),
    );
  }

  const creations = new SvelteMap<string, WorkspaceCreation>();

  async function refreshProjects(hostId?: string) {
    if (hostId && hostId !== LOCAL_WORKSPACE_HOST) {
      const model = federation();
      if (model?.catalogs.some((entry) => entry.host.id === hostId && entry.online))
        await model.refreshCatalog(hostId, { force: true });
    } else {
      await draft?.refreshProjects();
    }
  }

  async function createWorkspace(
    id: string,
    root: ACPNavProject,
    hostId = LOCAL_WORKSPACE_HOST,
    selectLocal?: (path: string) => void,
  ) {
    if (!draft || creations.has(id)) return;
    const model = federation();
    const creation = new WorkspaceCreation(root.nickname || root.name);
    creation.prepare(root.path, !!root.setupScript?.trim());
    creations.set(id, creation);
    try {
      const path = await draft.createWorktree(hostId, root.path, creation);
      if (selectLocal) {
        selectLocal(path);
        return;
      }
      const workspace = model?.projects
        .flatMap((group) => group.workspaces)
        .find((w) => w.host.id === hostId && w.project.path === path);
      if (!model || !workspace) throw new Error("Could not open the new workspace.");
      // Follow the draft across panes without switching the foreground tab.
      model.draftWorkspaceSelections.set(id, { hostId, workspace });
      model.transferProgress.set(id, creation.completedProgress(path));
    } catch (error) {
      rpc.showInfoMessage(
        formatError(error, { prefix: "Failed to create workspace" }),
        InfoMessageType.error,
      );
    } finally {
      creations.delete(id);
    }
  }

  return setContext(key, {
    statusFor,
    branchChange,
    changeBranch,
    renameBranch,
    refreshProjects,
    creations,
    createWorkspace: draft && createWorkspace,
  });
}
