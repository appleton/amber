import type { SessionId } from "@agentclientprotocol/sdk";
import type {
  ACPElicitationOutput,
  ACPElicitationParams,
  ConversationPendingApproval,
} from "@camber/helperapi/schemas";
import { find } from "lodash";
import { normalizeAgentServerName } from "../acp/agentServers";
import { ownedApprovalId, type OwnedOverview } from "../acp/owned/overview";
import type { FieldValue } from "./types";

interface PendingElicitation {
  request: ACPElicitationParams;
  /** Local forms in preview and test fixtures resolve a promise. */
  resolve?: (response: ACPElicitationOutput) => void;
  owned?: {
    card: ConversationPendingApproval;
    overview: Pick<OwnedOverview, "respond" | "approvalHidden">;
  };
}
export class ElicitationRepository {
  // Map of elicitationId -> pending elicitation awaiting user response
  private pendingByElicitationId = $state<Map<string, PendingElicitation>>(new Map());

  /**
   * Answers typed into a form that has not been resolved yet, by elicitation
   * id. They live here, not in the form component, for two reasons: the
   * component is remounted by an ordinary conversation switch, and only this
   * class can tell an optimistic removal from an authoritative one. A draft
   * dropped on the optimistic removal below would be gone by the time a failed
   * response restored the card, taking the user's answers with it.
   */
  private draftsByElicitationId = new Map<string, Record<string, FieldValue>>();

  /** Answers already entered for a pending elicitation, if any. */
  draftFor(elicitationId: string): Record<string, FieldValue> | undefined {
    return this.draftsByElicitationId.get(elicitationId);
  }

  rememberAnswer(elicitationId: string, name: string, value: FieldValue): void {
    this.draftsByElicitationId.set(elicitationId, {
      ...this.draftsByElicitationId.get(elicitationId),
      [name]: value,
    });
  }

  /**
   * First pending elicitation shown in a given chat. Entries tagged with a
   * session belong to that chat only; unattributed entries (no sessionId,
   * e.g. local previews) cannot be routed to one chat, so every chat shows them.
   */
  firstPendingForChat(
    sessionId: SessionId | null,
    agentServer: string | null,
  ): ACPElicitationParams | undefined {
    for (const { request, owned } of this.pendingByElicitationId.values()) {
      if (owned?.overview.approvalHidden(request.elicitationId)) continue;
      if (visibleInChat(request, sessionId, agentServer)) return request;
    }
    return undefined;
  }

  hasPendingForChat(sessionId: SessionId | null, agentServer: string | null): boolean {
    return this.firstPendingForChat(sessionId, agentServer) != null;
  }

  register(request: ACPElicitationParams): Promise<ACPElicitationOutput> {
    return new Promise<ACPElicitationOutput>((resolve) => {
      const next = new Map(this.pendingByElicitationId);
      next.set(request.elicitationId, { request, resolve });
      this.pendingByElicitationId = next;
    });
  }

  accept(elicitationId: string, content: Record<string, unknown>) {
    this.resolve(elicitationId, { action: "accept", content });
  }

  decline(elicitationId: string) {
    this.resolve(elicitationId, { action: "decline" });
  }

  /** Declines the elicitations a given chat shows (see firstPendingForChat). */
  declineAllForChat(sessionId: SessionId | null, agentServer: string | null) {
    const replies: Promise<void>[] = [];
    for (const [elicitationId, entry] of this.pendingByElicitationId) {
      if (visibleInChat(entry.request, sessionId, agentServer)) {
        const reply = this.resolve(elicitationId, { action: "decline" });
        if (reply) replies.push(reply);
      }
    }
    if (replies.length) return Promise.all(replies);
  }

  cancel(elicitationId: string) {
    this.resolve(elicitationId, { action: "cancel" });
  }

  isElicitationPending(elicitationId: string): boolean {
    const entry = this.pendingByElicitationId.get(elicitationId);
    return entry !== undefined && !entry.owned?.overview.approvalHidden(elicitationId);
  }

  hasPendingForSession(sessionId: SessionId, agentServer: string): boolean {
    return (
      find(
        Array.from(this.pendingByElicitationId.values()),
        ({ request, owned }) =>
          request.sessionId === sessionId &&
          request.agentServer === agentServer &&
          !owned?.overview.approvalHidden(request.elicitationId),
      ) != null
    );
  }

  reconcileOwnedApprovals(
    pending: readonly ConversationPendingApproval[],
    overview: Pick<OwnedOverview, "respond" | "approvalHidden">,
  ): void {
    const next = new Map<string, PendingElicitation>();
    for (const [id, entry] of this.pendingByElicitationId) {
      if (!entry.owned) next.set(id, entry);
    }
    for (const card of pending) {
      const { approval } = card;
      if (approval.kind !== "elicitation" || approval.elicitation?.mode !== "form") continue;
      const id = ownedApprovalId(card);
      const existing = this.pendingByElicitationId.get(id);
      next.set(
        id,
        existing ?? {
          owned: { card, overview },
          request: {
            ...approval.elicitation,
            elicitationId: id,
            sessionId: approval.sessionId,
            agentServer: normalizeAgentServerName(approval.agentServer),
          },
        },
      );
    }
    for (const [id, entry] of this.pendingByElicitationId) {
      if (entry.owned && !next.has(id)) this.draftsByElicitationId.delete(id);
    }
    if (!sameEntries(this.pendingByElicitationId, next)) {
      this.pendingByElicitationId = next;
    }
  }

  private resolve(elicitationId: string, response: ACPElicitationOutput) {
    const entry = this.pendingByElicitationId.get(elicitationId);
    if (!entry) return;
    if (entry.owned) {
      return entry.owned.overview
        .respond(entry.owned.card, {
          action: response.action,
          ...(response.content ? { content: response.content } : {}),
        })
        .catch(() => console.debug("acp: owned elicitation response failed"));
    }
    this.draftsByElicitationId.delete(elicitationId);
    entry.resolve?.(response);
    const next = new Map(this.pendingByElicitationId);
    next.delete(elicitationId);
    this.pendingByElicitationId = next;
  }
}

function visibleInChat(
  request: ACPElicitationParams,
  sessionId: SessionId | null,
  agentServer: string | null,
): boolean {
  // "" counts as unattributed too: helper-pushed approvals always carry a
  // string sessionId (no omitempty), which is empty when the helper had no
  // active session to attribute the elicitation to.
  if (request.sessionId == null || request.sessionId === "") return true;
  if (request.sessionId !== sessionId) return false;
  return request.agentServer == null || request.agentServer === agentServer;
}

function sameEntries(a: Map<string, PendingElicitation>, b: Map<string, PendingElicitation>) {
  if (a.size !== b.size) return false;
  for (const [id, entry] of a) {
    if (b.get(id) !== entry) return false;
  }
  return true;
}
