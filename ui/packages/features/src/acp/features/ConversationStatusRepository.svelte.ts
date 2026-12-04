import type { SessionId } from "@agentclientprotocol/sdk";
import type {
  ConversationBinding,
  ConversationOverviewResult,
  ConversationPendingApproval,
} from "@camber/helperapi/schemas";
import { createContext } from "svelte";
import { SvelteMap } from "svelte/reactivity";
import { DEFAULT_AGENT_SERVER, normalizeAgentServerName } from "../agentServers";
import { ownedApprovalId, type OwnedOverview } from "../owned/overview";
import type {
  NotificationRepository,
  NotificationShowParams,
  OwnedAttention,
} from "./NotificationRepository.svelte";
import type { ACPConversationLiveStatus } from "./session";

export type ACPConversationStatusRepository = Readonly<ACPConversationStatusRepositoryWriter>;

import { collectSubAgentDescendants } from "../conversationDescendants";

export interface DescendantCandidate {
  id: string;
  parentId?: string | null;
  workspacePath?: string | null;
  cwd?: string | null;
  sessionId: string | null;
  agentServer: string;
  liveStatus?: ACPConversationLiveStatus;
}

const emptyConversationStatus: ACPConversationLiveStatus = {
  working: false,
  waitingForUser: false,
  unread: false,
};

type OwnedStatus = {
  conversationId: string;
  unreadThrough: number;
  status: ACPConversationLiveStatus;
};

export class ACPConversationStatusRepositoryWriter {
  private ownedStatuses = $state.raw(new Map<string, OwnedStatus>());
  // Reading on a phone can acknowledge the shared summary before the desktop
  // that sent the turn has displayed its completion.
  private localCompletions = new SvelteMap<string, { legId: string; seq: number }>();
  private ownedWorkingAgents = $state.raw(new Set<string>());
  private readInFlight = new Map<string, number>();

  constructor(
    private notifications?: NotificationRepository,
    private owned?: Pick<OwnedOverview, "markRead" | "refresh">,
  ) {}

  syncOwnedOverview(snapshot: ConversationOverviewResult, live: boolean): void {
    const pending = new Map<string, ConversationPendingApproval>();
    for (const card of snapshot.pending) {
      if (!pending.has(card.conversationId)) pending.set(card.conversationId, card);
    }
    const statuses = new Map<string, OwnedStatus>();
    const workingAgents = new Set<string>();
    const attention: OwnedAttention[] = [];
    for (const summary of snapshot.summaries) {
      const card = pending.get(summary.conversationId);
      const agentServer = normalizeAgentServerName(summary.agentServer);
      const working = summary.liveStatus === "running" || summary.liveStatus === "cancelling";
      if (working) workingAgents.add(agentServer);
      const sessionId = summary.binding?.sessionId || card?.approval.sessionId;
      if (!sessionId) continue;
      const key = sessionKey(sessionId, agentServer);
      const local = this.localCompletions.get(key);
      if (local && (summary.readOnly || local.legId !== summary.binding?.legId))
        this.localCompletions.delete(key);
      const completed = this.localCompletions.get(key);
      const status: ACPConversationLiveStatus = {
        working,
        waitingForUser: card !== undefined,
        unread: summary.unreadThrough > 0,
      };
      statuses.set(key, {
        conversationId: summary.conversationId,
        unreadThrough: summary.unreadThrough,
        status: sameStatus(this.ownedStatuses.get(key)?.status, status)
          ? this.ownedStatuses.get(key)!.status
          : status,
      });
      if (card) {
        attention.push({
          type: card.approval.kind === "permission" ? "approval" : "elicitation",
          generation: ownedApprovalId(card),
          sessionId,
          agentServer,
          toolCall: card.approval.permission?.toolCall as NotificationShowParams["toolCall"],
        });
      } else if (completed) {
        // Like legacy markUnread, only a turn this surface submitted alerts
        // here. CLI, phone and other-window turns still mark the shared row
        // unread, which drives the sidebar and Dock badge.
        attention.push({
          type: "turn_completed",
          generation: JSON.stringify([summary.conversationId, completed.seq]),
          sessionId,
          agentServer,
        });
      }
    }
    for (const key of this.localCompletions.keys()) {
      if (!statuses.has(key)) this.localCompletions.delete(key);
    }
    this.ownedStatuses = statuses;
    this.ownedWorkingAgents = workingAgents;
    this.notifications?.syncOwnedAttention(attention, live);
  }

  getConversationStatus(
    sessionId: SessionId,
    agentServer = DEFAULT_AGENT_SERVER,
  ): ACPConversationLiveStatus {
    const key = sessionKey(sessionId, agentServer);
    const shared = this.ownedStatuses.get(key)?.status ?? emptyConversationStatus;
    return this.localCompletions.has(key) && !shared.unread ? { ...shared, unread: true } : shared;
  }
  get hasWorkingConversation() {
    return this.ownedWorkingAgents.size > 0;
  }
  hasWorkingConversationForAgent(agentServer: string) {
    return this.ownedWorkingAgents.has(normalizeAgentServerName(agentServer));
  }

  markOwnedLocalCompletion(binding: ConversationBinding, seq: number): void {
    const key = sessionKey(binding.sessionId, normalizeAgentServerName(binding.agentServer));
    this.localCompletions.set(key, { legId: binding.legId, seq });
    this.refreshOwnedStatus();
  }

  clearUnread(sessionId: SessionId, agentServer: string): void {
    const key = sessionKey(sessionId, agentServer);
    const hadLocal = this.localCompletions.delete(key);
    const status = this.ownedStatuses.get(key);
    if (status?.status.unread) this.acknowledgeRead(status);
    else if (hadLocal) this.refreshOwnedStatus();
  }

  /**
   * Clears the turn-completed unread state (and its notification) of every
   * descendant of `conversationId` that renders as its sub-agent (same sidebar
   * group; see collectSubAgentDescendants), found by walking `parentId` over
   * `conversations`. Descendants in another project, worktree or Chats keep
   * their unread, as do ones waiting for the user. One-shot:
   * call it when the parent becomes viewed; later completions mark unread as usual.
   */
  clearDescendantUnread(
    conversationId: string,
    conversations: readonly DescendantCandidate[],
  ): void {
    for (const child of collectSubAgentDescendants(conversations, conversationId)) {
      if (!child.sessionId) continue;
      const agentServer = normalizeAgentServerName(child.agentServer);
      const status = this.getConversationStatus(child.sessionId as SessionId, agentServer);
      if (status.unread && !status.waitingForUser && !child.liveStatus?.waitingForUser) {
        this.clearUnread(child.sessionId as SessionId, agentServer);
      }
    }
  }

  publicAPI(): ACPConversationStatusRepository {
    return this as ACPConversationStatusRepository;
  }

  private refreshOwnedStatus(): void {
    void this.owned
      ?.refresh()
      .catch((error) => console.debug("acp: owned status refresh failed", error));
  }

  private acknowledgeRead({ conversationId, unreadThrough }: OwnedStatus): void {
    if (!this.owned || (this.readInFlight.get(conversationId) ?? 0) >= unreadThrough) return;
    this.readInFlight.set(conversationId, unreadThrough);
    void this.owned
      .markRead(conversationId, unreadThrough)
      .then(() => this.owned?.refresh())
      .catch((error) => console.debug("acp: mark read failed", error))
      .finally(() => {
        if (this.readInFlight.get(conversationId) === unreadThrough) {
          this.readInFlight.delete(conversationId);
        }
      });
  }
}

const [getACPConversationStatusContext, setACPConversationStatusRepositoryContext] =
  createContext<ACPConversationStatusRepository>();

export { getACPConversationStatusContext };

export function setACPConversationStatusContext(
  notifications?: NotificationRepository,
  owned?: Pick<OwnedOverview, "markRead" | "refresh">,
): ACPConversationStatusRepositoryWriter {
  const repo = new ACPConversationStatusRepositoryWriter(notifications, owned);
  setACPConversationStatusRepositoryContext(repo.publicAPI());
  return repo;
}

function sessionKey(sessionId: SessionId, agentServer: string): string {
  return `${normalizeAgentServerName(agentServer)}\0${sessionId}`;
}

function sameStatus(a: ACPConversationLiveStatus | undefined, b: ACPConversationLiveStatus) {
  return (
    a && a.working === b.working && a.waitingForUser === b.waitingForUser && a.unread === b.unread
  );
}
