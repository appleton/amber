import { storedItem } from "@amber/lib/storage";
import type { FederatedProject, HostedWorkspace } from "./federatedProjects";

export type ProjectLink = readonly [string, string];

export const PROJECT_LINKS_KEY = "amber:federated-project-links:v1";

export function readProjectLinks(): ProjectLink[] {
  try {
    const stored: unknown = JSON.parse(storedItem(localStorage, PROJECT_LINKS_KEY) ?? "[]");
    if (!Array.isArray(stored)) return [];
    return stored.filter(
      (link): link is ProjectLink =>
        Array.isArray(link) &&
        link.length === 2 &&
        link.every((id) => typeof id === "string" && id.trim() !== "") &&
        link[0] !== link[1],
    );
  } catch {
    return [];
  }
}

export function projectLinkRepresentatives(links: readonly ProjectLink[]): Map<string, string> {
  const representatives = new Map<string, string>();
  function root(id: string): string {
    let parent = representatives.get(id);
    while (parent !== undefined && parent !== id) {
      id = parent;
      parent = representatives.get(id);
    }
    return id;
  }

  for (const [left, right] of links) {
    const [first, second] = [root(left), root(right)].sort();
    representatives.set(first, first);
    representatives.set(second, first);
  }
  return new Map([...representatives.keys()].map((id) => [id, root(id)]));
}

/** One identified checkout per project ID and host, preferring its root. */
export function identifiedClones(workspaces: readonly HostedWorkspace[]): HostedWorkspace[] {
  const clones = new Map<string, HostedWorkspace>();
  for (const workspace of workspaces) {
    const id = workspace.project.projectId;
    if (!id?.trim()) continue;
    const key = JSON.stringify([workspace.host.id, id]);
    const previous = clones.get(key);
    if (!previous || (previous.project.isWorktree && !workspace.project.isWorktree)) {
      clones.set(key, workspace);
    }
  }
  return [...clones.values()];
}

export function destinationClones(
  projects: readonly FederatedProject[],
  source: HostedWorkspace | undefined,
  destinationHostId: string,
): HostedWorkspace[] {
  const sourceId = source?.project.projectId;
  if (!source || !sourceId?.trim() || source.host.id === destinationHostId) return [];
  const group = projects.find(({ workspaces }) => workspaces.some(({ key }) => key === source.key));
  const clones = identifiedClones(group?.workspaces ?? []).filter(
    ({ host }) => host.id === destinationHostId,
  );
  // The ordinary transfer already reuses a destination registered under the source ID.
  return clones.some(({ project }) => project.projectId === sourceId) ? [] : clones;
}

export function canLinkClones(
  source: HostedWorkspace,
  target: HostedWorkspace,
  links: readonly ProjectLink[],
): boolean {
  const sourceId = source.project.projectId;
  const targetId = target.project.projectId;
  if (!sourceId?.trim() || !targetId?.trim() || source.host.id === target.host.id) return false;
  const representatives = projectLinkRepresentatives(links);
  return (
    (representatives.get(sourceId) ?? sourceId) !== (representatives.get(targetId) ?? targetId)
  );
}

export function projectLinkOptions(
  group: FederatedProject,
  projects: readonly FederatedProject[],
  links: readonly ProjectLink[],
) {
  const sources = identifiedClones(group.workspaces);
  const clones = identifiedClones(projects.flatMap(({ workspaces }) => workspaces));
  const representatives = projectLinkRepresentatives(links);
  const groupLinks = links.filter(([left]) =>
    sources.some(
      ({ project }) =>
        project.projectId && representatives.get(project.projectId) === representatives.get(left),
    ),
  );
  const eligibleSources = sources.filter((from) =>
    clones.some((to) => canLinkClones(from, to, links)),
  );
  return { clones, groupLinks, eligibleSources };
}

export function cloneSelectionKey({ key, project }: HostedWorkspace): string {
  return JSON.stringify([key, project.projectId]);
}

export function cloneLabel({ project, host }: HostedWorkspace): string {
  return `${project.nickname || project.name} · ${host.name} · ${project.path}`;
}
