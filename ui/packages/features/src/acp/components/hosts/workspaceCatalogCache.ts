import { removeStoredItem, storedItem } from "@amber/lib/storage";
import type { ACPNavConversation, ACPNavProject } from "../../navTypes";
import { ACP_CHAT_WORKSPACE_PATH } from "../../workspaceScope";
import type { RemoteWorkspaceCatalog } from "./federatedProjects";
import type { RemoteWorkspaceState } from "./remoteHosts";

const CACHE_KEY = "amber:federated-workspaces:v2";

type CachedProject = Pick<
  ACPNavProject,
  | "path"
  | "name"
  | "nickname"
  | "projectId"
  | "workspaceId"
  | "isWorktree"
  | "parentPath"
  | "displayOrder"
  | "createdAt"
>;

type CachedConversation = Pick<
  ACPNavConversation,
  "id" | "workspacePath" | "agentServer" | "title"
>;

interface CachedCatalog {
  homeDirectory?: string;
  projects: CachedProject[];
  conversations: CachedConversation[];
}

export function saveWorkspaceCache(catalogs: readonly RemoteWorkspaceCatalog[]) {
  try {
    const entries = catalogs.flatMap(({ host, state }) =>
      state ? [[host.id, cacheCatalog(state)]] : [],
    );
    localStorage.setItem(CACHE_KEY, JSON.stringify(Object.fromEntries(entries)));
  } catch {
    // Caching is optional when storage is unavailable or full.
  }
}

export function readWorkspaceCache(): Map<string, RemoteWorkspaceState> {
  try {
    removeStoredItem(localStorage, "amber:federated-workspaces:v1");
    const cache = JSON.parse(storedItem(localStorage, CACHE_KEY) ?? "{}") as Record<
      string,
      CachedCatalog
    >;
    return new Map(Object.entries(cache).map(([id, catalog]) => [id, restoreCatalog(catalog)]));
  } catch {
    return new Map();
  }
}

function cacheCatalog(state: RemoteWorkspaceState): CachedCatalog {
  const projects = state.projects.map(
    ({
      path,
      name,
      nickname,
      projectId,
      workspaceId,
      isWorktree,
      parentPath,
      displayOrder,
      createdAt,
    }) => ({
      path,
      name,
      nickname,
      projectId,
      workspaceId,
      isWorktree,
      parentPath,
      displayOrder,
      createdAt,
    }),
  );
  const visiblePaths = new Set(projects.map(({ path }) => path));
  visiblePaths.add(ACP_CHAT_WORKSPACE_PATH);
  const conversations = state.conversations
    .filter(
      ({ active, archived, workspacePath }) =>
        active && !archived && visiblePaths.has(workspacePath),
    )
    .map(({ id, workspacePath, agentServer, title, nickname }) => ({
      id,
      workspacePath,
      agentServer,
      title: nickname || title,
    }));
  return { projects, conversations, homeDirectory: state.homeDirectory };
}

function restoreCatalog(catalog: CachedCatalog): RemoteWorkspaceState {
  return {
    homeDirectory: typeof catalog.homeDirectory === "string" ? catalog.homeDirectory : undefined,
    projects: catalog.projects.map((project) => ({
      ...project,
      updatedAt: project.createdAt,
      collapsed: false,
    })),
    conversations: catalog.conversations.map((conversation) => ({
      ...conversation,
      cwd: conversation.workspacePath,
      workingDirectories: [],
      active: true,
      archived: false,
    })),
  };
}
