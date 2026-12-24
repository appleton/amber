import { expect, it } from "vitest";
import type { ACPNavProject } from "../../navTypes";
import { groupFederatedProjects, type RemoteWorkspaceCatalog } from "./federatedProjects";
import { canLinkClones, destinationClones } from "./projectLinks";

function project(projectId?: string, path = "/repo"): ACPNavProject {
  return {
    projectId,
    path,
    name: "repo",
    collapsed: false,
    isWorktree: false,
    displayOrder: 0,
    createdAt: "",
    updatedAt: "",
  };
}

function catalog(id: string, ...projects: ACPNavProject[]): RemoteWorkspaceCatalog {
  return {
    host: { id, name: id, transport: "ssh", url: "https://host.test" },
    online: true,
    state: { projects, conversations: [] },
  };
}

it("keeps path and name collisions separate and requires two distinct IDs on different hosts", () => {
  const local = [project("a"), project("b", "/other")];
  const catalogs = [catalog("remote", project("c")), catalog("legacy", project())];
  const groups = groupFederatedProjects(local, catalogs);
  expect(groups).toHaveLength(4);
  const [a, b, c, legacy] = groups.map(({ workspaces }) => workspaces[0]);
  expect(canLinkClones(a, b, [])).toBe(false);
  expect(canLinkClones(a, legacy, [])).toBe(false);
  expect(canLinkClones(a, c, [])).toBe(true);
  expect(canLinkClones(a, c, [["a", "c"]])).toBe(false);
  expect(
    canLinkClones(a, c, [
      ["a", "bridge"],
      ["bridge", "c"],
    ]),
  ).toBe(false);
  expect(destinationClones(groups, a, "remote")).toEqual([]);
});

it("deduplicates worktrees, keeps independent destination choices, and prefers the exact ID", () => {
  const destination = catalog(
    "remote",
    project("b"),
    {
      ...project("b", "/repo-worktree"),
      parentPath: "/repo",
      isWorktree: true,
    },
    project("c", "/another"),
  );
  const links = [
    ["a", "b"],
    ["b", "c"],
  ] as const;
  const groups = groupFederatedProjects([project("a")], [destination], links);
  expect(groups).toHaveLength(1);
  const source = groups[0].workspaces[0];
  expect(destinationClones(groups, source, "remote").map(({ project }) => project.path)).toEqual([
    "/repo",
    "/another",
  ]);

  destination.state?.projects.push(project("a", "/same-id"));
  const withExactId = groupFederatedProjects([project("a")], [destination], links);
  expect(destinationClones(withExactId, source, "remote")).toEqual([]);
});
