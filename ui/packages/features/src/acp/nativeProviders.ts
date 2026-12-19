import type { ACPAgentServers } from "@camber/rpc";

export const nativeProviders = [
  {
    id: "claude-native",
    command: "claude",
    registryId: "claude-acp",
    name: "Claude Code",
    guide: "https://code.claude.com/docs/en/setup",
  },
  {
    id: "codex-native",
    command: "codex",
    registryId: "codex-acp",
    name: "Codex",
    guide: "https://developers.openai.com/codex/cli/",
  },
] as const;

export function nativeProvider(id: string) {
  return nativeProviders.find((provider) => provider.id === id || provider.registryId === id);
}

// The early preview used a separate key. Only resolve the profile if the
// helper now resolves that key to a migrated native entry.
export function agentConfigKey(id: string, servers?: ACPAgentServers): string {
  const provider = nativeProvider(id);
  if (!provider || provider.id !== id || !servers || servers[id]) return id;
  const migrated = servers[provider.registryId];
  return migrated?.type === "native" &&
    migrated.command === provider.command &&
    migrated.native_preview_alias
    ? provider.registryId
    : id;
}
