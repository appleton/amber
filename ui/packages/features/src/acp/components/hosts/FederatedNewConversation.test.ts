import { fireEvent, render, screen } from "@testing-library/svelte";
import { expect, it, vi } from "vitest";
import type { ACPNavProject } from "../../navTypes";
import FederatedNewConversation from "./FederatedNewConversation.svelte";
import { groupFederatedProjects } from "./federatedProjects";

const remote = {
  id: "remote",
  name: "Build Mac",
  url: "https://build.test",
  transport: "ssh" as const,
  online: true,
};
const commit = "fedcba98".repeat(5);

function project(name: string): ACPNavProject {
  return {
    name,
    path: "/" + name,
    workspaceId: name,
    createdAt: "",
    updatedAt: "",
    displayOrder: 0,
    collapsed: false,
    isWorktree: false,
  };
}

function picker(revision?: (host: string, workspace: string) => Promise<{ commit: string }>) {
  const api = {
    list: vi.fn(),
    open: vi.fn(),
    transfer: vi.fn().mockResolvedValue({ workspacePath: "/imported" }),
    revision,
  };
  const onOpenLocal = vi.fn().mockResolvedValue(undefined);
  render(FederatedNewConversation, {
    props: {
      projects: groupFederatedProjects(
        [project("first"), project("second")],
        [{ host: remote, online: true }],
      ),
      remoteHosts: [remote],
      api,
      onOpenLocal,
      onTransferred: vi.fn(),
      onClose: vi.fn(),
    },
  });
  return { api, onOpenLocal };
}

it("blocks cross-host transfer until the current source revision is verified", async () => {
  let finishFirst!: (value: { branch: string; commit: string }) => void;
  const first = new Promise<{ branch: string; commit: string }>(
    (resolve) => (finishFirst = resolve),
  );
  const revision = vi
    .fn()
    .mockReturnValueOnce(first)
    .mockRejectedValueOnce(new Error("Could not read Git HEAD"))
    .mockResolvedValueOnce({ commit });
  const { api } = picker(revision);
  const source = screen.getByRole("combobox", { name: "Source workspace" });
  const destination = screen.getByRole("combobox", { name: "Destination" });
  await fireEvent.change(source, { target: { value: JSON.stringify(["local", "/second"]) } });
  await fireEvent.change(destination, { target: { value: remote.id } });
  const transfer = screen.getByRole("button", { name: "Transfer and Start" });
  expect(await screen.findByText("Git revision unavailable")).toBeInTheDocument();
  expect(transfer).toBeDisabled();

  finishFirst({ branch: "old-branch", commit: "a".repeat(40) });
  await first;
  expect(screen.queryByText(/old-branch/)).toBeNull();
  await fireEvent.submit(transfer.closest("form")!);
  expect(api.transfer).not.toHaveBeenCalled();

  await fireEvent.click(screen.getByRole("button", { name: "Refresh revision" }));
  expect(await screen.findByText(/Detached HEAD/)).toHaveTextContent("Detached HEAD · fedcba98");
  await fireEvent.click(transfer);
  expect(api.transfer).toHaveBeenCalledExactlyOnceWith(
    expect.objectContaining({ sourceWorkspaceId: "second", expectedCommit: commit }),
  );
});

it("opens a same-host conversation without a revision API", async () => {
  const { api, onOpenLocal } = picker();
  expect(screen.getByText("Git revision unavailable")).toBeInTheDocument();
  await fireEvent.click(screen.getByRole("button", { name: "Start Conversation" }));
  expect(onOpenLocal).toHaveBeenCalledExactlyOnceWith("/first", false);
  expect(api.transfer).not.toHaveBeenCalled();
});
