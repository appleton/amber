import { render, screen } from "@testing-library/svelte";
import { expect, it } from "vitest";
import WorkspaceTransferStatus from "./WorkspaceTransferStatus.svelte";
import {
  terminalLines,
  updateWorkspaceProgress,
  type WorkspaceTransferProgress,
} from "./workspaceProgress";

it("keeps one log open and replaces its contents as the transfer advances", async () => {
  let progress: WorkspaceTransferProgress = {
    direction: "push",
    stage: "check",
    hasSetup: true,
    output: "Checking checkout",
  };
  const view = render(WorkspaceTransferStatus, { props: { progress } });
  const steps = screen.getAllByRole("listitem");
  expect(steps).toHaveLength(4);
  expect(screen.getByRole("region")).toHaveTextContent("Checking checkout");
  for (const [stage, output] of [
    ["transfer", "Counting objects"],
    ["create", "Creating branch"],
    ["setup", "Installing dependencies"],
  ] as const) {
    progress = updateWorkspaceProgress(progress, { stage, output });
    await view.rerender({ progress });
    expect(screen.getByRole("region").textContent).toBe(output);
    expect(screen.getByRole("region").closest("li")).toHaveAttribute("aria-current", "step");
    expect(screen.getAllByRole("listitem")).toEqual(steps);
  }
});

it("shows just preparation and creation for an existing checkout without setup", () => {
  render(WorkspaceTransferStatus, { props: { progress: { stage: "create", output: "Checkout" } } });
  expect(screen.getAllByRole("listitem")).toHaveLength(2);
  expect(screen.getByText("Preparing")).toBeVisible();
  expect(screen.getByText("Creating workspace")).toBeVisible();
  expect(screen.getByRole("region")).toHaveTextContent("Checkout");
});

it("handles Git carriage returns, split CRLF and ANSI escapes with bounded scrollback", () => {
  const initial = updateWorkspaceProgress(
    { stage: "check" },
    { stage: "transfer", output: "Counting: 1%\rCounting: 100%\r" },
  );
  expect(terminalLines(initial.output!)).toBe("Counting: 100%");
  const next = updateWorkspaceProgress(initial, {
    stage: "transfer",
    output: "\n\x1b[32mDone\x1b[0m\r\n",
  });
  expect(terminalLines(next.output!)).toBe("Counting: 100%\nDone");
  expect(
    updateWorkspaceProgress(next, { stage: "transfer", output: "x".repeat(50000) }).output,
  ).toHaveLength(32768);
});
