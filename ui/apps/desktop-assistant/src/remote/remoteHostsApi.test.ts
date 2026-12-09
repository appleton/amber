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
const checkout = { path: "/src", projectId: "project", workspaceId: "checkout" };

const requestId = "de7367fe-11b9-4307-baef-7a299f9d7823";

describe("host project transfers", () => {
  beforeEach(() => vi.resetAllMocks());

  it("asks native Keychain for interactive access only when requested", async () => {
    vi.mocked(invoke).mockResolvedValue({ projects: [], conversations: [] });
    await workspaces.list("host");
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
    const result = { workspacePath: "/worktrees/imported" };
    vi.mocked(invoke)
      .mockResolvedValueOnce({ projects: [checkout] })
      .mockResolvedValueOnce(result);
    await expect(
      workspaces.transfer({
        sourceHostId,
        destinationHostId,
        destinationProjectId,
        sourcePath: checkout.path,
        expectedCommit,
        requestId,
      }),
    ).resolves.toEqual(result);
    expect(vi.mocked(invoke).mock.calls).toEqual([
      ["project_host_call", { hostId: sourceHostId, method: "camber/acpNav/list", params: {} }],
      [
        "transfer_git_workspace",
        {
          sourceHostId,
          destinationHostId,
          destinationProjectId,
          sourceWorkspaceId: checkout.workspaceId,
          expectedCommit,
          requestId,
        },
      ],
    ]);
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
