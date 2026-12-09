import { render, screen } from "@testing-library/svelte";
import { afterEach, describe, expect, it, vi } from "vitest";
import WorkspacePreviewContent from "./WorkspacePreviewContent.svelte";

const helperapi = vi.hoisted(() => ({
  camberGitStatus: vi.fn(),
}));

const github = vi.hoisted(() => ({
  branchFor: vi.fn((_path: string) => ""),
}));

vi.mock("@camber/helperapi", () => helperapi);
vi.mock("../../features/GithubRepository.svelte", () => ({
  getACPGithubRepo: () => github,
}));

const path = "/repo/.worktrees/sidebar";

function gitStatus(overrides: Record<string, unknown> = {}) {
  return {
    isRepo: true,
    branch: "aa/sidebar",
    detached: false,
    staged: [],
    unstaged: [],
    untracked: [],
    additions: 0,
    deletions: 0,
    ...overrides,
  };
}

describe("WorkspacePreviewContent", () => {
  afterEach(() => {
    helperapi.camberGitStatus.mockReset();
    github.branchFor.mockReset();
    github.branchFor.mockReturnValue("");
  });

  it("shows the worktree name, branch and diff stats", async () => {
    helperapi.camberGitStatus.mockResolvedValue(gitStatus({ additions: 12, deletions: 3 }));

    render(WorkspacePreviewContent, { props: { kind: "worktree", path, name: "sidebar" } });

    expect(screen.getByText("sidebar")).toBeInTheDocument();
    expect(screen.getByTitle(path)).toBeInTheDocument();
    expect(await screen.findByText("aa/sidebar")).toBeInTheDocument();
    expect(await screen.findByText("additions", { exact: false })).toBeInTheDocument();
    expect(screen.getByText("deletions", { exact: false })).toBeInTheDocument();
    expect(helperapi.camberGitStatus).toHaveBeenCalledWith({ path });
  });

  it("says there are no changes for a clean worktree", async () => {
    helperapi.camberGitStatus.mockResolvedValue(gitStatus());

    render(WorkspacePreviewContent, { props: { kind: "worktree", path, name: "sidebar" } });

    expect(await screen.findByText("No changes")).toBeInTheDocument();
  });

  it("falls back to the cached branch when git status fails", async () => {
    helperapi.camberGitStatus.mockRejectedValue(new Error("helper unavailable"));
    github.branchFor.mockReturnValue("aa/cached");

    render(WorkspacePreviewContent, { props: { kind: "worktree", path, name: "sidebar" } });

    expect(screen.getByText("aa/cached")).toBeInTheDocument();
    expect(screen.queryByText("No changes")).not.toBeInTheDocument();
  });

  it("shows a project's directory with its current branch", async () => {
    helperapi.camberGitStatus.mockResolvedValue(gitStatus({ branch: "main", additions: 4 }));

    render(WorkspacePreviewContent, {
      props: { kind: "project", path: "/repo", name: "camber" },
    });

    expect(screen.getByText("camber")).toBeInTheDocument();
    expect(await screen.findByText("main")).toBeInTheDocument();
    expect(screen.getByTitle("/repo")).toBeInTheDocument();
    expect(helperapi.camberGitStatus).toHaveBeenCalledWith({ path: "/repo" });
  });
});
