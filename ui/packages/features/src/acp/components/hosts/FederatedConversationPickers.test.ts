import { fireEvent, render, screen, waitFor } from "@testing-library/svelte";
import { tick } from "svelte";
import { afterEach, expect, it, vi } from "vitest";
import type { ACPNavProject } from "../../navTypes";
import FederatedConversationPickers from "./FederatedConversationPickers.svelte";
import type { FederatedConversationTarget, RemoteWorkspaceCatalog } from "./federatedProjects";
import { FederatedWorkspaces } from "./FederatedWorkspaces.svelte";

function project(
  path: string,
  projectId: string,
  overrides: Partial<ACPNavProject> = {},
): ACPNavProject {
  return {
    name: path.split("/").at(-1)!,
    path,
    projectId,
    workspaceId: path,
    createdAt: "",
    updatedAt: "",
    displayOrder: 0,
    collapsed: false,
    isWorktree: false,
    ...overrides,
  };
}

function catalog(id: string, projects: ACPNavProject[], online = true): RemoteWorkspaceCatalog {
  return {
    host: { id, name: id, url: `https://${id}.test`, transport: "ssh" },
    online,
    state: { projects, conversations: [] },
  };
}

const main = project("/local/Amber", "amber");
const worktree = project("/local/Inline", "amber", { isWorktree: true, parentPath: main.path });
const remoteMain = project("/server/Amber", "amber");
const remoteTree = project("/server/Catalog", "amber", {
  isWorktree: true,
  parentPath: remoteMain.path,
});

function fixture(catalogs: RemoteWorkspaceCatalog[], initialTarget?: FederatedConversationTarget) {
  const profiles = {
    list: vi.fn(),
    open: vi.fn(),
    forget: vi.fn(),
    update: vi.fn(),
    setup: { listSshHosts: vi.fn(), start: vi.fn(), cancel: vi.fn(), subscribe: vi.fn() },
  };
  const api = {
    list: vi.fn(async (id: string) => {
      const catalog = catalogs.find(({ host }) => host.id === id);
      if (!catalog?.online || !catalog.state) throw new Error("Host is offline.");
      return catalog.state;
    }),
    open: vi.fn(),
    transfer: vi.fn(),
  };
  const federation = new FederatedWorkspaces(profiles, api, () => [main, worktree]);
  federation.catalogs = catalogs;
  const onPendingTarget = vi.fn<(target: FederatedConversationTarget | null) => void>();
  const onUnavailable = vi.fn<(unavailable: boolean) => void>();
  const onLocalProject = vi.fn();
  const onLocalChat = vi.fn();
  const onAddProject = vi.fn();
  const props = {
    federation,
    initialTarget,
    cwd: worktree.path,
    isChat: false,
    onPendingTarget,
    onUnavailable,
    onLocalProject,
    onLocalChat,
    onAddProject,
  };
  return {
    ...render(FederatedConversationPickers, { props }),
    ...props,
    api,
  };
}

function picker(name: "Host" | "Project") {
  return screen.getByRole<HTMLSelectElement>("combobox", { name });
}

async function choose(name: "Host" | "Project", label: string) {
  const option = screen.getByRole<HTMLOptionElement>("option", { name: label });
  await fireEvent.change(picker(name), { target: { value: option.value } });
}

afterEach(() => localStorage.clear());

it("starts in the draft worktree and delegates local choices without routing a prompt", async () => {
  const {
    rerender,
    onLocalProject,
    onLocalChat,
    onAddProject,
    onPendingTarget,
    onUnavailable,
    api,
  } = fixture([]);
  expect(picker("Host")).toHaveDisplayValue("This Mac");
  expect(picker("Project").selectedOptions[0]).toHaveTextContent("Inline");
  expect(onPendingTarget).toHaveBeenCalledExactlyOnceWith(null);
  expect(onUnavailable).toHaveBeenLastCalledWith(false);

  await choose("Project", "Amber");
  expect(onLocalProject).toHaveBeenCalledExactlyOnceWith(main.path);
  expect(onUnavailable).toHaveBeenLastCalledWith(true);
  await rerender({ cwd: main.path });
  expect(onUnavailable).toHaveBeenLastCalledWith(false);
  expect(onPendingTarget).toHaveBeenCalledTimes(1);

  await choose("Project", "Chat");
  expect(onLocalChat).toHaveBeenCalledTimes(1);
  await rerender({ isChat: true });
  expect(picker("Project")).toHaveDisplayValue("Chat");
  expect(onUnavailable).toHaveBeenLastCalledWith(false);
  await choose("Project", "Add Project…");
  expect(onAddProject).toHaveBeenCalledTimes(1);
  expect(picker("Project")).toHaveDisplayValue("Chat");
  expect(api.open).not.toHaveBeenCalled();
  expect(api.transfer).not.toHaveBeenCalled();
});

it("chooses a destination checkout directly and keeps destination worktrees selectable", async () => {
  const { onPendingTarget, onLocalProject, onUnavailable, api } = fixture([
    catalog("Build Mac", [remoteMain, remoteTree]),
  ]);

  await choose("Host", "Build Mac");
  expect(picker("Project")).toHaveDisplayValue("Amber");
  expect(onPendingTarget).toHaveBeenLastCalledWith(
    expect.objectContaining({
      hostId: "Build Mac",
      workspace: expect.objectContaining({ project: remoteMain }),
    }),
  );
  expect(api.list).toHaveBeenCalledExactlyOnceWith("Build Mac");

  await choose("Project", "Catalog");
  expect(onPendingTarget).toHaveBeenLastCalledWith(
    expect.objectContaining({
      hostId: "Build Mac",
      workspace: expect.objectContaining({ project: remoteTree }),
    }),
  );
  expect(onUnavailable).toHaveBeenLastCalledWith(false);
  expect(screen.queryByRole("option", { name: "Inline" })).toBeNull();
  expect(screen.queryByRole("option", { name: "Chat" })).toBeNull();

  await choose("Host", "This Mac");
  expect(picker("Project").selectedOptions[0]).toHaveTextContent("Inline");
  expect(onPendingTarget).toHaveBeenLastCalledWith(null);
  expect(onLocalProject).not.toHaveBeenCalled();
});

it("uses the local main checkout for a push and a deterministic online main checkout for a pull", async () => {
  const server = project("/alpha/Server", "server");
  const other = project("/zulu/Server", "server");
  const { onPendingTarget, onUnavailable } = fixture([
    catalog("zulu", [other, remoteMain]),
    catalog("alpha", [server]),
    catalog("00-offline", [project("/offline/Server", "server")], false),
    catalog("builder", []),
  ]);

  await choose("Host", "builder");
  expect(onPendingTarget).toHaveBeenLastCalledWith(
    expect.objectContaining({
      hostId: "builder",
      workspace: expect.objectContaining({ project: main }),
    }),
  );
  await choose("Host", "This Mac");
  await choose("Project", "Server");
  expect(onPendingTarget).toHaveBeenLastCalledWith(
    expect.objectContaining({
      hostId: "local",
      workspace: expect.objectContaining({ project: server }),
    }),
  );
  expect(onUnavailable).toHaveBeenLastCalledWith(false);
});

it("round-trips a cross-host selection while awaiting an available main checkout", async () => {
  const tree = project("/server/Orphan", "orphan", { isWorktree: true });
  const onlyWorktree = catalog("remote", [tree]);
  const { onPendingTarget, onUnavailable, rerender, unmount } = fixture([onlyWorktree]);

  await choose("Project", "Orphan");
  const target = onPendingTarget.mock.lastCall?.[0];
  expect(target).toMatchObject({ hostId: "local", workspace: { project: tree } });
  expect(onUnavailable).toHaveBeenLastCalledWith(true);

  await rerender({ initialTarget: target! });
  expect(onPendingTarget).toHaveBeenCalledTimes(2);
  unmount();

  const restored = fixture([onlyWorktree], target!);
  expect(picker("Host")).toHaveDisplayValue("This Mac");
  expect(picker("Project")).toHaveDisplayValue("Orphan (unavailable)");
  expect(restored.onUnavailable).toHaveBeenLastCalledWith(true);
  expect(restored.onPendingTarget).toHaveBeenCalledExactlyOnceWith(target);

  const root = project("/server/Orphan Main", "orphan");
  await tick();
  restored.federation.catalogs = [catalog("remote", [tree, root])];
  await tick();
  expect(restored.onPendingTarget).toHaveBeenLastCalledWith(
    expect.objectContaining({
      hostId: "local",
      workspace: expect.objectContaining({ project: root }),
    }),
  );
  expect(restored.onUnavailable).toHaveBeenLastCalledWith(false);
});

it("restores an unavailable remote worktree and keeps it pinned through offline and missing catalogs", async () => {
  const { unmount, onPendingTarget } = fixture([catalog("remote", [remoteMain, remoteTree])]);
  await choose("Host", "remote");
  await choose("Project", "Catalog");
  const saved = onPendingTarget.mock.lastCall?.[0];
  unmount();

  const offline = catalog("remote", [remoteMain, remoteTree], false);
  const restored = fixture([offline], saved!);
  expect(picker("Host")).toHaveDisplayValue("remote (offline)");
  expect(picker("Project").selectedOptions[0]).toHaveTextContent("Catalog");
  expect(restored.onPendingTarget).toHaveBeenCalledExactlyOnceWith(
    expect.objectContaining({
      hostId: "remote",
      workspace: expect.objectContaining({ project: remoteTree }),
    }),
  );
  expect(restored.onUnavailable).toHaveBeenLastCalledWith(true);

  await waitFor(() => expect(restored.federation.catalogs[0]?.online).toBe(false));
  restored.federation.catalogs = [catalog("remote", [remoteMain])];
  await tick();
  expect(picker("Project")).toHaveDisplayValue("Catalog (unavailable)");
  expect(restored.onUnavailable).toHaveBeenLastCalledWith(true);
  expect(restored.onPendingTarget).toHaveBeenCalledTimes(1);

  restored.federation.catalogs = [];
  await tick();
  expect(picker("Host")).toHaveDisplayValue("remote (unavailable)");
  expect(restored.onUnavailable).toHaveBeenLastCalledWith(true);
  expect(restored.onLocalProject).not.toHaveBeenCalled();
});
