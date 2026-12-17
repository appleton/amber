import { fireEvent, render, screen, waitFor, within } from "@testing-library/svelte";
import type { ComponentProps } from "svelte";
import { get } from "svelte/store";
import { afterEach, describe, expect, it, vi } from "vitest";
import { getConversationActions } from "../conversationActions.svelte";
import { appState } from "../hostAdapter";
import { initializeStatefulModule } from "../hostRpc";
import type { ACPNavConversation, ACPNavProject } from "../navTypes";
import { ACP_CHAT_WORKSPACE_PATH } from "../workspaceScope";
import { showDesktopSystemContextMenu } from "./chat/desktopSystemContextMenu";
import Harness from "./DesktopSideBar.test.svelte";
import { FederatedWorkspaces } from "./hosts/FederatedWorkspaces.svelte";

vi.mock("./chat/desktopSystemContextMenu", () => ({ showDesktopSystemContextMenu: vi.fn() }));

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

const STORAGE_KEY = "camber.desktop.expandedSubAgents.v1";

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
  localStorage.removeItem(STORAGE_KEY);
});

function remoteModel() {
  const open = vi.fn();
  const model = new FederatedWorkspaces(
    {
      list: vi.fn(),
      forget: vi.fn(),
      update: vi.fn(),
      setup: { listSshHosts: vi.fn(), start: vi.fn(), cancel: vi.fn(), subscribe: vi.fn() },
    },
    { list: vi.fn(), open, transfer: vi.fn(), listAgents: vi.fn(), verifyAgent: vi.fn() },
    () => [],
  );
  return { open, model };
}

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

describe("federated sidebar", () => {
  function setup(activeRemote?: { hostId: string; conversationId: string }) {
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
            conv("same", "/repo", { title: "Remote parent" }),
            child("kid", "/repo", "same"),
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
        archiveSession,
        renameConversation,
        restoreConversation,
        deleteConversation,
        deleteState: { status: "success" },
      },
    } as unknown as Parameters<typeof model.runtimes.set>[1]);
    const editWorkspace = vi.spyOn(model, "editWorkspace").mockResolvedValue(undefined);
    const props = {
      projects: [project("/repo")],
      conversations: [conv("same", "/repo")],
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

  describe("remote worktree deletion", () => {
    afterEach(() => vi.useRealTimers());

    const remove = () => screen.getByRole("button", { name: "Delete worktree wt" });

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
      const { editWorkspace } = setup();
      vi.useFakeTimers();
      await fireEvent.click(remove());
      expect(screen.queryByText("Delete worktree?")).toBeNull();
      expect(screen.queryByText("Title branch")).toBeNull();
      expect(screen.getByText("Remote parent")).toBeVisible();
      await fireEvent.click(screen.getByRole("button", { name: "Cancel deleting worktree..." }));
      expect(remove()).toBeVisible();
      expect(screen.getByText("Title branch")).toBeVisible();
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
      expect(screen.queryByText("Deleting worktree...")).toBeNull();
    });

    it("also allows undo after confirming the composer's delete command", async () => {
      const { editWorkspace } = setup({ hostId: "server", conversationId: "branch" });
      getConversationActions()?.deleteWorktree("/wt");
      const confirm = await screen.findByRole("button", { name: "Delete Worktree" });
      await fireEvent.click(confirm);
      await fireEvent.click(screen.getByRole("button", { name: "Cancel deleting worktree..." }));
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

  it("numbers remote chats, expanded children and worktrees in visible order", async () => {
    const { open, openConversation } = setup();
    await fireEvent.keyDown(window, { metaKey: true, key: "1" });
    expect(open).toHaveBeenCalledWith("server", { workspacePath: "CHAT", conversationId: "chat" });
    expect(screen.queryByText("Title kid")).toBeNull();
    await fireEvent.click(screen.getByRole("button", { name: "Expand 1 sub-agent" }));
    await fireEvent.keyDown(window, { metaKey: true, key: "4" });
    expect(openConversation).toHaveBeenCalledWith(
      expect.objectContaining({ project: expect.objectContaining({ path: "/repo" }) }),
      "kid",
    );
    await fireEvent.click(screen.getByRole("button", { name: "Collapse 1 sub-agent" }));
    await fireEvent.keyDown(window, { metaKey: true, key: "4" });
    expect(openConversation).toHaveBeenLastCalledWith(
      expect.objectContaining({ project: expect.objectContaining({ path: "/wt" }) }),
      "branch",
    );
    await fireEvent.click(screen.getByRole("button", { name: "Collapse Remote repo" }));
    await fireEvent.keyDown(window, { metaKey: true, key: "3" });
    expect(openConversation).toHaveBeenCalledTimes(2);
  });

  it("opens collapsed remote children through search on the matching host", async () => {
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
    const { renameConversation, archiveSession, refresh } = setup();
    selectMenuAction("Rename Conversation");
    await fireEvent.contextMenu(screen.getByText("Remote parent"));
    const input = await screen.findByLabelText("Rename Remote parent");
    expect(present("Title same")).toBe(true);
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

  it("keeps the local row when the composer archives a matching remote ID", async () => {
    setup({ hostId: "server", conversationId: "same" });
    expect(getConversationActions()?.archiveConversation("same")).toBe(true);
    await waitFor(() => expect(screen.queryByText("Remote parent")).toBeNull());
    expect(present("Title same")).toBe(true);
    expect(screen.queryByText("Title kid")).toBeNull();
  });

  it("routes project settings and worktree creation to the remote project", async () => {
    const { showProjectSettings, createWorktree } = setup();
    const row = screen.getByRole("button", { name: "Collapse Remote repo" });
    selectMenuAction("Project Settings...");
    await fireEvent.contextMenu(row);
    expect(showProjectSettings).toHaveBeenCalledWith("server", "/repo");
    selectMenuAction("New Worktree");
    await fireEvent.contextMenu(row);
    expect(createWorktree).toHaveBeenCalledWith("server", "/repo");
  });
});

describe("DesktopSideBar sub-agent nesting", () => {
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
      expect(present("Title old")).toBe(true);
      expect(present("Title project")).toBe(true);
      expect(present("Title chat")).toBe(true);
      await fireEvent.click(screen.getByRole("button", { name: /Collapse Chats/ }));
      await waitFor(() => expect(present("Title old")).toBe(false));
      expect(present("Title chat")).toBe(false);
      expect(present("Title project")).toBe(true);
    } finally {
      appState.set(previous);
    }
  });

  it("nests a child under its rendered parent", () => {
    render(Harness, {
      props: {
        projects: [project("/repo")],
        conversations: [conv("p", "/repo"), child("c", "/repo", "p")],
      },
    });
    expect(present("Title p")).toBe(true);
    expect(present("Title c")).toBe(false);
    expect(screen.getByRole("button", { name: "Expand 1 sub-agent" })).toBeInTheDocument();
  });

  it("keeps a child top-level in its own section when the parent's worktree is collapsed", () => {
    render(Harness, {
      props: {
        projects: [project("/repo"), worktree("/repo/wt", "/repo", { collapsed: true })],
        conversations: [conv("p", "/repo/wt"), child("c", "/repo", "p")],
      },
    });
    expect(present("Title p")).toBe(false);
    expect(present("Title c")).toBe(true);
    expect(screen.queryByRole("button", { name: /sub-agent/ })).toBeNull();
  });

  it("keeps a child top-level when the parent's project is collapsed", () => {
    render(Harness, {
      props: {
        projects: [project("/a", { collapsed: true }), project("/b")],
        conversations: [conv("p", "/a"), child("c", "/b", "p")],
      },
    });
    expect(present("Title p")).toBe(false);
    expect(present("Title c")).toBe(true);
  });

  it("keeps a child top-level in its own group when the parent lives in another", async () => {
    render(Harness, {
      props: {
        projects: [project("/repo")],
        conversations: [conv("p", ACP_CHAT_WORKSPACE_PATH), child("c", "/repo", "p")],
      },
    });
    expect(present("Title c")).toBe(true);
    expect(screen.queryByRole("button", { name: /1 sub-agent/ })).toBeNull();
    await fireEvent.click(screen.getByRole("button", { name: /Collapse Chats/ }));
    await waitFor(() => expect(present("Title p")).toBe(false));
    expect(present("Title c")).toBe(true);
  });

  it("renders a sub-agent in another worktree under that worktree, not its parent", () => {
    render(Harness, {
      props: {
        projects: [project("/repo"), worktree("/wt", "/repo")],
        conversations: [conv("p", "/repo"), child("c", "/wt", "p")],
      },
    });
    expect(present("Title c")).toBe(true);
    expect(screen.queryByRole("button", { name: /1 sub-agent/ })).toBeNull();
  });

  it("keeps a parent past the limit when a descendant is working, counting hidden descendants", () => {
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
    expect(present("Title busy")).toBe(true);
    expect(present("Title plain")).toBe(false);
    // Only the plain parent and its child are hidden.
    expect(screen.getByRole("button", { name: "Show 2 more" })).toBeInTheDocument();
    expect(screen.getByRole("button", { name: /1 sub-agent · 1 running/ })).toBeInTheDocument();
  });

  it("auto-expands the parent of the open nested child without persisting", () => {
    render(Harness, {
      props: {
        projects: [project("/repo")],
        conversations: [conv("p", "/repo"), child("c", "/repo", "p")],
        activeConversationId: "c",
      },
    });
    expect(present("Title c")).toBe(true);
    expect(screen.getByRole("button", { name: /Collapse 1 sub-agent/ })).toHaveAttribute(
      "aria-expanded",
      "true",
    );
    expect(localStorage.getItem(STORAGE_KEY)).toBe("[]");
  });

  it("respects an explicit collapse of the auto-expanded parent", async () => {
    render(Harness, {
      props: {
        projects: [project("/repo")],
        conversations: [conv("p", "/repo"), child("c", "/repo", "p")],
        activeConversationId: "c",
      },
    });
    await fireEvent.click(screen.getByRole("button", { name: /Collapse 1 sub-agent/ }));
    await waitFor(() => expect(present("Title c")).toBe(false));
    expect(localStorage.getItem(STORAGE_KEY)).toBe("[]");
  });

  describe("archive cascade", () => {
    const middleClick = (title: string) =>
      fireEvent(
        screen.getByText(title),
        new MouseEvent("auxclick", { button: 1, bubbles: true, cancelable: true }),
      );
    const archivedIds = (spy: ReturnType<typeof vi.fn>) => spy.mock.calls.map((call) => call[3]);
    const props = (archiveSession: ReturnType<typeof vi.fn>) => ({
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
      expect(present("Title w")).toBe(true);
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
      // Parent is restored together with its sub-agent disclosure.
      await waitFor(() =>
        expect(screen.getByRole("button", { name: "Expand 1 sub-agent" })).toBeInTheDocument(),
      );
    });
  });
});

describe("DesktopSideBar empty states", () => {
  it("keeps empty sections visible while a project conversation exits", async () => {
    render(Harness, {
      props: {
        projects: [project("/empty"), project("/repo")],
        conversations: [conv("a", "/repo"), conv("b", "/repo")],
      },
    });
    const noChats = await screen.findByText("No chats");
    const emptyProject = screen.getByText("No conversations");

    await fireEvent.click(screen.getByRole("button", { name: "Archive Title a" }));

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
    expect(registered().worktreeFor("top")).toEqual({ path: "/wt", name: "Feature" });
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
