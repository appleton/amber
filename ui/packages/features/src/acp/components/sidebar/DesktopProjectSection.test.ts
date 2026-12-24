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
  branchChange: () => undefined,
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
        projectSessions: [],
        workspaces: orderedWorkspaces([project, worktree], [], new Map()),
        searchQuery: "",
        sessionVisibleLimit: 5,
        projectContentVisible: true,
        projectCollapsed: false,
        projectSessionsExpanded: true,
        sessionsFor: (path) => (path === worktree.path ? [activeWorktreeSession] : []),
        isSessionGroupExpanded: () => true,
        onToggleProjectCollapsed,
        onToggleSessionsExpanded: vi.fn(),
        onAddWorktree: vi.fn(),
        onOpenWorkspace,
        onRemoveWorktree,
        onArchiveSession: vi.fn(),
        onArchiveSessionNow: vi.fn(),
        onProjectContextMenu: vi.fn(),
        onWorktreeContextMenu: vi.fn(),
        onSessionContextMenu: vi.fn(),
        onReorderWorktrees: vi.fn(),
        onWorktreeDragActiveChange: vi.fn(),
      },
    });

    expect(screen.queryByText("Old workspace label")).toBeNull();
    await fireEvent.click(screen.getByRole("button", { name: "main" }));
    await fireEvent.click(screen.getByRole("button", { name: "team/feature" }));
    expect(onOpenWorkspace.mock.calls).toEqual([[project.path], [worktree.path]]);
    expect(onToggleProjectCollapsed).not.toHaveBeenCalled();

    const toggle = screen.getByRole("button", { name: "Collapse team/feature", expanded: true });
    await fireEvent.click(toggle);
    expect(toggle).toHaveAttribute("aria-expanded", "false");
    expect(screen.queryByRole("listitem")).toBeNull();
    expect(onOpenWorkspace).toHaveBeenCalledTimes(2);
    expect(onToggleProjectCollapsed).not.toHaveBeenCalled();

    await fireEvent.click(screen.getByRole("button", { name: "team/feature" }));
    expect(onOpenWorkspace).toHaveBeenLastCalledWith(worktree.path);
    expect(screen.queryByRole("listitem")).toBeNull();
    await fireEvent.click(screen.getByRole("button", { name: "Expand team/feature" }));
    expect(screen.getByRole("listitem")).toHaveTextContent("Active conversation");

    const deleteButton = screen.getByRole("button", {
      name: "Delete workspace team/feature",
    });

    await fireEvent.click(deleteButton);

    expect(onRemoveWorktree).toHaveBeenCalledWith("/repo/worktrees/feature");
    expect(onOpenWorkspace).toHaveBeenCalledTimes(3);
  });

  it("opens a hover card only for the project and dismisses it on workspace press", async () => {
    sidebar.openConversationPreview.mockClear();
    sidebar.closeConversationPreview.mockClear();

    render(DesktopProjectSection, {
      props: {
        project,
        projectSessions: [],
        workspaces: orderedWorkspaces([project, worktree], [], new Map()),
        searchQuery: "",
        sessionVisibleLimit: 5,
        projectContentVisible: true,
        projectCollapsed: false,
        projectSessionsExpanded: true,
        sessionsFor: () => [],
        isSessionGroupExpanded: () => true,
        onToggleProjectCollapsed: vi.fn(),
        onToggleSessionsExpanded: vi.fn(),
        onAddWorktree: vi.fn(),
        onOpenWorkspace: vi.fn(),
        onRemoveWorktree: vi.fn(),
        onArchiveSession: vi.fn(),
        onArchiveSessionNow: vi.fn(),
        onProjectContextMenu: vi.fn(),
        onWorktreeContextMenu: vi.fn(),
        onSessionContextMenu: vi.fn(),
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

  // The removed row is still on screen while it flies out, so the empty state
  // must not appear underneath it.
  it("holds back the empty state until the exit animation finishes", async () => {
    const emptyProjectProps = {
      project,
      projectSessions: [],
      workspaces: orderedWorkspaces([project], [], new Map()),
      searchQuery: "",
      sessionVisibleLimit: 5,
      projectContentVisible: true,
      projectCollapsed: false,
      projectSessionsExpanded: true,
      sessionsFor: () => [],
      isSessionGroupExpanded: () => true,
      onToggleProjectCollapsed: vi.fn(),
      onToggleSessionsExpanded: vi.fn(),
      onAddWorktree: vi.fn(),
      onOpenWorkspace: vi.fn(),
      onRemoveWorktree: vi.fn(),
      onArchiveSession: vi.fn(),
      onArchiveSessionNow: vi.fn(),
      onProjectContextMenu: vi.fn(),
      onWorktreeContextMenu: vi.fn(),
      onSessionContextMenu: vi.fn(),
      onReorderWorktrees: vi.fn(),
      onWorktreeDragActiveChange: vi.fn(),
    };

    const { rerender } = render(DesktopProjectSection, {
      props: { ...emptyProjectProps, rowExitAnimating: true },
    });

    expect(screen.queryByText("No conversations")).not.toBeInTheDocument();

    await rerender({ ...emptyProjectProps, rowExitAnimating: false });

    expect(screen.getByText("No conversations")).toBeInTheDocument();
  });

  // The worktree subtree has its own "No conversations" copy; archiving a
  // worktree's only conversation must not reveal it under the flying row.
  it("holds back the worktree empty state until the exit animation finishes", async () => {
    const emptyWorktreeProps = {
      project,
      projectSessions: [],
      workspaces: orderedWorkspaces([project, worktree], [], new Map()),
      searchQuery: "",
      sessionVisibleLimit: 5,
      projectContentVisible: true,
      projectCollapsed: false,
      projectSessionsExpanded: true,
      sessionsFor: () => [],
      isSessionGroupExpanded: () => true,
      onToggleProjectCollapsed: vi.fn(),
      onToggleSessionsExpanded: vi.fn(),
      onAddWorktree: vi.fn(),
      onOpenWorkspace: vi.fn(),
      onRemoveWorktree: vi.fn(),
      onArchiveSession: vi.fn(),
      onArchiveSessionNow: vi.fn(),
      onProjectContextMenu: vi.fn(),
      onWorktreeContextMenu: vi.fn(),
      onSessionContextMenu: vi.fn(),
      onReorderWorktrees: vi.fn(),
      onWorktreeDragActiveChange: vi.fn(),
    };

    const { rerender } = render(DesktopProjectSection, {
      props: { ...emptyWorktreeProps, rowExitAnimating: true },
    });

    expect(screen.queryByText("No conversations")).not.toBeInTheDocument();

    await rerender({ ...emptyWorktreeProps, rowExitAnimating: false });

    const emptyStates = screen.getAllByText("No conversations");
    expect(emptyStates).toHaveLength(2);

    // A later exit in another section must leave this worktree alone.
    await rerender({ ...emptyWorktreeProps, rowExitAnimating: true });
    for (const emptyState of emptyStates) expect(emptyState).toBeInTheDocument();
  });

  it("keeps the collapsed project header free of Open chips", () => {
    sidebar.rowState.mockImplementation((session: { id: string }) => ({
      selected: session.id === activeWorktreeSession.id,
    }));

    render(DesktopProjectSection, {
      props: {
        project,
        activeWorkspaceKey: JSON.stringify(["local", worktree.path]),
        projectSessions: [],
        workspaces: orderedWorkspaces([project, worktree], [], new Map()),
        searchQuery: "",
        sessionVisibleLimit: 5,
        projectContentVisible: false,
        projectCollapsed: true,
        projectSessionsExpanded: true,
        sessionsFor: (path) => (path === worktree.path ? [activeWorktreeSession] : []),
        isSessionGroupExpanded: () => true,
        onToggleProjectCollapsed: vi.fn(),
        onToggleSessionsExpanded: vi.fn(),
        onAddWorktree: vi.fn(),
        onOpenWorkspace: vi.fn(),
        onRemoveWorktree: vi.fn(),
        onArchiveSession: vi.fn(),
        onArchiveSessionNow: vi.fn(),
        onProjectContextMenu: vi.fn(),
        onWorktreeContextMenu: vi.fn(),
        onSessionContextMenu: vi.fn(),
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
      }));

      render(DesktopProjectSection, {
        props: {
          project,
          activeWorkspaceKey: JSON.stringify(["local", worktree.path]),
          projectSessions: [],
          workspaces: orderedWorkspaces([project, { ...worktree, collapsed }], [], new Map()),
          searchQuery: "",
          sessionVisibleLimit: 5,
          projectContentVisible: true,
          projectCollapsed: false,
          projectSessionsExpanded: true,
          sessionsFor: (path: string) =>
            path === worktree.path ? [activeWorktreeSession, nested] : [],
          isSessionGroupExpanded: () => true,
          onToggleProjectCollapsed: vi.fn(),
          onToggleSessionsExpanded: vi.fn(),
          onAddWorktree: vi.fn(),
          onOpenWorkspace: vi.fn(),
          onRemoveWorktree: vi.fn(),
          onArchiveSession: vi.fn(),
          onArchiveSessionNow: vi.fn(),
          onProjectContextMenu: vi.fn(),
          onWorktreeContextMenu: vi.fn(),
          onSessionContextMenu: vi.fn(),
          onReorderWorktrees: vi.fn(),
          onWorktreeDragActiveChange: vi.fn(),
        },
      });

      expect(screen.queryByText("Open")).toBeNull();
      const workspace = screen.getByRole("button", { name: "team/feature", current: true });
      expect(screen.getByRole("button", { name: "main" })).not.toHaveAttribute("aria-current");
      const card = workspace.closest(".desktop-sidebar-workspace");
      expect(card).toHaveClass("desktop-sidebar-row-selected");
      expect(card).toContainElement(screen.getByText("Active conversation"));
      expect(card?.querySelector(".desktop-sidebar-row-selected")).toBeNull();
      const current = screen
        .getAllByTestId("acp-conversation-row")
        .filter((button) => button.getAttribute("aria-current") === "true");
      expect(current).toHaveLength(1);
      expect(current[0]).toHaveTextContent(
        selectedId === nested.id ? nested.title : "Active conversation",
      );
    },
  );
});
