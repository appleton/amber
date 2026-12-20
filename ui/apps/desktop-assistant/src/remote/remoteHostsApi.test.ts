import type { RemoteHostSetupEvent } from "@camber/features/acp";
import { Channel, invoke } from "@tauri-apps/api/core";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { tauriRemoteHostsApi } from "./remoteHostsApi";

vi.mock("@tauri-apps/api/core", () => ({
  invoke: vi.fn(),
  Channel: class {
    onmessage: (message: unknown) => void = () => {};
  },
}));

const setup = tauriRemoteHostsApi.setup!;

function startedChannel(): Channel<RemoteHostSetupEvent> {
  const args = vi.mocked(invoke).mock.calls[0][1] as { onEvent: Channel<RemoteHostSetupEvent> };
  return args.onEvent;
}

describe("desktop SSH setup API", () => {
  beforeEach(() => vi.resetAllMocks());

  it("runs only by setup ID and step and streams output to the calling wizard", async () => {
    vi.mocked(invoke).mockResolvedValue(undefined);
    const receive = vi.fn();
    await setup.runFix!("first", "prerequisites", receive);
    expect(invoke).toHaveBeenCalledExactlyOnceWith("run_remote_host_setup_fix", {
      setupId: "first",
      step: "prerequisites",
      onOutput: expect.any(Channel),
    });
    const { onOutput } = vi.mocked(invoke).mock.calls[0][1] as { onOutput: Channel<string> };
    onOutput.onmessage("Installing…");
    expect(receive).toHaveBeenCalledWith("Installing…");
  });

  it("starts setup with a progress channel and fans events out to subscribers", async () => {
    vi.mocked(invoke).mockResolvedValue("setup-id");
    const receive = vi.fn();
    const unsubscribe = setup.subscribe(receive);

    await expect(setup.start("server", "Build Mac", "ssh")).resolves.toBe("setup-id");
    expect(invoke).toHaveBeenCalledExactlyOnceWith("start_remote_host_setup", {
      sshTarget: "server",
      name: "Build Mac",
      transport: "ssh",
      onEvent: expect.any(Channel),
    });

    const event: RemoteHostSetupEvent = { setupId: "setup-id", kind: "cancelled" };
    startedChannel().onmessage(event);
    expect(receive).toHaveBeenCalledExactlyOnceWith(event);

    unsubscribe();
    startedChannel().onmessage(event);
    expect(receive).toHaveBeenCalledOnce();
  });
});

const workspaces = tauriRemoteHostsApi.workspaces!;

it("reads the remote composer catalog through the narrow native operation", async () => {
  vi.resetAllMocks();
  const catalog = {
    agents: [
      { id: "codex", name: "Codex", authenticated: false },
      { id: "custom", name: "custom" },
    ],
    defaultAgentServer: "codex",
  };
  vi.mocked(invoke).mockResolvedValueOnce(catalog);
  await expect(workspaces.listAgents("remote")).resolves.toEqual(catalog);
  expect(invoke).toHaveBeenCalledExactlyOnceWith("project_host_call", {
    hostId: "remote",
    method: "camber/acpNav/listAgents",
    params: {},
  });
});

it("verifies only the selected agent and preserves the narrow native failure", async () => {
  vi.resetAllMocks();
  const failure = {
    message:
      "The selected agent needs you to sign in. Open Manage agents on the destination host and try again.",
    data: { reason: "authenticationRequired" },
  };
  vi.mocked(invoke).mockRejectedValueOnce(failure);
  await expect(workspaces.verifyAgent("remote", "codex")).rejects.toEqual(failure);
  expect(invoke).toHaveBeenCalledExactlyOnceWith("project_host_call", {
    hostId: "remote",
    method: "camber/acpNav/verifyAgent",
    params: { agentServer: "codex" },
  });
});

const checkout = { path: "/src", projectId: "project", workspaceId: "checkout" };

const requestId = "de7367fe-11b9-4307-baef-7a299f9d7823";

describe("host project transfers", () => {
  beforeEach(() => vi.resetAllMocks());

  it("asks native Keychain for interactive access only when requested", async () => {
    vi.mocked(invoke).mockResolvedValue({
      projects: [],
      conversations: [],
      homeDirectory: "/home/build",
    });
    await expect(workspaces.list("host")).resolves.toMatchObject({ homeDirectory: "/home/build" });
    await workspaces.list("host", { requestKeychainAccess: true });
    const request = { hostId: "host", method: "camber/acpNav/list", params: {} };
    expect(vi.mocked(invoke).mock.calls).toEqual([
      ["project_host_call", request],
      ["project_host_call", { ...request, requestKeychainAccess: true }],
    ]);
  });

  it("reads the source checkout's Git revision", async () => {
    const revision = { branch: "main", commit: "a".repeat(40) };
    vi.mocked(invoke).mockResolvedValueOnce(revision);
    await expect(workspaces.revision?.("remote", checkout.workspaceId)).resolves.toEqual(revision);
    expect(invoke).toHaveBeenCalledExactlyOnceWith("project_host_call", {
      hostId: "remote",
      method: "camber/acpNav/workspaceRevision",
      params: { workspaceId: checkout.workspaceId },
    });
  });

  it.each([
    ["local", "remote"],
    ["remote", "local"],
    ["remote", "another-remote"],
  ])("asks the native host to fetch from %s onto %s", async (sourceHostId, destinationHostId) => {
    const expectedCommit = "b".repeat(40);
    const destinationProjectId = "linked-clone";
    const result = { workspacePath: "/worktrees/imported", workspaceId: "imported-id" };
    const onProgress = vi.fn();
    vi.mocked(invoke)
      .mockResolvedValueOnce({ projects: [checkout] })
      .mockImplementationOnce(async (_name, args) => {
        const { onProgress: channel } = args as { onProgress: Channel<unknown> };
        channel.onmessage({ stage: "check", output: "Connecting to the destination helper…" });
        channel.onmessage({ stage: "transfer", output: "Counting objects: 42" });
        return result;
      });
    const imported = await workspaces.transfer(
      {
        sourceHostId,
        destinationHostId,
        destinationProjectId,
        sourcePath: checkout.path,
        expectedCommit,
        requestId,
      },
      onProgress,
    );
    expect(imported).toMatchObject(result);
    expect(onProgress).toHaveBeenCalledTimes(2);
    const { onProgress: channel } = vi.mocked(invoke).mock.calls[1][1] as {
      onProgress: Channel<unknown>;
    };
    const event = { stage: "transfer", output: "Counting objects: 42" };
    expect(onProgress).toHaveBeenLastCalledWith(event);
    channel.onmessage(event);
    expect(onProgress).toHaveBeenCalledTimes(2);
    expect(vi.mocked(invoke).mock.calls).toEqual([
      ["project_host_call", { hostId: sourceHostId, method: "camber/acpNav/list", params: {} }],
      [
        "transfer_git_workspace",
        {
          onProgress: expect.any(Channel),
          sourceHostId,
          destinationHostId,
          destinationProjectId,
          sourceWorkspaceId: checkout.workspaceId,
          expectedCommit,
          requestId,
        },
      ],
    ]);
    vi.mocked(invoke).mockResolvedValueOnce({ valid: false });
    await expect(imported.verify()).resolves.toBe(false);
    expect(invoke).toHaveBeenLastCalledWith("project_host_call", {
      hostId: destinationHostId,
      method: "camber/acpNav/verifyWorkspaceImport",
      params: { ...result, requestId },
    });
  });

  it("returns immediately on cancellation while waiting for the source host", async () => {
    const controller = new AbortController();
    let respond!: (value: unknown) => void;
    vi.mocked(invoke).mockReturnValueOnce(new Promise((resolve) => (respond = resolve)));
    const transfer = workspaces.transfer(
      { sourceHostId: "local", destinationHostId: "remote", sourcePath: checkout.path, requestId },
      undefined,
      controller.signal,
    );
    controller.abort();
    await expect(transfer).rejects.toMatchObject({ name: "AbortError" });
    respond({ projects: [checkout] });
    await Promise.resolve();
    expect(invoke).toHaveBeenCalledTimes(1);
  });

  it.each(["early", "active"])(
    "cancels a single %s native transfer after registration",
    async (when) => {
      const controller = new AbortController();
      vi.mocked(invoke)
        .mockResolvedValueOnce({ projects: [checkout] })
        .mockImplementationOnce(async (_name, args) => {
          const { onProgress } = args as { onProgress: Channel<unknown> };
          if (when === "early") controller.abort();
          expect(invoke).toHaveBeenCalledTimes(2);
          onProgress.onmessage({ stage: "check", output: "Connecting…" });
          if (when === "active") controller.abort();
          onProgress.onmessage({ stage: "transfer", output: "Pending…" });
          return null;
        })
        .mockResolvedValueOnce(undefined);
      await expect(
        workspaces.transfer(
          {
            sourceHostId: "local",
            destinationHostId: "remote",
            sourcePath: checkout.path,
            requestId,
          },
          undefined,
          controller.signal,
        ),
      ).rejects.toMatchObject({ name: "AbortError" });
      expect(invoke).toHaveBeenCalledTimes(3);
      expect(invoke).toHaveBeenLastCalledWith("cancel_git_workspace_transfer", { requestId });
    },
  );

  it("sends the destination checkout to the native transfer and lists only folders for browsing", async () => {
    vi.mocked(invoke).mockResolvedValueOnce({
      entries: [
        { path: "/src", relativePath: "src", kind: "directory" },
        { path: "/file", kind: "file" },
      ],
    });
    expect(await workspaces.listFolders!("remote", "/")).toEqual([{ path: "/src", name: "src" }]);
    vi.mocked(invoke)
      .mockResolvedValueOnce({ projects: [checkout] })
      .mockResolvedValueOnce({ commit: "a".repeat(40) })
      .mockResolvedValueOnce({ workspacePath: "/worktrees/new" });
    await workspaces.transfer({
      sourceHostId: "local",
      destinationHostId: "remote",
      checkoutPath: "/src/project",
      sourcePath: checkout.path,
      requestId,
    });
    expect(invoke).toHaveBeenLastCalledWith(
      "transfer_git_workspace",
      expect.objectContaining({ checkoutPath: "/src/project" }),
    );
  });

  it("recovers an interrupted checkout across drafts only at the same revision", async () => {
    const attempt = async (commit: string, path: string, success = false, adopt = true) => {
      const mock = vi.mocked(invoke);
      mock.mockResolvedValueOnce({ projects: [checkout] }).mockResolvedValueOnce({ commit });
      if (success) mock.mockResolvedValueOnce({ workspacePath: "/worktrees/new" });
      else mock.mockRejectedValueOnce(new Error("interrupted"));
      const result = workspaces.transfer({
        sourceHostId: "local",
        destinationHostId: "remote",
        checkoutPath: path,
        sourcePath: checkout.path,
        requestId: crypto.randomUUID(),
      });
      if (success) {
        const imported = await result;
        if (adopt) imported.acknowledge?.();
      } else await expect(result).rejects.toThrow("interrupted");
      const params = mock.mock.calls.at(-1)?.[1] as { requestId: string; expectedCommit: string };
      expect(params.expectedCommit).toBe(commit);
      return params.requestId;
    };
    const head = "b".repeat(40);
    const original = await attempt(head, "~/code/project");
    expect(await attempt(head, "~/other/project", true)).not.toBe(original);
    expect(await attempt("c".repeat(40), "~/code/project", true)).not.toBe(original);
    expect(await attempt(head, "~/code/project", true, false)).toBe(original);
    expect(await attempt(head, "~/code/project", true)).toBe(original);
    expect(await attempt(head, "~/code/project", true)).not.toBe(original);
  });

  it("retires only a definitively stale import receipt", async () => {
    const mock = vi.mocked(invoke);
    const attempt = async (error: object) => {
      mock
        .mockResolvedValueOnce({ projects: [checkout] })
        .mockResolvedValueOnce({ commit: "a".repeat(40) })
        .mockRejectedValueOnce(error);
      await expect(
        workspaces.transfer({
          sourceHostId: "local",
          destinationHostId: "remote",
          checkoutPath: "~/code/stale",
          sourcePath: checkout.path,
          requestId,
        }),
      ).rejects.toBe(error);
      return (mock.mock.calls.at(-1)?.[1] as { requestId: string }).requestId;
    };
    const id = await attempt(new Error("disconnected"));
    expect(await attempt({ data: { reason: "staleImport" } })).toBe(id);
    expect(await attempt(new Error("interrupted"))).not.toBe(id);
  });

  it("uses a selected workspace ID even if another checkout has since taken its path", async () => {
    vi.mocked(invoke).mockResolvedValueOnce({ projects: [checkout] });
    await expect(
      workspaces.transfer({
        sourceHostId: "remote",
        destinationHostId: "local",
        sourcePath: checkout.path,
        sourceWorkspaceId: "previous-checkout",
        requestId,
      }),
    ).rejects.toThrow("Refresh the project list");
    expect(invoke).toHaveBeenCalledOnce();
  });
});
