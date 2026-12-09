import {
  compareWorktreesByDisplayOrder,
  type ACPNavConversation,
  type ACPNavProject,
  type ACPNavState,
} from "../../navTypes";
import { projectLinkRepresentatives, type ProjectLink } from "./projectLinks";
import type { RemoteHost } from "./remoteHosts";

export const LOCAL_WORKSPACE_HOST = "local";

interface HostAvailability {
  online: boolean;
  status?: "checking" | "keychain" | "authorizing";
}

export function hostStatusLabel(host?: HostAvailability): string {
  if (!host || host.status === "checking") return "Checking…";
  if (host.status === "authorizing") return "Requesting access…";
  if (host.status === "keychain") return "Keychain access needed";
  return host.online ? "Online" : "Offline";
}

export interface WorkspaceHost extends HostAvailability {
  id: string;
  name: string;
}

export interface RemoteWorkspaceCatalog extends HostAvailability {
  host: RemoteHost;
  error?: string;
  state?: ACPNavState;
}

export interface HostedWorkspace {
  key: string;
  host: WorkspaceHost;
  project: ACPNavProject;
  conversations: ACPNavConversation[];
}

export interface FederatedConversationTarget {
  hostId: string;
  workspace: HostedWorkspace;
}

export interface FederatedProject {
  key: string;
  project: ACPNavProject;
  localRootPath?: string;
  workspaces: HostedWorkspace[];
}

const localHost: WorkspaceHost = { id: LOCAL_WORKSPACE_HOST, name: "This Mac", online: true };

export function groupFederatedProjects(
  localProjects: readonly ACPNavProject[],
  catalogs: readonly RemoteWorkspaceCatalog[],
  links: readonly ProjectLink[] = [],
): FederatedProject[] {
  const representatives = projectLinkRepresentatives(links);
  const groups = new Map<string, FederatedProject>();
  addHost(localHost, localProjects, []);
  for (const { host, online, status, state } of catalogs) {
    if (state)
      addHost(
        { id: host.id, name: host.name, online, status },
        state.projects,
        state.conversations,
      );
  }
  return [...groups.values()];

  function addHost(
    host: WorkspaceHost,
    projects: readonly ACPNavProject[],
    conversations: readonly ACPNavConversation[],
  ) {
    const byPath = new Map(projects.map((project) => [project.path, project]));
    const byWorkspace = new Map<string, ACPNavConversation[]>();
    for (const conversation of conversations) {
      if (conversation.archived || !conversation.active) continue;
      const list = byWorkspace.get(conversation.workspacePath) ?? [];
      list.push(conversation);
      byWorkspace.set(conversation.workspacePath, list);
    }
    const ordered = [
      ...projects.filter((project) => !project.isWorktree),
      ...projects.filter((project) => project.isWorktree).sort(compareWorktreesByDisplayOrder),
    ];
    for (const project of ordered) {
      const root = (project.parentPath && byPath.get(project.parentPath)) || project;
      const projectId = project.projectId || root.projectId;
      const key = projectId
        ? JSON.stringify(["project", representatives.get(projectId) ?? projectId])
        : JSON.stringify(["host", host.id, root.path]);
      let group = groups.get(key);
      if (!group) {
        group = {
          key,
          project: root,
          localRootPath: host.id === LOCAL_WORKSPACE_HOST ? root.path : undefined,
          workspaces: [],
        };
        groups.set(key, group);
      }
      group.workspaces.push({
        key: JSON.stringify([host.id, project.path]),
        host,
        project,
        conversations: byWorkspace.get(project.path) ?? [],
      });
    }
  }
}
