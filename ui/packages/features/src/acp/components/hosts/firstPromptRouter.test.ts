import { describe, expect, it, vi } from "vitest";
import type { ACPNavProject } from "../../navTypes";
import { groupFederatedProjects, type RemoteWorkspaceCatalog } from "./federatedProjects";
import {
  createFirstPromptRouter,
  RejectedFirstPrompt,
  type FirstPromptSubmission,
} from "./firstPromptRouter";

const project: ACPNavProject = {
  name: "source",
  path: "/src",
  workspaceId: "checkout",
  projectId: "p",
  collapsed: false,
  isWorktree: false,
  displayOrder: 0,
  createdAt: "",
  updatedAt: "",
};
const prompt: FirstPromptSubmission = {
  text: "hello",
  content: [{ type: "text", text: "hello" }],
  agentServer: "codex",
  config: { fast: true },
};
function setup(sourceHost: string, destination: string, isWorktree = false) {
  const checkout = { ...project, isWorktree };
  const catalogs: RemoteWorkspaceCatalog[] = [
    {
      host: { id: "remote", name: "remote", transport: "ssh", url: "" },
      online: true,
      state: { projects: sourceHost === "remote" ? [checkout] : [], conversations: [] },
    },
  ];
  const projects = groupFederatedProjects(sourceHost === "local" ? [checkout] : [], catalogs);
  const api = {
    transfer: vi.fn().mockResolvedValue({
      workspacePath: "/imported",
      workspaceId: "new",
      verify: async () => true,
    }),
    verifyAgent: vi.fn(),
    open: vi.fn(),
    list: vi.fn().mockResolvedValue({ projects: [{ path: "/imported", workspaceId: "new" }] }),
  };
  const local = vi.fn();
  const progress = vi.fn();
  const route = createFirstPromptRouter("conversation:draft", progress);
  const target = { hostId: destination, workspace: projects[0].workspaces[0] };
  const send = () => route(target, prompt, { projects, catalogs, api }, local);
  return { send, api, local, catalogs, progress, route, projects, target };
}

describe("first submission routing", () => {
  it("sends a project-free chat directly to the remote agent and reuses its ID on retry", async () => {
    const { api, catalogs, local, progress } = setup("local", "remote");
    const route = createFirstPromptRouter("conversation:draft", progress);
    const send = () =>
      route({ hostId: "remote", chat: true }, prompt, { api, catalogs, projects: [] }, local);
    api.open.mockRejectedValueOnce(new Error("Disconnected"));
    await expect(send()).rejects.toThrow("Disconnected");
    await send();
    expect(api.verifyAgent).toHaveBeenCalledWith("remote", "codex");
    expect(api.open).toHaveBeenCalledWith("remote", {
      workspacePath: "CHAT",
      conversationId: "conversation:draft",
      firstPrompt: prompt,
    });
    expect(api.open.mock.calls[1]).toEqual(api.open.mock.calls[0]);
    expect(local).not.toHaveBeenCalled();
    expect(api.transfer).not.toHaveBeenCalled();
    expect(progress).not.toHaveBeenCalled();
  });

  it("isolates a different destination after losing a remote acknowledgement", async () => {
    const { api, catalogs, local } = setup("remote", "remote");
    const projects = groupFederatedProjects([], catalogs);
    const route = createFirstPromptRouter("conversation:draft");
    const federation = { api, catalogs, projects };
    const chat = { hostId: "remote", chat: true } as const;
    api.open.mockRejectedValueOnce(new Error("Disconnected"));
    await expect(route(chat, prompt, federation, local)).rejects.toThrow("Disconnected");
    await route(
      { hostId: "remote", workspace: projects[0].workspaces[0] },
      prompt,
      federation,
      local,
    );
    expect(api.open.mock.calls[1][1].conversationId).not.toBe("conversation:draft");
    await route(chat, prompt, federation, local);
    expect(api.open.mock.calls[2]).toEqual(api.open.mock.calls[0]);
  });

  it("links a selected registered clone after a successful transfer", async () => {
    const { api, catalogs, local } = setup("local", "remote");
    const dest = { ...project, projectId: "existing", path: "/other" };
    catalogs[0].state!.projects = [dest];
    const projects = groupFederatedProjects([project], catalogs);
    const workspace = projects[0].workspaces[0];
    const linkProjects = vi.fn();
    const target = {
      hostId: "remote",
      workspace,
      destinationProjectId: "existing",
      checkoutPath: dest.path,
    };
    const route = createFirstPromptRouter("conversation:draft");
    api.transfer.mockRejectedValueOnce(new Error("interrupted"));
    await expect(
      route(target, prompt, { api, catalogs, projects, linkProjects }, local),
    ).rejects.toThrow("interrupted");
    expect(linkProjects).not.toHaveBeenCalled();
    await route(target, prompt, { api, catalogs, projects, linkProjects }, local);
    expect(api.transfer.mock.calls[1][0]).toMatchObject({ destinationProjectId: "existing" });
    expect(api.transfer.mock.calls[1][0]).not.toHaveProperty("checkoutPath");
    expect(linkProjects).toHaveBeenCalledWith(workspace, projects[1].workspaces[0]);
  });

  it("opens an existing destination worktree with the composed payload", async () => {
    const f = setup("remote", "remote", true);
    await f.send();
    expect(f.api.open).toHaveBeenCalledWith("remote", {
      workspacePath: "/src",
      firstPrompt: prompt,
      conversationId: "conversation:draft",
    });
    expect(f.api.transfer).not.toHaveBeenCalled();
    expect(f.api.verifyAgent).toHaveBeenCalledExactlyOnceWith("remote", "codex");
    expect(f.local).not.toHaveBeenCalled();
    expect(f.progress).not.toHaveBeenCalled();
  });
  it("verifies the destination agent before transferring a checkout", async () => {
    const f = setup("local", "remote");
    const error = new Error("Sign in through Manage agents on the destination host.");
    f.api.verifyAgent.mockRejectedValueOnce(error);
    await expect(f.send()).rejects.toBe(error);
    expect(f.api.verifyAgent).toHaveBeenCalledExactlyOnceWith("remote", "codex");
    expect(f.api.transfer).not.toHaveBeenCalled();
    expect(f.api.open).not.toHaveBeenCalled();

    f.api.transfer.mockImplementationOnce(async () => {
      expect(f.api.verifyAgent).toHaveBeenCalledTimes(2);
      return { workspacePath: "/imported", workspaceId: "new", verify: async () => true };
    });
    await f.send();
    expect(f.api.open).toHaveBeenCalledOnce();
  });
  it.each([
    ["remote", "local"],
    ["local", "remote"],
  ])("retries %s to %s with the original import request and destination path", async (from, to) => {
    const f = setup(from, to);
    const dispatch = to === "local" ? f.local : f.api.open;
    f.api.transfer.mockRejectedValueOnce(new Error("connection lost"));
    dispatch.mockRejectedValueOnce(new Error("agent unavailable"));
    await expect(f.send()).rejects.toThrow("connection lost");
    expect(f.progress).toHaveBeenLastCalledWith(null);
    await expect(f.send()).rejects.toThrow("agent unavailable");
    await f.send();
    expect(f.api.transfer).toHaveBeenCalledTimes(2);
    expect(f.api.transfer.mock.calls[0][0].checkoutPath).toBe("~/projects/source");
    expect(f.api.transfer.mock.calls[0][0]).toEqual(f.api.transfer.mock.calls[1][0]);
    expect(dispatch.mock.calls[0]).toEqual(dispatch.mock.calls[1]);
    if (to === "local") {
      expect(f.api.verifyAgent).not.toHaveBeenCalled();
      expect(f.local).toHaveBeenCalledWith("/imported", prompt, expect.any(String));
    } else
      expect(f.api.open).toHaveBeenCalledWith(
        "remote",
        expect.objectContaining({ workspacePath: "/imported", firstPrompt: prompt }),
      );
  });
  it.each([
    ["local", "remote", "push"],
    ["remote", "local", "pull"],
  ])("reports the %s to %s transfer until the conversation opens", async (from, to, direction) => {
    const f = setup(from, to);
    f.api.transfer.mockImplementationOnce(async (_input, report) => {
      expect(f.progress).toHaveBeenLastCalledWith(
        expect.objectContaining({ stage: "check", direction }),
      );
      report({ stage: "transfer", output: "Counting objects: 1" });
      await expect(f.send()).rejects.toThrow("already being sent");
      expect(f.progress).toHaveBeenLastCalledWith(
        expect.objectContaining({ stage: "transfer", direction, output: "Counting objects: 1" }),
      );
      report({ stage: "create", output: "Creating branch test" });
      expect(f.progress).toHaveBeenLastCalledWith(
        expect.objectContaining({ stage: "create", output: "Creating branch test" }),
      );
      return { workspacePath: "/imported", workspaceId: "new", verify: async () => true };
    });
    const dispatch = to === "local" ? f.local : f.api.open;
    dispatch.mockImplementationOnce(() => {
      expect(f.progress).toHaveBeenLastCalledWith(
        expect.objectContaining({ stage: "open", direction, output: "Creating branch test" }),
      );
      throw new Error("agent unavailable");
    });
    await expect(f.send()).rejects.toThrow("agent unavailable");
    expect(f.progress).toHaveBeenLastCalledWith(null);
    f.progress.mockClear();
    await f.send();
    expect(f.progress.mock.calls).toEqual([[{ stage: "open", direction }], [null]]);
  });
  it("keeps the draft when an import fails to identify the destination checkout", async () => {
    const f = setup("remote", "local");
    f.api.transfer.mockResolvedValueOnce({});
    await expect(f.send()).rejects.toThrow("workspace path");
    expect(f.local).not.toHaveBeenCalled();
  });

  it("uses a fresh command in the same imported conversation after a confirmed helper rejection", async () => {
    const f = setup("local", "remote");
    f.api.open.mockImplementationOnce(async (_host, target) => {
      const id = target.conversationId.replace(/^conversation:/, "");
      throw new Error(new RejectedFirstPrompt(id, "Model unavailable").serialize());
    });
    await expect(f.send()).rejects.toThrow("Model unavailable");
    await f.send();
    expect(f.api.transfer).toHaveBeenCalledOnce();
    const original = f.api.open.mock.calls[0][1];
    const retry = f.api.open.mock.calls[1][1];
    expect(retry.conversationId).toBe(original.conversationId);
    expect(retry.firstPrompt.commandId).toEqual(expect.any(String));
    expect(retry.firstPrompt.commandId).not.toBe(
      original.conversationId.replace(/^conversation:/, ""),
    );
  });

  it("rejects a transfer from a worktree and rejects an offline destination before dispatch", async () => {
    const f = setup("local", "remote", true);
    await expect(f.send()).rejects.toThrow("main checkout");
    f.catalogs[0].online = false;
    await expect(f.send()).rejects.toThrow("offline");
    expect(f.local).not.toHaveBeenCalled();
    expect(f.api.transfer).not.toHaveBeenCalled();
    expect(f.api.open).not.toHaveBeenCalled();
  });
});

it("never retries a prompt against a replacement at the imported path", async () => {
  const f = setup("local", "remote");
  const acknowledge = vi.fn();
  f.api.transfer.mockResolvedValueOnce({
    workspacePath: "/imported",
    workspaceId: "new",
    acknowledge,
  });
  f.api.open.mockRejectedValueOnce(new Error("disconnected"));
  await expect(f.send()).rejects.toThrow("disconnected");
  expect(acknowledge).not.toHaveBeenCalled();
  f.api.list.mockResolvedValueOnce({
    projects: [{ path: "/imported", workspaceId: "replacement" }],
  });
  await expect(f.send()).rejects.toThrow("removed or replaced");
  expect(f.api.open).toHaveBeenCalledOnce();
  expect(acknowledge).toHaveBeenCalledOnce();
});

it("checks the actual imported checkout even if the catalog still has the same ID", async () => {
  const f = setup("local", "remote");
  const verify = vi
    .fn()
    .mockResolvedValueOnce(true)
    .mockRejectedValueOnce(new Error("offline"))
    .mockResolvedValue(false);
  const acknowledge = vi.fn();
  f.api.transfer.mockResolvedValueOnce({
    workspacePath: "/imported",
    workspaceId: "new",
    verify,
    acknowledge,
  });
  f.api.open.mockRejectedValueOnce(new Error("disconnected"));
  await expect(f.send()).rejects.toThrow("disconnected");
  await expect(f.send()).rejects.toThrow("offline");
  expect(acknowledge).not.toHaveBeenCalled();
  await expect(f.send()).rejects.toThrow("removed or replaced");
  expect(f.api.open).toHaveBeenCalledTimes(1);
  expect(f.api.transfer).toHaveBeenCalledTimes(1);
  expect(acknowledge).toHaveBeenCalledOnce();
});

it("rejects a checkout replaced during setup before the first dispatch", async () => {
  const f = setup("local", "remote");
  f.api.transfer.mockResolvedValueOnce({
    workspacePath: "/imported",
    workspaceId: "new",
    verify: async () => false,
  });
  await expect(f.send()).rejects.toThrow("removed or replaced");
  expect(f.api.open).not.toHaveBeenCalled();
});

it("retires a stale linked transfer ID while preserving it for lost replies", async () => {
  const f = setup("local", "remote");
  f.catalogs[0].state!.projects = [{ ...project, path: "/linked", workspaceId: "other" }];
  const projects = groupFederatedProjects([project], f.catalogs);
  const send = () =>
    f.route(
      { ...f.target, destinationProjectId: project.projectId },
      prompt,
      { projects, catalogs: f.catalogs, api: f.api },
      f.local,
    );
  f.api.transfer
    .mockRejectedValueOnce(new Error("reply lost"))
    .mockRejectedValueOnce({ data: { reason: "staleImport" } });
  await expect(send()).rejects.toThrow("reply lost");
  await expect(send()).rejects.toMatchObject({ data: { reason: "staleImport" } });
  await send();
  const ids = f.api.transfer.mock.calls.map(([input]) => input.requestId);
  expect(ids[0]).toBe(ids[1]);
  expect(ids[2]).not.toBe(ids[0]);
});
