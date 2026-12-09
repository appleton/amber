import { waitFor } from "@testing-library/svelte";
import { afterEach, expect, it, vi } from "vitest";
import type { ACPNavProject, ACPNavState } from "../../navTypes";
import { FederatedWorkspaces } from "./FederatedWorkspaces.svelte";
import type { RemoteHost } from "./remoteHosts";
import { readWorkspaceCache } from "./workspaceCatalogCache";

const first: RemoteHost = {
  id: "first",
  name: "First host",
  url: "https://first.test",
  transport: "ssh",
};
const second: RemoteHost = { ...first, id: "second", name: "Second host" };
const snapshot: ACPNavState = {
  projects: [
    {
      path: "/srv/work",
      name: "Work",
      collapsed: false,
      isWorktree: false,
      displayOrder: 0,
      createdAt: "",
      updatedAt: "",
    },
  ],
  conversations: [],
};

function fixture() {
  const profiles = {
    list: vi.fn(async () => [first, second]),
    forget: vi.fn(),
    update: vi.fn(),
    setup: { listSshHosts: vi.fn(), start: vi.fn(), cancel: vi.fn(), subscribe: vi.fn() },
  };
  const api = { list: vi.fn(async (_id: string) => snapshot), open: vi.fn(), transfer: vi.fn() };
  const create = (projects: ACPNavProject[] = []) =>
    new FederatedWorkspaces(profiles, api, () => projects);
  return { profiles, api, create };
}

afterEach(() => localStorage.clear());

it("shows cached projects for an enrolled offline host after remount, independently of other hosts", async () => {
  const { api, create } = fixture();
  const before = create();
  await before.refresh();
  await waitFor(() => expect(before.projects).toHaveLength(2));

  api.list.mockImplementation(async (id) => {
    if (id === "first") throw new Error("offline");
    return snapshot;
  });
  const after = create();
  await after.refresh();
  expect(after.projects).toHaveLength(2);
  expect(after.catalogs.map(({ host, online }) => [host.id, online])).toEqual([
    ["first", false],
    ["second", true],
  ]);
});

it("requests Keychain access only on an explicit retry and resumes quiet polling after success", async () => {
  const { api, create } = fixture();
  api.list.mockRejectedValue({
    message: "Device credential unavailable in Keychain",
    data: { reason: "keychainUnavailable" },
  });
  const model = create();
  await model.refresh();
  await waitFor(() => expect(model.catalogs[0]?.status).toBe("keychain"));
  expect(api.list).toHaveBeenCalledWith("first");
  api.list.mockResolvedValue(snapshot);
  await model.refreshCatalog("first", { force: true, requestKeychainAccess: true });
  expect(api.list).toHaveBeenLastCalledWith("first", { requestKeychainAccess: true });
  expect(model.catalogs[0]).toMatchObject({ online: true, status: undefined, state: snapshot });
  await model.refreshCatalog("first");
  expect(api.list).toHaveBeenLastCalledWith("first");
});

it("discards a pending catalog and excludes its cached rows when its host is forgotten", async () => {
  const { profiles, api, create } = fixture();
  const models = create();
  await models.refresh();
  await waitFor(() => expect(models.projects).toHaveLength(2));

  let resolvePending!: (snapshot: ACPNavState) => void;
  const pending = new Promise<ACPNavState>((resolve) => (resolvePending = resolve));
  api.list.mockImplementation((id) => (id === "first" ? pending : Promise.resolve(snapshot)));
  await models.refresh();

  profiles.list.mockResolvedValue([second]);
  models.profilesChanged("first");
  resolvePending(snapshot);
  await waitFor(() => expect(models.catalogs.map(({ host }) => host.id)).toEqual(["second"]));
  expect(models.projects).toHaveLength(1);
  expect(models.projects[0]?.workspaces[0]?.host.id).toBe("second");

  // Re-enrolment of the same ID may also happen while the machine is offline.
  profiles.list.mockResolvedValue([first, second]);
  api.list.mockRejectedValue(new Error("offline"));
  const after = create();
  await after.refresh();
  expect(after.projects).toHaveLength(1);
  expect(after.projects[0]?.workspaces[0]?.host.id).toBe("second");
});

it("persists explicit links by ID, groups transitively, and removes only the selected link", async () => {
  const { api, create } = fixture();
  api.list.mockImplementation(async (id) => ({
    ...snapshot,
    projects: [{ ...snapshot.projects[0], projectId: id }],
  }));
  const modelWithLocal = create([{ ...snapshot.projects[0], projectId: "local-id" }]);
  await modelWithLocal.refresh();
  await waitFor(() => expect(modelWithLocal.projects).toHaveLength(3));
  const [here, there, elsewhere] = modelWithLocal.projects.map(({ workspaces }) => workspaces[0]);
  modelWithLocal.linkProjects(here, there);
  modelWithLocal.linkProjects(there, elsewhere);
  expect(modelWithLocal.projects).toHaveLength(1);
  expect(modelWithLocal.projects[0].workspaces).toHaveLength(3);

  const restored = create();
  await restored.refresh();
  await waitFor(() => expect(restored.projects[0]?.workspaces).toHaveLength(2));
  expect(restored.projects).toHaveLength(1);
  restored.unlinkProjects([first.id, second.id]);
  expect(restored.projects).toHaveLength(2);
  expect(restored.projectLinks).toEqual([["local-id", first.id]]);
});

it("persists only the project and conversation fields needed by offline rows", async () => {
  const { api, create } = fixture();
  const visibleConversation = {
    id: "visible",
    workspacePath: "/srv/work",
    cwd: "/srv/work/nested",
    agentServer: "poolside",
    title: "Draft",
    nickname: "Visible chat",
    active: true,
    archived: false,
    metadata: { note: "private metadata" },
    workingDirectories: ["/srv/work/nested"],
  };
  api.list.mockResolvedValue({
    projects: [
      {
        ...snapshot.projects[0]!,
        projectId: "stable-project",
        workspaceId: "stable-workspace",
        userPrompt: "private prompt",
        setupScript: "private setup",
        teardownScript: "private teardown",
        icon: {
          path: "/srv/work/icon.png",
          dataUrl: "data:image/png;base64,cHJpdmF0ZQ==",
        },
      },
    ],
    conversations: [
      visibleConversation,
      { ...visibleConversation, id: "archived", archived: true },
      { ...visibleConversation, id: "standalone", workspacePath: "CHAT" },
    ],
  });

  const model = create();
  await model.refresh();
  await waitFor(() => expect(model.catalogs.every(({ online }) => online)).toBe(true));

  const raw = localStorage.getItem("camber:federated-workspaces:v2")!;
  expect(JSON.parse(raw).first).toEqual({
    projects: [
      {
        path: "/srv/work",
        name: "Work",
        projectId: "stable-project",
        workspaceId: "stable-workspace",
        isWorktree: false,
        displayOrder: 0,
        createdAt: "",
      },
    ],
    conversations: [
      {
        id: "visible",
        workspacePath: "/srv/work",
        agentServer: "poolside",
        title: "Visible chat",
      },
    ],
  });
  expect(readWorkspaceCache().get("first")?.conversations[0]).toMatchObject({
    title: "Visible chat",
    active: true,
    archived: false,
  });
});
