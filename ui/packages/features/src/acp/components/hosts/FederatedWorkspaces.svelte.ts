import { SvelteMap } from "svelte/reactivity";
import { extractErrorMessage } from "../../errors";
import type { ACPNavProject } from "../../navTypes";
import {
  groupFederatedProjects,
  type FederatedConversationTarget,
  type HostedWorkspace,
  type RemoteWorkspaceCatalog,
} from "./federatedProjects";
import { createFirstPromptRouter, type FirstPromptSubmission } from "./firstPromptRouter";
import {
  canLinkClones,
  PROJECT_LINKS_KEY,
  readProjectLinks,
  type ProjectLink,
} from "./projectLinks";
import type { RemoteHostsApi, RemoteWorkspacesApi } from "./remoteHosts";

import { readWorkspaceCache, saveWorkspaceCache } from "./workspaceCatalogCache";

const REFRESH_INTERVAL_MS = 30_000;

export interface FederatedComposer {
  federation: FederatedWorkspaces;
  submitLocal: (
    path: string,
    submission: FirstPromptSubmission,
    conversationId: string,
  ) => Promise<void>;
}

export class FederatedWorkspaces {
  readonly draftTargets = new SvelteMap<string, FederatedConversationTarget>();
  private readonly draftRouters = new Map<string, ReturnType<typeof createFirstPromptRouter>>();

  async submitDraft(
    id: string,
    submission: FirstPromptSubmission,
    submitLocal: FederatedComposer["submitLocal"],
  ) {
    const target = this.draftTargets.get(id);
    if (!target) throw new Error("Choose a workspace for this conversation.");
    const route = this.draftRouters.get(id) ?? createFirstPromptRouter();
    this.draftRouters.set(id, route);
    await route(target, submission, this, submitLocal);
    this.draftRouters.delete(id);
    if (target.hostId !== "local") void this.refreshCatalog(target.hostId, { force: true });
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

  async refreshCatalog(id: string, { force = false, requestKeychainAccess = false } = {}) {
    const existing = this.catalogs.find(({ host }) => host.id === id);
    if (!existing || (this.requests.has(id) && (!force || existing.status === "authorizing")))
      return;
    const token = Symbol();
    this.requests.set(id, token);
    try {
      if (requestKeychainAccess) {
        this.catalogs = this.catalogs.map((catalog) =>
          catalog.host.id === id
            ? { ...catalog, status: "authorizing", error: undefined }
            : catalog,
        );
      }
      const state = requestKeychainAccess
        ? await this.api.list(id, { requestKeychainAccess: true })
        : await this.api.list(id);
      if (this.requests.get(id) !== token) return;
      this.catalogs = this.catalogs.map((catalog) =>
        catalog.host.id === id
          ? { ...catalog, state, online: true, status: undefined, error: undefined }
          : catalog,
      );
      saveWorkspaceCache(this.catalogs);
    } catch (cause) {
      if (this.requests.get(id) !== token) return;
      const data = cause && typeof cause === "object" && "data" in cause ? cause.data : undefined;
      const needsKeychain =
        data &&
        typeof data === "object" &&
        "reason" in data &&
        data.reason === "keychainUnavailable";
      const error = extractErrorMessage(cause, "Could not load projects from this host.");
      this.catalogs = this.catalogs.map((catalog) =>
        catalog.host.id === id
          ? {
              ...catalog,
              online: false,
              status: needsKeychain ? "keychain" : undefined,
              error:
                needsKeychain && !requestKeychainAccess
                  ? catalog.status === "keychain"
                    ? catalog.error
                    : undefined
                  : error,
            }
          : catalog,
      );
    } finally {
      if (this.requests.get(id) === token) this.requests.delete(id);
    }
  }
}
