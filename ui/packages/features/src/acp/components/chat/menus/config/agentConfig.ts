import type { ACPAgentServers } from "@camber/rpc";
import { DEFAULT_AGENT_SERVER } from "../../../../agentServers";
import type { AcpAgentRegistryRepository } from "../../../../features/AgentRegistryRepository.svelte";
import type { ACPChatSessionScope } from "../../../../features/ChatSessionScope.svelte";
import type { ACPSessionRepository } from "../../../../features/SessionRepository.svelte";
import { agentServerIconUrl } from "../../../../localAgentIcon";
import { nativeProvider } from "../../../../nativeProviders";

export function agentServerOptions(repo: ACPSessionRepository): string[] {
  return repo.agents.agentServerNames;
}

// The early preview used a separate key. Only collapse the selection if the
// helper now resolves that key to a migrated native entry.
function pickerKey(id: string, servers?: ACPAgentServers): string {
  const provider = nativeProvider(id);
  if (!provider || provider.id !== id || !servers || servers[id]) return id;
  const migrated = servers[provider.registryId];
  return migrated?.type === "native" &&
    migrated.command === provider.command &&
    migrated.native_preview_alias
    ? provider.registryId
    : id;
}

export function selectedAgentServer(scope: ACPChatSessionScope, servers?: ACPAgentServers): string {
  return pickerKey(scope.activeAgentServer || DEFAULT_AGENT_SERVER, servers);
}

export function agentName(
  registry: AcpAgentRegistryRepository,
  agentServer: string,
  servers?: ACPAgentServers, fallbackName?:string,
): string {
  const native = nativeProvider(agentServer);
  if (native) {
    // Only two separately configured entries need a qualifier. Never use
    // profile paths, account details or other environment values as labels.
    if (servers?.[native.registryId] && servers[native.id]) {
      const profile = agentServer === native.registryId ? "Original profile" : "Additional profile";
      return `${native.name} · ${profile}`;
    }
    return native.name;
  }
  return registry.getAgent(agentServer)?.name ?? fallbackName ?? agentServer;
}

// Local CLIs share provider artwork with the registry entries. Keep this
// mapping presentation-only so installs and session routing retain their IDs.
export function agentBrand(registry: AcpAgentRegistryRepository, agentServer: string) {
  return registry.getAgent(nativeProvider(agentServer)?.registryId ?? agentServer);
}

export function agentIconUrl(
  registry: AcpAgentRegistryRepository,
  agentServer: string,
): string | undefined {
  return agentServerIconUrl(agentServer, agentBrand(registry, agentServer));
}

// Picker icons carry provider identity; other surfaces (notably the sidebar)
// keep inheriting their surrounding foreground colour.
export function agentPickerIconUrl(
  registry: AcpAgentRegistryRepository,
  agentServer: string,
): string | undefined {
  return agentIconUrl(registry, agentServer);
}

// Matched by both the agent-server key and the registry agent id, so aliased
// server keys pointing at the Claude registry entry still count.
export function isClaudeAgent(registry: AcpAgentRegistryRepository, agentServer: string): boolean {
  return (
    agentServer === "claude-native" ||
    agentServer === "claude-acp" ||
    registry.getAgent(agentServer)?.id === "claude-acp"
  );
}

export function isCodexAgent(registry: AcpAgentRegistryRepository, agentServer: string): boolean {
  return (
    agentServer === "codex-native" ||
    agentServer === "codex-acp" ||
    registry.getAgent(agentServer)?.id === "codex-acp"
  );
}

export function agentPickerIconProps(
  registry: AcpAgentRegistryRepository,
  agentServer: string,
): { class: string } {
  if (isClaudeAgent(registry, agentServer)) {
    return { class: "text-[#d97757]" };
  }

  return { class: "" };
}

// Brand tint as a raw CSS colour, for surfaces that colour the logo through CSS
// custom properties rather than a Tailwind `text-*` class (e.g. the working
// indicator's masked, animated glyph). Mirrors agentPickerIconProps' palette.
export function agentBrandTint(
  registry: AcpAgentRegistryRepository,
  agentServer: string,
): string | undefined {
  if (isClaudeAgent(registry, agentServer)) {
    return "#d97757";
  }
  return undefined;
}

export function shouldResetSessionForAgentSelection(
  scope: ACPChatSessionScope,
  agentServer: string,
  servers?: ACPAgentServers,
): boolean {
  return (
    selectedAgentServer(scope, servers) !== agentServer ||
    pickerKey(scope.sessionAgentServer ?? "", servers) !== agentServer
  );
}
