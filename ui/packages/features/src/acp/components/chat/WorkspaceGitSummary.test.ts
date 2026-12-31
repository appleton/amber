import {
  initializeStatefulModule as initializeHelperApi,
  type GitHubPRStatus,
  type GitStatusOutput,
} from "@camber/helperapi";
import { fireEvent, render, screen } from "@testing-library/svelte";
import { expect, it, vi } from "vitest";
import { initializeStatefulModule } from "../../hostRpc";
import WorkspaceGitSummary from "./WorkspaceGitSummary.svelte";

const clean: GitStatusOutput = {
  isRepo: true,
  branch: "feature",
  upstream: "origin/feature",
  detached: false,
  ahead: 0,
  behind: 0,
  staged: [],
  unstaged: [],
  untracked: [],
  stashCount: 0,
  additions: 0,
  deletions: 0,
};

const yesterday = new Date();
yesterday.setDate(yesterday.getDate() - 1);
const pr: GitHubPRStatus = {
  state: "open",
  number: 7,
  title: "Improve navigation",
  headRefName: "feature",
  baseRefName: "release",
  author: "octo",
  authorAvatarUrl: "https://avatars.githubusercontent.com/u/42",
  additions: 1234,
  deletions: 56,
  url: "https://github.com/o/r/pull/7",
  isDraft: false,
  reviewDecision: "changes_requested",
  checks: { status: "failure", total: 3, passed: 2, failed: 1, pending: 0 },
  commentCount: 0,
  createdAt: yesterday.toISOString(),
  updatedAt: new Date().toISOString(),
};
const permalink = "https://github.com/o/r/runs/12";
const detail = {
  ...pr,
  checkRuns: [
    { name: "test", status: "COMPLETED", conclusion: "SUCCESS", url: "" },
    {
      name: "build",
      status: "COMPLETED",
      conclusion: "FAILURE",
      url: "https://ci.example/build",
      permalink,
    },
    { name: "test", status: "SUCCESS", conclusion: "", url: "https://ci.example/test" },
  ],
};
function setup(status = pr) {
  const sender = vi.fn().mockResolvedValue(undefined);
  initializeStatefulModule(sender);
  const jsonrpcCall = vi.fn().mockResolvedValue({ detail });
  initializeHelperApi({ jsonrpcCall, jsonrpcNotify: vi.fn() });
  const view = render(WorkspaceGitSummary, { path: "/repo", reviewDiff: vi.fn(), pr: status });
  return { sender, jsonrpcCall, view };
}

it("opens the PR from the title and loads grouped checks only on disclosure", async () => {
  const { sender, jsonrpcCall, view } = setup();
  expect(view.container).toHaveTextContent(
    /#7\s*Improve navigation\s*Open\s*octo\s*opened yesterday\s*release ← feature\s*\+1,234\s*−56\s*2\/3/,
  );
  expect(screen.getByRole("presentation")).toHaveAttribute("src", pr.authorAvatarUrl);
  await fireEvent.click(screen.getByText("#7"));
  await fireEvent.click(screen.getByText("opened yesterday"));
  expect(sender).not.toHaveBeenCalled();
  await fireEvent.click(screen.getByRole("button", { name: /#7 Improve navigation/ }));
  expect(sender).toHaveBeenCalledWith("openExternalURL", [pr.url]);

  const toggle = screen.getByRole("button", { name: /2\/3 checks passing/ });
  expect(toggle).toHaveTextContent("2/3");
  expect(toggle).toHaveAttribute("aria-expanded", "false");
  expect(jsonrpcCall).not.toHaveBeenCalled();
  await fireEvent.click(toggle);
  expect(toggle).toHaveAttribute("aria-expanded", "true");
  expect(jsonrpcCall).toHaveBeenCalledWith("camber/github/prDetail", { path: "/repo" });
  const headings = await screen.findAllByRole("heading");
  expect(headings[0]).toHaveTextContent("1 failing check");
  expect(headings[1]).toHaveTextContent("2 successful checks");
  expect(screen.getByRole("link", { name: "Open check build" })).toHaveAttribute("href", permalink);
  const tests = screen.getAllByRole("link", { name: "Open check test" });
  expect(tests[0]).toHaveAttribute("href", pr.url + "/checks");
  expect(tests[1]).toHaveAttribute("href", "https://ci.example/test");
  await fireEvent.click(toggle);
  expect(screen.queryByRole("region")).toBeNull();
});

it("displays workflow, event and timing, and collapses groups independently", async () => {
  const { jsonrpcCall, sender } = setup();
  jsonrpcCall.mockResolvedValueOnce({
    detail: {
      ...detail,
      checkRuns: [
        {
          ...detail.checkRuns[0],
          workflow: "UI CI",
          event: "pull_request",
          startedAt: "2026-06-25T12:00:00Z",
          completedAt: "2026-06-25T12:00:18Z",
        },
        { name: "deploy", status: "IN_PROGRESS", conclusion: "" },
        { name: "verify", status: "QUEUED", conclusion: "" },
      ],
    },
  });
  await fireEvent.click(screen.getByRole("button", { name: /checks passing/ }));
  const run = await screen.findByRole("link", { name: "Open check UI CI / test (pull_request)" });
  expect(run.textContent).toBe("UI CI / test (pull_request)");
  const timing = screen.getByText("Successful in 18s");
  expect(timing.closest("a, button")).toBeNull();
  await fireEvent.click(timing);
  expect(sender).not.toHaveBeenCalled();
  const group = screen.getByRole("button", { name: "1 successful check" });
  await fireEvent.click(group);
  expect(group).toHaveAttribute("aria-expanded", "false");
  expect(run).not.toBeInTheDocument();
  expect(screen.getByRole("button", { name: "1 check in progress" })).toHaveAttribute(
    "aria-expanded",
    "true",
  );
  expect(screen.getByRole("button", { name: "1 queued check" })).toHaveAttribute(
    "aria-expanded",
    "true",
  );
});

it("discards results for a different PR and allows retry", async () => {
  const { jsonrpcCall } = setup();
  jsonrpcCall.mockResolvedValueOnce({ detail: { ...detail, number: 9 } });
  await fireEvent.click(screen.getByRole("button", { name: /checks passing/ }));
  await fireEvent.click(await screen.findByRole("button", { name: "Retry" }));
  expect(await screen.findByText("build")).toBeInTheDocument();
});

it("gets metadata from PR detail for older helpers", async () => {
  setup({
    ...pr,
    headRefName: undefined,
    baseRefName: undefined,
    author: undefined,
    authorAvatarUrl: undefined,
    additions: undefined,
    deletions: undefined,
  });
  expect(await screen.findByTitle("release ← feature")).toHaveTextContent("release ← feature");
  expect(screen.getByText("octo")).toBeInTheDocument();
  expect(screen.getByTitle("Pull request changes")).toHaveTextContent(/\+1,234\s*−56/);
});

it.each(["draft", "closed", "merged"] as const)(
  "shows the %s state independently of checks",
  (state) => {
    setup({ ...pr, state, author: "", authorAvatarUrl: undefined });
    expect(screen.getByText(new RegExp("^" + state + "$", "i"))).toBeInTheDocument();
    expect(screen.queryByRole("presentation")).toBeNull();
    expect(screen.getByText("opened yesterday")).toBeInTheDocument();
  },
);

it("omits missing dates and the disclosure for PRs without checks", () => {
  const { jsonrpcCall } = setup({
    ...pr,
    createdAt: undefined,
    checks: { status: "none", total: 0, passed: 0, failed: 0, pending: 0 },
  });
  expect(screen.getAllByRole("button")).toHaveLength(1);
  expect(screen.queryByText(/opened/)).toBeNull();
  expect(screen.getByTitle("release ← feature")).toBeInTheDocument();
  expect(jsonrpcCall).not.toHaveBeenCalled();
});

it("hides a clean tree and counts a partially staged file once when reviewing changes", async () => {
  const reviewDiff = vi.fn();
  const view = render(WorkspaceGitSummary, { path: "/repo", git: clean, reviewDiff });
  expect(view.container).toHaveTextContent(/^$/);
  await view.rerender({ git: { ...clean, ahead: 2 } });
  expect(screen.queryByText("Changes")).toBeNull();
  const file = { path: "index.ts", status: "modified" as const };
  await view.rerender({
    git: {
      ...clean,
      ahead: 2,
      behind: 1,
      staged: [file],
      unstaged: [file],
      untracked: [{ path: "new.ts", status: "untracked" }],
      additions: 19,
      deletions: 5,
    },
  });
  const changes = screen.getByRole("button", { name: /Review Diff/ });
  expect(changes).toHaveTextContent("Changes");
  expect(changes).not.toHaveTextContent("Review Diff");
  expect(changes).toHaveTextContent("2 files");
  expect(changes).toHaveTextContent("19 additions");
  expect(changes).toHaveTextContent("5 deletions");
  expect(screen.getByText("2 ahead")).toBeInTheDocument();
  expect(screen.getByText("1 behind")).toBeInTheDocument();
  await fireEvent.click(changes);
  expect(reviewDiff).toHaveBeenCalledOnce();
});
