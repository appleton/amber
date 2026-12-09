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
const descriptor = { projectId: "project", commit: "b".repeat(40), projectName: "Amber", size: 3 };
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
  ])("copies committed Git data from %s to %s", async (sourceHostId, destinationHostId) => {
    const rpc = vi.mocked(invoke);
    rpc
      .mockResolvedValueOnce({ projects: [checkout] })
      .mockResolvedValueOnce({ commit: "a" })
      .mockResolvedValueOnce(descriptor)
      .mockResolvedValueOnce({ data: "YWJj" })
      .mockResolvedValueOnce({ nextOffset: 3 })
      .mockResolvedValueOnce({ path: "/worktrees/amber" });

    await expect(
      workspaces.transfer({
        sourceHostId,
        destinationHostId,
        sourcePath: checkout.path,
        expectedCommit: descriptor.commit,
        requestId,
      }),
    ).resolves.toEqual({ workspacePath: "/worktrees/amber" });

    expect(rpc.mock.calls.map(([, args]) => args)).toEqual([
      { hostId: sourceHostId, method: "camber/acpNav/list", params: {} },
      {
        hostId: destinationHostId,
        method: "camber/acpNav/workspaceBundleBase",
        params: { projectId: "project" },
      },
      {
        hostId: sourceHostId,
        method: "camber/acpNav/exportWorkspace",
        params: {
          requestId,
          workspaceId: "checkout",
          baseCommit: "a",
          expectedCommit: descriptor.commit,
        },
      },
      {
        hostId: sourceHostId,
        method: "camber/acpNav/readWorkspaceBundle",
        params: { requestId, offset: 0 },
      },
      {
        hostId: destinationHostId,
        method: "camber/acpNav/writeWorkspaceBundle",
        params: { requestId, offset: 0, data: "YWJj" },
      },
      {
        hostId: destinationHostId,
        method: "camber/acpNav/importWorkspace",
        params: { requestId, ...descriptor },
      },
      ...[sourceHostId, destinationHostId].map((hostId) => ({
        hostId,
        method: "camber/acpNav/releaseWorkspaceBundle",
        params: { requestId },
      })),
    ]);
  });

  it.each([
    ["local", "remote"],
    ["remote", "local"],
  ])(
    "imports a missing project from %s on %s with a full bundle",
    async (sourceHostId, destinationHostId) => {
      const rpc = vi.mocked(invoke);
      rpc
        .mockResolvedValueOnce({ projects: [checkout] })
        .mockResolvedValueOnce({})
        .mockResolvedValueOnce(descriptor)
        .mockResolvedValueOnce({ data: "YWJj" })
        .mockResolvedValueOnce({ nextOffset: 3 })
        .mockResolvedValueOnce({ path: "/new/checkout" });
      await expect(
        workspaces.transfer({
          sourceHostId,
          destinationHostId,
          sourcePath: checkout.path,
          requestId,
        }),
      ).resolves.toEqual({ workspacePath: "/new/checkout" });
      expect(rpc.mock.calls[2][1]).toMatchObject({
        hostId: sourceHostId,
        params: { baseCommit: undefined },
      });
      expect(rpc.mock.calls[5][1]).toMatchObject({
        hostId: destinationHostId,
        method: "camber/acpNav/importWorkspace",
        params: { ...descriptor, requestId },
      });
    },
  );

  it.each([
    [6, 4, 4],
    [undefined, 4, undefined],
    [6, undefined, undefined],
  ])(
    "negotiates source and destination chunk limits (%s, %s)",
    async (sourceMax, destinationMax, expected) => {
      const rpc = vi.mocked(invoke);
      rpc
        .mockResolvedValueOnce({ projects: [checkout] })
        .mockResolvedValueOnce({ maxChunkBytes: destinationMax })
        .mockResolvedValueOnce({ ...descriptor, size: 6, maxChunkBytes: sourceMax })
        .mockResolvedValueOnce({ data: "YWFhYQ==" })
        .mockResolvedValueOnce({ nextOffset: 4 })
        .mockResolvedValueOnce({ data: "YWE=" })
        .mockResolvedValueOnce({ nextOffset: 6 })
        .mockResolvedValueOnce({ path: "/new/checkout" });
      await workspaces.transfer({
        sourceHostId: "local",
        destinationHostId: "remote",
        sourcePath: checkout.path,
        requestId,
      });
      expect(rpc.mock.calls[3][1]).toMatchObject({
        params: { requestId, offset: 0, ...(expected && { maxBytes: expected }) },
      });
      expect((rpc.mock.calls[3][1] as { params: { maxBytes?: number } }).params.maxBytes).toBe(
        expected,
      );
      expect((rpc.mock.calls[5][1] as { params: { maxBytes?: number } }).params.maxBytes).toBe(
        expected && 2,
      );
    },
  );

  it("stops before copying when the exported commit differs from the preview", async () => {
    vi.mocked(invoke)
      .mockResolvedValueOnce({ projects: [checkout] })
      .mockResolvedValueOnce({})
      .mockResolvedValueOnce(descriptor);

    await expect(
      workspaces.transfer({
        sourceHostId: "local",
        destinationHostId: "remote",
        sourcePath: checkout.path,
        expectedCommit: "a".repeat(40),
        requestId,
      }),
    ).rejects.toThrow("The exported commit differs from the source revision shown.");
    expect(invoke).toHaveBeenCalledTimes(3);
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

  it("uses the destination's existing commit without transferring bytes", async () => {
    vi.mocked(invoke)
      .mockResolvedValueOnce({ projects: [checkout] })
      .mockResolvedValueOnce({ commit: descriptor.commit })
      .mockResolvedValueOnce({ ...descriptor, size: 0 })
      .mockResolvedValueOnce({ path: "/existing/worktrees/new" });
    await expect(
      workspaces.transfer({
        sourceHostId: "local",
        destinationHostId: "remote",
        sourcePath: checkout.path,
        requestId,
      }),
    ).resolves.toEqual({ workspacePath: "/existing/worktrees/new" });
    expect(vi.mocked(invoke).mock.calls[3][1]).toMatchObject({
      method: "camber/acpNav/importWorkspace",
    });
  });
});
