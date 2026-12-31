import { removeStoredItem, storedItem } from "@amber/lib/storage";
import type { FederatedProjectTarget } from "./federatedProjects";

const key = (id: string) => "amber:projects-folder:" + id;

export function projectsFolder(hostId: string) {
  return storedItem(localStorage, key(hostId)) || "~/projects";
}

export function saveProjectsFolder(hostId: string, value: string) {
  const path = value.trim();
  if (!path || path === "~/projects") removeStoredItem(localStorage, key(hostId));
  else localStorage.setItem(key(hostId), path);
}

export function validFolder(path: string) {
  return (
    /^(~|\/|~?\/.+)$/.test(path) &&
    !path.includes("//") &&
    !/[\r\n\0]/.test(path) &&
    !path.split("/").some((part) => part === "." || part === ".." || part.toLowerCase() === ".git")
  );
}

export function inFolder(folder: string, name: string) {
  return folder.replace(/\/+$/, "") + "/" + name;
}

export function checkoutPath({ hostId, workspace, checkoutPath }: FederatedProjectTarget) {
  if (checkoutPath) return checkoutPath;
  const project = workspace.project;
  const name = (project.nickname || project.name || "").trim();
  // Display names can come from another host. Keep them to a single component.
  const safe =
    name &&
    !/[\/\\\r\n\0]/.test(name) &&
    ![".", "..", ".git"].includes(name.toLowerCase()) &&
    new TextEncoder().encode(name).length <= 255;
  return inFolder(
    projectsFolder(hostId),
    safe ? name : "project-" + (project.projectId ?? "").replace(/[^a-z0-9]/gi, "").slice(0, 8),
  );
}
