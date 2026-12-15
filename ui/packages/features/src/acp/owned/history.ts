import type { HostScope } from "../hostScope";

/** Resolve a provider history record only when the user opens, restores or deletes it. */
export async function inspectProviderHistory(
  agentServer: string,
  sessionId: string,
  workspace: string,
  cwd: string | undefined,
  open: HostScope["api"]["camberConversationOpen"],
) {
  const conversationId =
    "history:" + encodeURIComponent(agentServer) + ":" + encodeURIComponent(sessionId);
  const result = await open({
    conversationId,
    intent: "inspect",
    agentServer,
    discoveredSessionId: sessionId,
    workspace,
    cwd,
  });
  if (result.binding?.sessionId !== sessionId || result.binding.agentServer !== agentServer)
    throw new Error("Provider history identity changed");
  return { conversationId, binding: result.binding };
}
