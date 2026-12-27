import { fireEvent, render, screen, waitFor, within } from "@testing-library/svelte";
import { tick } from "svelte";
import { afterEach, expect, it, vi } from "vitest";
import { appState } from "../../hostAdapter";
import { initializeStatefulModule } from "../../hostRpc";
import type { ACPNavProject } from "../../navTypes";
import { _resetFileIconDataUriCacheForTests } from "../chat/fileIconDataUri";
import type { NativeMenuIcon } from "../chat/nativeMenuIcons";
import Harness from "./FederatedConversationPickers.test.svelte";
import {
  groupFederatedProjects,
  type FederatedConversationTarget,
  type RemoteWorkspaceCatalog,
} from "./federatedProjects";
import { FederatedWorkspaces } from "./FederatedWorkspaces.svelte";
import { WorkspacePush } from "./WorkspaceCreation.svelte";

vi.mock("../chat/nativeMenuIcons", () => ({
  wireIconFor: vi.fn(async (icon: NativeMenuIcon) => {
    if (typeof icon === "string") return { pngBase64: `glyph:${icon}` };
    if ("tile" in icon) return { pngBase64: `tile:${icon.tile}:${icon.background}` };
    if ("file" in icon) return { filePath: icon.file };
    if ("folder" in icon) return { folder: true };
    return undefined;
  }),
}));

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

function fixture(
  catalogs: RemoteWorkspaceCatalog[],
  {
    draftId,
    initialTarget,
    localProjects = [main, worktree],
    operatingSystem = "win32",
    remoteSender,
  }: {
    draftId?: string;
    initialTarget?: FederatedConversationTarget;
    localProjects?: ACPNavProject[];
    operatingSystem?: string;
    remoteSender?: import("../../hostRpc").HostMessageSender;
  } = {},
) {
  appState.update((state) => ({
    ...state,
    environment: { ...state.environment, assistantHost: "desktop", operatingSystem },
  }));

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
    listAgents: vi.fn(),
    verifyAgent: vi.fn(),
  };
  const federation = new FederatedWorkspaces(profiles, api, () => localProjects);
  federation.catalogs = catalogs;
  const onPendingTarget = vi.fn<(target: FederatedConversationTarget | null) => void>();
  const onUnavailable = vi.fn<(unavailable: boolean) => void>();
  const onLocalProject = vi.fn();
  const onLocalChat = vi.fn();
  const onAddProject = vi.fn();
  const props = {
    createWorktree: vi.fn<(hostId: string, path: string) => Promise<string>>(),
    draftId,
    federation,
    remoteSender,
    initialTarget,
    localProjects,
    cwd: worktree.path,
    isChat: false,
    onPendingTarget,
    onUnavailable,
    onLocalProject,
    onLocalChat,
    onAddProject,
    onAddHost: vi.fn(),
  };
  return {
    ...render(Harness, { props }),
    ...props,
    api,
  };
}

function hostPicker() {
  return screen.getByRole("button", { name: /^Host: / });
}

function projectPicker() {
  return screen.getByRole("button", { name: /Change chat, project, or workspace/ });
}

async function chooseHost(label: string) {
  await fireEvent.click(hostPicker());
  await fireEvent.click(screen.getByRole("menuitem", { name: label }));
}

async function openProjectMenu() {
  await fireEvent.click(projectPicker());
  return within(screen.getByRole("menu"));
}

async function chooseProject(label: string) {
  const menu = await openProjectMenu();
  await fireEvent.click(menu.getByRole("menuitem", { name: label }));
}

afterEach(() => {
  localStorage.clear();
  _resetFileIconDataUriCacheForTests();
  appState.update((state) => ({
    ...state,
    environment: { ...state.environment, assistantHost: "", operatingSystem: undefined },
  }));
});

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
  expect(screen.queryByText("on")).toBeNull();
  expect(screen.queryByRole("button", { name: /^Host: / })).toBeNull();
  expect(projectPicker()).toHaveTextContent("Inline");
  expect(onPendingTarget).toHaveBeenCalledExactlyOnceWith(null);
  expect(onUnavailable).toHaveBeenLastCalledWith(false);

  await chooseProject("Main checkout");
  expect(onLocalProject).toHaveBeenCalledExactlyOnceWith(main.path);
  expect(onUnavailable).toHaveBeenLastCalledWith(true);
  await rerender({ cwd: main.path });
  expect(onUnavailable).toHaveBeenLastCalledWith(false);
  expect(onPendingTarget).toHaveBeenCalledTimes(1);

  await chooseProject("Chat");
  expect(onLocalChat).toHaveBeenCalledTimes(1);
  await rerender({ isChat: true });
  expect(projectPicker()).toHaveTextContent("Chat");
  expect(onUnavailable).toHaveBeenLastCalledWith(false);
  await chooseProject("Add Project…");
  expect(onAddProject).toHaveBeenCalledTimes(1);
  expect(projectPicker()).toHaveTextContent("Chat");
  expect(api.open).not.toHaveBeenCalled();
  expect(api.transfer).not.toHaveBeenCalled();
});

it("selects the correct main checkout when two projects share a branch name", async () => {
  const other = project("/local/Other", "other", { branch: "main" });
  const { onLocalProject } = fixture([], {
    localProjects: [{ ...main, branch: "main" }, worktree, other],
  });
  const menu = await openProjectMenu();
  const checkouts = menu.getAllByRole("menuitem", { name: "main" });
  expect(checkouts).toHaveLength(2);
  await fireEvent.click(checkouts[1]);
  expect(onLocalProject).toHaveBeenCalledExactlyOnceWith(other.path);
});

it("keeps the project icon in the menu when the trigger shows a branch", async () => {
  const clone = project("/local/Clone", "amber", { nickname: "Other Amber" });
  const tree = { ...worktree, nickname: "Old name", branch: "aa/topic" };
  const icon = { dataUrl: "data:image/png;base64,icon", path: "icon.png" };
  fixture([], { localProjects: [clone, { ...main, nickname: "App", icon }, tree] });
  expect(projectPicker().querySelector("img")).toBeNull();
  expect(projectPicker()).toHaveTextContent(/^aa\/topic$/);
  expect(projectPicker()).toHaveAccessibleName(/current: App aa\/topic$/);
  const menu = await openProjectMenu();
  expect(menu.getByRole("heading", { name: "App" }).querySelector("img")).toHaveAttribute(
    "src",
    icon.dataUrl,
  );
  expect(menu.getByRole("menuitem", { name: /aa\/topic.*Selected/ })).toBeVisible();
  expect(menu.queryByText("Old name")).toBeNull();
});

it("clears a failed push when the draft moves to a newly created remote workspace", async () => {
  const { federation, createWorktree, onPendingTarget } = fixture(
    [catalog("remote", [remoteMain])],
    { draftId: "draft" },
  );
  await chooseHost("remote");
  const failed = new WorkspacePush("Previous project");
  failed.error = "Transfer failed";
  federation.workspacePushes.set("draft", failed);
  createWorktree.mockImplementation(async () => {
    federation.catalogs = [catalog("remote", [remoteMain, remoteTree])];
    return remoteTree.path;
  });
  await chooseProject("New Workspace…");
  expect(createWorktree).toHaveBeenCalledExactlyOnceWith("remote", remoteMain.path);
  await waitFor(() => expect(projectPicker()).toHaveTextContent("Catalog"));
  expect(federation.workspacePushes.has("draft")).toBe(false);
  expect(onPendingTarget).toHaveBeenLastCalledWith(
    expect.objectContaining({
      hostId: "remote",
      workspace: expect.objectContaining({ project: remoteTree }),
    }),
  );
});

it("shows a workspace reserved by the sidebar but waits for checkout before selection", async () => {
  fixture([], { localProjects: [main, { ...worktree, busy: "creating" }] });
  const menu = await openProjectMenu();
  expect(menu.getByRole("menuitem", { name: /Inline/ })).toBeDisabled();
});

it("disables creation while the selected remote host reconnects", async () => {
  const tree = { ...remoteTree, branch: "build/topic" };
  const remote = catalog("remote", [{ ...remoteMain, nickname: "Server" }, tree]);
  const { federation, api } = fixture([remote], { draftId: "draft" });
  await chooseHost("remote");
  await chooseProject("build/topic");
  expect(projectPicker()).toHaveTextContent(/^build\/topic$/);
  api.list.mockRejectedValue(new Error("Host is offline."));
  federation.catalogs = [{ ...remote, online: false, status: "checking" }];
  await tick();
  const menu = await openProjectMenu();
  expect(menu.getByRole("menuitem", { name: "New Workspace…" })).toBeDisabled();
});

it("chooses a destination checkout directly and keeps destination worktrees selectable", async () => {
  const { onPendingTarget, onLocalProject, onUnavailable, api } = fixture([
    catalog("Build Mac", [remoteMain, remoteTree]),
  ]);

  await chooseHost("Build Mac");
  expect(projectPicker()).toHaveTextContent("Amber");
  expect(onPendingTarget).toHaveBeenLastCalledWith(
    expect.objectContaining({
      hostId: "Build Mac",
      workspace: expect.objectContaining({ project: remoteMain }),
    }),
  );
  expect(api.list).toHaveBeenCalledExactlyOnceWith("Build Mac");

  const menu = await openProjectMenu();
  expect(menu.queryByRole("menuitem", { name: "Inline" })).toBeNull();
  expect(menu.getByRole("menuitem", { name: "Chat" })).toBeEnabled();
  expect(menu.queryByRole("menuitem", { name: "Add Project…" })).toBeNull();
  await fireEvent.click(menu.getByRole("menuitem", { name: "Catalog" }));
  expect(onPendingTarget).toHaveBeenLastCalledWith(
    expect.objectContaining({
      hostId: "Build Mac",
      workspace: expect.objectContaining({ project: remoteTree }),
    }),
  );
  expect(onUnavailable).toHaveBeenLastCalledWith(false);

  await chooseHost("This Mac");
  expect(projectPicker()).toHaveTextContent("Inline");
  expect(onPendingTarget).toHaveBeenLastCalledWith(null);
  expect(onLocalProject).not.toHaveBeenCalled();
});

it("keeps Chat on the chosen host even when it has no projects", async () => {
  const { onPendingTarget, onUnavailable, onLocalChat, rerender } = fixture([
    catalog("remote", []),
    catalog("other", []),
  ]);
  await chooseHost("remote");
  await chooseProject("Chat");
  expect(hostPicker()).toHaveTextContent("remote");
  expect(projectPicker()).toHaveTextContent("Chat");
  expect(onUnavailable).toHaveBeenLastCalledWith(false);
  expect(onPendingTarget).toHaveBeenLastCalledWith({ hostId: "remote", chat: true });
  expect(onLocalChat).not.toHaveBeenCalled();
  await chooseHost("other");
  expect(onPendingTarget).toHaveBeenLastCalledWith({ hostId: "other", chat: true });
  await chooseHost("This Mac");
  expect(onLocalChat).toHaveBeenCalledOnce();
  expect(onPendingTarget).toHaveBeenLastCalledWith(null);
  await rerender({ isChat: true });
  await chooseHost("remote");
  expect(onPendingTarget).toHaveBeenLastCalledWith({ hostId: "remote", chat: true });
  await chooseProject("Main checkout");
  expect(onPendingTarget).toHaveBeenLastCalledWith(
    expect.objectContaining({ workspace: expect.objectContaining({ project: main }) }),
  );
});

it("uses the local main checkout for a push and a deterministic online main checkout for a pull", async () => {
  const server = project("/alpha/Server", "server", { branch: "server-trunk" });
  const other = project("/zulu/Server", "server");
  const { onPendingTarget, onUnavailable } = fixture([
    catalog("zulu", [other, remoteMain]),
    catalog("alpha", [server]),
    catalog("00-offline", [project("/offline/Server", "server")], false),
    catalog("builder", []),
  ]);

  await chooseHost("builder");
  expect(onPendingTarget).toHaveBeenLastCalledWith(
    expect.objectContaining({
      hostId: "builder",
      workspace: expect.objectContaining({ project: main }),
    }),
  );
  await chooseHost("This Mac");
  await chooseProject("server-trunk");
  expect(onPendingTarget).toHaveBeenLastCalledWith(
    expect.objectContaining({
      hostId: "local",
      workspace: expect.objectContaining({ project: server }),
    }),
  );
  expect(onUnavailable).toHaveBeenLastCalledWith(false);
});

it("pushes the chosen clone and never switches sources when it goes offline", async () => {
  const remote = catalog("remote", [remoteMain]);
  const builder = catalog("builder", []);
  const { onPendingTarget, federation, onUnavailable } = fixture([remote, builder]);
  await chooseHost("remote");
  await chooseHost("builder");
  expect(onPendingTarget).toHaveBeenLastCalledWith(
    expect.objectContaining({
      hostId: "builder",
      workspace: expect.objectContaining({ project: remoteMain }),
    }),
  );
  onPendingTarget.mockClear();
  federation.catalogs = [{ ...remote, online: false }, builder];
  await tick();
  expect(onUnavailable).toHaveBeenLastCalledWith(true);
  expect(onPendingTarget).not.toHaveBeenCalled();
});

it("keeps the selected local checkout when a linked clone sorts first", async () => {
  const clone = project("/local/AAA", "amber");
  const { onPendingTarget, rerender } = fixture([catalog("builder", [])], {
    localProjects: [clone, main, worktree],
  });
  await rerender({ cwd: main.path });
  await chooseHost("builder");
  expect(onPendingTarget).toHaveBeenLastCalledWith(
    expect.objectContaining({
      hostId: "builder",
      workspace: expect.objectContaining({ project: main }),
    }),
  );
});

it("round-trips a cross-host selection while awaiting an available main checkout", async () => {
  const tree = project("/server/Orphan", "orphan", { isWorktree: true });
  const onlyWorktree = catalog("remote", [tree]);
  const { onPendingTarget, onUnavailable, rerender, unmount } = fixture([onlyWorktree]);

  await chooseProject("Orphan");
  const target = onPendingTarget.mock.lastCall?.[0];
  expect(target).toMatchObject({ hostId: "local", workspace: { project: tree } });
  expect(onUnavailable).toHaveBeenLastCalledWith(true);

  await rerender({ initialTarget: target! });
  expect(onPendingTarget).toHaveBeenCalledTimes(2);
  unmount();

  const restored = fixture([onlyWorktree], { initialTarget: target! });
  expect(hostPicker()).toHaveTextContent("This Mac");
  expect(projectPicker()).toHaveTextContent("Orphan (unavailable)");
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

it("falls back to This Mac when the saved destination is offline", async () => {
  const { unmount, onPendingTarget } = fixture([catalog("remote", [remoteMain, remoteTree])]);
  await chooseHost("remote");
  await chooseProject("Catalog");
  const saved = onPendingTarget.mock.lastCall?.[0];
  unmount();

  const offline = catalog("remote", [remoteMain, remoteTree], false);
  const restored = fixture([offline], { initialTarget: saved! });
  expect(hostPicker()).toHaveTextContent("This Mac");
  expect(projectPicker()).toHaveTextContent("Inline");
  expect(restored.onUnavailable).toHaveBeenLastCalledWith(false);
  expect(restored.onPendingTarget).toHaveBeenLastCalledWith(null);
  await fireEvent.click(hostPicker());
  expect(screen.getByRole("menuitem", { name: "remote (offline)" })).toBeDisabled();
  restored.federation.catalogs = [catalog("remote", [remoteMain, remoteTree])];
  await tick();
  expect(hostPicker()).toHaveTextContent("This Mac");
  expect(screen.getByRole("menuitem", { name: "remote" })).toBeEnabled();
});

it("keeps a selected remote worktree pinned through replaced and missing catalogs", async () => {
  const restored = fixture([catalog("remote", [remoteMain, remoteTree])]);
  await chooseHost("remote");
  await chooseProject("Catalog");
  restored.onPendingTarget.mockClear();
  const replacementTree = { ...remoteTree, workspaceId: "replacement" };
  const replacement = catalog("remote", [remoteMain, replacementTree]);
  restored.api.list.mockResolvedValue(replacement.state!);
  restored.federation.catalogs = [replacement];
  await tick();
  expect(projectPicker()).toHaveTextContent("Catalog (unavailable)");
  expect(restored.onUnavailable).toHaveBeenLastCalledWith(true);
  expect(restored.onPendingTarget).not.toHaveBeenCalled();
  const menu = await openProjectMenu();
  expect(menu.getByRole("menuitem", { name: "Catalog" })).toBeVisible();
  expect(menu.queryByText("Selected")).toBeNull();

  restored.federation.catalogs = [];
  await tick();
  expect(hostPicker()).toHaveTextContent("remote (unavailable)");
  expect(restored.onUnavailable).toHaveBeenLastCalledWith(true);
  expect(restored.onLocalProject).not.toHaveBeenCalled();
});

it("presents ordered local projects, worktrees, and remote-only projects in the native menu", async () => {
  const earlierTree = project("/local/Earlier", "amber", {
    isWorktree: true,
    parentPath: main.path,
    displayOrder: -1,
  });
  const between = project("/local/Between", "between");
  const clone = project("/local/Clone", "amber", { nickname: "Other Amber" });
  const remoteOnly = project("/server/Server", "server");
  const sender = vi.fn(async (method: string) =>
    method === "showDesktopContextMenu" ? JSON.stringify(["local", clone.path]) : undefined,
  );
  initializeStatefulModule(sender);
  const { onLocalProject } = fixture([catalog("remote", [remoteMain, remoteOnly])], {
    draftId: "draft",
    localProjects: [main, between, clone, worktree, earlierTree],
    operatingSystem: "darwin",
  });

  await fireEvent.click(projectPicker());
  await waitFor(() => expect(onLocalProject).toHaveBeenCalledExactlyOnceWith(clone.path));
  expect(screen.queryByRole("menu")).toBeNull();
  expect(sender).toHaveBeenCalledWith("showDesktopContextMenu", [
    expect.objectContaining({
      highlightStyle: "themed",
      items: [
        expect.objectContaining({ label: "Chat", icon: { pngBase64: "glyph:chats" } }),
        { kind: "separator", label: "Amber", icon: { filePath: main.path } },
        expect.objectContaining({ kind: "action", label: "Main checkout", checked: false }),
        expect.objectContaining({
          label: "Earlier",
          icon: { pngBase64: "glyph:git-branch" },
        }),
        expect.objectContaining({ label: "Inline", checked: true }),
        expect.objectContaining({
          label: "New Workspace…",
          enabled: true,
          icon: { pngBase64: "glyph:plus" },
        }),
        { kind: "separator", label: "Between", icon: { filePath: between.path } },
        expect.objectContaining({ kind: "action", label: "Main checkout" }),
        expect.objectContaining({ label: "New Workspace…", enabled: true }),
        { kind: "separator", label: "Other Amber", icon: { filePath: clone.path } },
        expect.objectContaining({ kind: "action", label: "Main checkout" }),
        expect.objectContaining({ label: "New Workspace…", enabled: true }),
        { kind: "separator", label: "Server", icon: { folder: true } },
        expect.objectContaining({ kind: "action", label: "Main checkout" }),
        expect.objectContaining({ label: "New Workspace…", enabled: false }),
        { kind: "separator" },
        expect.objectContaining({
          label: "Add Project…",
          icon: { pngBase64: "glyph:folder-plus" },
        }),
      ],
    }),
  ]);
  await waitFor(() => expect(sender).toHaveBeenCalledWith("fileIconDataUri", [clone.path]));
});

it.each([true, false])(
  "renders the Mac folder in a hosted draft (copy to host: %s)",
  async (copy) => {
    const uri = "data:image/png;base64,folder";
    const sender = vi.fn(async (method: string) =>
      method === "fileIconDataUri" ? uri : undefined,
    );
    const remoteSender = vi.fn(async () => undefined);
    initializeStatefulModule(sender);
    const localProjects = copy ? [main] : [];
    const catalogs = [catalog("remote", copy ? [] : [remoteMain])];
    const workspace = groupFederatedProjects(localProjects, catalogs)[0].workspaces[0];
    fixture(catalogs, {
      localProjects,
      remoteSender,
      operatingSystem: "darwin",
      initialTarget: { hostId: "remote", workspace },
    });
    await waitFor(() => expect(projectPicker().querySelector("img")).toHaveAttribute("src", uri));
    expect(sender).toHaveBeenCalledWith("fileIconDataUri", [copy ? main.path : null]);
    expect(remoteSender).not.toHaveBeenCalledWith("fileIconDataUri", expect.anything());
    await fireEvent.click(projectPicker());
    await waitFor(() =>
      expect(sender).toHaveBeenCalledWith("showDesktopContextMenu", [
        expect.objectContaining({
          items: expect.arrayContaining([
            expect.objectContaining({
              label: "Amber",
              icon: copy ? { filePath: main.path } : { folder: true },
            }),
          ]),
        }),
      ]),
    );
  },
);

it("opens the native picker with cached branches if a host stops responding", async () => {
  const sender = vi.fn(async () => undefined);
  initializeStatefulModule(sender);
  const catalogs = [catalog("remote", [remoteMain, remoteTree])];
  const workspace = groupFederatedProjects([], catalogs)[0].workspaces[1];
  const { api } = fixture(catalogs, {
    operatingSystem: "darwin",
    initialTarget: { hostId: "remote", workspace },
  });
  api.list.mockImplementation(() => new Promise(() => {}));
  vi.useFakeTimers();
  try {
    await fireEvent.click(projectPicker());
    await vi.advanceTimersByTimeAsync(500);
    expect(sender).toHaveBeenCalledWith("showDesktopContextMenu", [
      expect.objectContaining({
        items: expect.arrayContaining([
          expect.objectContaining({ label: "Catalog", checked: true }),
        ]),
      }),
    ]);
  } finally {
    vi.useRealTimers();
  }
});

it("refreshes the remote catalog before presenting a native menu", async () => {
  const sender = vi.fn(async () => undefined);
  initializeStatefulModule(sender);
  const tree = { ...remoteTree, branch: "team/current" };
  const catalogs = [catalog("remote", [remoteMain, tree])];
  const workspace = groupFederatedProjects([], catalogs)[0].workspaces[1];
  const { api } = fixture(catalogs, {
    operatingSystem: "darwin",
    initialTarget: { hostId: "remote", workspace },
  });
  const added = project("/server/added", "amber", {
    isWorktree: true,
    parentPath: remoteMain.path,
    branch: "team/new",
  });
  api.list.mockResolvedValue({ projects: [remoteMain, tree, added], conversations: [] });
  await fireEvent.click(projectPicker());
  await waitFor(() =>
    expect(sender).toHaveBeenCalledWith("showDesktopContextMenu", [
      expect.objectContaining({
        items: expect.arrayContaining([
          expect.objectContaining({ label: "team/new" }),
          expect.objectContaining({ label: "team/current", checked: true }),
        ]),
      }),
    ]),
  );
  expect(projectPicker()).toHaveTextContent(/^team\/current$/);
});

it("starts the remote menu with Chat and uses the system folder for remote roots", async () => {
  const uri = "data:image/png;base64,abc";
  const sender = vi.fn(async (method: string) => (method === "fileIconDataUri" ? uri : undefined));
  initializeStatefulModule(sender);
  const catalogs = [catalog("remote", [remoteMain, remoteTree])];
  const workspace = groupFederatedProjects([], catalogs)[0].workspaces[0];
  fixture(catalogs, {
    localProjects: [],
    operatingSystem: "darwin",
    initialTarget: { hostId: "remote", workspace },
  });

  await waitFor(() => expect(projectPicker().querySelector("img")).toHaveAttribute("src", uri));
  expect(sender).toHaveBeenCalledWith("fileIconDataUri", [null]);
  await fireEvent.click(projectPicker());
  await waitFor(() =>
    expect(sender).toHaveBeenCalledWith("showDesktopContextMenu", [
      expect.objectContaining({
        items: [
          expect.objectContaining({ label: "Chat", icon: { pngBase64: "glyph:chats" } }),
          { kind: "separator", label: "Amber", icon: { folder: true } },
          expect.objectContaining({
            label: "Main checkout",
            checked: true,
            icon: { pngBase64: "glyph:git-branch" },
          }),
          expect.objectContaining({
            label: "Catalog",
            icon: { pngBase64: "glyph:git-branch" },
          }),
        ],
      }),
    ]),
  );
});

it("offers remote-only projects even when This Mac has no projects", async () => {
  const server = project("/server/Server", "server");
  const { onPendingTarget, onUnavailable } = fixture([catalog("remote", [server])], {
    localProjects: [],
  });

  expect(projectPicker()).toHaveTextContent("Select project");
  await chooseProject("Main checkout");
  expect(onPendingTarget).toHaveBeenLastCalledWith(
    expect.objectContaining({
      hostId: "local",
      workspace: expect.objectContaining({ project: server }),
    }),
  );
  expect(onUnavailable).toHaveBeenLastCalledWith(false);
});

it("shows a connecting status while macOS handles authorization", async () => {
  fixture([{ ...catalog("remote", [], false), status: "authorizing" }]);

  await fireEvent.click(hostPicker());
  expect(screen.getByRole("menuitem", { name: "remote (connecting…)" })).toBeVisible();
});

it("uses the configured icon and color for a host in the menu and on selection", async () => {
  const remote = catalog("builder", []);
  remote.host = { ...remote.host, icon: "mac-mini", color: "#8844cc" };
  fixture([remote]);
  await fireEvent.click(hostPicker());
  const row = screen.getByRole("menuitem", { name: "builder" });
  expect(row.querySelector('[data-icon="mac-mini"]')).toHaveStyle("--host-color: #8844cc");
  await fireEvent.click(row);
  expect(hostPicker().querySelector('[data-icon="mac-mini"]')).toHaveStyle("--host-color: #8844cc");
});

it("offers host setup even when the only remote is offline", async () => {
  const { onAddHost } = fixture([catalog("builder", [], false)]);
  await chooseHost("Add host…");
  expect(onAddHost).toHaveBeenCalledOnce();
  expect(hostPicker()).toHaveTextContent("This Mac");
});

it("sends colored host icons to the native menu and applies its selection", async () => {
  const remote = catalog("builder", []);
  remote.host = { ...remote.host, icon: "mac-mini", color: "#8844cc" };
  const sender = vi.fn(async (method: string) =>
    method === "showDesktopContextMenu" ? "builder" : undefined,
  );
  initializeStatefulModule(sender);
  fixture([remote, catalog("other", [], false)], { operatingSystem: "darwin" });
  await fireEvent.click(hostPicker());
  await waitFor(() => expect(hostPicker()).toHaveTextContent("builder"));
  expect(sender).toHaveBeenCalledWith("showDesktopContextMenu", [
    expect.objectContaining({
      items: [
        expect.objectContaining({
          label: "This Mac",
          checked: true,
          icon: { pngBase64: expect.stringMatching(/^tile:laptop:/) },
        }),
        expect.objectContaining({ label: "builder", icon: { pngBase64: "tile:mac-mini:#8844cc" } }),
        expect.objectContaining({ label: "other (offline)", enabled: false }),
        { kind: "separator" },
        expect.objectContaining({ label: "Add host…", icon: { pngBase64: "glyph:plus" } }),
      ],
    }),
  ]);
});
