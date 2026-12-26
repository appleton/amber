import { fireEvent, render, screen, waitFor } from "@testing-library/svelte";
import { get } from "svelte/store";
import { afterEach, expect, it, vi } from "vitest";
import { appState } from "../hostAdapter";
import AgentConfigurationSection from "./AgentConfigurationSection.svelte";

const { call, openLocalConfig, refresh } = vi.hoisted(() => ({
  call: vi.fn(async () => ({})),
  openLocalConfig: vi.fn(),
  refresh: vi.fn(async () => {}),
}));

vi.mock("../hostScope", async (original) => {
  const actual = await original<typeof import("../hostScope")>();
  return {
    ...actual,
    getHostScope: () => ({
      ...actual.getHostScope(),
      hostId: "remote",
      api: { camberAcpNavCheckAgentRuntimes: async () => ({ npx: { available: true } }) },
      rpc: { jsonrpc: call },
    }),
  };
});
vi.mock("../assistantConfig", () => ({
  ASSISTANT_CONFIG_DISPLAY_PATH: "assistant.json",
  openAssistantConfigFile: openLocalConfig,
}));
vi.mock("../features/AgentRegistryRepository.svelte", () => ({
  getACPAgentRegistryRepo: () => ({
    agents: [],
    state: { status: "success", value: [] },
    getAgent: () => undefined,
    load: async () => {},
  }),
}));
vi.mock("../features/AgentUpdateRepository.svelte", async (original) => ({
  ...(await original<typeof import("../features/AgentUpdateRepository.svelte")>()),
  getACPAgentUpdateRepo: () => ({ refresh: vi.fn(), busyAgentServer: null, error: null }),
}));
vi.mock("../features/AgentServersRepository.svelte", () => ({
  getACPAgentServersRepo: () => ({ refresh }),
}));
vi.mock("../features/SessionRepository.svelte", () => ({
  getACPSessionRepo: () => ({
    agents: {
      installedVersionFor: () => null,
      loadCachedConfigFromStore: async () => {},
      readOwnedAgentState: async () => {},
    },
  }),
}));
vi.mock("../features/ConversationRepository.svelte", () => ({
  getACPConversationRepo: () => ({}),
}));

const initial = get(appState);
afterEach(() => {
  appState.set(initial);
  vi.clearAllMocks();
});

it("creates and edits a custom agent on the selected helper without displaying stored launch details", async () => {
  appState.set({
    ...initial,
    userSettings: {
      ...initial.userSettings,
      acpAgentServers: {
        custom: { type: "custom", command: "private-command", args: ["private-token"] },
      },
    },
  });
  render(AgentConfigurationSection, { remoteAgentSettings: true });
  expect(screen.queryByText("private-command")).toBeNull();
  expect(screen.queryByText("Amber Local")).toBeNull();

  await fireEvent.click(screen.getByRole("button", { name: "Edit..." }));
  await fireEvent.input(screen.getByLabelText("Command"), { target: { value: "/opt/new-acp" } });
  await fireEvent.click(screen.getByRole("button", { name: "Save agent" }));
  await waitFor(() =>
    expect(call).toHaveBeenCalledExactlyOnceWith("camber/app/saveCustomAgentServer", {
      agentServer: "custom",
      create: false,
      command: "/opt/new-acp",
    }),
  );

  await fireEvent.click(screen.getByRole("button", { name: "Add..." }));
  await fireEvent.input(screen.getByLabelText("Agent ID"), { target: { value: "new-agent" } });
  await fireEvent.input(screen.getByLabelText("Command"), { target: { value: "new-acp" } });
  await fireEvent.input(screen.getByLabelText("Arguments (one per line)"), {
    target: { value: "--stdio\n--quiet" },
  });
  await fireEvent.click(screen.getByRole("button", { name: "Save agent" }));
  await waitFor(() =>
    expect(call).toHaveBeenLastCalledWith("camber/app/saveCustomAgentServer", {
      agentServer: "new-agent",
      create: true,
      command: "new-acp",
      args: ["--stdio", "--quiet"],
    }),
  );
  expect(openLocalConfig).not.toHaveBeenCalled();
});
