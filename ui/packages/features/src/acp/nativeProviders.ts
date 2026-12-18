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
