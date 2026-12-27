import { fromPromise, success, waiting, type AsyncState } from "@camber/lib/async-state";
import { createContext } from "svelte";
import { SvelteMap } from "svelte/reactivity";
import type { WorkspaceCreation } from "../components/hosts/WorkspaceCreation.svelte";
import type { WorkspaceTransferProgress } from "../components/hosts/workspaceProgress";
import { normalizeACPError, type ACPRequestError } from "../errors";
import { getHostScope } from "../hostScope";
import {
  ACP_DESKTOP_PROJECTS_EVENT,
  ACP_WORKTREE_RENAMED_EVENT,
  type ACPNavProject,
  type ACPNavProjectSettings,
  type ACPProjectsState,
  type WorktreeBusyKind,
} from "../navTypes";

type NoSetters<T> = { readonly [K in keyof T]: T[K] };
interface ACPRefreshOptions {
  showLoading?: boolean;
}

export type ACPProjectRepository = NoSetters<ACPProjectRepositoryWriter>;

export class ACPProjectRepositoryWriter {
  private readonly api = getHostScope().api;

  // Transient worktree state is kept entirely in memory: the backend never
  // returns `busy`, so any UI state we want to show is layered on top of the
  // server snapshot in mergeTransientWorktrees(). We cache the latest
  // unmerged server snapshot so that overlay changes re-merge from a clean
  // baseline rather than re-merging an already-decorated list.
  private serverProjects: ACPNavProject[] = [];
  readonly workspaceCreations = new SvelteMap<string, WorkspaceCreation>();
  // Once the workspace is ready, only the draft opened for it should show the log.
  readonly draftWorkspaceProgress = new SvelteMap<string, WorkspaceTransferProgress>();
  private pendingWorktrees = new Map<string, ACPNavProject>();
  private busyWorktrees = new Map<string, WorktreeBusyKind>();
  private deleteRequested = new Set<string>();
  // Names the user chose for a worktree before its server row existed (or
  // while creation was still running). createWorktree upserts the row with the
  // generated name, so the rename is applied after creation to make the
  // user's name win.
  private pendingRenames = new Map<string, string>();
  // Settles the renameProject() promise of the latest deferred rename.
  private renameWaiters = new Map<
    string,
    { resolve: () => void; reject: (error: unknown) => void }
  >();

  refreshState = $state<AsyncState<ACPNavProject[], ACPRequestError>>(waiting);
  emitter = new EventTarget();

  // The last successfully merged snapshot. A default refresh() flips
  // refreshState to "loading" before the new list arrives; without this,
  // `projects` would transiently report [] mid-reload, which reads as "no
  // projects" to consumers (e.g. the desktop chat pane swaps the transcript
  // for the empty state and back, resetting scroll). Keeping the last list
  // visible during a reload avoids that flicker.
  private lastLoadedProjects = $state<ACPNavProject[]>([]);

  readonly projects = $derived(
    this.refreshState.status === "success"
      ? this.refreshState.value
      : this.refreshState.status === "loading"
        ? this.lastLoadedProjects
        : [],
  );

  readNavState() {
    return this.api.camberAcpNavList({});
  }

  async refresh({ showLoading = true }: ACPRefreshOptions = {}): Promise<void> {
    const result = await fromPromise(
      async () => {
        const state = await this.readNavState();
        return state.projects ?? [];
      },
      (state) => {
        if (!showLoading && state.status === "loading") return;
        if (state.status === "success") {
          this.applyProjects(state.value);
        } else {
          this.refreshState = state;
        }
      },
      { mapError: normalizeACPError },
    );

    if (result.status === "success") {
      this.emitState();
    }
  }

  async upsertProject(project: {
    path: string;
    name: string;
    isWorktree?: boolean;
    parentPath?: string;
  }): Promise<void> {
    if (!project.path) return;
    await this.api.camberAcpNavUpsertProject({
      path: project.path,
      name: project.name,
      isWorktree: project.isWorktree ?? false,
      parentPath: project.parentPath,
    });
    await this.refresh();
  }

  async removeProject(path: string): Promise<void> {
    this.applyProjects((await this.api.camberAcpNavRemoveProject({ path })).projects ?? []);
  }

  async renameProject(path: string, name: string): Promise<void> {
    const trimmed = name.trim();
    if (!path || !trimmed) return;
    if (this.pendingWorktrees.has(path)) {
      this.pendingRenames.set(path, trimmed);
      // A newer name supersedes the earlier one; its caller is done.
      this.renameWaiters.get(path)?.resolve();
      // Settles when the deferred rename settles (see clearWorktreeBusy).
      return new Promise<void>((resolve, reject) => {
        this.renameWaiters.set(path, { resolve, reject });
        this.reapplyOverlays();
      });
    }
    this.applyProjects(
      (await this.api.camberAcpNavRenameProject({ path, name: trimmed })).projects ?? [],
    );
  }

  async setProjectCollapsed(path: string, collapsed: boolean): Promise<void> {
    if (!path) return;
    this.applyProjects(
      (await this.api.camberAcpNavSetProjectCollapsed({ path, collapsed })).projects ?? [],
    );
  }

  async reorderProjects(paths: string[]): Promise<void> {
    this.applyProjects((await this.api.camberAcpNavReorderProjects({ paths })).projects ?? []);
  }

  async reorderWorktrees(parentPath: string, paths: string[]): Promise<void> {
    if (!parentPath) return;
    this.applyProjects(
      (await this.api.camberAcpNavReorderWorktrees({ parentPath, paths })).projects ?? [],
    );
  }

  async getProjectSettings(path: string): Promise<ACPNavProjectSettings | undefined> {
    if (!path) return undefined;
    return (await this.api.camberAcpNavGetProjectSettings({ path })).settings;
  }

  async listProjectIcons(path: string) {
    return this.api.camberAcpNavListProjectIcons({ path });
  }

  async setProjectIcon(path: string, iconPath: string, iconData?: string): Promise<void> {
    const { icon, iconRevision } = await this.api.camberAcpNavSetProjectIcon({
      path,
      iconPath,
      iconData,
    });
    this.applyProjects(
      this.serverProjects.map((project) =>
        project.path === path ? { ...project, icon, iconRevision } : project,
      ),
    );
  }

  async setProjectSettings(
    settings: ACPNavProjectSettings,
  ): Promise<ACPNavProjectSettings | undefined> {
    if (!settings.path) return undefined;
    const updated = (
      await this.api.camberAcpNavSetProjectSettings({
        path: settings.path,
        setupScript: settings.setupScript,
        teardownScript: settings.teardownScript,
        userPrompt: settings.userPrompt,
      })
    ).settings;
    if (!updated) return undefined;

    this.applyProjects(
      this.serverProjects.map((project) =>
        project.path === updated.path
          ? {
              ...project,
              setupScript: updated.setupScript,
              teardownScript: updated.teardownScript,
              userPrompt: updated.userPrompt,
            }
          : project,
      ),
    );
    return updated;
  }

  replaceProjects(projects: ACPNavProject[]): void {
    this.applyProjects(projects);
  }

  applyNavState(state: { projects?: ACPNavProject[] | null }): void {
    this.applyProjects(state.projects ?? []);
  }

  // Adds a placeholder worktree row that is rendered until the matching
  // server-side row appears. Used between prepareWorktree and createWorktree.
  addPendingWorktree(
    worktree: ACPNavProject,
    kind: WorktreeBusyKind = "creating",
    creation?: WorkspaceCreation,
  ): string {
    if (creation) this.workspaceCreations.set(worktree.path, creation);
    this.pendingWorktrees.set(worktree.path, worktree);
    this.busyWorktrees.set(worktree.path, kind);
    this.reapplyOverlays();
    return worktree.path;
  }

  setWorktreeBusy(path: string, kind: WorktreeBusyKind): void {
    this.busyWorktrees.set(path, kind);
    this.reapplyOverlays();
  }

  getWorktreeBusy(path: string): WorktreeBusyKind | undefined {
    return this.busyWorktrees.get(path);
  }

  requestDelete(path: string): void {
    this.deleteRequested.add(path);
    this.reapplyOverlays();
  }

  isDeleteRequested(path: string): boolean {
    return this.deleteRequested.has(path);
  }

  clearWorktreeBusy(path: string): void {
    this.workspaceCreations.delete(path);
    this.busyWorktrees.delete(path);
    this.pendingWorktrees.delete(path);
    this.deleteRequested.delete(path);
    this.reapplyOverlays();
    const rename = this.pendingRenames.get(path);
    if (rename !== undefined) void this.flushPendingRename(path, rename);
  }

  // Applies a rename queued while the worktree was pending. The overlay name
  // stays in place until the RPC settles so the row never flashes the
  // generated name; on failure the server name shows again and the error
  // reaches the original renameProject() caller.
  private async flushPendingRename(path: string, name: string): Promise<void> {
    const waiter = this.renameWaiters.get(path);
    this.renameWaiters.delete(path);
    const finish = () => {
      if (this.pendingRenames.get(path) === name) this.pendingRenames.delete(path);
    };
    const row = this.serverProjects.find((project) => project.path === path);
    if (!row || row.name === name) {
      finish();
      this.reapplyOverlays();
      waiter?.resolve();
      return;
    }
    try {
      const result = await this.api.camberAcpNavRenameProject({ path, name });
      finish();
      this.applyProjects(result.projects ?? []);
      waiter?.resolve();
    } catch (error) {
      finish();
      this.reapplyOverlays();
      console.error("Failed to apply workspace rename after creation", error);
      waiter?.reject(error);
    }
  }

  private reapplyOverlays(): void {
    this.applyProjects(this.serverProjects);
  }

  publicAPI(): ACPProjectRepository {
    return this as ACPProjectRepository;
  }

  // applyProjects accepts the canonical server-shape snapshot (no overlays).
  // Caching it lets later overlay changes re-merge without sneaking in
  // already-merged data.
  private applyProjects(projects: ACPNavProject[]): void {
    const renamed = this.renamedWorktreePaths(this.serverProjects, projects);
    const previous = new Map(this.serverProjects.map((project) => [project.path, project]));
    this.serverProjects = projects.map((project) => {
      const current = previous.get(project.path);
      if (current && (current.iconRevision ?? 0) > (project.iconRevision ?? 0)) {
        return { ...project, icon: current.icon, iconRevision: current.iconRevision };
      }
      return project;
    });
    const merged = this.mergeTransientWorktrees(this.serverProjects);
    this.lastLoadedProjects = merged;
    this.refreshState = success(merged);
    this.emitState();
    if (renamed.length > 0) {
      this.emitter.dispatchEvent(
        new CustomEvent<{ paths: string[] }>(ACP_WORKTREE_RENAMED_EVENT, {
          detail: { paths: renamed },
        }),
      );
    }
  }

  // Worktrees present in both snapshots whose display name changed. Compares
  // server snapshots (not the merged overlay) so a rename applied from any
  // source is seen, including a deferred rename whose overlay name was already
  // showing when the RPC result arrives. A rename also renames the git branch.
  private renamedWorktreePaths(before: ACPNavProject[], after: ACPNavProject[]): string[] {
    const previous = new Map(before.map((project) => [project.path, project]));
    const paths: string[] = [];
    for (const project of after) {
      const old = previous.get(project.path);
      if (!old || !project.isWorktree) continue;
      if ((old.nickname || old.name) !== (project.nickname || project.name)) {
        paths.push(project.path);
      }
    }
    return paths;
  }

  // Overlays in-memory transient state (busy kind, pending placeholders) onto
  // the latest snapshot from the server. The merge is the single source of
  // truth for the `busy` field — any inbound `busy` on a project is stripped
  // unless the path is currently tracked in busyWorktrees.
  private mergeTransientWorktrees(projects: ACPNavProject[]): ACPNavProject[] {
    const byPath = new Map(projects.map((project) => [project.path, project]));
    for (const [path, project] of this.pendingWorktrees) {
      if (!byPath.has(path)) {
        // Match the helper's insert order until the saved row takes over.
        // Existing siblings can already have negative display orders.
        let firstOrder = 0;
        for (const sibling of byPath.values()) {
          if (sibling.isWorktree && sibling.parentPath === project.parentPath) {
            firstOrder = Math.min(firstOrder, sibling.displayOrder);
          }
        }
        byPath.set(path, { ...project, displayOrder: firstOrder - 1 });
      }
    }
    const merged: ACPNavProject[] = [];
    for (const project of byPath.values()) {
      const { busy: _dropBusy, deleteRequested: _dropDeleteRequested, ...baseProject } = project;
      const renamed = this.pendingRenames.get(project.path);
      if (renamed !== undefined) baseProject.name = renamed;
      const busy = this.busyWorktrees.get(project.path);
      const requestedDelete = this.deleteRequested.has(project.path);
      if (busy || requestedDelete) {
        merged.push({
          ...baseProject,
          ...(busy ? { busy } : {}),
          ...(requestedDelete ? { deleteRequested: true } : {}),
        });
      } else {
        merged.push(baseProject);
      }
    }
    return merged;
  }

  private emitState(): void {
    this.emitter.dispatchEvent(
      new CustomEvent<ACPProjectsState>(ACP_DESKTOP_PROJECTS_EVENT, {
        detail: { projects: this.projects },
      }),
    );
  }
}

const [getACPProjectContext, setACPProjectRepositoryContext] =
  createContext<ACPProjectRepository>();

export { getACPProjectContext };

export function setACPProjectContext(): ACPProjectRepositoryWriter {
  const repo = new ACPProjectRepositoryWriter();
  setACPProjectRepositoryContext(repo.publicAPI());
  return repo;
}

export { setACPProjectRepositoryContext as _setACPProjectContextForTests };

export function getACPProjectRepo(): ACPProjectRepository {
  return getACPProjectContext();
}
