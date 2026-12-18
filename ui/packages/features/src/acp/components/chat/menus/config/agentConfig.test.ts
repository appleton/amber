import { describe, expect, it } from "vitest";
import type { AcpAgentRegistryRepository } from "../../../../features/AgentRegistryRepository.svelte";
import type { ACPChatSessionScope } from "../../../../features/ChatSessionScope.svelte";
import type { ACPSessionRepository } from "../../../../features/SessionRepository.svelte";
import {
  agentIconUrl,
  agentName,
  agentPickerIconProps,
  agentPickerIconUrl,
  agentServerOptions,
  isClaudeAgent,
  isCodexAgent,
  selectedAgentServer,
  shouldResetSessionForAgentSelection,
} from "./agentConfig";

function repo(overrides: Record<string, any> = {}): ACPSessionRepository {
  return {
    agents: {
      agentServerNames: ["poolside", "codex"],
    },
    sessionAgentServer: "poolside",
    ...overrides,
  } as unknown as ACPSessionRepository;
}

function scope(overrides: Partial<ACPChatSessionScope> = {}): ACPChatSessionScope {
  return {
    activeAgentServer: "poolside",
    sessionAgentServer: "poolside",
    ...overrides,
  } as ACPChatSessionScope;
}

function registry(
  agents: Record<string, { id?: string; name: string; icon?: string } | string>,
): AcpAgentRegistryRepository {
  return {
    getAgent: (id: string) => {
      const agent = agents[id];
      return typeof agent === "string" ? { name: agent } : agent;
    },
  } as AcpAgentRegistryRepository;
}

describe("agent config menu helpers", () => {
  it("does not offer a handoff to the same migrated profile from a preview chat", () => {
    const current = scope({
      activeAgentServer: "codex-native",
      sessionAgentServer: "codex-native",
    });
    const migrated = {
      "codex-acp": { type: "native", command: "codex", native_preview_alias: true },
    } as const;
    const other = { "codex-acp": { type: "native", command: "codex" } } as const;
    expect(selectedAgentServer(current, other)).toBe("codex-native");
    expect(shouldResetSessionForAgentSelection(current, "codex-acp", other)).toBe(true);
    expect(selectedAgentServer(current, migrated)).toBe("codex-acp");
    expect(shouldResetSessionForAgentSelection(current, "codex-acp", migrated)).toBe(false);
    expect(shouldResetSessionForAgentSelection(current, "claude-acp", migrated)).toBe(true);
    expect(
      selectedAgentServer(current, {
        ...migrated,
        "codex-native": { type: "native", command: "codex" },
      }),
    ).toBe("codex-native");
  });

  it.each([
    ["codex", "Codex"],
    ["claude", "Claude Code"],
  ])("distinguishes separate %s profiles only when both are available", (provider, label) => {
    const agents = registry({});
    const original = provider + "-acp";
    const preview = provider + "-native";
    const config = { type: "native", command: provider } as const;
    const servers = {
      [original]: config,
      [preview]: { ...config, env: { HOME: "/private/profile" } },
    };
    expect(agentName(agents, original, servers)).toBe(label + " · Original profile");
    expect(agentName(agents, preview, servers)).toBe(label + " · Additional profile");
    expect(agentName(agents, original, { [original]: config })).toBe(label);
    expect(agentName(agents, preview, { [preview]: config })).toBe(label);
  });

  it("shows the provider names without suffixes even when the registry is offline", () => {
    const agents = registry({});
    expect(agentName(agents, "claude-acp")).toBe("Claude Code");
    expect(agentName(agents, "codex-acp")).toBe("Codex");
    expect(agentName(agents, "codex-native")).toBe("Codex");
    expect(agentName(agents, "claude-native")).toBe("Claude Code");
    expect(isClaudeAgent(agents, "claude-native")).toBe(true);
    expect(isCodexAgent(agents, "codex-native")).toBe(true);
    expect(isClaudeAgent(agents, "codex-native")).toBe(false);
  });

  it.each(["claude", "codex"])(
    "uses the same %s branding across native and ACP surfaces",
    (provider) => {
      const legacy = provider + "-acp";
      const native = provider + "-native";
      const icon = "https://example.com/" + provider + ".svg";
      const agents = registry({ [legacy]: { id: legacy, name: provider, icon } });
      expect(agentIconUrl(agents, native)).toBe(icon);
      expect(agentPickerIconUrl(agents, native)).toBe(icon);
      expect(agentPickerIconProps(agents, native)).toEqual(agentPickerIconProps(agents, legacy));
    },
  );

  it("offers no agent options when no agent servers are configured", () => {
    expect(agentServerOptions(repo({ agents: { agentServerNames: [] } }))).toEqual([]);
    expect(selectedAgentServer(scope({ activeAgentServer: "" }))).toBe("poolside");
  });

  it("uses Amber and registry display names for agent labels", () => {
    const agents = registry({ poolside: "Poolside", codex: "Codex CLI" });

    expect(agentName(agents, "poolside")).toBe("Poolside");
    expect(agentName(agents, "codex")).toBe("Codex CLI");
    expect(agentName(agents, "unknown")).toBe("unknown");
  });

  it("returns picker-only brand colours for Amber and Anthropic agent icons", () => {
    const agents = registry({
      aliasedClaude: { id: "claude-acp", name: "Claude Agent" },
      codex: { id: "codex-acp", name: "Codex" },
    });

    expect(agentPickerIconProps(agents, "poolside")).toEqual({ class: "" });
    expect(agentPickerIconProps(agents, "claude-acp")).toEqual({ class: "text-[#d97757]" });
    expect(agentPickerIconProps(agents, "aliasedClaude")).toEqual({
      class: "text-[#d97757]",
    });
    expect(agentPickerIconProps(agents, "codex")).toEqual({ class: "" });
    expect(agentPickerIconUrl(agents, "codex")).toBe(agentIconUrl(agents, "codex"));
  });

  it("identifies Claude by server key or registry agent id", () => {
    const agents = registry({
      aliasedClaude: { id: "claude-acp", name: "Claude Agent" },
      codex: { id: "codex-acp", name: "Codex" },
    });

    expect(isClaudeAgent(agents, "claude-acp")).toBe(true);
    expect(isClaudeAgent(agents, "aliasedClaude")).toBe(true);
    expect(isClaudeAgent(agents, "codex")).toBe(false);
    expect(isClaudeAgent(agents, "unknown")).toBe(false);
  });

  it("identifies Codex by server key or registry agent id", () => {
    const agents = registry({
      aliasedCodex: { id: "codex-acp", name: "Codex Agent" },
      claude: { id: "claude-acp", name: "Claude" },
    });

    expect(isCodexAgent(agents, "codex-acp")).toBe(true);
    expect(isCodexAgent(agents, "aliasedCodex")).toBe(true);
    expect(isCodexAgent(agents, "claude")).toBe(false);
    expect(isCodexAgent(agents, "unknown")).toBe(false);
  });

  it("resets the current draft when switching away from the selected session agent", () => {
    expect(shouldResetSessionForAgentSelection(scope(), "poolside")).toBe(false);
    expect(shouldResetSessionForAgentSelection(scope(), "codex")).toBe(true);
    expect(
      shouldResetSessionForAgentSelection(scope({ activeAgentServer: "codex" }), "codex"),
    ).toBe(true);
  });
});
