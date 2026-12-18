import type { ACPNavProject } from "../../navTypes";
import type { HostedWorkspace } from "../hosts/federatedProjects";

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
    const row = { key: JSON.stringify(["local", project.path]), project };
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
