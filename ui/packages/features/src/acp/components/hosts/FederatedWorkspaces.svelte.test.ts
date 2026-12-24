import { waitFor } from "@testing-library/svelte";
import { afterEach, expect, it, vi } from "vitest";
import type { ACPNavProject, ACPNavState } from "../../navTypes";
import { FederatedWorkspaces } from "./FederatedWorkspaces.svelte";
import type { FirstPromptSubmission } from "./firstPromptRouter";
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
  const api = {
    list: vi.fn(async (_id: string) => snapshot),
    renameProject: vi.fn(),
    removeWorktree: vi.fn(),
    open: vi.fn(),
    transfer: vi.fn(),
    listAgents: vi.fn(),
    verifyAgent: vi.fn<(hostId: string, agentServer: string) => Promise<void>>(),
  };
  const create = (projects: ACPNavProject[] = []) =>
    new FederatedWorkspaces(profiles, api, () => projects);
  return { profiles, api, create };
}

afterEach(() => localStorage.clear());

it("waits for a superseding catalog refresh before opening a successful push", async () => {
  const { api, create } = fixture();
  const source = { ...snapshot.projects[0]!, workspaceId: "checkout", projectId: "project" };
  const model = create([source]);
  api.list.mockResolvedValue({ projects: [], conversations: [] });
  model.catalogs = [{ host: first, online: true, state: { projects: [], conversations: [] } }];
  const workspace = model.projects[0]!.workspaces[0]!;
  model.draftTargets.set("draft", { hostId: first.id, workspace });
  let finishFirst!: (state: ACPNavState) => void;
  let finishLatest!: (state: ACPNavState) => void;
  api.list
    .mockImplementationOnce(() => new Promise((resolve) => (finishFirst = resolve)))
    .mockImplementationOnce(() => new Promise((resolve) => (finishLatest = resolve)));
  const acknowledge = vi.fn();
  api.transfer.mockResolvedValue({ workspacePath: "/imported", workspaceId: "new", acknowledge });
  const pushing = model.startWorkspacePush("draft", "~/code/work");
  await waitFor(() => expect(api.list).toHaveBeenCalledOnce());
  const refreshing = model.refreshCatalog(first.id, { force: true });
  finishFirst({ projects: [], conversations: [] });
  await new Promise((resolve) => setTimeout(resolve, 0));
  expect(model.workspacePushes.get("draft")?.error).toBeUndefined();
  expect(acknowledge).not.toHaveBeenCalled();
  finishLatest({
    projects: [
      { ...source, path: "/code/work", workspaceId: "main" },
      {
        ...source,
        path: "/imported",
        workspaceId: "new",
        isWorktree: true,
        parentPath: "/code/work",
      },
    ],
    conversations: [],
  });
  await Promise.all([refreshing, pushing]);
  expect(model.workspacePushes.has("draft")).toBe(false);
  expect(acknowledge).toHaveBeenCalledOnce();
  expect(model.draftTargets.get("draft")?.workspace?.project.path).toBe("/imported");
});

it("keeps the import receipt while a failed refresh leaves the draft on the source", async () => {
  const { api, create } = fixture();
  const source = { ...snapshot.projects[0]!, workspaceId: "checkout", projectId: "project" };
  const model = create([source]);
  model.catalogs = [{ host: first, online: true, state: { projects: [], conversations: [] } }];
  const workspace = model.projects[0]!.workspaces[0]!;
  model.draftTargets.set("draft", { hostId: first.id, workspace });
  const acknowledge = vi.fn();
  api.transfer.mockResolvedValue({ workspacePath: "/imported", workspaceId: "new", acknowledge });
  api.list.mockRejectedValueOnce(new Error("Disconnected"));
  await model.startWorkspacePush("draft", "~/code/work");
  expect(model.workspacePushes.get("draft")?.error).toBeTruthy();
  expect(model.draftTargets.get("draft")?.workspace?.key).toBe(workspace.key);
  expect(acknowledge).not.toHaveBeenCalled();
});

it("edits a worktree only on its host and refuses to remove its replacement", async () => {
  const { api, create } = fixture();
  const parent = { ...snapshot.projects[0]!, teardownScript: "remote cleanup" };
  const project = {
    ...parent,
    isWorktree: true,
    path: "/srv/branch",
    parentPath: parent.path,
    workspaceId: "original",
  };
  const state = { projects: [parent, project], conversations: [] };
  api.list.mockResolvedValue(state);
  const model = create();
  model.catalogs = [{ host: first, online: true, state }];
  const workspace = model.projects[0]!.workspaces.find((item) => item.project.isWorktree)!;
  const removeWorktree = vi.fn().mockRejectedValueOnce(new Error("teardown failed"));
  const projectRefresh = vi.fn();
  const conversationRefresh = vi.fn();
  const setWorktreeBusy = vi.fn();
  const clearWorktreeBusy = vi.fn();
  const core = {
    host: { hostId: first.id },
    acpWorktreeRepo: { removeWorktree },
    acpProjectRepo: {
      refresh: projectRefresh,
      getWorktreeBusy: vi.fn(),
      setWorktreeBusy,
      clearWorktreeBusy,
    },
    acpConversationRepo: { refresh: conversationRefresh },
  };
  model.runtimes.set(first.id, core as unknown as Parameters<typeof model.runtimes.set>[1]);
  const withHost = vi.spyOn(model, "withHost");

  await model.editWorkspace(workspace, { name: "Feature" });
  expect(api.renameProject).toHaveBeenCalledExactlyOnceWith(first.id, project.path, "Feature");
  api.list.mockResolvedValueOnce({
    ...state,
    projects: [parent, { ...project, workspaceId: "replacement" }],
  });
  await expect(model.editWorkspace(workspace, { remove: true })).rejects.toThrow(
    "no longer available",
  );
  expect(withHost).not.toHaveBeenCalled();
  await expect(model.editWorkspace(workspace, { remove: true })).rejects.toThrow("teardown failed");
  expect(setWorktreeBusy).toHaveBeenCalledWith(project.path, "tearing_down");
  expect(clearWorktreeBusy).toHaveBeenCalledExactlyOnceWith(project.path);
  expect(projectRefresh).not.toHaveBeenCalled();
  expect(conversationRefresh).not.toHaveBeenCalled();
  await model.editWorkspace(workspace, { remove: true });
  expect(withHost).toHaveBeenLastCalledWith(first.id, expect.any(Function));
  expect(removeWorktree).toHaveBeenLastCalledWith(project.path, expect.any(Function));
  expect(projectRefresh).toHaveBeenCalledOnce();
  expect(conversationRefresh).toHaveBeenCalledOnce();
  expect(api.removeWorktree).not.toHaveBeenCalled();
});

const prompt: FirstPromptSubmission = {
  text: "Hello",
  content: [{ type: "text", text: "Hello" }],
  agentServer: "destination-agent",
  config: {},
};

function draftFixture() {
  const { api, create } = fixture();
  const checkout = {
    ...snapshot.projects[0],
    path: "/local/work",
    projectId: "project-id",
    workspaceId: "workspace-id",
  };
  const model = create([checkout]);
  model.catalogs = [{ host: first, online: true, state: snapshot }];
  const local = model.projects
    .flatMap(({ workspaces }) => workspaces)
    .find(({ host }) => host.id === "local")!;
  const target = { hostId: first.id, workspace: local };
  model.draftTargets.set("draft", target);
  function deferVerification() {
    let finishVerification!: () => void;
    api.verifyAgent.mockReturnValueOnce(
      new Promise<void>((resolve) => {
        finishVerification = resolve;
      }),
    );
    return finishVerification;
  }
  return { api, model, target, deferVerification, submitLocal: vi.fn() };
}

it.each(["CHAT", "/srv/work"])("sends in the prepared remote tab for %s", async (workspacePath) => {
  const { api, model, submitLocal } = draftFixture();
  const id = model.unboundDraftId;
  const workspace = model.projects
    .flatMap((p) => p.workspaces)
    .find((w) => w.host.id === first.id)!;
  const target =
    workspacePath === "CHAT"
      ? { hostId: first.id, chat: true as const }
      : { hostId: first.id, workspace };
  model.draftTargets.set(id, target);
  if (workspacePath !== "CHAT")
    model.transferProgress.set(id, { stage: "open", output: "Workspace ready" });
  api.open.mockRejectedValueOnce(new Error("Disconnected"));
  await expect(model.submitDraft(id, prompt, submitLocal)).rejects.toThrow("Disconnected");
  expect(model.draftTargets.get(id)).toBe(target);
  if (workspacePath !== "CHAT")
    expect(model.transferProgress.get(id)?.output).toBe("Workspace ready");
  await model.submitDraft(id, prompt, submitLocal);
  expect(model.transferProgress.has(id)).toBe(false);
  expect(api.open.mock.calls).toEqual([
    [first.id, { workspacePath, conversationId: id, firstPrompt: prompt }],
    [first.id, { workspacePath, conversationId: id, firstPrompt: prompt }],
  ]);
  expect(model.draftTargets.has(id)).toBe(false);
  expect(model.unboundDraftId).not.toBe(id);
});

it("keeps a failed verification retryable and verifies before transfer and open", async () => {
  const { api, model, target, deferVerification, submitLocal } = draftFixture();
  const failure = {
    message: "Sign in to the destination agent.",
    data: { reason: "authenticationRequired" },
  };
  api.verifyAgent.mockRejectedValueOnce(failure);
  const finishVerification = deferVerification();
  api.transfer.mockResolvedValue({ workspacePath: "/imported", workspaceId: "new" });
  const send = () => model.submitDraft("draft", prompt, submitLocal);

  await expect(send()).rejects.toEqual(failure);
  expect(model.draftTargets.get("draft")).toEqual(target);
  expect(model.submittingDrafts.has("draft")).toBe(false);
  expect(api.transfer).not.toHaveBeenCalled();
  expect(api.open).not.toHaveBeenCalled();

  const retry = send();
  expect(model.submittingDrafts.get("draft")).toBe(prompt);
  expect(model.transferProgress.has("draft")).toBe(false);
  await expect(send()).rejects.toThrow("already being sent");
  expect(api.transfer).not.toHaveBeenCalled();
  expect(api.open).not.toHaveBeenCalled();
  expect(api.verifyAgent.mock.calls).toEqual([
    [first.id, prompt.agentServer],
    [first.id, prompt.agentServer],
  ]);

  finishVerification();
  await retry;
  expect(model.submittingDrafts.has("draft")).toBe(false);
  expect(api.transfer).toHaveBeenCalledOnce();
  expect(api.open).toHaveBeenCalledExactlyOnceWith(first.id, {
    workspacePath: "/imported",
    firstPrompt: prompt,
    conversationId: expect.any(String),
  });
  expect(submitLocal).not.toHaveBeenCalled();
});

it.each(["destination", "agent"])(
  "abandons a verified send when the %s changes",
  async (change) => {
    const { api, model, target, deferVerification, submitLocal } = draftFixture();
    const finishVerification = deferVerification();
    let agentServer = prompt.agentServer;
    const send = model.submitDraft(
      "draft",
      prompt,
      submitLocal,
      () => agentServer === prompt.agentServer,
    );
    if (change === "destination") model.draftTargets.set("draft", { ...target, hostId: second.id });
    else agentServer = "other-agent";
    finishVerification();

    await expect(send).rejects.toThrow("destination or agent changed");
    expect(model.submittingDrafts.has("draft")).toBe(false);
    expect(api.transfer).not.toHaveBeenCalled();
    expect(api.open).not.toHaveBeenCalled();
    expect(submitLocal).not.toHaveBeenCalled();
  },
);

it("uses local submission without verifying an agent on another host", async () => {
  const { api, model, target, submitLocal } = draftFixture();
  model.draftTargets.set("draft", { ...target, hostId: "local" });
  await model.submitDraft("draft", prompt, submitLocal);
  expect(api.verifyAgent).not.toHaveBeenCalled();
  expect(submitLocal).toHaveBeenCalledExactlyOnceWith(
    target.workspace.project.path,
    prompt,
    expect.any(String),
  );
});

it("shows cached projects for an enrolled offline host after remount, independently of other hosts", async () => {
  const { api, create } = fixture();
  const withHome = { ...snapshot, homeDirectory: "/srv" };
  api.list.mockResolvedValue(withHome);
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
  expect(after.catalogs[0]?.state?.homeDirectory).toBe("/srv");
  expect(after.catalogs.map(({ host, online }) => [host.id, online])).toEqual([
    ["first", false],
    ["second", true],
  ]);
});

it("automatically requests access once while the system prompt is open", async () => {
  const { profiles, api, create } = fixture();
  profiles.list.mockResolvedValue([first]);
  let allow!: (value: ACPNavState) => void;
  api.list
    .mockRejectedValueOnce({ data: { reason: "keychainUnavailable" } })
    .mockImplementationOnce(
      () =>
        new Promise((resolve) => {
          allow = resolve;
        }),
    );
  const model = create();
  await model.refresh();
  await waitFor(() => expect(model.catalogs[0]?.status).toBe("authorizing"));
  await model.refresh();
  await model.refreshCatalog("first", { force: true });
  expect(api.list.mock.calls).toEqual([["first"], ["first", { requestKeychainAccess: true }]]);
  allow(snapshot);
  await waitFor(() => expect(model.catalogs[0]).toMatchObject({ online: true, state: snapshot }));
  await model.refreshCatalog("first");
  expect(api.list).toHaveBeenLastCalledWith("first");
});

it("keeps a declined prompt dismissed during polling and allows an explicit retry", async () => {
  const { profiles, api, create } = fixture();
  profiles.list.mockResolvedValue([first]);
  const locked = { data: { reason: "keychainUnavailable" } };
  const cancelled = { ...locked, message: "Keychain access was cancelled." };
  api.list.mockRejectedValueOnce(locked).mockRejectedValueOnce(cancelled).mockRejectedValue(locked);
  const model = create();
  await model.refresh();
  await waitFor(() => expect(model.catalogs[0]?.status).toBe("accessFailed"));
  await model.refreshCatalog("first");
  expect(model.catalogs[0]).toMatchObject({ online: false, error: cancelled.message });
  expect(api.list.mock.calls).toEqual([
    ["first"],
    ["first", { requestKeychainAccess: true }],
    ["first"],
  ]);
  api.list.mockRejectedValueOnce(locked).mockResolvedValueOnce(snapshot);
  await model.refreshCatalog("first", { force: true });
  expect(api.list).toHaveBeenLastCalledWith("first", { requestKeychainAccess: true });
  expect(model.catalogs[0]).toMatchObject({ online: true, status: undefined });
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
      {
        id: "standalone",
        workspacePath: "CHAT",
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

it("signals a replacement store for authenticated attach before listing it again", async () => {
  const { profiles, api, create } = fixture();
  profiles.list.mockResolvedValue([first]);
  api.list.mockRejectedValueOnce({ data: { reason: "storeChanged" } });
  const model = create();
  await model.refresh();
  await waitFor(() => expect(model.catalogs[0]?.status).toBe("storeChanged"));
  expect(model.catalogs[0]?.online).toBe(false);
  api.list.mockResolvedValue(snapshot);
  await model.refreshCatalog(first.id, { force: true });
  expect(model.catalogs[0]?.online).toBe(true);
  expect(model.catalogs[0]?.status).toBeUndefined();
});
