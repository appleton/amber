import { cleanup, fireEvent, render, screen, within } from "@testing-library/svelte";
import { afterEach, describe, expect, it, vi } from "vitest";
import { appState } from "../hostAdapter";
import { nativeProviders } from "../nativeProviders";
import AgentConfigurationSection from "./AgentConfigurationSection.svelte";

const { openExternalURL, recheck, refreshCachedConfig } = vi.hoisted(() => ({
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
    state: { status: "loading" },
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
  getACPAgentUpdateRepo: () => ({ refresh: vi.fn() }),
}));
vi.mock("../features/ConversationRepository.svelte", () => ({
  getACPConversationRepo: () => ({}),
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
    agents: { refreshCachedConfig, authRequiredForAgent: () => true },
  }),
}));

afterEach(() => {
  cleanup();
  vi.clearAllMocks();
});

describe("Local agents", () => {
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
