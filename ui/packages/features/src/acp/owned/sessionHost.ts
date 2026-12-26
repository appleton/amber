import type { ContentBlock } from "@agentclientprotocol/sdk";
import { get } from "svelte/store";
import { withClaudeSessionFeatures } from "../claudePromptSuggestions";
import { hostContextBlock } from "../features/session/hostContext";
import type { PublicAgentRepository, PublicSession } from "../features/session/public";
import type { AppState } from "../hostAdapter";
import type { HostScope } from "../hostScope";
import {
  ACP_IDE_WORKSPACE_PATH,
  acpSessionWorkspacePath,
  acpWorkingDirectories,
  acpWorkspaceFolders,
} from "../workspaceScope";

export function draftScope(state: AppState, cwd: string, isChat: boolean) {
  const folders = acpWorkspaceFolders(state, cwd);
  return {
    workspace: isChat ? undefined : acpSessionWorkspacePath(state, folders, cwd, isChat),
    workingDirectories: acpWorkingDirectories(folders, cwd),
  };
}
export async function firstPrompt(
  { api, appState }: Pick<HostScope, "api" | "appState">,
  agents: PublicAgentRepository,
  isClaudeAgent: ((agent: string) => boolean) | undefined,
  s: PublicSession,
  content: ContentBlock[],
  meta?: Record<string, unknown>,
) {
  const state = get(appState);
  let context;
  if (agents.promptCapabilitiesFor(s.agentServer)?.embeddedContext) {
    const project = draftScope(state, s.cwd, s.isChat).workspace;
    const settings =
      state.environment.assistantHost === "desktop" && project && project !== ACP_IDE_WORKSPACE_PATH
        ? await api.camberAcpNavGetProjectSettings({ path: project }).catch(() => undefined)
        : undefined;
    context = hostContextBlock({
      assistantVersion: state.environment.assistantVersion,
      userPrompt: settings?.settings.userPrompt,
    });
  }
  const claude =
    isClaudeAgent?.(s.agentServer) ??
    (s.agentServer === "claude-acp" || s.agentServer === "claude-native");
  const slash =
    claude &&
    content.length === 1 &&
    content[0]?.type === "text" &&
    /^\/[A-Za-z0-9][A-Za-z0-9:_-]*(?:\s|$)/.test(content[0].text);
  const options = withClaudeSessionFeatures(s.agentServer, meta, claude)?.claudeCode;
  // The v2 metadata schema accepts only the Claude presentation switches.
  // Provider routing and caller identity are supplied by the helper.
  const code =
    typeof options === "object" && options !== null ? (options as Record<string, unknown>) : null;
  const flags = code?.options as { promptSuggestions?: boolean } | undefined;
  const types = Array.isArray(code?.emitRawSDKMessages)
    ? code.emitRawSDKMessages
        .filter(
          (msg): msg is { type: "prompt_suggestion" | "active_goal" } =>
            typeof msg === "object" &&
            msg !== null &&
            "type" in msg &&
            (msg.type === "prompt_suggestion" || msg.type === "active_goal"),
        )
        .map(({ type }) => ({ type }))
    : undefined;
  const newSessionMeta = code
    ? {
        ...(slash && context ? { useHostContext: true } : {}),
        claudeCode: {
          ...(typeof flags?.promptSuggestions === "boolean"
            ? { options: { promptSuggestions: flags.promptSuggestions } }
            : {}),
          ...(types ? { emitRawSDKMessages: types } : {}),
        },
      }
    : undefined;
  return { content: context && !slash ? [...content, context] : content, newSessionMeta };
}
