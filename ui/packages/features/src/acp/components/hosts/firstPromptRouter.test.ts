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
    transfer: vi.fn().mockResolvedValue({ workspacePath: "/imported" }),
    verifyAgent: vi.fn(),
    open: vi.fn(),
    list: vi.fn(),
  };
  const local = vi.fn();
  const progress = vi.fn();
  const route = createFirstPromptRouter(progress);
  const target = { hostId: destination, workspace: projects[0].workspaces[0] };
  const send = () => route(target, prompt, { projects, catalogs, api }, local);
  return { send, api, local, catalogs, progress };
}

describe("first submission routing", () => {
  it("opens an existing destination worktree with the composed payload", async () => {
    const f = setup("remote", "remote", true);
    await f.send();
    expect(f.api.open).toHaveBeenCalledWith("remote", {
      workspacePath: "/src",
      firstPrompt: prompt,
      conversationId: expect.any(String),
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
      return { workspacePath: "/imported" };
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
    f.api.transfer.mockImplementationOnce(async (_input, onSourceChecked) => {
      expect(f.progress).toHaveBeenLastCalledWith({ stage: "check", direction });
      onSourceChecked();
      await expect(f.send()).rejects.toThrow("already being sent");
      expect(f.progress).toHaveBeenLastCalledWith({ stage: "transfer", direction });
      return { workspacePath: "/imported" };
    });
    const dispatch = to === "local" ? f.local : f.api.open;
    dispatch.mockImplementationOnce(() => {
      expect(f.progress).toHaveBeenLastCalledWith({ stage: "open", direction });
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
