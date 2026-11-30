import type { SessionId } from "@agentclientprotocol/sdk";
import type {
  ConversationBinding,
  ConversationOverviewResult,
  ConversationPendingApproval,
} from "@camber/helperapi/schemas";
import { keyBy, mapValues } from "lodash";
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

type LiveSessionStatus = Pick<NotificationShowParams, "agentServer"> &
  Pick<ACPConversationLiveStatus, "working" | "waitingForUser"> & {
    conversationId: string;
    sessionId: SessionId | null;
  };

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
  private statuses = $state.raw<Record<string, ACPConversationLiveStatus>>({});
  private conversationBySession = new Map<string, string>();
  // Helper-pushed statuses from the conversation summaries — the only signal
  // for turns driven on ANOTHER surface (see SidebarController.rowLiveStatus);
  // `syncLiveSessions` only sees this surface's own flags. Plain Map, not
  // $state: consumed by untracked lifecycle checks (eviction / idle-close
  // protection); the sidebar reads pushed liveStatus off the summaries itself.
  private remoteStatuses = new Map<
    string,
    Pick<ACPConversationLiveStatus, "working" | "waitingForUser">
  >();
  private remoteStatusRevision = $state(0);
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
        status,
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

  /**
   * Local status merged with the helper-pushed remote overlay. NOTE: the
   * remote overlay is intentionally NOT reactive ($state) — it exists for
   * untracked lifecycle checks (eviction / idle-close protection). Reactive
   * consumers only re-derive when the local `statuses` record changes;
   * anything that must render remote turns should read the pushed liveStatus
   * off the conversation summaries instead (see SidebarController).
   */
  getConversationStatus(
    sessionId: SessionId,
    agentServer = DEFAULT_AGENT_SERVER,
  ): ACPConversationLiveStatus {
    if (this.owned) {
      const key = sessionKey(sessionId, agentServer);
      const shared = this.ownedStatuses.get(key)?.status ?? emptyConversationStatus;
      return this.localCompletions.has(key) && !shared.unread
        ? { ...shared, unread: true }
        : shared;
    }
    const conversationId = this.getConversationId(sessionId, agentServer);
    const local = conversationId
      ? (this.statuses[conversationId] ?? emptyConversationStatus)
      : emptyConversationStatus;
    const remote = this.remoteStatuses.get(sessionKey(sessionId, agentServer));
    if (!remote) return local;
    return {
      ...local,
      working: local.working || remote.working,
      waitingForUser: local.waitingForUser || remote.waitingForUser,
    };
  }

  /**
   * Ingest the helper-pushed live statuses that ride on conversation
   * summaries, so cross-surface turns are visible to status consumers.
   * Replaces the previous remote snapshot wholesale on every nav push.
   */
  syncRemoteStatuses(
    sessions: readonly {
      sessionId: SessionId | null;
      agentServer: string;
      liveStatus?: ACPConversationLiveStatus;
    }[],
  ): void {
    if (this.owned) return;
    this.remoteStatuses.clear();
    for (const session of sessions) {
      if (!session.sessionId || !session.liveStatus) continue;
      const { working, waitingForUser } = session.liveStatus;
      if (!working && !waitingForUser) continue;
      this.remoteStatuses.set(
        sessionKey(session.sessionId, normalizeAgentServerName(session.agentServer)),
        { working, waitingForUser },
      );
    }
    this.remoteStatusRevision += 1;
  }

  get hasWorkingConversation(): boolean {
    if (this.owned) return this.ownedWorkingAgents.size > 0;
    void this.remoteStatusRevision;
    return (
      Object.values(this.statuses).some((status) => status.working) ||
      [...this.remoteStatuses.values()].some((status) => status.working)
    );
  }

  hasWorkingConversationForAgent(agentServer: string): boolean {
    if (this.owned) return this.ownedWorkingAgents.has(normalizeAgentServerName(agentServer));
    void this.remoteStatusRevision;
    const prefix = `${normalizeAgentServerName(agentServer)}\0`;
    for (const [key, status] of this.remoteStatuses) {
      if (key.startsWith(prefix) && status.working) return true;
    }
    for (const [key, conversationId] of this.conversationBySession) {
      if (key.startsWith(prefix) && this.statuses[conversationId]?.working) return true;
    }
    return false;
  }

  syncLiveSessions(sessions: LiveSessionStatus[]): void {
    if (this.owned) return;
    const liveSessionKeys = new Set<string>();

    for (const session of sessions) {
      if (session.sessionId) {
        const key = sessionKey(session.sessionId, session.agentServer);
        liveSessionKeys.add(key);
        this.conversationBySession.set(key, session.conversationId);
      }
    }

    for (const key of this.conversationBySession.keys()) {
      if (!liveSessionKeys.has(key)) {
        this.conversationBySession.delete(key);
      }
    }

    const next = mapValues(keyBy(sessions, "conversationId"), (session) => ({
      working: session.working,
      waitingForUser: session.waitingForUser,
      unread: this.statuses[session.conversationId]?.unread ?? false,
    }));
    // Called on every session update of every session; keep the record's
    // identity stable when no status changed so sidebar rows and tab status
    // badges are not re-derived once per streaming chunk.
    if (!statusesEqual(this.statuses, next)) {
      this.statuses = next;
    }
  }

  markUnread(sessionId: SessionId, agentServer: string): void {
    if (this.owned) return;
    this.patchSessionStatus(sessionId, agentServer, { working: false, unread: true });
    this.notifications?.dismiss(sessionId, agentServer);
    void this.notifications?.show({ type: "turn_completed", sessionId, agentServer });
  }

  markOwnedLocalCompletion(binding: ConversationBinding, seq: number): void {
    const key = sessionKey(binding.sessionId, normalizeAgentServerName(binding.agentServer));
    this.localCompletions.set(key, { legId: binding.legId, seq });
    this.refreshOwnedStatus();
  }

  clearUnread(sessionId: SessionId, agentServer: string): void {
    if (this.owned) {
      const key = sessionKey(sessionId, agentServer);
      const hadLocal = this.localCompletions.delete(key);
      const status = this.ownedStatuses.get(key);
      if (status?.status.unread) this.acknowledgeRead(status);
      else if (hadLocal) this.refreshOwnedStatus();
      return;
    }
    this.patchSessionStatus(sessionId, agentServer, { unread: false });
    this.notifications?.dismiss(sessionId, agentServer);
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

  markWaitingForUser(params: NotificationShowParams): void {
    if (this.owned) return;
    this.patchSessionStatus(params.sessionId, params.agentServer, {
      waitingForUser: true,
      unread: true,
    });
    void this.notifications?.show(params);
  }

  clearWaitingForUser(sessionId: SessionId, agentServer: string): void {
    if (this.owned) return;
    this.patchSessionStatus(sessionId, agentServer, { waitingForUser: false });
    this.notifications?.dismiss(sessionId, agentServer);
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

  private patchSessionStatus(
    sessionId: SessionId,
    agentServer: string,
    patch: Partial<ACPConversationLiveStatus>,
  ): void {
    const conversationId = this.getConversationId(sessionId, agentServer);
    if (!conversationId) return;
    this.statuses = {
      ...this.statuses,
      [conversationId]: {
        ...(this.statuses[conversationId] ?? emptyConversationStatus),
        ...patch,
      },
    };
  }

  private getConversationId(sessionId: SessionId, agentServer: string): string | undefined {
    return this.conversationBySession.get(sessionKey(sessionId, agentServer));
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

function statusesEqual(
  a: Record<string, ACPConversationLiveStatus>,
  b: Record<string, ACPConversationLiveStatus>,
): boolean {
  const aKeys = Object.keys(a);
  if (aKeys.length !== Object.keys(b).length) return false;
  return aKeys.every((key) => {
    const left = a[key];
    const right = b[key];
    return (
      right !== undefined &&
      left.working === right.working &&
      left.waitingForUser === right.waitingForUser &&
      left.unread === right.unread
    );
  });
}
