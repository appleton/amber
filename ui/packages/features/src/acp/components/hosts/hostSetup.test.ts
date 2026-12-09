import { describe, expect, it, vi } from "vitest";
import { startHostSetup } from "./hostSetup";
import type { RemoteHostSetupApi, RemoteHostSetupEvent } from "./remoteHosts";

describe("startHostSetup", () => {
  function pendingSetup() {
    let resolveStart!: (id: string) => void;
    let listener: (event: RemoteHostSetupEvent) => void;
    const unsubscribe = vi.fn();
    const api = {
      listSshHosts: vi.fn(async () => []),
      start: vi.fn(
        () =>
          new Promise<string>((resolve) => {
            resolveStart = resolve;
          }),
      ),
      cancel: vi.fn(async () => {}),
      subscribe: vi.fn((receive: (event: RemoteHostSetupEvent) => void) => {
        listener = receive;
        return unsubscribe;
      }),
    } satisfies RemoteHostSetupApi;
    const receive = vi.fn();
    const attempt = startHostSetup(api, "server", undefined, "tailscale", receive, vi.fn());
    return {
      api,
      attempt,
      receive,
      unsubscribe,
      emit: (event: RemoteHostSetupEvent) => listener(event),
      resolve: (id: string) => resolveStart(id),
    };
  }

  it("subscribes before start and replays matching early events in order", async () => {
    const { api, receive, emit, resolve, unsubscribe } = pendingSetup();
    expect(api.subscribe.mock.invocationCallOrder[0]).toBeLessThan(
      api.start.mock.invocationCallOrder[0],
    );

    const step = { setupId: "mine", kind: "step", step: "connect", status: "done" } as const;
    const error = { setupId: "mine", kind: "error", message: "Connection failed" } as const;
    emit(step);
    emit({ ...error, setupId: "other" });
    emit(error);
    expect(receive).not.toHaveBeenCalled();

    resolve("mine");
    await vi.waitFor(() => expect(receive.mock.calls).toEqual([[step], [error]]));
    expect(unsubscribe).toHaveBeenCalledOnce();
    emit(step);
    expect(receive).toHaveBeenCalledTimes(2);
  });

  it("unsubscribes immediately on close and cancels once the setup ID arrives", async () => {
    const { api, attempt, receive, emit, resolve, unsubscribe } = pendingSetup();
    const stopped = attempt.cancel();
    expect(unsubscribe).toHaveBeenCalledOnce();
    expect(api.cancel).not.toHaveBeenCalled();
    emit({ setupId: "mine", kind: "cancelled" });
    resolve("mine");
    await stopped;
    await attempt.cancel();
    expect(api.cancel).toHaveBeenCalledExactlyOnceWith("mine");
    expect(receive).not.toHaveBeenCalled();
  });
});
