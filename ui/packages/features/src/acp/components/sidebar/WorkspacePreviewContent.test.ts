import { render, screen } from "@testing-library/svelte";
import { afterEach, describe, expect, it, vi } from "vitest";
import type { GitHubPRStatus } from "../../github/githubStatus";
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

  it("labels the worktree with its checked-out branch and keeps diff stats on the host row", async () => {
    helperapi.camberGitStatus.mockResolvedValue(gitStatus({ additions: 12, deletions: 3 }));

    render(WorkspacePreviewContent, { props: { kind: "worktree", path, name: "sidebar" } });

    expect(screen.getByTitle(path)).toBeInTheDocument();
    const branch = await screen.findByText("aa/sidebar");
    expect(branch).toHaveAttribute("title", "aa/sidebar");
    expect(screen.getByText("This Mac").parentElement).toHaveTextContent("12 additions");
    expect(screen.queryByText("sidebar")).not.toBeInTheDocument();
    expect(await screen.findByText("additions", { exact: false })).toBeInTheDocument();
    expect(screen.getByText("deletions", { exact: false })).toBeInTheDocument();
    expect(helperapi.camberGitStatus).toHaveBeenCalledWith({ path });
  });

  it("identifies the remote host without looking up its path on this Mac", () => {
    const host = {
      id: "remote",
      name: "Build Mac",
      online: true,
      icon: "cloud" as const,
      color: "#8844cc",
    };
    render(WorkspacePreviewContent, {
      props: { kind: "worktree", path, name: "sidebar", host, cachedBranch: "build/sidebar" },
    });
    expect(screen.getByText("build/sidebar")).toBeVisible();
    expect(screen.queryByText("sidebar")).not.toBeInTheDocument();
    const hostRow = screen.getByText("Build Mac").parentElement!;
    expect(hostRow.querySelector('[data-icon="cloud"]')).toHaveStyle("--host-color: #8844cc");
    expect(screen.getByTitle(path)).toBeVisible();
    expect(helperapi.camberGitStatus).not.toHaveBeenCalled();
    expect(github.branchFor).not.toHaveBeenCalled();
  });

  it("refreshes a main checkout branch on the destination host", async () => {
    const remoteGitStatus = vi.fn().mockResolvedValue(gitStatus({ branch: "feature/new" }));
    const host = { id: "build", name: "Build Mac", online: true };
    render(WorkspacePreviewContent, {
      props: {
        kind: "worktree",
        path,
        name: "Main checkout",
        host,
        cachedBranch: "main",
        remoteGitStatus,
      },
    });
    expect(await screen.findByText("feature/new")).toBeVisible();
    expect(screen.queryByText("main")).toBeNull();
    expect(screen.queryByText("Main checkout")).toBeNull();
    expect(remoteGitStatus).toHaveBeenCalledWith({ path });
    expect(helperapi.camberGitStatus).not.toHaveBeenCalled();
  });

  it("labels detached HEAD without showing a stale branch", async () => {
    helperapi.camberGitStatus.mockResolvedValue(gitStatus({ detached: true }));
    render(WorkspacePreviewContent, { props: { kind: "worktree", path, name: "sidebar" } });
    expect(await screen.findByText("(detached)")).toBeVisible();
    expect(screen.queryByText("aa/sidebar")).toBeNull();
  });

  it("marks an offline host next to its name in the workspace preview", () => {
    const host = { id: "remote", name: "Build Mac", online: false };
    render(WorkspacePreviewContent, { props: { kind: "worktree", path, name: "sidebar", host } });
    expect(screen.getByText("Build Mac (offline)")).toBeVisible();
    expect(screen.getByText("sidebar")).toBeVisible();
    expect(helperapi.camberGitStatus).not.toHaveBeenCalled();
  });

  it("shows the cached PR immediately and ignores a late response after switching hosts", async () => {
    const status: GitHubPRStatus = {
      number: 12,
      title: "Update sidebar",
      url: "",
      state: "open",
      isDraft: false,
      checks: { status: "pending", total: 0, passed: 0, failed: 0, pending: 0 },
      commentCount: 1,
      reviewDecision: "review_required",
      updatedAt: "",
    };
    const host = { id: "build", name: "Build Mac", online: true };
    const props = { kind: "worktree" as const, path, name: "sidebar", host };
    let resolveDetail!: (detail: GitHubPRStatus) => void;
    const detail = new Promise<GitHubPRStatus>((resolve) => (resolveDetail = resolve));
    const { rerender } = render(WorkspacePreviewContent, {
      props: { ...props, pullRequest: { status, loadDetail: () => detail } },
    });
    expect(screen.getByText("PR #12")).toBeVisible();
    expect(screen.getByText("1 comment")).toBeVisible();
    await rerender({
      ...props,
      host: { id: "other", name: "Other Mac", online: false },
      pullRequest: { status: { ...status, number: 23, title: "Other changes" } },
    });
    resolveDetail({ ...status, commentCount: 9 });
    await detail;
    expect(screen.getByText("PR #23")).toBeVisible();
    expect(screen.getByText("Other changes")).toBeVisible();
    expect(screen.queryByText("9 comments")).toBeNull();
    expect(screen.queryByText("PR #12")).toBeNull();
  });

  it("omits the diff summary for a clean worktree", async () => {
    helperapi.camberGitStatus.mockResolvedValue(gitStatus());

    render(WorkspacePreviewContent, { props: { kind: "worktree", path, name: "sidebar" } });

    expect(await screen.findByText("aa/sidebar")).toBeVisible();
    expect(screen.queryByText("No changes")).toBeNull();
    expect(screen.queryByText(/additions|deletions/)).toBeNull();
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
