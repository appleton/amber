import {
  compareWorktreesByDisplayOrder,
  remoteConversationWorkspace,
  type ACPNavConversation,
  type ACPNavProject,
} from "../../navTypes";
import { projectLinkRepresentatives, type ProjectLink } from "./projectLinks";
import {
  hostSettings,
  type HostIconId,
  type RemoteHost,
  type RemoteWorkspaceState,
} from "./remoteHosts";

export const LOCAL_WORKSPACE_HOST = "local";

interface HostAvailability {
  online: boolean;
  status?: "checking" | "accessFailed" | "authorizing" | "storeChanged";
}

export function hostStatusLabel(host?: HostAvailability): string {
  if (!host || host.status === "checking") return "Checking…";
  if (host.status === "authorizing") return "Connecting…";
  return host.online ? "Online" : "Offline";
}

export interface WorkspaceHost extends HostAvailability {
  homeDirectory?: string;
  icon?: HostIconId;
  color?: string;
  id: string;
  name: string;
}

export interface RemoteWorkspaceCatalog extends HostAvailability {
  host: RemoteHost;
  refreshedAt?: number;
  error?: string;
  state?: RemoteWorkspaceState;
}

export interface HostedWorkspace {
  key: string;
  host: WorkspaceHost;
  project: ACPNavProject;
  conversations: ACPNavConversation[];
}

export type FederatedConversationTarget =
  | FederatedProjectTarget
  | { hostId: string; chat: true; workspace?: never };

export interface FederatedProjectTarget {
  chat?: false;
  checkoutPath?: string;
  destinationProjectId?: string;
  verifyImport?: () => Promise<boolean>;
  hostId: string;
  workspace: HostedWorkspace;
}

export function needsWorkspacePush(target?: FederatedConversationTarget) {
  return (
    !!target?.workspace &&
    target.hostId !== LOCAL_WORKSPACE_HOST &&
    target.workspace.host.id !== target.hostId &&
    !target.destinationProjectId
  );
}

export interface FederatedProject {
  key: string;
  project: ACPNavProject;
  localRootPath?: string;
  workspaces: HostedWorkspace[];
}

export const localHost: WorkspaceHost = {
  id: LOCAL_WORKSPACE_HOST,
  name: "This Mac",
  online: true,
};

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
        { id: host.id, ...hostSettings(host), online, status, homeDirectory: state.homeDirectory },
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
      const path =
        host.id === LOCAL_WORKSPACE_HOST
          ? conversation.workspacePath
          : remoteConversationWorkspace(conversation, projects, host.homeDirectory);
      const list = byWorkspace.get(path) ?? [];
      list.push(conversation);
      byWorkspace.set(path, list);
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
