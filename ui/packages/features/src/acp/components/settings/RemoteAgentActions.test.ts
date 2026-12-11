import { fireEvent, render, screen, waitFor } from "@testing-library/svelte";
import { get } from "svelte/store";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { appState } from "../../hostAdapter";
import RemoteAgentActions from "./RemoteAgentActions.svelte";

const { agents, agentServers, terminals } = vi.hoisted(() => ({
  agents: {
    authRequiredForAgent: vi.fn(),
    authMethodsForAgent: vi.fn(),
    getInitializeResponse: vi.fn(),
    isAgentConfigFresh: vi.fn(),
    nonSessionErrorFor: vi.fn(),
    refreshCachedConfig: vi.fn(),
  },
  agentServers: { setPinnedDefaultAgentServer: vi.fn() },
  terminals: { createTab: vi.fn(), deleteTab: vi.fn() },
}));

vi.mock("../../features/AgentRegistryRepository.svelte", () => ({
  getACPAgentRegistryRepo: () => ({ getAgent: () => undefined, load: vi.fn() }),
}));
vi.mock("../../features/SessionRepository.svelte", () => ({
  getACPSessionRepo: () => ({ agents }),
}));
vi.mock("../../features/AgentServersRepository.svelte", () => ({
  getACPAgentServersRepo: () => agentServers,
}));
vi.mock("../../features/AssistantTerminalRepository.svelte", () => ({
  getCurrentAssistantTerminalRepo: () => terminals,
}));
vi.mock("../AssistantTerminalView.svelte", () => ({ default: () => {} }));

const initialState = get(appState);

beforeEach(() => {
  vi.resetAllMocks();
  appState.set({ ...initialState, homeDirectory: "/home/helper" });
  agents.authRequiredForAgent.mockReturnValue(true);
  agents.authMethodsForAgent.mockReturnValue([]);
  terminals.createTab.mockResolvedValue({ id: "private-login" });
});

afterEach(() => appState.set(initialState));

it("opens and verifies a private login using the bound host and configured agent name", async () => {
  agents.authMethodsForAgent.mockReturnValue([
    {
      id: "camber-claude-account",
      name: "Sign in to Claude",
      type: "terminal",
      command: "provider-controlled-command",
    },
  ]);
  agents.refreshCachedConfig.mockImplementation(async () => {
    agents.authRequiredForAgent.mockReturnValue(false);
    agents.isAgentConfigFresh.mockReturnValue(true);
  });
  render(RemoteAgentActions, { agentServer: "claude-acp", disabled: false });

  await fireEvent.click(screen.getByRole("button", { name: "Sign in to Claude" }));
  expect(terminals.createTab).toHaveBeenCalledExactlyOnceWith(
    "/home/helper",
    "claude-acp",
    undefined,
    "agentLogin",
  );

  await fireEvent.click(await screen.findByRole("button", { name: "I'm logged in" }));
  expect(agents.refreshCachedConfig).toHaveBeenCalledExactlyOnceWith("claude-acp", "/home/helper", {
    fresh: true,
  });
  await waitFor(() => expect(terminals.deleteTab).toHaveBeenCalledWith("private-login"));
});

it("offers the host default without launching an unrecognized provider sign-in", async () => {
  agents.authMethodsForAgent.mockReturnValue([
    {
      id: "generic-browser-login",
      name: "Sign in to Claude",
      type: "terminal",
      command: "provider-controlled-command",
    },
  ]);
  render(RemoteAgentActions, { agentServer: "custom-provider", disabled: false });

  expect(screen.getByText(/Complete this provider’s sign-in on the host/)).toBeInTheDocument();
  expect(screen.queryByRole("button", { name: "Sign in to Claude" })).toBeNull();
  await fireEvent.click(screen.getByRole("button", { name: "Make default" }));
  expect(agentServers.setPinnedDefaultAgentServer).toHaveBeenCalledExactlyOnceWith(
    "custom-provider",
  );
  expect(terminals.createTab).not.toHaveBeenCalled();
});

it("acknowledges the composer only after the selected host verifies the completed login", async () => {
  const complete = vi.fn().mockResolvedValue(undefined);
  agents.authMethodsForAgent.mockReturnValue([
    { id: "camber-codex-device", name: "Sign in with device code", type: "terminal" },
  ]);
  render(RemoteAgentActions, { agentServer: "codex-acp", disabled: false, onSignedIn: complete });
  const signIn = await screen.findByRole("button", { name: "Sign in with device code" });
  await waitFor(() => expect(signIn).toBeEnabled());
  await fireEvent.click(signIn);
  expect(terminals.createTab).toHaveBeenCalledExactlyOnceWith(
    "/home/helper",
    "codex-acp",
    undefined,
    "agentLogin",
  );
  const confirm = await screen.findByRole("button", { name: "I'm logged in" });
  await fireEvent.click(confirm);
  expect(complete).not.toHaveBeenCalled();
  expect(terminals.deleteTab).not.toHaveBeenCalled();
  agents.authRequiredForAgent.mockReturnValue(false);
  agents.isAgentConfigFresh.mockReturnValue(true);
  await fireEvent.click(confirm);
  await waitFor(() => expect(complete).toHaveBeenCalledOnce());
  expect(terminals.deleteTab).toHaveBeenCalledExactlyOnceWith("private-login");
});
