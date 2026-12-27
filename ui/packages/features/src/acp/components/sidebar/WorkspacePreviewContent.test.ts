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

  it("does not label a large workspace as clean when line totals are skipped", async () => {
    helperapi.camberGitStatus.mockResolvedValue(
      gitStatus({ changeCount: 44599, lineStatsOmitted: true }),
    );
    render(WorkspacePreviewContent, { props: { path, name: "sidebar" } });
    expect(await screen.findByText(`${(44599).toLocaleString()} changes`)).toBeVisible();
    expect(screen.queryByText("No changes")).toBeNull();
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
      props: { path, name: "sidebar", host },
    });
    expect(screen.getByText("sidebar")).toBeVisible();
    const hostRow = screen.getByText("Build Mac").parentElement!;
    expect(hostRow.querySelector('[data-icon="cloud"]')).toHaveStyle("--host-color: #8844cc");
    expect(screen.getByTitle(path)).toBeVisible();
    expect(helperapi.camberGitStatus).not.toHaveBeenCalled();
    expect(github.branchFor).not.toHaveBeenCalled();
  });

  it("labels detached HEAD without showing a stale branch", async () => {
    helperapi.camberGitStatus.mockResolvedValue(gitStatus({ detached: true }));
    render(WorkspacePreviewContent, { props: { path, name: "sidebar" } });
    expect(await screen.findByText("(detached)")).toBeVisible();
    expect(screen.queryByText("aa/sidebar")).toBeNull();
  });

  it("marks an offline host next to its name in the project preview", () => {
    const host = { id: "remote", name: "Build Mac", online: false };
    render(WorkspacePreviewContent, { props: { path, name: "sidebar", host } });
    expect(screen.getByText("Build Mac (offline)")).toBeVisible();
    expect(screen.getByText("sidebar")).toBeVisible();
    expect(helperapi.camberGitStatus).not.toHaveBeenCalled();
  });

  it("indicates when the project is clean", async () => {
    helperapi.camberGitStatus.mockResolvedValue(gitStatus());

    render(WorkspacePreviewContent, { props: { path, name: "sidebar" } });

    expect(await screen.findByText("aa/sidebar")).toBeVisible();
    expect(screen.getByText("No changes")).toBeVisible();
    expect(screen.queryByText(/additions|deletions/)).toBeNull();
  });

  it("falls back to the cached branch when git status fails", async () => {
    helperapi.camberGitStatus.mockRejectedValue(new Error("helper unavailable"));
    github.branchFor.mockReturnValue("aa/cached");

    render(WorkspacePreviewContent, { props: { path, name: "sidebar" } });

    expect(screen.getByText("aa/cached")).toBeInTheDocument();
    expect(screen.queryByText("No changes")).not.toBeInTheDocument();
  });

  it("shows a project's directory with its current branch", async () => {
    helperapi.camberGitStatus.mockResolvedValue(gitStatus({ branch: "main", additions: 4 }));

    render(WorkspacePreviewContent, {
      props: { path: "/repo", name: "camber" },
    });

    expect(screen.getByText("camber")).toBeInTheDocument();
    expect(await screen.findByText("main")).toBeInTheDocument();
    expect(screen.getByText("camber").parentElement).toHaveTextContent("4 additions");
    expect(screen.getByTitle("/repo")).toBeInTheDocument();
    expect(helperapi.camberGitStatus).toHaveBeenCalledWith({ path: "/repo", view: "summary" });
  });
});
