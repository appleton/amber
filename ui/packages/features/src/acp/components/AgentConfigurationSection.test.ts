import { cleanup, fireEvent, render, screen, within } from "@testing-library/svelte";
import { afterEach, describe, expect, it, vi } from "vitest";
import { appState } from "../hostAdapter";
import { nativeProviders } from "../nativeProviders";
import AgentConfigurationSection from "./AgentConfigurationSection.svelte";

const {
  openExternalURL,
  recheck,
  refreshCachedConfig,
  applyNative,
  nativeOffers,
  removeAgent,
  archiveAgent,
} = vi.hoisted(() => ({
  removeAgent: vi.fn(),
  archiveAgent: vi.fn((_name, remove) => remove()),
  applyNative: vi.fn(),
  nativeOffers: [] as { provider: string; action: string; agentServer: string }[],
  openExternalURL: vi.fn(),
  recheck: vi.fn(),
  refreshCachedConfig: vi.fn(),
}));

vi.mock("../hostRpc", () => ({ rpc: { openExternalURL } }));
vi.mock("@camber/helperapi", () => ({
  camberAcpNavCheckAgentRuntimes: async () => ({ npx: { available: true } }),
}));
vi.mock("../features/AgentRegistryRepository.svelte", () => ({
  getACPAgentRegistryRepo: () => ({
    state: { status: "success" },
    agents: ["claude-acp", "codex-acp"].map((id) => ({
      id,
      name: "Old adapter",
      version: "1",
      distribution: { npx: { package: id } },
    })),
    load: vi.fn(),
    getAgent: vi.fn(),
  }),
}));
vi.mock("../features/AgentUpdateRepository.svelte", () => ({
  getACPAgentUpdateRepo: () => ({
    nativeOffers,
    applyNative,
    checkNativeProviders: vi.fn(),
    refresh: vi.fn(),
    updateFor: vi.fn(),
    hasUpdate: vi.fn(),
    progressFor: vi.fn(),
  }),
}));
vi.mock("../features/ConversationRepository.svelte", () => ({
  getACPConversationRepo: () => ({ archiveAgentServer: archiveAgent }),
}));
vi.mock("../features/AgentServersRepository.svelte", () => ({
  getACPAgentServersRepo: () => ({
    state: { status: "success" },
    refresh: vi.fn(),
    handleDidChange: recheck,
  }),
}));
vi.mock("../features/SessionRepository.svelte", () => ({
  getACPSessionRepo: () => ({
    agents: {
      loadCachedConfigFromStore: vi.fn(async () => {}),
      removeAgentServer: removeAgent,
      installedVersionFor: vi.fn(),
      refreshCachedConfig,
      authRequiredForAgent: () => true,
    },
  }),
}));

afterEach(() => {
  cleanup();
  nativeOffers.length = 0;
  appState.update((state) => ({
    ...state,
    environment: { ...state.environment, nativeProvidersEnabled: undefined, assistantHost: "" },
  }));
  vi.clearAllMocks();
});

describe("Local agents", () => {
  it("restores both registry installs and the original file in rollback mode", () => {
    appState.update((state) => ({
      ...state,
      environment: {
        ...state.environment,
        assistantHost: "desktop",
        nativeProvidersEnabled: false,
      },
      userSettings: { ...state.userSettings, acpAgentServers: {} },
    }));
    render(AgentConfigurationSection);
    expect(screen.queryByText("Local agents")).toBeNull();
    expect(screen.queryByText("Setup guide")).toBeNull();
    expect(screen.getByText("Most popular")).toBeVisible();
    expect(screen.getAllByText("Old adapter")).toHaveLength(2);
    expect(screen.getAllByRole("button", { name: "Install" })).toHaveLength(2);
    expect(screen.getAllByText("assistant.json").length).toBeGreaterThan(0);
    expect(screen.queryByText("assistant-v2.json")).toBeNull();
  });

  it("shows upgraded provider keys only as local agents", () => {
    appState.update((state) => ({
      ...state,
      userSettings: {
        ...state.userSettings,
        acpAgentServers: {
          "claude-acp": { type: "native", command: "claude" },
          "codex-acp": { type: "native", command: "codex" },
        },
      },
    }));
    render(AgentConfigurationSection);
    expect(screen.getAllByText("Sign in from a new chat.")).toHaveLength(2);
    expect(screen.queryByText("Old adapter")).toBeNull();
    expect(screen.queryByText("Existing ACP adapters")).toBeNull();
    expect(screen.queryByText("claude-acp")).toBeNull();
    expect(screen.queryByText("codex-acp")).toBeNull();
  });
  it.each(nativeProviders)("installs $name explicitly and reloads the picker", async (provider) => {
    appState.update((s) => ({ ...s, userSettings: { ...s.userSettings, acpAgentServers: {} } }));
    const offer = { provider: provider.command, action: "install", agentServer: provider.id };
    nativeOffers.push(offer);
    render(AgentConfigurationSection);
    const card = within(screen.getByRole("heading", { name: provider.name }).closest("article")!);
    expect(applyNative).not.toHaveBeenCalled();
    await fireEvent.click(card.getByRole("button", { name: "Install" }));
    expect(applyNative).toHaveBeenCalledExactlyOnceWith(offer);
    expect(recheck).toHaveBeenCalledOnce();
  });

  it.each(nativeProviders)(
    "only offers the $name guide when its CLI is missing",
    async (provider) => {
      appState.update((state) => ({
        ...state,
        userSettings: { ...state.userSettings, acpAgentServers: {} },
      }));
      const view = render(AgentConfigurationSection);
      const card = within(screen.getByRole("heading", { name: provider.name }).closest("article")!);
      expect(card.queryByRole("button", { name: "Enable" })).toBeNull();
      await fireEvent.click(card.getByRole("button", { name: "Setup guide" }));
      expect(openExternalURL).toHaveBeenCalledWith(provider.guide);
      await fireEvent(window, new Event("focus"));
      expect(recheck).toHaveBeenCalledOnce();

      appState.update((state) => ({
        ...state,
        userSettings: {
          ...state.userSettings,
          acpAgentServers: { [provider.id]: { type: "native", command: provider.command } },
        },
      }));
      expect(await card.findByText("Sign in from a new chat.")).toBeInTheDocument();
      expect(card.queryByRole("button")).toBeNull();
      view.unmount();
      await fireEvent(window, new Event("focus"));
      expect(recheck).toHaveBeenCalledOnce();
    },
  );
});

it("keeps disable rejection in the confirmation and allows retry", async () => {
  appState.update((state) => ({
    ...state,
    environment: {
      ...state.environment,
      nativeProvidersEnabled: false,
      capabilities: { ...state.environment.capabilities, nativeConfirmDialog: false },
    },
    userSettings: { ...state.userSettings, acpAgentServers: { "codex-acp": { command: "codex" } } },
  }));
  removeAgent.mockRejectedValueOnce({
    code: -32040,
    message: "Stop the active conversation or wait for it to finish, then retry.",
  });
  render(AgentConfigurationSection);
  await fireEvent.click(screen.getByRole("button", { name: "Disable" }));
  const dialog = screen.getByRole("dialog");
  await fireEvent.click(within(dialog).getByRole("button", { name: "Disable" }));
  expect(await within(dialog).findByText(/Stop the active conversation.*then retry/)).toBeVisible();
  expect(within(dialog).getByRole("button", { name: "Disable" })).toBeEnabled();
  removeAgent.mockResolvedValueOnce({ state: { agentServers: {} } });
  await fireEvent.click(within(dialog).getByRole("button", { name: "Disable" }));
  expect(removeAgent).toHaveBeenCalledTimes(2);
});

it("only removes when the definition disappears while disable confirmation is open", async () => {
  appState.update((state) => ({
    ...state,
    environment: {
      ...state.environment,
      nativeProvidersEnabled: false,
      capabilities: { ...state.environment.capabilities, nativeConfirmDialog: false },
    },
    userSettings: { ...state.userSettings, acpAgentServers: { "codex-acp": { command: "codex" } } },
  }));
  render(AgentConfigurationSection);
  await fireEvent.click(screen.getByRole("button", { name: "Disable" }));
  appState.update((state) => ({
    ...state,
    userSettings: { ...state.userSettings, acpAgentServers: {} },
  }));
  removeAgent.mockRejectedValueOnce({ message: "Agent is no longer configured" });
  await fireEvent.click(
    within(screen.getByRole("dialog")).getByRole("button", { name: "Disable" }),
  );
  expect(await screen.findByText("Agent is no longer configured")).toBeVisible();
  expect(removeAgent).toHaveBeenCalledExactlyOnceWith("codex-acp");
  expect(refreshCachedConfig).not.toHaveBeenCalled();
});
