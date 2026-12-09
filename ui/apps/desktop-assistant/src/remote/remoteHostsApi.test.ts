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
