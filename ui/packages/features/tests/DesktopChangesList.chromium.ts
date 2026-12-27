import "#tailwind.css";
import { camberGitStage, camberGitStatus, type GitStatusOutput } from "@camber/helperapi";
import { cleanup, fireEvent, render } from "@testing-library/svelte";
import { afterEach, expect, it, vi } from "vitest";
// eslint-disable-next-line no-restricted-imports -- Exercise the internal list in a real browser without exporting it from ACP.
import DesktopChangesList from "../src/acp/components/chat/DesktopChangesList.svelte";

vi.mock("@camber/helperapi", async (original) => ({
  ...(await original<typeof import("@camber/helperapi")>()),
  camberGitStatus: vi.fn(),
  camberGitStage: vi.fn(),
}));

afterEach(cleanup);

it("bounds mounted changes and can stage the last file after scrolling", async () => {
  const holder = document.createElement("div");
  holder.style.cssText = "height:500px;width:380px";
  document.body.appendChild(holder);
  const status: GitStatusOutput = {
    isRepo: true,
    branch: "topic",
    detached: false,
    ahead: 0,
    behind: 0,
    staged: [],
    unstaged: [],
    additions: 0,
    deletions: 0,
    stashCount: 0,
    untracked: Array.from({ length: 500 }, (_, i) => ({
      path: `cache/file-${String(i).padStart(3, "0")}.ts`,
      status: "untracked",
    })),
  };
  vi.mocked(camberGitStatus).mockResolvedValue(status);
  vi.mocked(camberGitStage).mockResolvedValue(status);
  const view = render(DesktopChangesList, { target: holder, props: { worktreePath: "/test" } });
  expect(await view.findByText("file-000.ts")).toBeVisible();
  expect(view.queryByText("file-499.ts")).toBeNull();
  expect(holder.querySelectorAll("li").length).toBeLessThan(60);
  const scroller = holder.querySelector(".changes-list-scroll")!;
  scroller.scrollTop = scroller.scrollHeight;
  const last = await view.findByLabelText("Stage cache/file-499.ts");
  expect(last).toBeVisible();
  expect(view.queryByText("file-000.ts")).toBeNull();
  expect(holder.querySelectorAll("li").length).toBeLessThan(60);
  await fireEvent.click(last);
  expect(camberGitStage).toHaveBeenCalledWith({ path: "/test", files: ["cache/file-499.ts"] });
});
