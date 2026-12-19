import { cleanup, fireEvent, render, screen, waitFor } from "@testing-library/svelte";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import type { FederatedWorkspaces } from "./FederatedWorkspaces.svelte";
import HostedAgentSettings from "./HostedAgentSettings.svelte";

const { openAgentSettings } = vi.hoisted(() => ({ openAgentSettings: vi.fn() }));
vi.mock("../../hostScope", async (original) => {
  const { onDestroy } = await import("svelte");
  return {
    ...(await original<typeof import("../../hostScope")>()),
    getHostView:
      () =>
      (
        anchor: unknown,
        props: {
          hostId: string;
          onError: (error: Error) => void;
          children: (anchor: unknown) => void;
        },
      ) => {
        let active = true;
        onDestroy(() => {
          active = false;
        });
        props.children(anchor);
        const onError = props.onError;
        void openAgentSettings(props.hostId).catch((e: Error) => {
          if (active) onError(e);
        });
      },
  };
});
vi.mock("../AgentConfigurationSection.svelte", () => ({ default: () => {} }));

beforeEach(() => {
  vi.stubGlobal(
    "ResizeObserver",
    class {
      observe() {}
      unobserve() {}
      disconnect() {}
    },
  );
});
afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
});

it("keeps errors on their host, retries the selected host, and offers a route back to the draft", async () => {
  let rejectFirst!: (error: Error) => void;
  openAgentSettings
    .mockImplementationOnce(
      () =>
        new Promise((_, reject) => {
          rejectFirst = reject;
        }),
    )
    .mockRejectedValueOnce(new Error("Second host offline"))
    .mockResolvedValue(undefined);
  const onReturnToDraft = vi.fn();
  const props = {
    federation: {
      catalogs: ["one", "two"].map((id) => ({ host: { id, name: id }, online: true })),

      agents: { listFor: () => ({ status: "loading" }) },
    } as unknown as FederatedWorkspaces,
    hostId: "one",
    onHostChange: vi.fn(),
    onAddHost: vi.fn(),
    onReturnToDraft,
  };
  const { rerender } = render(HostedAgentSettings, props);
  expect(openAgentSettings).toHaveBeenCalledWith("one");
  expect(screen.getByRole("group", { name: "Agent catalog" })).toBeDisabled();
  await fireEvent.click(screen.getByRole("button", { name: /^Agent settings host: / }));
  await fireEvent.click(screen.getByRole("menuitem", { name: "two" }));
  expect(props.onHostChange).toHaveBeenCalledWith("two");
  await rerender({ ...props, hostId: "two" });
  expect(await screen.findByRole("alert")).toHaveTextContent("Second host offline");
  rejectFirst(new Error("First host offline"));
  await fireEvent.click(screen.getByRole("button", { name: "Retry" }));
  await waitFor(() => expect(screen.queryByRole("alert")).toBeNull());
  expect(screen.getByRole("group", { name: "Agent catalog" })).toBeDisabled();
  expect(openAgentSettings.mock.calls).toEqual([["one"], ["two"], ["two"]]);
  await fireEvent.click(screen.getByRole("button", { name: "Back to draft" }));
  expect(onReturnToDraft).toHaveBeenCalledOnce();
});
