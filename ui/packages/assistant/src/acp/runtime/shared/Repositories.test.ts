import { render, waitFor } from "@testing-library/svelte";
import { expect, it, vi } from "vitest";
import type { Repositories } from "./Repositories.svelte";
import Harness from "./Repositories.test.svelte";
it("mounts owned contexts, routes cold overview revisions and retires their listeners", async () => {
  let repo!: Repositories;
  let revision = 2;
  const sender = vi.fn(async (_method: string, args: unknown[]) => {
    if (args[0] === "camber/conversation/overview")
      return { revision, pending: [], summaries: [], agentStates: [] };
    if (args[0] === "camber/conversation/agent/state")
      return {
        agentServer: "poolside",
        revision: 1,
        readiness: "idle",
        capabilities: {},
        availableCommands: [],
        options: [],
        modes: null,
        authMethods: [],
      };
    throw new Error("unexpected request " + args[0]);
  });
  const debugReady = vi.fn();
  const view = render(Harness, {
    props: {
      sender,
      onACPDebugReady: debugReady,
      created: (value: Repositories) => {
        repo = value;
      },
    },
  });
  await waitFor(() => expect(repo.overview?.snapshot?.revision).toBe(2));
  expect(debugReady).toHaveBeenCalledExactlyOnceWith(repo.acpConnectionPool.debug);
  repo.ownedEndpoint.conversationDisconnected();
  expect(repo.acpRepo.disconnected).toBe(true);
  repo.ownedEndpoint.conversationResyncRequired({ subscriptionId: "one" });
  expect(repo.acpRepo.disconnected).toBe(true);
  repo.ownedEndpoint.conversationResyncRequired({});
  expect(repo.acpRepo.disconnected).toBe(false);
  await waitFor(() =>
    expect(
      sender.mock.calls.filter(([, args]) => args[0] === "camber/conversation/overview"),
    ).toHaveLength(2),
  );
  revision = 3;
  repo.ownedEndpoint.conversationOverviewDidChange({ revision });
  await waitFor(() => expect(repo.overview.snapshot?.revision).toBe(3));
  await view.unmount();
  repo.ownedEndpoint.conversationOverviewDidChange({ revision: 3 });
  repo.ownedEndpoint.conversationResyncRequired({});
  await Promise.resolve();
  expect(sender.mock.calls.map(([, args]) => args[0])).toEqual([
    "camber/conversation/overview",
    "camber/conversation/agent/state",
    "camber/conversation/overview",
    "camber/conversation/overview",
  ]);
});

it("requires the helper store identity before issuing any request", () => {
  const sender = vi.fn(),
    created = vi.fn();
  expect(() => render(Harness, { props: { sender, created, storeId: "" } })).toThrow(
    "Missing helper conversation store ID",
  );
  expect(sender).not.toHaveBeenCalled();
  expect(created).not.toHaveBeenCalled();
});
