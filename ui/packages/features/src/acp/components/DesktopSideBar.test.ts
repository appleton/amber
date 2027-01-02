import * as helper from "@camber/helperapi";
import { fireEvent, render, screen, waitFor, within } from "@testing-library/svelte";
import { tick, type ComponentProps } from "svelte";
import { get } from "svelte/store";
import { afterEach, describe, expect, it, onTestFinished, vi } from "vitest";
import { getConversationActions } from "../conversationActions.svelte";
import { ACPAgentRepository } from "../features/AgentRepository.svelte";
import type { ACPProjectRepository } from "../features/ProjectRepository.svelte";
import { appState } from "../hostAdapter";
import { initializeStatefulModule } from "../hostRpc";
import { navToConversationSummary, type ACPNavConversation, type ACPNavProject } from "../navTypes";
import { ACP_CHAT_WORKSPACE_PATH } from "../workspaceScope";
import { showDesktopSystemContextMenu } from "./chat/desktopSystemContextMenu";
import Harness from "./DesktopSideBar.test.svelte";
import { FederatedWorkspaces } from "./hosts/FederatedWorkspaces.svelte";
import { WorkspaceCreation } from "./hosts/WorkspaceCreation.svelte";
import { ROW_EXIT_DURATION_MS } from "./sidebar/rowExitTransition";
import * as menuSpec from "./ui/menuSpec";

vi.mock("./chat/desktopSystemContextMenu", () => ({ showDesktopSystemContextMenu: vi.fn() }));

function workspaceCard(name: string) {
  return screen.getByRole("button", { name }).closest<HTMLElement>(".desktop-sidebar-workspace")!;
}

function selectMenuAction(label: string) {
  vi.mocked(showDesktopSystemContextMenu).mockImplementationOnce(async (items) => {
    const action = items.find((item) => item.kind === "action" && item.label === label);
    if (action?.kind === "action" && action.enabled) return action.id;
  });
}

// Host RPCs (search index, etc.) are not under test; answer them with nothing.
initializeStatefulModule(async () => undefined);

class NoopObserver {
  observe() {}
  unobserve() {}
  disconnect() {}
}
vi.stubGlobal("ResizeObserver", NoopObserver);
vi.stubGlobal("IntersectionObserver", NoopObserver);
vi.stubGlobal(
  "matchMedia",
  (query: string) =>
    ({
      matches: false,
      media: query,
      addEventListener() {},
      removeEventListener() {},
      addListener() {},
      removeListener() {},
    }) as unknown as MediaQueryList,
);

function project(path: string, extra: Partial<ACPNavProject> = {}): ACPNavProject {
  return {
    path,
    name: path.split("/").at(-1) ?? path,
    isWorktree: false,
    collapsed: false,
    displayOrder: 0,
    createdAt: "2026-07-29T00:00:00Z",
    updatedAt: "2026-07-29T00:00:00Z",
    ...extra,
  };
}

function worktree(path: string, parentPath: string, extra: Partial<ACPNavProject> = {}) {
  return project(path, { isWorktree: true, parentPath, ...extra });
}

// `age` orders rows: the list sorts newest first, so a larger age sits lower.
function conv(
  id: string,
  cwd: string,
  extra: Partial<ACPNavConversation> & { age?: number } = {},
): ACPNavConversation {
  const { age = 0, ...rest } = extra;
  return {
    id,
    workspacePath: cwd,
    agentServer: "poolside",
    sessionId: `session-${id}`,
    cwd,
    title: `Title ${id}`,
    updatedAt: new Date(Date.UTC(2026, 6, 29, 12, 0, 0) - age * 60_000).toISOString(),
    active: true,
    archived: false,
    workingDirectories: [cwd],
    ...rest,
  };
}

const child = (id: string, cwd: string, parentId: string, extra = {}) =>
  conv(id, cwd, { parentId, rootId: parentId, ...extra });

// Collapsed containers stay in the DOM but inert and aria-hidden, so look for
// the accessible row button rather than the text.
const present = (title: string) =>
  screen.queryByRole("button", { name: new RegExp(`^${title} - `) }) !== null;

afterEach(() => {
  localStorage.removeItem("camber.desktop.workspaceSlots.v1");
});

function remoteModel(localProjects: ACPNavProject[] = []) {
  const open = vi.fn();
  const model = new FederatedWorkspaces(
    {
      list: vi.fn(),
      forget: vi.fn(),
      update: vi.fn(),
      setup: { listSshHosts: vi.fn(), start: vi.fn(), cancel: vi.fn(), subscribe: vi.fn() },
    },
    { list: vi.fn(), open, transfer: vi.fn(), listAgents: vi.fn(), verifyAgent: vi.fn() },
    () => localProjects,
  );
  return { open, model };
}

it("keeps a new workspace first among siblings and only polls Git after checkout", async () => {
  // Leave the initial poll in flight while the checkout finishes.
  const statuses = vi
    .spyOn(helper, "camberGithubWorktreeStatuses")
    .mockReturnValue(new Promise(() => {}));
  try {
    const projects = [
      project("/repo"),
      worktree("/recent", "/repo", { displayOrder: -2 }),
      worktree("/earlier", "/repo", { displayOrder: -1 }),
    ];
    const prepared = worktree("/new", "/repo", { branch: "team/new" });
    let repo!: ACPProjectRepository;
    render(Harness, {
      props: { projects, conversations: [], onProjectRepo: (value) => (repo = value) },
    });
    const order = () =>
      screen
        .getAllByRole("button", { name: /^(team\/new|recent|earlier)$/ })
        .map((button) => button.ariaLabel);
    repo.addPendingWorktree(prepared);
    const row = await screen.findByRole("button", { name: "team/new" });
    expect(row).toBeDisabled();
    expect(row).toHaveAccessibleDescription("Creating workspace…");
    expect(row).toHaveTextContent(/^team\/new$/);
    expect(order()).toEqual(["team/new", "recent", "earlier"]);
    expect(statuses).toHaveBeenCalledWith({ paths: ["/earlier", "/recent", "/repo"] });
    expect(statuses).not.toHaveBeenCalledWith({ paths: expect.arrayContaining(["/new"]) });

    repo.applyNavState({ projects: [...projects, { ...prepared, displayOrder: -3 }] });
    repo.setWorktreeBusy(prepared.path, "running_setup");
    await waitFor(() =>
      expect(statuses).toHaveBeenCalledWith({ paths: expect.arrayContaining(["/new"]) }),
    );
    repo.clearWorktreeBusy(prepared.path);
    expect(await screen.findByRole("button", { name: "team/new" })).toBe(row);
    expect(row).toBeEnabled();
    expect(order()).toEqual(["team/new", "recent", "earlier"]);
  } finally {
    statuses.mockRestore();
  }
});

it("assigns the first nine available workspaces, including empty ones, in saved order", async () => {
  localStorage.setItem(
    "camber.desktop.workspaceSlots.v1",
    JSON.stringify([[JSON.stringify(["local", "/repo"]), 1]]),
  );
  const onSelectWorkspace = vi.fn();
  render(Harness, {
    props: {
      projects: [
        project("/repo"),
        ...Array.from({ length: 9 }, (_, i) =>
          worktree("/wt" + i, "/repo", { displayOrder: i + 1 }),
        ),
      ],
      conversations: [conv("first", "/repo"), conv("second", "/repo", { age: 1 })],
      onSelectWorkspace,
    },
  });
  await fireEvent.keyDown(window, { metaKey: true, code: "Digit1" });
  await fireEvent.keyDown(window, { metaKey: true, code: "Digit2" });
  await fireEvent.keyDown(window, { metaKey: true, code: "Digit9" });
  expect(onSelectWorkspace.mock.calls).toEqual([
    ["local", "/wt0", []],
    ["local", "/repo", ["first", "second"]],
    ["local", "/wt7", []],
  ]);
  await fireEvent.keyDown(window, { metaKey: true, key: "Meta" });
  expect(await screen.findByTitle("⌘9")).toBeVisible();
  expect(screen.queryByTitle("⌘10")).toBeNull();
  await fireEvent.keyUp(window, { key: "Meta" });
});

it.each([
  ["/first", "/second"],
  ["/second", "/first"],
  ["/last", "/repo"],
])(
  "selects a neighbor in saved workspace order when deleting %s without a chat",
  async (path, next) => {
    localStorage.setItem(
      "camber.desktop.workspaceSlots.v1",
      JSON.stringify([[JSON.stringify(["local", "/repo"]), 2]]),
    );
    const onSelectWorkspace = vi.fn();
    render(Harness, {
      props: {
        projects: [
          project("/other"),
          project("/repo"),
          worktree("/last", "/repo", { displayOrder: 3 }),
          worktree("/first", "/repo", { displayOrder: 1 }),
          worktree("/second", "/repo", { displayOrder: 2 }),
        ],
        conversations: [],
        activeWorkspace: { hostId: "local", workspacePath: path },
        onSelectWorkspace,
      },
    });
    await fireEvent.click(
      screen.getByRole("button", { name: "Delete workspace " + path.slice(1) }),
    );
    expect(onSelectWorkspace).toHaveBeenCalledExactlyOnceWith("local", next, []);
  },
);

it.each([false, true])(
  "undo restores an empty workspace unless the user navigated (navigated=%s)",
  async (navigated) => {
    const onSelectWorkspace = vi.fn();
    const view = render(Harness, {
      props: {
        projects: [project("/repo"), worktree("/empty", "/repo")],
        conversations: [],
        activeWorkspace: { hostId: "local", workspacePath: "/empty" },
        onSelectWorkspace,
      },
    });
    let finishOpening!: () => void;
    const opening = new Promise<void>((resolve) => {
      finishOpening = resolve;
    });
    onSelectWorkspace.mockReturnValueOnce(opening);
    await fireEvent.click(screen.getByRole("button", { name: "Delete workspace empty" }));
    expect(onSelectWorkspace).toHaveBeenCalledExactlyOnceWith("local", "/repo", []);
    await view.rerender({
      activeWorkspace: { hostId: "local", workspacePath: "/repo" },
      activeConversationId: "draft",
    });
    finishOpening();
    await opening;
    await tick();
    if (navigated) await view.rerender({ activeConversationId: "another-chat" });
    await fireEvent.click(screen.getByRole("button", { name: "Cancel deleting workspace..." }));
    await tick();
    if (navigated) expect(onSelectWorkspace).toHaveBeenCalledOnce();
    else expect(onSelectWorkspace).toHaveBeenLastCalledWith("local", "/empty", []);
  },
);

it("skips unavailable workspaces for shortcuts and selection after deletion", async () => {
  const { model } = remoteModel();
  const server = { id: "server", name: "Server", transport: "ssh" as const, url: "" };
  model.catalogs = [
    {
      host: { ...server, id: "away", name: "Away" },
      online: false,
      state: { projects: [project("/offline")], conversations: [] },
    },
    {
      host: server,
      online: true,
      state: {
        projects: [
          project("/repo"),
          worktree("/creating", "/repo", { busy: "creating", displayOrder: 1 }),
          worktree("/ready", "/repo", { busy: "running_setup", displayOrder: 2 }),
        ],
        conversations: [],
      },
    },
  ];
  const onSelectWorkspace = vi.fn();
  render(Harness, {
    props: {
      projects: [],
      conversations: [],
      activeWorkspace: { hostId: "server", workspacePath: "/ready" },
      onSelectWorkspace,
      federation: {
        model,
        projects: model.projects,
        chooseWorkspace: vi.fn(),
        openConversation: vi.fn(),
      },
    },
  });
  expect(screen.getByRole("button", { name: "Main checkout on Away" })).toBeDisabled();
  expect(screen.getByRole("button", { name: "creating on Server" })).toBeDisabled();
  for (const key of ["1", "2", "3"]) await fireEvent.keyDown(window, { metaKey: true, key });
  expect(onSelectWorkspace.mock.calls).toEqual([
    ["server", "/repo", []],
    ["server", "/ready", []],
  ]);
  onSelectWorkspace.mockClear();
  await fireEvent.click(screen.getByRole("button", { name: "Delete workspace ready on Server" }));
  expect(onSelectWorkspace).toHaveBeenCalledExactlyOnceWith("server", "/repo", []);
});

it("drags Main checkout below a worktree and restores its position on remount", async () => {
  const props = {
    projects: [project("/repo"), worktree("/repo/feature", "/repo")],
    conversations: [conv("root", "/repo"), conv("feature", "/repo/feature")],
  };
  const view = render(Harness, { props });
  const main = screen.getByText("Main checkout").closest("button")!;
  const branch = screen.getByText("feature").closest("button")!;
  const below = () =>
    !!(
      screen.getByText("feature").compareDocumentPosition(screen.getByText("Main checkout")) &
      Node.DOCUMENT_POSITION_FOLLOWING
    );
  expect(below()).toBe(false);
  for (const [index, button] of [main, branch].entries()) {
    const row = button.closest<HTMLElement>("[data-reorderable-item]")!;
    vi.spyOn(row, "getBoundingClientRect").mockReturnValue(
      new DOMRect(0, 100 + index * 50, 200, 50),
    );
  }
  await fireEvent.pointerDown(main, { button: 0, clientX: 10, clientY: 110 });
  await fireEvent.pointerMove(window, { clientX: 10, clientY: 198 });
  const preview = document.querySelector<HTMLElement>(".reorder-drag-preview")!;
  expect(preview).toHaveAttribute("inert");
  expect(within(preview).getByText("Main checkout")).toBeInTheDocument();
  expect(within(preview).getByText("1 conversation")).toBeInTheDocument();
  await fireEvent.pointerUp(window, { clientX: 10, clientY: 198 });
  expect(preview).not.toBeInTheDocument();
  await waitFor(() => expect(below()).toBe(true));
  view.unmount();
  render(Harness, { props });
  expect(below()).toBe(true);
});

it("reopens remote chats on their own host from Chats without a registered project", async () => {
  const { open, model } = remoteModel();
  model.catalogs = [
    {
      host: { id: "server", name: "Server", transport: "ssh", url: "" },
      online: true,
      state: {
        projects: [],
        conversations: [
          conv("remote", "/working", { workspacePath: ACP_CHAT_WORKSPACE_PATH }),
          conv("hidden", ACP_CHAT_WORKSPACE_PATH, { archived: true }),
          conv("inactive", ACP_CHAT_WORKSPACE_PATH, { active: false }),
        ],
      },
    },
  ];
  render(Harness, {
    props: {
      projects: [],
      conversations: [],
      federation: {
        model,
        projects: [],
        chooseWorkspace: vi.fn(),
        openConversation: vi.fn(),
      },
    },
  });
  expect(screen.queryByText("No chats")).toBeNull();
  expect(screen.queryByText("Title hidden")).toBeNull();
  expect(screen.queryByText("Title inactive")).toBeNull();
  await fireEvent.click(screen.getByText("Title remote"));
  expect(open).toHaveBeenCalledWith("server", { workspacePath: "CHAT", conversationId: "remote" });
});

describe("Chats across hosts", () => {
  function setup() {
    const { open, model } = remoteModel();
    const server = { id: "server", name: "Server", transport: "ssh" as const, url: "" };
    model.catalogs = [
      {
        host: { ...server, icon: "cloud" },
        online: true,
        state: {
          projects: [],
          conversations: [
            conv("same", "CHAT", { title: "Remote", age: 2 }),
            child("child", "CHAT", "same", { age: 5.5 }),
            conv("old", "CHAT", { age: 6 }),
          ],
        },
      },
      {
        host: { ...server, id: "offline", name: "Laptop" },
        online: false,
        state: { projects: [], conversations: [conv("same", "CHAT", { title: "Away", age: 3 })] },
      },
    ];
    const onNewChat = vi.fn();
    render(Harness, {
      props: {
        onNewChat,
        projects: [],
        conversations: [
          conv("same", "CHAT", { title: "Local", age: 1 }),
          conv("recent", "CHAT", { age: 4 }),
          conv("older", "CHAT", { age: 5 }),
        ],
        federation: {
          model,
          projects: [],
          chooseWorkspace: vi.fn(),
          openConversation: vi.fn(),
          onAddHost: vi.fn(),
        },
      },
    });
    return { open, onNewChat, chats: within(screen.getByRole("group", { name: "Chats" })) };
  }

  it("interleaves chats by recency with a single limit and keeps spawned chats on their host", async () => {
    const { open, chats } = setup();
    expect(chats.getAllByTestId("acp-conversation-row").map((b) => b.textContent?.trim())).toEqual([
      "Local",
      "Remote",
      "Away",
      "Title recent",
      "Title older",
    ]);
    expect(chats.queryByText("This Mac")).toBeNull();
    expect(chats.queryByText("Server")).toBeNull();
    expect(chats.queryByTitle("This Mac")).toBeNull();
    const hostIcon = chats.getByTitle("Server");
    expect(hostIcon.firstElementChild).toHaveAttribute("aria-hidden", "true");
    expect(hostIcon.querySelector(".host-app-icon")).toBeNull();
    expect(chats.getByRole("button", { name: "Remote on Server" })).toBeEnabled();
    expect(chats.getByRole("button", { name: "Away on Laptop" })).toBeDisabled();
    await fireEvent.keyDown(window, { metaKey: true, key: "2" });
    expect(open).toHaveBeenCalledWith("server", { workspacePath: "CHAT", conversationId: "same" });
    await fireEvent.click(chats.getByRole("button", { name: "Show 2 more" }));
    await fireEvent.click(chats.getByRole("button", { name: "Title child on Server" }));
    expect(open).toHaveBeenCalledWith("server", { workspacePath: "CHAT", conversationId: "child" });
    expect(chats.getByText("Title old")).toBeInTheDocument();
  });

  it("opens the shared host picker for New chat", async () => {
    const { onNewChat } = setup();
    await fireEvent.click(screen.getByRole("button", { name: "New chat" }));
    expect(screen.getAllByRole("menuitem")[0]).toHaveTextContent("This Mac");
    expect(screen.getByRole("menuitem", { name: "Laptop (offline)" })).toBeDisabled();
    await fireEvent.click(screen.getByRole("menuitem", { name: "Server" }));
    expect(onNewChat).toHaveBeenCalledExactlyOnceWith("server");
  });

  it("starts a local chat directly when there are no other hosts", async () => {
    const onNewChat = vi.fn();
    render(Harness, { props: { projects: [], conversations: [], onNewChat } });
    await fireEvent.click(screen.getByRole("button", { name: "New chat" }));
    expect(onNewChat).toHaveBeenCalledExactlyOnceWith("local");
    expect(screen.queryByRole("menu")).toBeNull();
  });
});

describe("New workspace host picker", () => {
  const root = project("/repo", { projectId: "repo", workspaceId: "main" });
  const clone = project("/remote/repo", { projectId: "repo", workspaceId: "remote-main" });
  const server = { id: "server", name: "Server", transport: "ssh" as const, url: "" };

  function setup(local: ACPNavProject[], remote: ACPNavProject[]) {
    const { model } = remoteModel(local);
    model.catalogs = [
      {
        host: { ...server, icon: "cloud" },
        online: true,
        state: { projects: remote, conversations: [] },
      },
      { host: { ...server, id: "other", name: "Other" }, online: false },
    ];
    const createWorktree = vi.fn();
    const chooseWorkspace = vi.fn();
    const onWorkspaceCreation = vi.fn<(creation: WorkspaceCreation) => void>();
    const onAddHost = vi.fn();
    render(Harness, {
      props: {
        projects: local,
        conversations: [],
        onWorkspaceCreation,
        federation: {
          model,
          projects: model.projects,
          createWorktree,
          chooseWorkspace,
          onAddHost,
          openConversation: vi.fn(),
        },
      },
    });
    const button = screen.getByRole("button", { name: "Add workspace for repo" });
    return { model, createWorktree, chooseWorkspace, onWorkspaceCreation, onAddHost, button };
  }

  it("keeps the local-only button direct", () => {
    render(Harness, { props: { projects: [root], conversations: [] } });
    expect(screen.queryByRole("button", { name: "This Mac" })).toBeNull();
    expect(screen.getByRole("button", { name: "Add workspace for repo" })).not.toHaveAttribute(
      "aria-haspopup",
    );
  });

  it("shows the conversation count followed by on, a monochrome symbol and the host name", () => {
    setup([root], [clone, worktree("/remote/feature", clone.path)]);
    for (const name of ["Main checkout", "Main checkout on Server", "feature on Server"]) {
      const row = screen.getByRole("button", { name });
      expect(row).not.toHaveTextContent("on Server");
      const card = workspaceCard(name);
      const local = name === "Main checkout";
      const on = within(card).getByText("on");
      expect(on.previousElementSibling).toHaveTextContent("0 conversations");
      const icon = on.nextElementSibling!;
      expect(icon.firstElementChild).toHaveAttribute("aria-hidden", "true");
      expect(icon.querySelector(".host-app-icon")).toBeNull();
      expect(icon.querySelector('[aria-label="Online"]')).toBeNull();
      expect(icon?.nextElementSibling).toHaveTextContent(local ? "This Mac" : "Server");
    }
  });

  it("anchors This Mac under the pointer and leaves the project alone on dismissal", async () => {
    const previous = get(appState);
    const menu = vi.spyOn(menuSpec, "presentNativeMenu").mockResolvedValue(undefined);
    try {
      appState.set({
        ...previous,
        environment: {
          ...previous.environment,
          assistantHost: "desktop",
          operatingSystem: "darwin",
        },
      });
      const { button, model, createWorktree } = setup([root], []);
      await fireEvent.click(button, { clientX: 224, clientY: 320, detail: 1 });
      await waitFor(() => expect(menu).toHaveBeenCalledOnce());
      const [rows, anchor, options] = menu.mock.calls[0];
      expect(rows[0]).toMatchObject({ id: "local", label: "This Mac", enabled: true });
      expect(anchor).toEqual({ x: 200, y: 300 });
      expect(options?.highlightStyle).toBe("themed");
      expect(createWorktree).not.toHaveBeenCalled();
      expect(model.api.transfer).not.toHaveBeenCalled();
    } finally {
      menu.mockRestore();
      appState.set(previous);
    }
  });

  it("offers This Mac first, disables offline hosts and opens host setup", async () => {
    const { button, onAddHost, createWorktree } = setup([root], []);
    await fireEvent.click(button);
    expect(screen.getAllByRole("menuitem")[0]).toHaveTextContent("This Mac");
    expect(screen.getByRole("menuitem", { name: "Other (offline)" })).toBeDisabled();
    await fireEvent.click(screen.getByRole("menuitem", { name: "Add host…" }));
    expect(onAddHost).toHaveBeenCalledOnce();
    expect(createWorktree).not.toHaveBeenCalled();
  });

  it("uses the selected host's existing main checkout", async () => {
    const { button, model, createWorktree } = setup([root], [clone]);
    vi.spyOn(model, "refreshCatalog").mockResolvedValue(undefined);
    await fireEvent.click(button);
    await fireEvent.click(screen.getByRole("menuitem", { name: "Server" }));
    await waitFor(() =>
      expect(createWorktree).toHaveBeenCalledWith(
        "server",
        clone.path,
        expect.any(WorkspaceCreation),
      ),
    );
    expect(model.api.transfer).not.toHaveBeenCalled();
  });

  it("opens a regular draft for a first push without starting the transfer", async () => {
    const { button, model, createWorktree, chooseWorkspace, onWorkspaceCreation } = setup(
      [root],
      [],
    );
    await fireEvent.click(button);
    await fireEvent.click(screen.getByRole("menuitem", { name: "Server" }));
    expect(chooseWorkspace).toHaveBeenCalledWith(
      expect.objectContaining({ project: root }),
      "server",
    );
    expect(onWorkspaceCreation).not.toHaveBeenCalled();
    expect(model.api.transfer).not.toHaveBeenCalled();
    expect(createWorktree).not.toHaveBeenCalled();
  });

  it("acts on This Mac even though it is the default host", async () => {
    const { button, model } = setup([], [clone]);
    vi.mocked(model.api.transfer).mockResolvedValue({
      workspacePath: "/local/wt",
      workspaceId: "local-wt",
      verify: async () => true,
    });
    await fireEvent.click(button);
    await fireEvent.click(screen.getByRole("menuitem", { name: "This Mac" }));
    await waitFor(() =>
      expect(model.api.transfer).toHaveBeenCalledWith(
        expect.objectContaining({
          sourceHostId: "server",
          sourceWorkspaceId: "remote-main",
          destinationHostId: "local",
        }),
        expect.any(Function),
      ),
    );
  });
});

describe("federated sidebar", () => {
  function setup(
    activeRemote?: { hostId: string; conversationId: string },
    draft?: ACPNavConversation,
    homePath?: string,
  ) {
    const { open, model } = remoteModel();
    model.catalogs = [
      {
        host: { id: "server", name: "Server", transport: "ssh", url: "" },
        online: true,
        state: {
          projects: [project("/repo", { name: "Remote repo" }), worktree("/wt", "/repo")],
          conversations: [
            conv("old", "CHAT", { active: false, archived: true }),
            conv("chat", "CHAT"),
            draft ?? conv("same", "/repo", { title: "Remote parent" }),
            child("kid", "/repo", "same", { age: 1 }),
            conv("branch", "/wt"),
          ],
        },
      },
    ];
    const openConversation = vi.fn();
    const showProjectSettings = vi.fn();
    const createWorktree = vi.fn();
    const archiveSession = vi.fn(async () => ["same"]);
    const renameConversation = vi.fn();
    const restoreConversation = vi.fn();
    const deleteConversation = vi.fn();
    const refresh = vi.spyOn(model, "refreshCatalog").mockResolvedValue(undefined);
    model.runtimes.set("server", {
      host: { hostId: "server" },
      acpConversationRepo: {
        sessions: draft
          ? [
              {
                ...navToConversationSummary(draft),
                title: draft.sessionId ? draft.title : "On the server",
                draftPromptPresent: true,
              },
            ]
          : model.catalogs[0]!.state!.conversations!.map(navToConversationSummary),
        archiveSession,
        renameConversation,
        restoreConversation,
        deleteConversation,
        deleteState: { status: "success" },
      },
    } as unknown as Parameters<typeof model.runtimes.set>[1]);
    const editWorkspace = vi.spyOn(model, "editWorkspace").mockResolvedValue(undefined);
    const props = {
      home: homePath ? { hostId: "server", path: homePath } : undefined,
      projects: [project("/repo")],
      conversations: [conv("same", "/repo")],
      onSelectWorkspace: vi.fn(),
      onActiveConversationIdChange: vi.fn(() => "replacement"),
      federation: {
        model,
        projects: model.projects,
        activeRemote,
        openConversation,
        chooseWorkspace: vi.fn(),
        showProjectSettings,
        createWorktree,
      },
    };
    const view = render(Harness, { props });
    return {
      view,
      props,
      editWorkspace,
      open,
      openConversation,
      showProjectSettings,
      createWorktree,
      archiveSession,
      renameConversation,
      restoreConversation,
      deleteConversation,
      refresh,
    };
  }

  it("summarizes activity on the matching host only", async () => {
    const { props, openConversation } = setup(
      undefined,
      conv("same", "/repo", {
        liveStatus: { working: true, waitingForUser: false, unread: false },
      }),
    );
    const remote = within(screen.getByRole("group", { name: "Server · /repo" }));
    expect(remote.queryByRole("button", { name: /Collapse Main checkout/ })).toBeNull();
    expect(remote.getByLabelText("Workspace responding")).toBeVisible();
    expect(screen.getAllByLabelText("Workspace responding")).toHaveLength(1);
    expect(remote.queryByTestId("acp-conversation-row")).toBeNull();

    expect(props.onSelectWorkspace).not.toHaveBeenCalled();
    expect(openConversation).not.toHaveBeenCalled();
  });

  it("uses the draft preview from the workspace's own host", () => {
    setup(
      undefined,
      conv("same", "/repo", { sessionId: undefined, title: "New conversation" }),
      "/repo",
    );
    const remote = screen.getByRole("button", { name: "On the server" });
    expect(within(remote.parentElement!).getByLabelText("Unsent draft")).toBeVisible();
    expect(workspaceCard("Main checkout on Server")).toHaveTextContent("2 conversations");
    expect(workspaceCard("Main checkout")).toHaveTextContent("1 conversation");
  });

  it("marks an unsent remote reply without changing the saved title or the matching local row", () => {
    setup(undefined, conv("same", "/repo", { title: "Saved title" }), "/repo");
    const remote = screen.getByRole("button", { name: "Saved title" });
    expect(within(remote.parentElement!).getByLabelText("Unsent draft")).toBeVisible();
    expect(screen.getAllByLabelText("Unsent draft")).toHaveLength(1);
  });

  it("highlights only the active host's checkout for an open workspace", async () => {
    const { view } = setup({ hostId: "server", conversationId: "same" });
    const remote = within(screen.getByRole("group", { name: "Server · /repo" }));
    await view.rerender({ activeWorkspace: { hostId: "server", workspacePath: "/repo" } });
    expect(screen.getByRole("button", { current: true })).toBe(
      remote.getByRole("button", { name: "Main checkout on Server" }),
    );
    expect(screen.queryByText("Open")).toBeNull();
    await view.rerender({ activeWorkspace: { hostId: "local", workspacePath: "/repo" } });
    expect(screen.getByRole("button", { current: true })).not.toBe(
      remote.getByRole("button", { name: "Main checkout on Server" }),
    );
  });

  describe("remote worktree deletion", () => {
    afterEach(() => vi.useRealTimers());

    const remove = () => screen.getByRole("button", { name: "Delete workspace wt on Server" });

    it("selects the preceding remote checkout only when that host's workspace is active", async () => {
      const { view, props } = setup({ hostId: "server", conversationId: "branch" });
      await view.rerender({ activeWorkspace: { hostId: "server", workspacePath: "/wt" } });
      await fireEvent.click(remove());
      expect(props.onSelectWorkspace).toHaveBeenCalledExactlyOnceWith("server", "/repo", [
        "same",
        "kid",
      ]);
      expect(props.onActiveConversationIdChange).not.toHaveBeenCalled();
    });

    it.each(["replacement", "another-chat"])(
      "undo respects the current selection (%s)",
      async (activeConversationId) => {
        const { view, props, openConversation, editWorkspace } = setup({
          hostId: "server",
          conversationId: "branch",
        });
        await fireEvent.click(remove());
        expect(props.onActiveConversationIdChange).toHaveBeenCalledWith(null);
        await view.rerender({
          activeConversationId,
          federation: { ...props.federation, activeRemote: undefined },
        });
        await fireEvent.keyDown(window, { metaKey: true, key: "z" });
        expect(remove()).toBeVisible();
        expect(editWorkspace).not.toHaveBeenCalled();
        if (activeConversationId === "replacement") {
          expect(openConversation).toHaveBeenCalledWith(
            expect.objectContaining({ host: expect.objectContaining({ id: "server" }) }),
            "branch",
          );
        } else expect(openConversation).not.toHaveBeenCalled();
      },
    );

    it("hides the row immediately and lets Cancel undo deletion without a confirmation", async () => {
      const { editWorkspace, props } = setup();
      vi.useFakeTimers();
      await fireEvent.click(remove());
      expect(props.onSelectWorkspace).not.toHaveBeenCalled();
      expect(screen.queryByText("Delete workspace?")).toBeNull();
      expect(screen.queryByRole("button", { name: "wt on Server" })).toBeNull();
      expect(screen.getByRole("button", { name: "Main checkout on Server" })).toBeVisible();
      await fireEvent.click(screen.getByRole("button", { name: "Cancel deleting workspace..." }));
      expect(remove()).toBeVisible();
      expect(screen.getByRole("button", { name: "wt on Server" })).toBeVisible();
      await vi.advanceTimersByTimeAsync(4000);
      expect(editWorkspace).not.toHaveBeenCalled();
    });

    it("waits for the full undo window before deleting on the original host", async () => {
      const { editWorkspace } = setup();
      vi.useFakeTimers();
      await fireEvent.click(remove());
      await vi.advanceTimersByTimeAsync(2999);
      expect(editWorkspace).not.toHaveBeenCalled();
      await vi.advanceTimersByTimeAsync(1);
      expect(editWorkspace).toHaveBeenCalledExactlyOnceWith(
        expect.objectContaining({
          host: expect.objectContaining({ id: "server" }),
          project: expect.objectContaining({ path: "/wt" }),
        }),
        { remove: true },
      );
      expect(screen.queryByText("Deleting workspace...")).toBeNull();
    });

    it("also allows undo after confirming the composer's delete command", async () => {
      const { editWorkspace } = setup({ hostId: "server", conversationId: "branch" });
      getConversationActions()?.deleteWorktree("/wt");
      const confirm = await screen.findByRole("button", { name: "Delete Workspace" });
      await fireEvent.click(confirm);
      await fireEvent.click(screen.getByRole("button", { name: "Cancel deleting workspace..." }));
      expect(editWorkspace).not.toHaveBeenCalled();
      expect(remove()).toBeVisible();
    });

    it("restores the remote row if teardown fails", async () => {
      const { editWorkspace } = setup();
      editWorkspace.mockRejectedValueOnce(new Error("Host offline"));
      vi.useFakeTimers();
      await fireEvent.click(remove());
      await vi.advanceTimersByTimeAsync(3000);
      expect(remove()).toBeVisible();
      expect(screen.getAllByText(/Host offline/).length).toBeGreaterThan(0);
      await vi.advanceTimersByTimeAsync(5000);
    });

    it("cancels pending work on unmount", async () => {
      const { editWorkspace, view } = setup();
      vi.useFakeTimers();
      await fireEvent.click(remove());
      view.unmount();
      await vi.advanceTimersByTimeAsync(3000);
      expect(editWorkspace).not.toHaveBeenCalled();
    });
  });

  it("numbers chats and workspace headings once each, including identical paths on different hosts", async () => {
    const {
      open,
      openConversation,
      props: { onSelectWorkspace },
    } = setup();
    await fireEvent.keyDown(window, { metaKey: true, key: "Meta" });
    expect(await screen.findByTitle("⌘1")).toBeVisible();
    for (const [label, shortcut] of [
      ["Main checkout", "⌘2"],
      ["Main checkout on Server", "⌘3"],
      ["wt on Server", "⌘4"],
    ]) {
      expect(
        within(screen.getByRole("button", { name: label }).parentElement!).getByTitle(shortcut),
      ).toBeVisible();
    }
    expect(screen.queryByTitle("⌘5")).toBeNull();
    await fireEvent.keyUp(window, { key: "Meta" });
    expect(screen.queryByTitle("⌘2")).toBeNull();

    for (const key of ["1", "2", "3", "4", "5"])
      await fireEvent.keyDown(window, { metaKey: true, key });
    expect(open).toHaveBeenCalledWith("server", { workspacePath: "CHAT", conversationId: "chat" });
    expect(onSelectWorkspace.mock.calls).toEqual([
      ["local", "/repo", ["same"]],
      ["server", "/repo", ["same", "kid"]],
      ["server", "/wt", ["branch"]],
    ]);
    expect(openConversation).not.toHaveBeenCalled();
    await fireEvent.click(screen.getByRole("button", { name: "Collapse Remote repo" }));
    await fireEvent.keyDown(window, { metaKey: true, key: "3" });
    expect(onSelectWorkspace).toHaveBeenCalledTimes(3);
  });

  it("routes Cmd-T to the tab menu and keeps Cmd-P for the search palette", async () => {
    setup();
    const open = vi.fn((event: Event) => event.preventDefault());
    window.addEventListener("camber:desktop-new-tab", open);
    onTestFinished(() => window.removeEventListener("camber:desktop-new-tab", open));
    expect(await fireEvent.keyDown(window, { metaKey: true, key: "t" })).toBe(false);
    expect(open).toHaveBeenCalledOnce();
    expect(screen.queryByRole("dialog", { name: "Search conversations" })).toBeNull();
    await fireEvent.keyDown(window, { metaKey: true, key: "p" });
    expect(await screen.findByRole("dialog", { name: "Search conversations" })).toBeVisible();
    await fireEvent.keyDown(window, { metaKey: true, key: "t" });
    expect(
      window.dispatchEvent(new CustomEvent("camber:desktop-new-tab", { cancelable: true })),
    ).toBe(false);
    expect(open).toHaveBeenCalledOnce();
  });

  it("opens spawned remote conversations through search on the matching host", async () => {
    const { openConversation } = setup();
    await fireEvent.click(screen.getByRole("button", { name: "Search" }));
    const dialog = await screen.findByRole("dialog", { name: "Search conversations" });
    const input = within(dialog).getByPlaceholderText(/Search conversations/);
    await fireEvent.input(input, { target: { value: "kid" } });
    await waitFor(() => expect(dialog).toHaveTextContent("Remote repo · Server"));
    await fireEvent.keyDown(input, { metaKey: true, key: "1" });
    expect(openConversation).toHaveBeenCalledWith(
      expect.objectContaining({ host: expect.objectContaining({ id: "server" }) }),
      "kid",
    );
  });

  it("keeps archived sessions out of normal search and restores on the owning host", async () => {
    const { restoreConversation, refresh } = setup();
    await fireEvent.click(screen.getByRole("button", { name: "Search" }));
    const dialog = await screen.findByRole("dialog", { name: "Search conversations" });
    expect(dialog).not.toHaveTextContent("Title old");
    await fireEvent.click(within(dialog).getByRole("button", { name: "Remote archive" }));
    expect(dialog).toHaveTextContent("Title old");
    await fireEvent.click(within(dialog).getByText("Restore"));
    await waitFor(() =>
      expect(restoreConversation).toHaveBeenCalledWith(
        "CHAT",
        expect.objectContaining({ id: "old" }),
      ),
    );
    expect(refresh).toHaveBeenCalledWith("server", { force: true });
  });

  it("renames and archives only on the owning host despite identical local IDs", async () => {
    const { renameConversation, archiveSession, refresh } = setup(undefined, undefined, "/repo");
    selectMenuAction("Rename Conversation");
    await fireEvent.contextMenu(screen.getByText("Remote parent"));
    const input = await screen.findByLabelText("Rename Remote parent");
    expect(workspaceCard("Main checkout")).toHaveTextContent("1 conversation");
    await fireEvent.input(input, { target: { value: "New title" } });
    await fireEvent.keyDown(input, { key: "Enter" });
    expect(renameConversation).toHaveBeenCalledWith("same", "New title");
    await fireEvent(
      screen.getByText("Remote parent"),
      new MouseEvent("auxclick", { button: 1, bubbles: true, cancelable: true }),
    );
    expect(archiveSession).toHaveBeenCalledWith("/repo", "session-same", "poolside", "same");
    await waitFor(() => expect(refresh).toHaveBeenCalledTimes(2));
    expect(refresh).toHaveBeenCalledWith("server", { force: true });
  });

  it("requires confirmation before deleting a remote standalone conversation", async () => {
    const { deleteConversation, refresh } = setup();
    selectMenuAction("Delete Conversation...");
    await fireEvent.contextMenu(screen.getByText("Title chat"));
    const confirm = await screen.findByRole("button", { name: "Delete Conversation" });
    expect(deleteConversation).not.toHaveBeenCalled();
    await fireEvent.click(confirm);
    expect(deleteConversation).toHaveBeenCalledWith("chat", "session-chat", "poolside");
    await waitFor(() => expect(refresh).toHaveBeenCalledWith("server", { force: true }));
  });

  it("shows only offline dots in the sidebar and every connection state on Home", async () => {
    const { view, props } = setup({ hostId: "server", conversationId: "same" }, undefined, "/repo");
    const { model } = props.federation;
    for (const [status, label] of [
      ["checking", "Checking…"],
      ["accessFailed", "Offline"],
      ["authorizing", "Connecting…"],
      [undefined, "Online"],
    ] as const) {
      model.catalogs = [{ ...model.catalogs[0]!, online: !status, status }];
      await view.rerender({ federation: { ...props.federation, projects: model.projects } });
      const home = within(screen.getByRole("region", { name: "Workspace home" }));
      const remote = within(workspaceCard("Main checkout on Server"));
      expect(home.getByRole("img", { name: label })).toBeVisible();
      const dot = remote.queryByRole("img", { name: /^(Online|Offline|Checking…|Connecting…)$/ });
      if (label === "Offline") expect(dot).toHaveAccessibleName("Offline");
      else expect(dot).toBeNull();
    }
  });

  it("targets the remote checkout from Home when the same path exists locally", async () => {
    const { props } = setup({ hostId: "server", conversationId: "same" }, undefined, "/repo");
    const home = within(screen.getByRole("region", { name: "Workspace home" }));
    selectMenuAction("New Conversation");
    await fireEvent.contextMenu(home.getByRole("heading", { level: 1 }));
    await waitFor(() =>
      expect(props.federation.chooseWorkspace).toHaveBeenCalledWith(
        expect.objectContaining({
          host: expect.objectContaining({ id: "server" }),
          project: expect.objectContaining({ path: "/repo" }),
        }),
      ),
    );
  });

  it("keeps the local row when the composer archives a matching remote ID", async () => {
    setup({ hostId: "server", conversationId: "same" }, undefined, "/repo");
    expect(screen.getByText("Remote parent")).toBeVisible();
    expect(getConversationActions()?.archiveConversation("same")).toBe(true);
    await waitFor(() => expect(screen.queryByText("Remote parent")).toBeNull());
    expect(workspaceCard("Main checkout")).toHaveTextContent("1 conversation");
    expect(screen.queryByText("Title kid")).toBeNull();
  });

  it("routes project settings and worktree creation to the remote project", async () => {
    const { showProjectSettings, createWorktree } = setup();
    const row = screen.getByRole("button", { name: "Collapse Remote repo" });
    selectMenuAction("Project Settings...");
    await fireEvent.contextMenu(row);
    expect(showProjectSettings).toHaveBeenCalledWith("server", "/repo");
    selectMenuAction("New Workspace");
    await fireEvent.contextMenu(row);
    expect(createWorktree).toHaveBeenCalledWith("server", "/repo", expect.any(WorkspaceCreation));
  });
});

describe("DesktopSideBar workspace conversations", () => {
  it("shows legacy home-scoped remote conversations in Chats", async () => {
    const previous = get(appState);
    try {
      appState.set({
        ...previous,
        homeDirectory: "/home/service",
        environment: { ...previous.environment, isRemote: true },
      });
      render(Harness, {
        props: {
          projects: [project("/repo")],
          conversations: [
            conv("old", "/home/service"),
            conv("project", "/repo", { workspacePath: "/" }),
            conv("chat", "/repo", { workspacePath: "CHAT" }),
          ],
        },
      });
      const chats = within(screen.getByRole("group", { name: "Chats" }));
      expect(chats.getByText("Title old")).toBeVisible();
      expect(chats.getByText("Title chat")).toBeVisible();
      expect(chats.queryByText("Title project")).toBeNull();
      await fireEvent.click(screen.getByRole("button", { name: /Collapse Chats/ }));
      expect(workspaceCard("Main checkout")).toHaveTextContent("1 conversation");
    } finally {
      appState.set(previous);
    }
  });

  it("counts all generations of spawned conversations", () => {
    render(Harness, {
      props: {
        projects: [project("/repo")],
        conversations: [
          conv("p", "/repo"),
          child("c", "/repo", "p"),
          child("g", "/repo", "c", { rootId: "p" }),
        ],
        activeConversationId: "g",
      },
    });
    expect(workspaceCard("Main checkout")).toHaveTextContent("3 conversations");
    expect(screen.queryByTestId("acp-conversation-row")).toBeNull();

    expect(screen.queryByRole("button", { name: /sub-agent/ })).toBeNull();
  });

  it("shows both workspace summaries despite a legacy collapsed flag", () => {
    render(Harness, {
      props: {
        projects: [project("/repo"), worktree("/repo/wt", "/repo", { collapsed: true })],
        conversations: [conv("p", "/repo/wt"), child("c", "/repo", "p")],
      },
    });
    for (const name of ["Main checkout", "wt"])
      expect(workspaceCard(name)).toHaveTextContent("1 conversation");

    expect(screen.queryByRole("button", { name: /sub-agent/ })).toBeNull();
  });

  it("keeps a child top-level when the parent's project is collapsed", () => {
    render(Harness, {
      props: {
        projects: [project("/a", { collapsed: true }), project("/b")],
        conversations: [conv("p", "/a"), child("c", "/b", "p")],
      },
    });
    expect(workspaceCard("Main checkout")).toHaveTextContent("1 conversation");
  });

  it("keeps a child top-level in its own group when the parent lives in another", async () => {
    render(Harness, {
      props: {
        projects: [project("/repo")],
        conversations: [conv("p", ACP_CHAT_WORKSPACE_PATH), child("c", "/repo", "p")],
      },
    });
    expect(workspaceCard("Main checkout")).toHaveTextContent("1 conversation");
    await fireEvent.click(screen.getByRole("button", { name: /Collapse Chats/ }));
    expect(workspaceCard("Main checkout")).toHaveTextContent("1 conversation");
  });

  it("renders a sub-agent in another worktree under that worktree, not its parent", () => {
    render(Harness, {
      props: {
        projects: [project("/repo"), worktree("/wt", "/repo")],
        conversations: [conv("p", "/repo"), child("c", "/wt", "p")],
      },
    });
    expect(workspaceCard("wt")).toHaveTextContent("1 conversation");
    expect(workspaceCard("Main checkout")).toHaveTextContent("1 conversation");
  });

  it("includes older spawned conversations in workspace activity", () => {
    const others = [0, 1, 2, 3, 4].map((i) => conv(`o${i}`, "/repo", { age: i }));
    const hiddenPlain = conv("plain", "/repo", { age: 10 });
    const hiddenPlainKid = child("plain-kid", "/repo", "plain", { age: 10 });
    const busyParent = conv("busy", "/repo", { age: 20 });
    const busyKid = child("busy-kid", "/repo", "busy", {
      age: 20,
      liveStatus: { working: true, waitingForUser: false, unread: false },
    });
    render(Harness, {
      props: {
        projects: [project("/repo")],
        conversations: [...others, hiddenPlain, hiddenPlainKid, busyParent, busyKid],
      },
    });
    expect(workspaceCard("Main checkout")).toHaveTextContent("9 conversations");
    expect(screen.getByLabelText("Workspace responding")).toBeVisible();
    expect(screen.queryByTestId("acp-conversation-row")).toBeNull();
  });

  describe("archive cascade", () => {
    const middleClick = (title: string) =>
      fireEvent(
        screen.getByText(title),
        new MouseEvent("auxclick", { button: 1, bubbles: true, cancelable: true }),
      );
    const archivedIds = (spy: ReturnType<typeof vi.fn>) => spy.mock.calls.map((call) => call[3]);
    const props = (archiveSession: ReturnType<typeof vi.fn>) => ({
      home: { hostId: "local", path: "/repo" },
      projects: [project("/repo")],
      conversations: [conv("p", "/repo"), child("c", "/repo", "p")],
      archiveSession,
    });

    it("archives sub-agents after the parent archive succeeds", async () => {
      const archiveSession = vi.fn(async () => {});
      render(Harness, { props: props(archiveSession) });
      await middleClick("Title p");
      await waitFor(() => expect(archivedIds(archiveSession)).toEqual(["p", "c"]));
    });

    it("does not archive a child twice when the helper already closed it", async () => {
      const archiveSession = vi.fn(async () => ["p", "c"]);
      render(Harness, { props: props(archiveSession) });
      await middleClick("Title p");
      expect(archivedIds(archiveSession)).toEqual(["p"]);
    });

    it("archives sub-agents spawned after the cascade began", async () => {
      let repo: Parameters<NonNullable<ComponentProps<typeof Harness>["onConversationRepo"]>>[0];
      const archiveSession = vi.fn(async (...args: unknown[]) => {
        if (args[3] === "p") {
          // Parent and child kept running meanwhile and spawned more work.
          repo.replaceConversations([
            conv("p", "/repo"),
            child("c", "/repo", "p"),
            child("n", "/repo", "p", { age: 1 }),
            child("ng", "/repo", "c", { age: 2, rootId: "p" }),
          ]);
        }
      });
      render(Harness, {
        props: { ...props(archiveSession), onConversationRepo: (r: typeof repo) => (repo = r) },
      });
      await middleClick("Title p");
      await waitFor(() => expect(archiveSession).toHaveBeenCalledTimes(4));
      expect(archivedIds(archiveSession).sort()).toEqual(["c", "n", "ng", "p"]);
    });

    it("archives grandchildren when archiving a mid-level child", async () => {
      const archiveSession = vi.fn(async () => {});
      render(Harness, {
        props: {
          home: { hostId: "local", path: "/repo" },
          projects: [project("/repo")],
          conversations: [
            conv("p", "/repo"),
            child("m", "/repo", "p", { age: 1 }),
            child("g", "/repo", "m", { age: 2, rootId: "p" }),
          ],
          activeConversationId: "m",
          archiveSession,
        },
      });
      await middleClick("Title m");
      await waitFor(() => expect(archivedIds(archiveSession)).toEqual(["m", "g"]));
    });

    it("leaves a sub-agent in another worktree when the parent is archived", async () => {
      const archiveSession = vi.fn(async () => {});
      render(Harness, {
        props: {
          home: { hostId: "local", path: "/repo" },
          projects: [project("/repo"), worktree("/wt", "/repo")],
          conversations: [
            conv("p", "/repo"),
            child("c", "/repo", "p", { age: 1 }),
            child("w", "/wt", "p", { age: 2 }),
            child("wg", "/repo", "w", { age: 3, rootId: "p" }),
          ],
          archiveSession,
        },
      });
      await middleClick("Title p");
      await waitFor(() => expect(archivedIds(archiveSession).sort()).toEqual(["c", "p", "wg"]));
      expect(workspaceCard("wt")).toHaveTextContent("1 conversation");
    });

    it("leaves sub-agents alone when the parent archive fails", async () => {
      const archiveSession = vi.fn(async (...args: unknown[]) => {
        if (args[3] === "p") throw new Error("boom");
      });
      render(Harness, { props: props(archiveSession) });
      await middleClick("Title p");
      await waitFor(() => expect(archiveSession).toHaveBeenCalledTimes(1));
      await new Promise((resolve) => setTimeout(resolve, 20));
      expect(archivedIds(archiveSession)).toEqual(["p"]);
      await waitFor(() => expect(present("Title p")).toBe(true));
      expect(present("Title c")).toBe(true);
    });
  });
});

describe("Workspace conversation rows", () => {
  it("keeps active conversations first and moves finished turns into completion order", async () => {
    const working = conv("running", "/repo", {
      age: 30,
      liveStatus: { working: true, waitingForUser: false, unread: false },
    });
    const waiting = conv("waiting", "/repo", {
      age: 40,
      liveStatus: { working: false, waitingForUser: true, unread: false },
    });
    const recent = conv("recent", "/repo", {
      age: 20,
      lastTurnEndedAt: "2026-07-29T11:59:00.000Z",
    });
    const unread = conv("unread", "/repo", {
      age: 5,
      lastTurnEndedAt: "2026-07-29T11:56:00.000Z",
      liveStatus: { working: false, waitingForUser: false, unread: true },
    });
    const legacy = conv("legacy", "/repo", { age: 2 });
    let repo: Parameters<NonNullable<ComponentProps<typeof Harness>["onConversationRepo"]>>[0];
    render(Harness, {
      props: {
        home: { hostId: "local", path: "/repo" },
        projects: [project("/repo")],
        conversations: [legacy, unread, recent, working, waiting],
        onConversationRepo: (value) => (repo = value),
      },
    });
    const home = within(screen.getByRole("region", { name: "Workspace home" }));
    const titles = () => home.getAllByText(/^Title /).map((node) => node.textContent);
    expect(titles()).toEqual([
      "Title running",
      "Title waiting",
      "Title recent",
      "Title legacy",
      "Title unread",
    ]);
    expect(home.getAllByRole("time").map((time) => time.getAttribute("datetime"))).toEqual([
      working.updatedAt,
      waiting.updatedAt,
      recent.lastTurnEndedAt,
      legacy.updatedAt,
      unread.lastTurnEndedAt,
    ]);

    repo!.replaceConversations([
      legacy,
      unread,
      recent,
      waiting,
      { ...working, liveStatus: undefined, lastTurnEndedAt: "2026-07-29T12:00:00.000Z" },
    ]);
    await waitFor(() =>
      expect(titles()).toEqual([
        "Title waiting",
        "Title running",
        "Title recent",
        "Title legacy",
        "Title unread",
      ]),
    );
  });

  it("moves focus through visible Home conversations and expanded children in display order", async () => {
    render(Harness, {
      props: {
        home: { hostId: "local", path: "/repo" },
        projects: [project("/repo")],
        conversations: [
          conv("a", "/repo", { age: 1 }),
          child("worker", "/repo", "a"),
          conv("b", "/repo", { age: 2 }),
        ],
      },
    });
    const page = screen.getByRole("region", { name: "Workspace home" });
    const home = within(page);
    const first = home.getByRole("button", { name: /^Title a/ });
    const last = home.getByRole("button", { name: /^Title b/ });
    expect(await fireEvent.keyDown(page, { key: "j", metaKey: true })).toBe(true);
    await fireEvent.keyDown(page, { key: "ArrowDown" });
    expect(first).toHaveFocus();
    await fireEvent.keyDown(first, { key: "j" });
    const worker = home.getByRole("button", { name: /^Title worker/ });
    expect(worker).toHaveFocus();
    await fireEvent.keyDown(worker, { key: "j" });
    expect(last).toHaveFocus();
    await fireEvent.keyDown(last, { key: "ArrowDown" });
    expect(last).toHaveFocus();
    await fireEvent.keyDown(last, { key: "k" });
    expect(worker).toHaveFocus();
    await fireEvent.keyDown(worker, { key: "ArrowUp" });
    expect(first).toHaveFocus();
    await fireEvent.keyDown(first, { key: "k" });
    expect(first).toHaveFocus();
    await fireEvent.keyDown(first, { key: "h" });
    await fireEvent.keyDown(first, { key: "j" });
    expect(last).toHaveFocus();
  });

  it("reveals the undo countdown when archiving from the Home context menu", async () => {
    const onCollapsedChange = vi.fn();
    render(Harness, {
      props: {
        home: { hostId: "local", path: "/repo" },
        projects: [project("/repo")],
        conversations: [conv("a", "/repo")],
        collapsed: true,
        onCollapsedChange,
      },
    });
    selectMenuAction("Archive Conversation");
    await fireEvent.contextMenu(
      within(screen.getByRole("region", { name: "Workspace home" })).getByText("Title a"),
    );
    expect(onCollapsedChange).toHaveBeenCalledWith(false);
    expect(screen.getByText("Archiving conversation...")).toBeInTheDocument();
  });

  it("archives the focused Home conversation with e and lets ⌘Z cancel the countdown", async () => {
    const archiveSession = vi.fn(async () => []);
    const onCollapsedChange = vi.fn();
    render(Harness, {
      props: {
        home: { hostId: "local", path: "/repo" },
        projects: [project("/repo")],
        conversations: [
          conv("a", "/repo", { age: 1 }),
          child("worker", "/repo", "a"),
          conv("b", "/repo", { age: 2 }),
        ],
        collapsed: true,
        onCollapsedChange,
        archiveSession,
      },
    });
    const page = screen.getByRole("region", { name: "Workspace home" });
    const home = within(page);
    const first = home.getByRole("button", { name: /^Title a/ });
    const next = home.getByRole("button", { name: /^Title b/ });
    expect(await fireEvent.keyDown(page, { key: "e" })).toBe(true);
    first.focus();
    expect(await fireEvent.keyDown(first, { key: "e", metaKey: true })).toBe(true);
    const animate = vi.spyOn(first.closest(".home-thread")!, "animate");
    await fireEvent.keyDown(first, { key: "e" });
    expect(animate).toHaveBeenCalledWith(
      expect.anything(),
      expect.objectContaining({ duration: ROW_EXIT_DURATION_MS }),
    );
    expect(onCollapsedChange).toHaveBeenCalledWith(false);
    expect(screen.getByText("Archiving 2 conversations...")).toBeInTheDocument();
    expect(home.queryByText("Title a")).toBeNull();
    expect(home.queryByText("Title worker")).toBeNull();
    expect(next).toHaveFocus();
    await fireEvent.keyDown(next, { key: "e", repeat: true });
    expect(next).toHaveFocus();
    const archive = home.getByRole("button", { name: "2 archived conversations" });
    await fireEvent.click(archive);
    expect(home.getByRole("button", { name: "Restore Title a" })).toBeEnabled();
    expect(home.getByRole("button", { name: "Restore Title worker" })).toBeEnabled();

    await fireEvent.keyDown(next, { key: "z", metaKey: true });
    expect(archive).not.toBeInTheDocument();
    expect(screen.queryByText("Archiving 2 conversations...")).toBeNull();
    expect(home.getByText("Title a")).toBeVisible();
    expect(home.getByText("Title worker")).toBeVisible();
    expect(archiveSession).not.toHaveBeenCalled();
  });

  it("restores a pending child together with a subsequently archived parent", async () => {
    const archiveSession = vi.fn(async () => []);
    const restoreChild = vi.fn();
    render(Harness, {
      props: {
        onCloseConversationForRemoval: (_host, id) =>
          id === "worker" ? Promise.resolve(restoreChild) : undefined,
        home: { hostId: "local", path: "/repo" },
        projects: [project("/repo")],
        conversations: [conv("a", "/repo"), child("worker", "/repo", "a")],
        archiveSession,
      },
    });
    const home = within(screen.getByRole("region", { name: "Workspace home" }));
    for (const title of [/^Title worker/, /^Title a/]) {
      const button = home.getByRole("button", { name: title });
      button.focus();
      await fireEvent.keyDown(button, { key: "e" });
    }
    expect(restoreChild).toHaveBeenCalledExactlyOnceWith(true);
    await fireEvent.click(home.getByRole("button", { name: "2 archived conversations" }));
    await fireEvent.click(home.getByRole("button", { name: "Restore Title worker" }));
    expect(home.getByRole("button", { name: /^Title worker/ })).toBeVisible();
    expect(home.getByRole("button", { name: /^Title a/ })).toBeVisible();
    expect(screen.queryByText(/Archiving/)).toBeNull();
    expect(archiveSession).not.toHaveBeenCalled();
  });

  it("restores a pending archive from Home before it reaches the helper", async () => {
    const archiveSession = vi.fn(async () => []);
    render(Harness, {
      props: {
        home: { hostId: "local", path: "/repo" },
        projects: [project("/repo")],
        conversations: [conv("a", "/repo"), child("worker", "/repo", "a")],
        archiveSession,
      },
    });
    const home = within(screen.getByRole("region", { name: "Workspace home" }));
    const worker = home.getByRole("button", { name: /^Title worker/ });
    const animate = vi.spyOn(worker.closest("li")!, "animate");
    worker.focus();
    await fireEvent.keyDown(worker, { key: "e" });
    expect(animate).toHaveBeenCalledWith(
      expect.anything(),
      expect.objectContaining({ duration: ROW_EXIT_DURATION_MS }),
    );
    await fireEvent.click(home.getByRole("button", { name: "1 archived conversation" }));
    await fireEvent.click(home.getByRole("button", { name: "Restore Title worker" }));
    expect(home.getByRole("button", { name: /^Title worker/ })).toBeVisible();
    expect(screen.queryByText("Archiving conversation...")).toBeNull();
    expect(archiveSession).not.toHaveBeenCalled();
  });

  it("opens and closes only the focused conversation’s subagents with h/l and the arrow keys", async () => {
    render(Harness, {
      props: {
        home: { hostId: "local", path: "/repo" },
        projects: [project("/repo")],
        conversations: [conv("a", "/repo"), child("worker", "/repo", "a"), conv("b", "/repo")],
      },
    });
    const home = within(screen.getByRole("region", { name: "Workspace home" }));
    const parent = home.getByRole("button", { name: /^Title a/ });
    const disclosure = home.getByRole("button", { name: "1 subagent for Title a" });
    const other = home.getByRole("button", { name: /^Title b/ });
    other.focus();
    expect(await fireEvent.keyDown(other, { key: "ArrowRight" })).toBe(true);
    parent.focus();
    expect(disclosure).toHaveAttribute("aria-expanded", "true");
    await fireEvent.keyDown(parent, { key: "h" });
    expect(await fireEvent.keyDown(parent, { key: "l", metaKey: true })).toBe(true);
    expect(disclosure).toHaveAttribute("aria-expanded", "false");
    for (const [open, close] of [
      ["l", "h"],
      ["ArrowRight", "ArrowLeft"],
    ] as const) {
      await fireEvent.keyDown(parent, { key: open });
      await fireEvent.keyDown(parent, { key: open, repeat: true });
      expect(disclosure).toHaveAttribute("aria-expanded", "true");
      expect(home.getByText("Title worker")).toBeVisible();
      expect(parent).toHaveFocus();
      await fireEvent.keyDown(parent, { key: "j" });
      const worker = home.getByRole("button", { name: /^Title worker/ });
      expect(worker).toHaveFocus();
      expect(await fireEvent.keyDown(worker, { key: open })).toBe(false);
      expect(worker).toHaveFocus();
      await fireEvent.keyDown(worker, { key: close });
      expect(parent).toHaveFocus();
      await fireEvent.keyDown(parent, { key: close, repeat: true });
      expect(disclosure).toHaveAttribute("aria-expanded", "false");
      expect(home.queryByText("Title worker")).toBeNull();
      expect(parent).toHaveFocus();
    }
  });

  it("nests single-line CLI and saved native agents under their own Home conversation", async () => {
    const openSubagent = vi.fn();
    render(Harness, {
      props: {
        home: { hostId: "local", path: "/repo" },
        projects: [project("/repo")],
        openSubagent,
        conversations: [
          child("nested", "/repo", "cli"),
          child("cli", "/repo", "parent"),
          conv("other", "/repo", { age: 1 }),
          conv("parent", "/repo", {
            age: 2,
            metadata: {
              subagents: [
                { key: "claude:a", title: "Check docs", status: "completed" },
                { key: "claude:b", parentKey: "claude:a", title: "Check links" },
                { key: "codex:worker", title: "Review tests", status: "running" },
              ],
            },
          }),
        ],
      },
    });
    const home = within(screen.getByRole("region", { name: "Workspace home" }));
    const disclosure = home.getByRole("button", { name: "5 subagents for Title parent" });
    expect(home.getAllByRole("button", { name: /subagents for/ })).toHaveLength(1);
    expect(disclosure).toHaveAttribute("aria-expanded", "true");
    const agentList = home.getAllByRole("list")[0]!;
    expect(agentList.previousElementSibling).toHaveTextContent("Title parent");
    expect(agentList.children).toHaveLength(3);
    const cli = within(agentList).getByRole("button", { name: /^Title cli/ });
    expect(cli.querySelector(".grid")).toBeNull();
    expect(cli.closest("li")).toHaveTextContent("Title nested");
    expect(within(agentList).queryByRole("button", { name: /Archive Title cli/ })).toBeNull();
    const claude = within(agentList).getByRole("button", { name: /Check docs/ });
    expect(claude).not.toHaveTextContent("Completed");
    expect(claude.closest("li")).toHaveTextContent("Check links");
    await fireEvent.click(claude);
    expect(openSubagent).toHaveBeenCalledWith(
      "parent",
      expect.objectContaining({ key: "claude:a" }),
      false,
    );
    await fireEvent.click(home.getByRole("button", { name: /Review tests/ }), { metaKey: true });
    expect(openSubagent).toHaveBeenCalledWith(
      "parent",
      expect.objectContaining({ key: "codex:worker" }),
      true,
    );
    expect(disclosure).toHaveAttribute("aria-expanded", "true");
    await fireEvent.click(disclosure);
    expect(disclosure).toHaveAttribute("aria-expanded", "false");
    expect(home.queryByRole("list")).toBeNull();
    expect(home.getByRole("button", { name: /^Title parent/ })).toBeVisible();
    expect(home.getByRole("button", { name: /^Title other/ })).toBeVisible();
    await fireEvent.click(disclosure);
    expect(disclosure).toHaveAttribute("aria-expanded", "true");
    expect(home.getByText("Title nested")).toBeVisible();
    expect(home.getByText("Check links")).toBeVisible();
    expect(home.getByText("Review tests")).toBeVisible();
    const nested = home.getByRole("button", { name: "Check links" });
    nested.focus();
    expect(await fireEvent.keyDown(nested, { key: "e" })).toBe(true);
    expect(nested).toHaveFocus();
    await fireEvent.keyDown(nested, { key: "ArrowLeft" });
    expect(disclosure).toHaveAttribute("aria-expanded", "false");
    expect(home.getByRole("button", { name: /^Title parent/ })).toHaveFocus();
  });

  it("shows each conversation's model, fast mode and effort beneath the title", () => {
    const cache = vi.spyOn(ACPAgentRepository.prototype, "cachedConfigFor").mockReturnValue({
      agentServer: "codex",
      configOptions: [
        {
          id: "model",
          name: "Model",
          type: "select",
          currentValue: "other",
          options: [
            { value: "other", name: "Other model" },
            { value: "gpt-6.3-astra", name: "GPT-6.3 Astra" },
          ],
        },
        {
          id: "reasoning_effort",
          name: "Reasoning effort",
          type: "select",
          currentValue: "high",
          options: ["low", "medium", "high", "xhigh"].map((value) => ({ value, name: value })),
        },
        { id: "fast-mode", name: "Fast mode", type: "boolean", currentValue: false },
      ],
      availableCommands: [],
      modes: null,
      promptCapabilities: null,
      agentInfo: null,
      cachedAt: new Date().toISOString(),
    });
    onTestFinished(() => cache.mockRestore());
    const selections = { model: "gpt-6.3-astra", "fast-mode": true, reasoning_effort: "low" };
    render(Harness, {
      props: {
        home: { hostId: "local", path: "/repo" },
        projects: [project("/repo")],
        conversations: [
          conv("fast", "/repo", {
            agentServer: "codex",
            metadata: { sessionConfig: { selections } },
          }),
          conv("older", "/repo", { agentServer: "codex" }),
        ],
      },
    });
    const home = within(screen.getByRole("region", { name: "Workspace home" }));
    const fast = home.getByRole("button", { name: /^Title fast/ });
    expect(within(fast).getByText("GPT-6.3 Astra")).toBeVisible();
    expect(within(fast).getByText("Light")).toBeVisible();
    expect(within(fast).getByLabelText("Fast mode")).toBeVisible();
    const older = home.getByRole("button", { name: /^Title older/ });
    expect(within(older).getByText("codex")).toBeVisible();
    expect(older).not.toHaveTextContent(/GPT-6.3 Astra|Light/);
    expect(within(older).queryByLabelText("Fast mode")).toBeNull();
  });

  it("shows the draft pencil only while a prompt is pending", async () => {
    let repo: Parameters<NonNullable<ComponentProps<typeof Harness>["onConversationRepo"]>>[0];
    render(Harness, {
      props: {
        home: { hostId: "local", path: "/repo" },
        projects: [project("/repo")],
        conversations: [conv("a", "/repo")],
        onConversationRepo: (value) => (repo = value),
      },
    });
    repo!.setDraftPromptPresence("a", true);
    expect(await screen.findByLabelText("Unsent draft")).toBeVisible();
    const home = within(screen.getByRole("region", { name: "Workspace home" }));
    expect(home.getByRole("time")).toBeVisible();
    repo!.setDraftPromptPresence("a", false);
    expect(await home.findByRole("time")).toBeVisible();
    await waitFor(() => expect(screen.queryByLabelText("Unsent draft")).toBeNull());
  });

  it("previews closed conversations, refreshing only active rows until the turn settles", async () => {
    const read = vi
      .spyOn(helper, "camberConversationReadPreviews")
      .mockResolvedValueOnce({
        previews: {
          idle: "**Most recent reply**\n\n## See [details](https://example.org)",
          busy: "Running\n  tests",
        },
      })
      .mockResolvedValueOnce({ previews: { busy: "Testing the second case" } })
      .mockResolvedValue({ previews: { busy: "Both tests passed" } });
    onTestFinished(() => read.mockRestore());
    let repo: Parameters<NonNullable<ComponentProps<typeof Harness>["onConversationRepo"]>>[0];
    const idle = conv("idle", "/repo", { age: 2 });
    const busy = conv("busy", "/repo", {
      liveStatus: { working: true, waitingForUser: false, unread: false },
    });
    render(Harness, {
      props: {
        home: { hostId: "local", path: "/repo" },
        projects: [project("/repo")],
        conversations: [idle, busy],
        onConversationRepo: (value) => (repo = value),
      },
    });
    const home = within(screen.getByRole("region", { name: "Workspace home" }));
    const reply = await home.findByText("Most recent reply See details");
    expect(reply.textContent).toBe("Most recent reply See details");
    expect(home.getByText("Running tests").textContent).toBe("Running tests");
    expect(await home.findByText("Testing the second case", {}, { timeout: 2500 })).toBeVisible();
    expect(read).toHaveBeenLastCalledWith({ conversationIds: ["busy"] });
    repo!.replaceConversations([
      idle,
      { ...busy, liveStatus: undefined, lastTurnEndedAt: "2026-07-29T12:05:00Z" },
    ]);
    expect(await home.findByText("Both tests passed")).toBeVisible();
    expect(reply).toBeVisible();
    expect(read).toHaveBeenLastCalledWith({ conversationIds: ["busy"] });
  });

  it("moves recent tools through the live preview until reply text resumes", async () => {
    const first = { toolCallId: "a", title: "Read /repo/main.go", kind: "read" };
    const read = vi
      .spyOn(helper, "camberConversationReadPreviews")
      .mockResolvedValueOnce({
        previews: { busy: "Read /repo/main.go" },
        tools: { busy: [{ ...first, status: "in_progress" }] },
      })
      .mockResolvedValueOnce({
        previews: { busy: "Run tests" },
        tools: {
          busy: [
            {
              toolCallId: "b",
              title: "/bin/zsh -lc 'cd /repo && CI=1 pnpm test'",
              kind: "execute",
              status: "failed",
            },
            { ...first, status: "completed" },
          ],
        },
      })
      .mockResolvedValue({ previews: { busy: "I found the failure." } });
    onTestFinished(() => read.mockRestore());
    render(Harness, {
      props: {
        home: { hostId: "local", path: "/repo" },
        projects: [project("/repo")],
        conversations: [
          conv("busy", "/repo", {
            liveStatus: { working: true, waitingForUser: false, unread: false },
          }),
        ],
      },
    });
    const calls = within(await screen.findByRole("list", { name: "Recent tool calls" }));
    const initial = calls.getByRole("listitem");
    expect(initial).toHaveTextContent("Read ./main.go");
    expect(initial).toHaveTextContent("in progress");
    await calls.findByText("pnpm test", {}, { timeout: 2500 });
    const items = calls.getAllByRole("listitem");
    expect(items).toHaveLength(2);
    expect(items[0]).toHaveTextContent("failed");
    expect(items[1]).toBe(initial);
    expect(initial).toHaveTextContent("completed");
    expect(await screen.findByText("I found the failure.", {}, { timeout: 2500 })).toBeVisible();
    expect(initial).not.toBeInTheDocument();
  });

  it("shows each conversation’s activity on its own row", () => {
    render(Harness, {
      props: {
        home: { hostId: "local", path: "/repo" },
        projects: [project("/repo")],
        conversations: [
          conv("a", "/repo", {
            liveStatus: { working: true, waitingForUser: false, unread: false },
          }),
          conv("b", "/repo", {
            liveStatus: { working: false, waitingForUser: true, unread: false },
          }),
          conv("c", "/repo", {
            liveStatus: { working: false, waitingForUser: false, unread: true },
          }),
          conv("idle", "/repo", { age: 9 }),
        ],
      },
    });
    const home = within(screen.getByRole("region", { name: "Workspace home" }));
    expect(home.queryByRole("img", { name: "Online" })).toBeNull();
    expect(home.getByLabelText("Conversation responding")).toBeVisible();
    expect(home.getByLabelText("Waiting for your input")).toBeVisible();
    expect(home.getByLabelText("Unread conversation")).toBeVisible();
    expect(home.queryByRole("button", { name: /^Archive Title / })).toBeNull();
    expect(home.getAllByRole("time")).toHaveLength(4);
    expect(
      within(home.getByRole("button", { name: /^Title idle/ })).getByRole("time"),
    ).toHaveAttribute("datetime", conv("idle", "/repo", { age: 9 }).updatedAt);
    expect(workspaceCard("Main checkout")).toHaveTextContent("4 conversations");
  });

  it("updates the workspace status as conversations wait, respond, and become unread", async () => {
    const unread = conv("a", "/repo", {
      liveStatus: { working: false, waitingForUser: false, unread: true },
    });
    const working = conv("b", "/repo", {
      liveStatus: { working: true, waitingForUser: false, unread: false },
    });
    const waiting = conv("c", "/repo", {
      liveStatus: { working: true, waitingForUser: true, unread: false },
    });
    let repo: Parameters<NonNullable<ComponentProps<typeof Harness>["onConversationRepo"]>>[0];
    render(Harness, {
      props: {
        projects: [project("/repo")],
        conversations: [unread, working, waiting],
        onConversationRepo: (value) => (repo = value),
      },
    });

    expect(screen.queryByRole("button", { name: "Collapse Main checkout" })).toBeNull();
    expect(screen.queryByRole("listitem")).toBeNull();
    expect(screen.getByRole("img", { name: "Waiting for your input" })).toBeVisible();
    expect(screen.queryByRole("img", { name: "Workspace responding" })).toBeNull();
    expect(screen.queryByRole("img", { name: "Unread conversation" })).toBeNull();

    repo!.replaceConversations([unread, working]);
    expect(await screen.findByRole("img", { name: "Workspace responding" })).toBeVisible();
    repo!.replaceConversations([unread]);
    expect(await screen.findByRole("img", { name: "Unread conversation" })).toBeVisible();
    repo!.replaceConversations([conv("a", "/repo")]);
    await waitFor(() =>
      expect(screen.queryByRole("img", { name: "Unread conversation" })).toBeNull(),
    );

    expect(screen.queryByText("Title a")).toBeNull();
  });

  it("shows activity once on the workspace row", () => {
    render(Harness, {
      props: {
        projects: [project("/repo")],
        conversations: [
          conv("a", "/repo", {
            liveStatus: { working: true, waitingForUser: false, unread: false },
          }),
        ],
      },
    });
    expect(screen.getByLabelText("Workspace responding")).toBeVisible();
    expect(screen.queryByLabelText("Conversation responding")).toBeNull();
    expect(present("Title a")).toBe(false);
  });

  it("keeps the unread dot on the workspace when its sibling disappears", async () => {
    const projects = [project("/repo")];
    const session = conv("a", "/repo", {
      liveStatus: { working: false, waitingForUser: false, unread: true },
    });
    let repo: Parameters<NonNullable<ComponentProps<typeof Harness>["onConversationRepo"]>>[0];
    render(Harness, {
      props: {
        projects,
        conversations: [session, conv("b", "/repo")],
        onConversationRepo: (value) => (repo = value),
      },
    });
    expect(screen.getByLabelText("Unread conversation")).toBeVisible();
    expect(workspaceCard("Main checkout")).toHaveTextContent("2 conversations");
    repo!.replaceConversations([session]);
    await waitFor(() => expect(workspaceCard("Main checkout")).toHaveTextContent("1 conversation"));
    expect(screen.getByLabelText("Unread conversation")).toBeVisible();
  });
});

describe("DesktopSideBar empty states", () => {
  it("keeps the empty workspace summary inside its project", async () => {
    const onActiveConversationIdChange = vi.fn();
    render(Harness, {
      props: {
        projects: [project("/empty")],
        conversations: [],
        onActiveConversationIdChange,
      },
    });
    const card = workspaceCard("Main checkout");
    expect(card).toHaveTextContent("0 conversations");
    expect(card).not.toHaveTextContent("This Mac");
    expect(within(card).queryByText("on")).toBeNull();
    expect(screen.queryByRole("button", { name: "Collapse Main checkout" })).toBeNull();

    expect(onActiveConversationIdChange).not.toHaveBeenCalled();
  });

  it("keeps empty sections visible while a project conversation exits", async () => {
    render(Harness, {
      props: {
        home: { hostId: "local", path: "/repo" },
        projects: [project("/empty"), project("/repo")],
        conversations: [conv("a", "/repo"), conv("b", "/repo")],
      },
    });
    const noChats = await screen.findByText("No chats");
    const emptyProject = screen.getByText("0 conversations");

    selectMenuAction("Archive Conversation");
    await fireEvent.contextMenu(screen.getByText("Title a"));

    expect(screen.getByText("Archiving conversation...")).toBeInTheDocument();
    expect(noChats).toBeVisible();
    expect(emptyProject).toBeVisible();
  });
});

describe("DesktopSideBar composer conversation actions", () => {
  const registered = () => {
    const actions = getConversationActions();
    if (!actions) throw new Error("sidebar did not register conversation actions");
    return actions;
  };

  it("offers archive only for conversations the sidebar knows", () => {
    render(Harness, {
      props: { projects: [project("/repo")], conversations: [conv("a", "/repo")] },
    });
    expect(registered().canArchive("a")).toBe(true);
    expect(registered().canArchive("missing")).toBe(false);
    expect(registered().archiveConversation("missing")).toBe(false);
  });

  it("resolves the worktree a conversation runs in, only when removal would clean it up", () => {
    render(Harness, {
      props: {
        projects: [project("/repo"), worktree("/wt", "/repo", { nickname: "Feature" })],
        conversations: [
          conv("root", "/repo"),
          conv("top", "/wt", { age: 1 }),
          conv("sub", "/wt/packages/ui", { age: 2 }),
          conv("ide", "/wt", { age: 3, workspacePath: "IDE" }),
        ],
      },
    });
    expect(registered().worktreeFor("root")).toBeNull();
    expect(registered().worktreeFor("top")).toEqual({ path: "/wt", name: "wt" });
    // Worktree removal only cleans up conversations in the worktree itself.
    expect(registered().worktreeFor("sub")).toBeNull();
    // Its stored workspace isn't the worktree, so removal would leave it behind.
    expect(registered().worktreeFor("ide")).toBeNull();
  });

  it("opens a collapsed sidebar so the archive undo toast is visible", async () => {
    const onCollapsedChange = vi.fn();
    const archiveSession = vi.fn(async () => {});
    render(Harness, {
      props: {
        projects: [project("/repo")],
        conversations: [conv("a", "/repo")],
        collapsed: true,
        onCollapsedChange,
        archiveSession,
      },
    });
    expect(registered().archiveConversation("a")).toBe(true);
    expect(onCollapsedChange).toHaveBeenCalledWith(false);
    // The countdown runs first, so nothing is archived yet and it can be undone.
    expect(archiveSession).not.toHaveBeenCalled();
    expect(await screen.findByText("Archiving conversation...")).toBeInTheDocument();
  });
});
