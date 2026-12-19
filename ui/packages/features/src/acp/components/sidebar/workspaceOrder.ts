import { worktreeBlocksUI, type ACPNavProject } from "../../navTypes";
import { LOCAL_WORKSPACE_HOST, type HostedWorkspace } from "../hosts/federatedProjects";

export interface SidebarWorkspace {
  key: string;
  project: ACPNavProject;
  remote?: HostedWorkspace;
}

// The helper orders only child worktrees. Insert main checkouts and linked
// hosts at their saved positions without changing the order of project roots.
export function orderedWorkspaces(
  local: ACPNavProject[],
  remote: HostedWorkspace[],
  slots: ReadonlyMap<string, number>,
): SidebarWorkspace[] {
  const rows: SidebarWorkspace[] = [];
  const positioned: SidebarWorkspace[] = [];
  for (const project of local) {
    const row = { key: JSON.stringify([LOCAL_WORKSPACE_HOST, project.path]), project };
    if (!project.isWorktree && slots.has(row.key)) positioned.push(row);
    else rows.push(row);
  }
  for (const workspace of remote) {
    const row = { key: workspace.key, project: workspace.project, remote: workspace };
    if (slots.has(row.key)) positioned.push(row);
    else rows.push(row);
  }
  const index = (row: SidebarWorkspace) => slots.get(row.key)!;
  for (const row of positioned.sort((a, b) => index(a) - index(b))) {
    rows.splice(index(row), 0, row);
  }
  return rows;
}

export function workspaceBlocked(project: ACPNavProject): boolean {
  return (
    project.deleteRequested === true ||
    (project.busy !== undefined && worktreeBlocksUI(project.busy))
  );
}

export function workspaceTitle(project: ACPNavProject, status?: { branch: string }): string {
  // Use the navigation snapshot until the first full status arrives. An
  // explicit empty branch from Git supersedes the snapshot after detaching.
  const branch = status?.branch ?? project.branch;
  if (branch) return branch;
  // A missing status can also mean the host is offline or still loading.
  if (!status && !project.isWorktree) return "Main checkout";
  return project.path.split("/").filter(Boolean).at(-1) || project.path;
}

export function workspaceHeading(branch: string, hostName?: string): string {
  return hostName ? `${branch} on ${hostName}` : branch;
}
