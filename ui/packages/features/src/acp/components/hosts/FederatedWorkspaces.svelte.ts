import type { GitHubWorktreeStatus } from "@camber/helperapi";
import { SvelteMap } from "svelte/reactivity";
import { extractErrorMessage } from "../../errors";
import type { ACPConversationRepository } from "../../features/ConversationRepository.svelte";
import type { ACPProjectRepository } from "../../features/ProjectRepository.svelte";
import type { ACPSessionRepository } from "../../features/SessionRepository.svelte";
import type { ACPWorktreeRepository } from "../../features/WorktreeRepository";
import type { HostScope } from "../../hostScope";
import { newConversationID, type ACPNavProject, type ACPNavState } from "../../navTypes";
import {
  groupFederatedProjects,
  LOCAL_WORKSPACE_HOST,
  needsWorkspacePush,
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
import type { RemoteHostsApi, RemoteWorkspacesApi, RemoteWorkspaceState } from "./remoteHosts";
import { WorkspacePush } from "./WorkspaceCreation.svelte";
import type { WorkspaceTransferProgress } from "./workspaceProgress";

import { RemoteComposerAgents } from "./RemoteComposerAgents.svelte";
import { readWorkspaceCache, saveWorkspaceCache } from "./workspaceCatalogCache";

function catalogErrorReason(cause: unknown): unknown {
  const data = cause && typeof cause === "object" && "data" in cause ? cause.data : undefined;
  return data && typeof data === "object" && "reason" in data ? data.reason : undefined;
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

interface WorkspaceRuntime {
  refreshAgents: () => Promise<unknown>;
  host: HostScope;
  acpConversationRepo: ACPConversationRepository;
  acpProjectRepo: ACPProjectRepository;
  acpRepo: ACPSessionRepository;
  acpWorktreeRepo: ACPWorktreeRepository;
}

export class FederatedWorkspaces {
  readonly runtimes = new SvelteMap<string, WorkspaceRuntime>();
  async withHost<T>(id: string, fn: (core: WorkspaceRuntime) => T | Promise<T>): Promise<T> {
    const runtime = this.runtimes.get(id);
    if (!this.catalogs.some((c) => c.host.id === id && c.online))
      throw new Error("This host is offline.");
    if (!runtime || runtime.host.hostId !== id) throw new Error("The host is still connecting.");
    return fn(runtime);
  }

  readonly agents = new RemoteComposerAgents();
  readonly draftTargets = new SvelteMap<string, FederatedConversationTarget>();
  readonly draftWorkspaceSelections = new SvelteMap<string, DraftWorkspaceSelection>();
  readonly draftAgentSelections = new SvelteMap<string, string>();
  unboundDraftId = $state(newConversationID());
  readonly submittingDrafts = new SvelteMap<string, FirstPromptSubmission>();
  readonly transferProgress = new SvelteMap<string, WorkspaceTransferProgress>();
  private readonly draftRouters = new Map<string, ReturnType<typeof createFirstPromptRouter>>();

  // The draft survives the move from the source checkout to the new workspace.
  // Keep the transfer here so navigating away never changes the foreground tab.
  readonly workspacePushes = new SvelteMap<string, WorkspacePush>();

  selectDraftWorkspace(id: string, next: DraftWorkspaceSelection | undefined) {
    if (this.transferProgress.get(id)?.stage === "open") this.transferProgress.delete(id);
    if (this.workspacePushes.get(id)?.error) this.workspacePushes.delete(id);
    if (next) this.draftWorkspaceSelections.set(id, next);
    else this.draftWorkspaceSelections.delete(id);
  }

  async startWorkspacePush(id: string, path: string) {
    const target = this.draftTargets.get(id);
    if (
      !target?.workspace ||
      !needsWorkspacePush(target) ||
      this.workspacePushes.has(id) ||
      this.submittingDrafts.has(id)
    )
      return;
    const { hostId, workspace: source } = target;
    const { project } = source;
    const creation = new WorkspacePush(project.nickname || project.name);
    creation.prepare(
      project.path,
      false,
      source.host.id === LOCAL_WORKSPACE_HOST ? "push" : "betweenHosts",
    );
    creation.progress = { ...creation.progress, pushPath: path };
    this.workspacePushes.set(id, creation);
    try {
      if (!this.catalogs.some((c) => c.host.id === hostId && c.online))
        throw new Error("The selected host is offline.");
      const current = this.projects
        .flatMap((group) => group.workspaces)
        .find(
          (w) =>
            w.key === source.key &&
            w.project.workspaceId === project.workspaceId &&
            w.project.projectId === project.projectId,
        );
      if (
        !current?.host.online ||
        current.project.isWorktree ||
        current.project.busy ||
        current.project.deleteRequested ||
        !project.workspaceId
      )
        throw new Error("The main checkout is unavailable.");
      const { workspacePath, workspaceId, acknowledge, verify } = await this.api.transfer(
        {
          sourceHostId: source.host.id,
          sourcePath: project.path,
          sourceWorkspaceId: project.workspaceId,
          destinationHostId: hostId,
          checkoutPath: path,
          requestId: creation.id,
        },
        creation.report,
        creation.controller.signal,
      );
      creation.finishing = true;
      if (!workspacePath?.trim()) throw new Error("The import returned no workspace path.");
      creation.report({
        stage: creation.progress.stage === "setup" ? "setup" : "create",
        output: "\nRefreshing projects…\n",
      });
      await this.refreshCatalog(hostId, { force: true });
      const workspace = this.projects
        .flatMap((group) => group.workspaces)
        .find(
          (w) =>
            w.host.id === hostId &&
            w.project.path === workspacePath &&
            !!workspaceId &&
            w.project.workspaceId === workspaceId &&
            !w.project.busy &&
            !w.project.deleteRequested,
        );
      if (!workspace?.host.online) throw new Error("Could not open the imported workspace.");
      const selected = this.draftTargets.get(id);
      if (selected?.hostId === hostId && selected.workspace?.key === source.key) {
        const next = { hostId, workspace, verifyImport: verify };
        this.draftWorkspaceSelections.set(id, next);
        this.draftTargets.set(id, next);
        this.transferProgress.set(id, creation.completedProgress(workspacePath));
        acknowledge?.();
      }
      this.workspacePushes.delete(id);
    } catch (cause) {
      if (creation.cancelling && cause === creation.controller.signal.reason) {
        this.workspacePushes.delete(id);
        void this.refreshCatalog(hostId, { force: true });
        return;
      }
      creation.error =
        "Failed to create workspace: " + extractErrorMessage(cause, "Could not push the project.");
    }
  }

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
    this.submittingDrafts.set(id, submission);
    try {
      const route =
        this.draftRouters.get(id) ??
        createFirstPromptRouter(id, (progress) => {
          if (progress) this.transferProgress.set(id, progress);
          else this.transferProgress.delete(id);
        });
      this.draftRouters.set(id, route);
      await route(target, submission, this, submitLocal, () => {
        if (this.draftTargets.get(id) !== target || !isCurrent()) {
          throw new Error("The destination or agent changed before the prompt could be sent.");
        }
      });
      this.draftRouters.delete(id);
      this.transferProgress.delete(id);
      if (remote && this.draftTargets.get(id) === target) {
        this.draftTargets.delete(id);
        this.draftAgentSelections.delete(id);
        this.draftWorkspaceSelections.delete(id);
        if (this.unboundDraftId === id) this.unboundDraftId = newConversationID();
      }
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

  private githubStatuses = new SvelteMap<string, Map<string, GitHubWorktreeStatus>>();

  statusFor(hostId: string, path: string) {
    return this.githubStatuses.get(hostId)?.get(path);
  }

  private async refreshStatuses(id: string, state: ACPNavState) {
    if (!this.api.worktreeStatuses) return;
    const paths = state.projects.map(({ path }) => path);
    if (!paths.length) {
      this.githubStatuses.delete(id);
      return;
    }
    try {
      const { statuses } = await this.api.worktreeStatuses(id, paths);
      // A host may have refreshed again or been forgotten while GitHub was responding.
      if (this.catalogs.find(({ host }) => host.id === id)?.state !== state) return;
      this.githubStatuses.set(id, new Map(statuses.map((status) => [status.path, status])));
    } catch {
      // GitHub may be unavailable even when the host is connected.
    }
  }

  async editWorkspace(
    { host, project }: HostedWorkspace,
    change: { name: string } | { remove: true },
  ) {
    if (!this.catalogs.some((catalog) => catalog.host.id === host.id && catalog.online))
      throw new Error("This host is unavailable.");
    const { projects } = await this.api.list(host.id);
    const current = projects.find(
      (item) => item.path === project.path && item.workspaceId === project.workspaceId,
    );
    if (
      !current ||
      current.busy ||
      current.deleteRequested ||
      current.isWorktree !== project.isWorktree
    )
      throw new Error("This workspace is no longer available.");
    if ("name" in change) {
      if (!this.api.renameProject) throw new Error("This host cannot rename workspaces.");
      await this.api.renameProject(host.id, project.path, change.name.trim());
    } else {
      if (!current.isWorktree) throw new Error("The main checkout can’t be deleted.");
      await this.withHost(host.id, async (core) => {
        if (core.host.hostId !== host.id) throw new Error("This host is unavailable.");
        const { path } = current;
        const projectRepo = core.acpProjectRepo;
        if (projectRepo.getWorktreeBusy(path)) throw new Error("This workspace is busy.");
        projectRepo.setWorktreeBusy(path, "tearing_down");
        try {
          await core.acpWorktreeRepo.removeWorktree(path, (kind) =>
            projectRepo.setWorktreeBusy(path, kind),
          );
        } finally {
          projectRepo.clearWorktreeBusy(path);
        }
        await Promise.all([
          projectRepo.refresh({ showLoading: false }),
          core.acpConversationRepo.refresh({ showLoading: false }),
        ]);
      });
    }
    await this.refreshCatalog(host.id, { force: true });
  }

  private requests = new Map<string, { done?: Promise<void> }>();
  private profilesGeneration = 0;
  private loadingProfiles = false;

  constructor(
    private profiles: RemoteHostsApi,
    readonly api: RemoteWorkspacesApi,
    readonly localProjects: () => readonly ACPNavProject[],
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
      this.githubStatuses.delete(forgottenId);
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
      for (const id of this.githubStatuses.keys()) {
        if (!enrolled.has(id)) this.githubStatuses.delete(id);
      }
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
    const token: { done?: Promise<void> } = {};
    this.requests.set(id, token);
    token.done = this.loadCatalog(existing, force, token);
    await token.done;
  }

  private async loadCatalog(
    existing: RemoteWorkspaceCatalog,
    force: boolean,
    token: { done?: Promise<void> },
  ) {
    const { id } = existing.host;
    try {
      let state: RemoteWorkspaceState;
      try {
        state = await this.api.list(id);
      } catch (cause) {
        if (this.requests.get(id) !== token || catalogErrorReason(cause) !== "keychainUnavailable")
          throw cause;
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
      void this.refreshStatuses(id, state);
      if (!existing.online) void this.agents.load(id, () => this.api.listAgents(id));
      saveWorkspaceCache(this.catalogs);
    } catch (cause) {
      if (this.requests.get(id) !== token) return;
      const reason = catalogErrorReason(cause);
      const accessFailed = reason === "keychainUnavailable";
      const error =
        accessFailed && existing.status === "accessFailed" && !force
          ? existing.error
          : extractErrorMessage(cause, "Could not load projects from this host.");
      this.catalogs = this.catalogs.map((catalog) =>
        catalog.host.id === id
          ? {
              ...catalog,
              online: false,
              status: accessFailed
                ? "accessFailed"
                : reason === "storeChanged"
                  ? "storeChanged"
                  : undefined,
              error,
            }
          : catalog,
      );
    } finally {
      // If a notification superseded this refresh, wait for its catalog
      // before the caller tries to open a just-imported workspace.
      const latest = this.requests.get(id);
      if (latest === token) this.requests.delete(id);
      else await latest?.done;
    }
  }
}
