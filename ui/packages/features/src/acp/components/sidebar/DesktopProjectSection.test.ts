import { fireEvent, render, screen } from "@testing-library/svelte";
import { afterEach, describe, expect, it, vi } from "vitest";
import type { ACPConversationSummary, ACPNavProject } from "../../navTypes";
import DesktopProjectSection from "./DesktopProjectSection.svelte";
import { orderedWorkspaces, workspaceTitle } from "./workspaceOrder";

vi.stubGlobal(
  "ResizeObserver",
  vi.fn(() => ({ observe: vi.fn(), unobserve: vi.fn() })),
);

const sidebar = vi.hoisted(() => ({
  isLoading: false,
  isRenamingProject: vi.fn(() => false),
  isRenamingConversation: vi.fn(() => false),
  rowState: vi.fn((_session: { id: string }) => ({ selected: false })),
  getSessionAgentServer: vi.fn(
    (session: { agentServer?: string }) => session.agentServer ?? "poolside",
  ),
  reviewSessionKey: vi.fn((session: { id: string }) => session.id),
  agentIconColorClass: vi.fn(() => ""),
  liveSessionFor: vi.fn(() => null),
  openConversationPreview: vi.fn(),
  leaveConversationPreview: vi.fn(),
  cancelConversationPreviewOpen: vi.fn(),
  unmountConversationPreviewRow: vi.fn(),
  refreshConversationPreview: vi.fn(),
  closeConversationPreview: vi.fn(),
  newConversation: vi.fn(),
}));

const github = vi.hoisted(() => ({
  isRepoFor: vi.fn(() => true),
  worktreeStatusFor: vi.fn((path: string) => ({
    branch: path === "/repo" ? "main" : "team/feature",
    isRepo: true,
  })),
  categoryFor: vi.fn(() => "none"),
}));

vi.mock("./SidebarController.svelte", () => ({
  getAcpSidebarController: () => sidebar,
}));

vi.mock("../../features/GithubRepository.svelte", () => ({
  getACPGithubRepo: () => github,
}));

const project: ACPNavProject = {
  path: "/repo",
  name: "Repo",
  isWorktree: false,
  collapsed: false,
  displayOrder: 0,
  createdAt: "2026-07-27T10:00:00Z",
  updatedAt: "2026-07-27T10:00:00Z",
};

const worktree: ACPNavProject = {
  path: "/repo/worktrees/feature",
  name: "feature",
  nickname: "Old workspace label",
  isWorktree: true,
  parentPath: "/repo",
  collapsed: false,
  displayOrder: 0,
  createdAt: "2026-07-27T10:00:00Z",
  updatedAt: "2026-07-27T10:00:00Z",
};

const activeWorktreeSession: ACPConversationSummary = {
  id: "active-conversation",
  sessionId: "active-session",
  cwd: worktree.path,
  title: "Active conversation",
  agentServer: "poolside",
  workingDirectories: [worktree.path],
  updatedAt: "2026-07-27T10:00:00Z",
  source: "native_session",
  readOnly: false,
  errorMessage: null,
  cancellationReason: null,
  conversationId: "active-conversation",
  conversationKind: "agentic",
  agentId: null,
  _meta: {},
};

describe("DesktopProjectSection", () => {
  afterEach(() => {
    sidebar.rowState.mockReset();
    sidebar.rowState.mockReturnValue({ selected: false });
  });

  it("uses the navigation branch immediately until live Git status takes over", () => {
    const checkout = { ...worktree, branch: "team/from-head" };
    expect(workspaceTitle(checkout)).toBe("team/from-head");
    expect(workspaceTitle({ ...project, branch: "main" })).toBe("main");
    expect(workspaceTitle(checkout, { branch: "team/switched" })).toBe("team/switched");
    expect(workspaceTitle(checkout, { branch: "" })).toBe("feature");
  });

  it("opens the workspace from the heading and keeps delete separate", async () => {
    const onRemoveWorktree = vi.fn();
    const onOpenWorkspace = vi.fn();
    const onToggleProjectCollapsed = vi.fn();

    render(DesktopProjectSection, {
      props: {
        project,
        workspaces: orderedWorkspaces([project, worktree], [], new Map()),
        projectContentVisible: true,
        projectCollapsed: false,
        sessionsFor: (path) => (path === worktree.path ? [activeWorktreeSession] : []),
        onToggleProjectCollapsed,
        onAddWorktree: vi.fn(),
        onOpenWorkspace,
        onRemoveWorktree,
        onProjectContextMenu: vi.fn(),
        onWorktreeContextMenu: vi.fn(),
        onReorderWorktrees: vi.fn(),
        onWorktreeDragActiveChange: vi.fn(),
      },
    });

    expect(screen.queryByText("Old workspace label")).toBeNull();
    await fireEvent.click(screen.getByRole("button", { name: "main" }));
    await fireEvent.click(screen.getByRole("button", { name: "team/feature" }));
    expect(onOpenWorkspace.mock.calls).toEqual([[project.path], [worktree.path]]);
    expect(onToggleProjectCollapsed).not.toHaveBeenCalled();

    expect(screen.queryByRole("button", { name: "Collapse team/feature" })).toBeNull();
    expect(screen.queryByText("Active conversation")).toBeNull();
    expect(screen.getByText("1 conversation")).toBeInTheDocument();
    expect(screen.getByText("0 conversations")).toBeInTheDocument();

    const newConversationButton = screen.getByRole("button", {
      name: "New conversation in team/feature",
    });
    const deleteButton = screen.getByRole("button", {
      name: "Delete workspace team/feature",
    });
    expect(newConversationButton).toAppearBefore(deleteButton);
    await fireEvent.click(newConversationButton);
    expect(sidebar.newConversation).toHaveBeenCalledWith(worktree.path);

    await fireEvent.click(deleteButton);

    expect(onRemoveWorktree).toHaveBeenCalledWith("/repo/worktrees/feature");
    expect(onOpenWorkspace).toHaveBeenCalledTimes(2);
  });

  it("opens a hover card only for the project and dismisses it on workspace press", async () => {
    sidebar.openConversationPreview.mockClear();
    sidebar.closeConversationPreview.mockClear();

    render(DesktopProjectSection, {
      props: {
        project,
        workspaces: orderedWorkspaces([project, worktree], [], new Map()),
        projectContentVisible: true,
        projectCollapsed: false,
        sessionsFor: () => [],
        onToggleProjectCollapsed: vi.fn(),
        onAddWorktree: vi.fn(),
        onOpenWorkspace: vi.fn(),
        onRemoveWorktree: vi.fn(),
        onProjectContextMenu: vi.fn(),
        onWorktreeContextMenu: vi.fn(),
        onReorderWorktrees: vi.fn(),
        onWorktreeDragActiveChange: vi.fn(),
      },
    });

    const projectHeader = screen.getByRole("button", { name: "Collapse Repo" }).parentElement!;
    const worktreeHeader = screen.getByRole("button", { name: /^team\/feature/ }).parentElement!;

    await fireEvent.pointerEnter(projectHeader);
    await fireEvent.pointerEnter(screen.getByRole("button", { name: "main" }).parentElement!);
    await fireEvent.pointerEnter(worktreeHeader);

    expect(sidebar.openConversationPreview).toHaveBeenNthCalledWith(
      1,
      expect.objectContaining({ kind: "project", path: "/repo", name: "Repo" }),
      expect.anything(),
    );
    expect(sidebar.openConversationPreview).toHaveBeenCalledTimes(1);

    // Pressing a header (a click, a menu button, or the start of a drag)
    // dismisses the card rather than leaving it beside a menu or drag.
    await fireEvent.pointerDown(worktreeHeader);
    expect(sidebar.closeConversationPreview).toHaveBeenCalled();
  });

  it("keeps the collapsed project header free of Open chips", () => {
    sidebar.rowState.mockImplementation((session: { id: string }) => ({
      selected: session.id === activeWorktreeSession.id,
    }));

    render(DesktopProjectSection, {
      props: {
        project,
        activeWorkspaceKey: JSON.stringify(["local", worktree.path]),
        workspaces: orderedWorkspaces([project, worktree], [], new Map()),
        projectContentVisible: false,
        projectCollapsed: true,
        sessionsFor: (path) => (path === worktree.path ? [activeWorktreeSession] : []),
        onToggleProjectCollapsed: vi.fn(),
        onAddWorktree: vi.fn(),
        onOpenWorkspace: vi.fn(),
        onRemoveWorktree: vi.fn(),
        onProjectContextMenu: vi.fn(),
        onWorktreeContextMenu: vi.fn(),
        onReorderWorktrees: vi.fn(),
        onWorktreeDragActiveChange: vi.fn(),
      },
    });

    const projectHeader = screen.getByRole("button", { name: "Expand Repo" }).parentElement;
    expect(projectHeader).not.toHaveTextContent("Open");
  });

  it.each([
    { selectedId: activeWorktreeSession.id, collapsed: false },
    { selectedId: activeWorktreeSession.id, collapsed: true },
    { selectedId: "nested", collapsed: false },
  ])(
    "highlights the complete workspace card for $selectedId (collapsed=$collapsed)",
    ({ selectedId, collapsed }) => {
      const nested = {
        ...activeWorktreeSession,
        id: "nested",
        conversationId: "nested",
        title: "Other conversation",
      };
      sidebar.rowState.mockImplementation((session: { id: string }) => ({
        selected: session.id === selectedId,
        waitingForUser: session.id === "nested",
        working: session.id !== "nested",
        unread: true,
      }));

      render(DesktopProjectSection, {
        props: {
          project,
          activeWorkspaceKey: JSON.stringify(["local", worktree.path]),
          workspaces: orderedWorkspaces([project, { ...worktree, collapsed }], [], new Map()),
          projectContentVisible: true,
          projectCollapsed: false,
          sessionsFor: (path: string) =>
            path === worktree.path ? [activeWorktreeSession, nested] : [],
          onToggleProjectCollapsed: vi.fn(),
          onAddWorktree: vi.fn(),
          onOpenWorkspace: vi.fn(),
          onRemoveWorktree: vi.fn(),
          onProjectContextMenu: vi.fn(),
          onWorktreeContextMenu: vi.fn(),
          onReorderWorktrees: vi.fn(),
          onWorktreeDragActiveChange: vi.fn(),
        },
      });

      expect(screen.queryByText("Open")).toBeNull();
      const workspace = screen.getByRole("button", { name: "team/feature", current: true });
      expect(screen.getByRole("button", { name: "main" })).not.toHaveAttribute("aria-current");
      const card = workspace.closest(".desktop-sidebar-workspace");
      expect(card).toHaveClass("desktop-sidebar-row-selected");
      expect(card).toContainElement(screen.getByText("2 conversations"));
      expect(screen.queryByText("Active conversation")).toBeNull();
      expect(card).toContainElement(screen.getByRole("img", { name: "Waiting for your input" }));
      expect(screen.queryByLabelText("Workspace responding")).toBeNull();
      expect(screen.queryByLabelText("Unread conversation")).toBeNull();
      expect(card?.querySelector(".desktop-sidebar-row-selected")).toBeNull();
    },
  );
});
