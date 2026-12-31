import { amberAcpNavList } from "@amber/helperapi";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import * as hostScope from "../hostScope";
import { ACPConversationRepositoryWriter } from "./ConversationRepository.svelte";
import { ACPProjectRepositoryWriter } from "./ProjectRepository.svelte";
import { refreshACPNavState } from "./refreshACPNavState";

vi.mock("@amber/helperapi", () => ({
  amberAcpNavList: vi.fn(),
}));

describe("refreshACPNavState", () => {
  beforeEach(() => {
    vi.clearAllMocks();
  });
  afterEach(() => vi.restoreAllMocks());

  it("refreshes each workspace from the host captured by its repository", async () => {
    const local = hostScope.getHostScope();
    const emptyNav = { projects: [], conversations: [] };
    const remoteList = vi.fn<typeof amberAcpNavList>().mockResolvedValue(emptyNav);
    const localList = vi.fn<typeof amberAcpNavList>().mockResolvedValue(emptyNav);
    const getHostScope = vi.spyOn(hostScope, "getHostScope");
    getHostScope.mockReturnValue({ ...local, api: { ...local.api, amberAcpNavList: localList } });
    const localProjects = new ACPProjectRepositoryWriter();
    const localConversations = new ACPConversationRepositoryWriter();
    getHostScope.mockReturnValue({
      ...local,
      hostId: "remote",
      api: { ...local.api, amberAcpNavList: remoteList },
    });
    const remoteProjects = new ACPProjectRepositoryWriter();
    const remoteConversations = new ACPConversationRepositoryWriter();
    getHostScope.mockImplementation(() => {
      throw new Error("Host context is unavailable outside repository construction");
    });
    getHostScope.mockClear();

    await Promise.all([
      refreshACPNavState(remoteProjects, remoteConversations),
      refreshACPNavState(localProjects, localConversations),
    ]);

    expect(getHostScope).not.toHaveBeenCalled();
    expect(remoteList).toHaveBeenCalledExactlyOnceWith({});
    expect(localList).toHaveBeenCalledExactlyOnceWith({});
    expect(amberAcpNavList).not.toHaveBeenCalled();
  });

  it("refreshes projects and conversations with one acpNav/list request", async () => {
    vi.mocked(amberAcpNavList).mockResolvedValue({
      projects: [
        {
          path: "/repo",
          name: "repo",
          isWorktree: false,
          collapsed: false,
          displayOrder: 0,
          createdAt: "2026-06-19T10:00:00Z",
          updatedAt: "2026-06-19T10:00:00Z",
        },
      ],
      conversations: [
        {
          id: "conv-1",
          workspacePath: "/repo",
          cwd: "/repo",
          agentServer: "poolside",
          sessionId: "session-1",
          title: "Conversation",
          active: true,
          archived: false,
          updatedAt: "2026-06-19T10:00:00Z",
          workingDirectories: ["/repo"],
        },
      ],
    });
    const projects = new ACPProjectRepositoryWriter();
    const conversations = new ACPConversationRepositoryWriter();

    await refreshACPNavState(projects, conversations);

    expect(amberAcpNavList).toHaveBeenCalledOnce();
    expect(projects.projects).toEqual([expect.objectContaining({ path: "/repo" })]);
    expect(conversations.sessions).toEqual([expect.objectContaining({ id: "conv-1" })]);
  });

  it("falls back to repository refresh error handling when acpNav/list fails", async () => {
    vi.mocked(amberAcpNavList).mockRejectedValue(new Error("boom"));
    const projects = {
      readNavState: () => amberAcpNavList({}),
      applyNavState: vi.fn(),
      refresh: vi.fn().mockResolvedValue(undefined),
    };
    const conversations = {
      applyNavState: vi.fn(),
      refresh: vi.fn().mockResolvedValue(undefined),
    };

    await refreshACPNavState(projects, conversations);

    expect(amberAcpNavList).toHaveBeenCalledOnce();
    expect(projects.applyNavState).not.toHaveBeenCalled();
    expect(conversations.applyNavState).not.toHaveBeenCalled();
    expect(projects.refresh).toHaveBeenCalledWith({ showLoading: false });
    expect(conversations.refresh).toHaveBeenCalledWith({ showLoading: false });
  });
});
