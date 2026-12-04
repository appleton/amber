import type { ContentBlock, RequestPermissionRequest } from "@agentclientprotocol/sdk";
import { normalizeAgentServerName } from "../agentServers";
import type { ACPDumpEntry } from "../debugDump";
import { withoutHostContextBlocks } from "../features/session/hostContext";
import type { ACPPendingPermissionRequest } from "../features/session/types";
import { newConversationID } from "../navTypes";
import { applySessionInfoUpdate, buildSessionInfo } from "../sessionInfo";
import { entrySessionId } from "../trajectory";
import { TurnMaterializer } from "../TurnMaterializer";
import type { TranscriptNotification } from "../types";

/**
 * Build a local preview with its own conversation ID. The original session ID
 * identifies frames in the dump.
 */
export function materializeLocalDebugDump(entries: ACPDumpEntry[], agentServer: string) {
  agentServer = normalizeAgentServerName(agentServer);
  const conversationId = newConversationID();
  let sessionId = "loaded-session";
  for (const entry of entries) {
    const id = entry && typeof entry === "object" ? entrySessionId(entry) : null;
    if (!id) continue;
    sessionId = id;
    break;
  }
  const materializer = new TurnMaterializer("complete", agentServer);
  let sessionInfo = buildSessionInfo(sessionId, "/", "native_session");
  const pending = new Map<unknown, ACPPendingPermissionRequest>();

  // The preview must own its contents, including nested tool data and cards.
  for (const [index, entry] of structuredClone(entries).entries()) {
    if (!entry || typeof entry !== "object") continue;
    const entrySession = entrySessionId(entry);
    if (entrySession !== null && entrySession !== sessionId) continue;
    if (entry._direction === "incoming" && entry.method === "session/update") {
      const update = (entry.params as TranscriptNotification | undefined)?.update;
      if (!update || typeof update.sessionUpdate !== "string") continue;
      if (update.sessionUpdate === "session_info_update") {
        sessionInfo = applySessionInfoUpdate(sessionInfo, sessionId, update);
      }
      if (update.sessionUpdate !== "current_mode_update" || materializer.events.length > 0) {
        materializer.apply(update);
      }
    } else if (entry._direction === "outgoing" && entry.method === "session/prompt") {
      const prompt = (entry.params as { prompt?: ContentBlock[] } | undefined)?.prompt;
      if (!Array.isArray(prompt)) continue;
      materializer.resetContinuation();
      for (const content of withoutHostContextBlocks(prompt)) {
        materializer.apply({ sessionUpdate: "user_message_chunk", content });
      }
    } else if (entry.method === "session/request_permission") {
      if (entry._direction === "incoming" && entry._type === "request") {
        const params = entry.params as RequestPermissionRequest | undefined;
        if (!params?.toolCall || !Array.isArray(params.options)) continue;
        pending.set(entry.id ?? index, {
          id: `dump:${index}`,
          agentServer,
          sessionId,
          toolCall: params.toolCall,
          options: params.options,
        });
      } else if (entry._direction === "outgoing" && entry._type === "response") {
        if (entry.id == null) pending.clear();
        else pending.delete(entry.id);
      }
    }
  }

  materializer.completeOpenToolCalls();
  return {
    agentServer,
    conversationId,
    sessionId,
    sessionInfo: { ...sessionInfo, conversationId, readOnly: true },
    events: materializer.events.slice(),
    turns: materializer.turns.slice(),
    plan: materializer.plan,
    pendingPermissionRequests: [...pending.values()],
  };
}
