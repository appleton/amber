import { SvelteMap } from "svelte/reactivity";
import { extractErrorMessage } from "../../errors";
import { newConversationID, type ACPNavProject, type ACPNavState } from "../../navTypes";
import {
  groupFederatedProjects,
  LOCAL_WORKSPACE_HOST,
  type FederatedConversationTarget,
  type HostedWorkspace,
  type RemoteWorkspaceCatalog,
} from "./federatedProjects";
import {
  createFirstPromptRouter,
  type FirstPromptSubmission,
  type WorkspaceTransferProgress,
} from "./firstPromptRouter";
import {
  canLinkClones,
  PROJECT_LINKS_KEY,
  readProjectLinks,
  type ProjectLink,
} from "./projectLinks";
import type { RemoteHostsApi, RemoteWorkspacesApi } from "./remoteHosts";

import { RemoteComposerAgents } from "./RemoteComposerAgents.svelte";
import { readWorkspaceCache, saveWorkspaceCache } from "./workspaceCatalogCache";

function isKeychainUnavailable(cause: unknown): boolean {
  const data = cause && typeof cause === "object" && "data" in cause ? cause.data : undefined;
  return (
    !!data && typeof data === "object" && "reason" in data && data.reason === "keychainUnavailable"
  );
}

const REFRESH_INTERVAL_MS = 30_000;

export interface FederatedComposer {
  onAddHost: () => void;
  federation: FederatedWorkspaces;
  submitLocal: (
    path: string,
    submission: FirstPromptSubmission,
    conversationId: string,
  ) => Promise<void>;
}

export interface DraftWorkspaceSelection {
  hostId: string;
  workspace?: HostedWorkspace;
  chat?: boolean;
}

export class FederatedWorkspaces {
  readonly agents = new RemoteComposerAgents();
  readonly draftTargets = new SvelteMap<string, FederatedConversationTarget>();
  readonly draftWorkspaceSelections = new SvelteMap<string, DraftWorkspaceSelection>();
  readonly draftAgentSelections = new SvelteMap<string, string>();
  unboundDraftId = $state(newConversationID());
  readonly submittingDrafts = new SvelteMap<string, "verifyingAgent" | "sending">();
  readonly transferProgress = new SvelteMap<string, WorkspaceTransferProgress>();
  private readonly draftRouters = new Map<string, ReturnType<typeof createFirstPromptRouter>>();

  async submitDraft(
    id: string,
    submission: FirstPromptSubmission,
    submitLocal: FederatedComposer["submitLocal"],
    isCurrent: () => boolean = () => true,
  ) {
    if (this.submittingDrafts.has(id)) throw new Error("This prompt is already being sent.");
    const target = this.draftTargets.get(id);
    if (!target) throw new Error("Choose a workspace for this conversation.");
    const remote = target.hostId !== LOCAL_WORKSPACE_HOST;
    this.submittingDrafts.set(id, remote ? "verifyingAgent" : "sending");
    try {
      const route =
        this.draftRouters.get(id) ??
        createFirstPromptRouter((progress) => {
          if (progress) this.transferProgress.set(id, progress);
          else this.transferProgress.delete(id);
        });
      this.draftRouters.set(id, route);
      await route(target, submission, this, submitLocal, () => {
        if (this.draftTargets.get(id) !== target || !isCurrent()) {
          throw new Error("The destination or agent changed before the prompt could be sent.");
        }
        this.submittingDrafts.set(id, "sending");
      });
      this.draftRouters.delete(id);
      if (remote) void this.refreshCatalog(target.hostId, { force: true });
    } finally {
      this.submittingDrafts.delete(id);
    }
  }

  catalogs = $state.raw<RemoteWorkspaceCatalog[]>([]);
  private links = $state.raw<ProjectLink[]>(readProjectLinks());
  get projectLinks(): readonly ProjectLink[] {
    return this.links;
  }
  projects = $derived.by(() =>
    groupFederatedProjects(this.localProjects(), this.catalogs, this.links),
  );

  linkProjects(selectedSource: HostedWorkspace, selectedTarget: HostedWorkspace) {
    const workspaces = this.projects.flatMap(({ workspaces }) => workspaces);
    const current = (selected: HostedWorkspace) =>
      workspaces.find(
        ({ key, project }) =>
          key === selected.key && project.projectId === selected.project.projectId,
      );
    const source = current(selectedSource);
    const target = current(selectedTarget);
    const links = readProjectLinks();
    const sourceId = source?.project.projectId;
    const targetId = target?.project.projectId;
    if (source && target && sourceId && targetId && canLinkClones(source, target, links)) {
      this.saveProjectLinks([...links, [sourceId, targetId]]);
      return;
    }
    throw new Error("Choose two separate projects on different hosts.");
  }

  unlinkProjects([left, right]: ProjectLink) {
    this.saveProjectLinks(
      readProjectLinks().filter(
        ([a, b]) => !(a === left && b === right) && !(a === right && b === left),
      ),
    );
  }

  private saveProjectLinks(links: ProjectLink[]) {
    localStorage.setItem(PROJECT_LINKS_KEY, JSON.stringify(links));
    this.links = links;
  }
  private requests = new Map<string, symbol>();
  private profilesGeneration = 0;
  private loadingProfiles = false;

  constructor(
    private profiles: RemoteHostsApi,
    readonly api: RemoteWorkspacesApi,
    private localProjects: () => readonly ACPNavProject[],
  ) {}

  start() {
    const poll = () => {
      if (!this.loadingProfiles) void this.refresh();
    };
    poll();
    const interval = setInterval(poll, REFRESH_INTERVAL_MS);
    const syncLinks = (event: StorageEvent) => {
      if (event.key === PROJECT_LINKS_KEY || event.key === null) this.links = readProjectLinks();
    };
    window.addEventListener("focus", poll);
    window.addEventListener("storage", syncLinks);
    return () => {
      clearInterval(interval);
      window.removeEventListener("focus", poll);
      window.removeEventListener("storage", syncLinks);
      ++this.profilesGeneration;
      this.requests.clear();
    };
  }

  profilesChanged = (forgottenId?: string) => {
    if (forgottenId) {
      this.agents.forget(forgottenId);
      this.requests.delete(forgottenId);
      this.catalogs = this.catalogs.filter(({ host }) => host.id !== forgottenId);
      saveWorkspaceCache(this.catalogs);
    }
    void this.refresh();
  };

  async refresh() {
    const generation = ++this.profilesGeneration;
    this.loadingProfiles = true;
    try {
      const hosts = await this.profiles.list();
      if (generation !== this.profilesGeneration) return;
      const enrolled = new Set(hosts.map(({ id }) => id));
      for (const { host } of this.catalogs) if (!enrolled.has(host.id)) this.agents.forget(host.id);
      for (const id of this.requests.keys()) {
        if (!enrolled.has(id)) this.requests.delete(id);
      }
      const previous = new Map(this.catalogs.map((catalog) => [catalog.host.id, catalog]));
      const cached = readWorkspaceCache();
      this.catalogs = hosts.map((host) => {
        const catalog = previous.get(host.id);
        return {
          host,
          online: catalog?.online ?? false,
          status: catalog ? catalog.status : "checking",
          error: catalog?.error,
          refreshedAt: catalog?.refreshedAt,
          state: catalog?.state ?? cached.get(host.id),
        };
      });
      saveWorkspaceCache(this.catalogs);
      for (const host of hosts) void this.refreshCatalog(host.id);
    } catch {
      // Keep the last confirmed enrolments when the profile store is unavailable.
    } finally {
      if (generation === this.profilesGeneration) this.loadingProfiles = false;
    }
  }

  refreshCatalogIfStale(id: string) {
    const catalog = this.catalogs.find(({ host }) => host.id === id);
    if (
      catalog?.online &&
      catalog.refreshedAt &&
      Date.now() - catalog.refreshedAt < REFRESH_INTERVAL_MS
    )
      return;
    return this.refreshCatalog(id);
  }

  async refreshCatalog(id: string, { force = false } = {}) {
    const existing = this.catalogs.find(({ host }) => host.id === id);
    if (!existing || (this.requests.has(id) && (!force || existing.status === "authorizing")))
      return;
    const token = Symbol();
    this.requests.set(id, token);
    try {
      let state: ACPNavState;
      try {
        state = await this.api.list(id);
      } catch (cause) {
        if (this.requests.get(id) !== token || !isKeychainUnavailable(cause)) throw cause;
        // After a declined prompt, polls still notice newly granted access silently.
        // Only an explicit retry should bring the system dialog back.
        if (existing.status === "accessFailed" && !force) throw cause;
        this.catalogs = this.catalogs.map((catalog) =>
          catalog.host.id === id
            ? { ...catalog, online: false, status: "authorizing", error: undefined }
            : catalog,
        );
        state = await this.api.list(id, { requestKeychainAccess: true });
      }
      if (this.requests.get(id) !== token) return;
      this.catalogs = this.catalogs.map((catalog) =>
        catalog.host.id === id
          ? {
              ...catalog,
              state,
              online: true,
              status: undefined,
              error: undefined,
              refreshedAt: Date.now(),
            }
          : catalog,
      );
      if (!existing.online) void this.agents.load(id, () => this.api.listAgents(id));
      saveWorkspaceCache(this.catalogs);
    } catch (cause) {
      if (this.requests.get(id) !== token) return;
      const accessFailed = isKeychainUnavailable(cause);
      const error =
        accessFailed && existing.status === "accessFailed" && !force
          ? existing.error
          : extractErrorMessage(cause, "Could not load projects from this host.");
      this.catalogs = this.catalogs.map((catalog) =>
        catalog.host.id === id
          ? {
              ...catalog,
              online: false,
              status: accessFailed ? "accessFailed" : undefined,
              error,
            }
          : catalog,
      );
    } finally {
      if (this.requests.get(id) === token) this.requests.delete(id);
    }
  }
}
