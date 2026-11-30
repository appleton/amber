import { render, waitFor } from "@testing-library/svelte";
import { expect, it, vi } from "vitest";
import type { Repositories } from "./Repositories.svelte";
import Harness from "./Repositories.test.svelte";
const legacy = vi.hoisted(() =>
  vi.fn(() => {
    throw new Error("legacy driver constructed");
  }),
);
vi.mock("@camber/features/acp", async (original) => ({
  ...(await original<typeof import("@camber/features/acp")>()),
  setACPContext: legacy,
  ACPConnectionPool: legacy,
}));
it("mounts owned contexts, routes cold overview revisions and retires their listeners", async () => {
  let repo!: Repositories;
  const sender = vi.fn(async (_method: string, args: unknown[]) => {
    if (args[0] === "camber/conversation/overview")
      return { revision: 2, pending: [], summaries: [], agentStates: [] };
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
  const view = render(Harness, {
    props: {
      sender,
      created: (value: Repositories) => {
        repo = value;
      },
    },
  });
  await waitFor(() => expect(repo.overview?.snapshot?.revision).toBe(2));
  repo.ownedEndpoint!.conversationDisconnected();
  repo.ownedEndpoint!.conversationResyncRequired({});
  await waitFor(() =>
    expect(
      sender.mock.calls.filter(([, args]) => args[0] === "camber/conversation/overview"),
    ).toHaveLength(2),
  );
  await view.unmount();
  repo.ownedEndpoint!.conversationOverviewDidChange({ revision: 3 });
  repo.ownedEndpoint!.conversationResyncRequired({});
  await Promise.resolve();
  expect(sender.mock.calls.map(([, args]) => args[0])).toEqual([
    "camber/conversation/overview",
    "camber/conversation/agent/state",
    "camber/conversation/overview",
  ]);
  expect(legacy).not.toHaveBeenCalled();
});
