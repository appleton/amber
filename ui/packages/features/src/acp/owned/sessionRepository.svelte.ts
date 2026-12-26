import { SvelteMap } from "svelte/reactivity";
import { DEFAULT_AGENT_SERVER, normalizeAgentServerName } from "../agentServers";
import {
  ACP_DEBUG_DUMP_LOADED_EVENT,
  debugDumpLoadedDetail,
  normalizeDumpEntries,
} from "../debugDump";
import type {
  ACPConversationStatusRepository,
  DescendantCandidate,
} from "../features/ConversationStatusRepository.svelte";
import type { OwnedPermissionCoordinator } from "../features/PermissionCoordinator";
import type { PublicAgentRepository, PublicSessionRepository } from "../features/session/public";
import { getHostScope, type HostScope } from "../hostScope";
import { newConversationID, type ACPClosedSession } from "../navTypes";
import { mergeSeedSessionInfo } from "../sessionInfo";
import { materializeLocalDebugDump } from "./debugReplay";
import { inspectProviderHistory } from "./history";
import type { OwnedOverview } from "./overview";
import {
  OwnedAgentExitError,
  OwnedChatSession,
  type SessionServices,
} from "./sessionFacade.svelte";
import type { SessionTransport } from "./sessionTransport";
import { forgetViewport, pruneViewports } from "./viewportPreview";

export interface OwnedRepositoryOptions {
  draftTitleReset?: SessionServices["draftTitleReset"];
  debug?: SessionServices["debug"];
  port: SessionTransport;
  agents: PublicAgentRepository;
  status: ACPConversationStatusRepository;
  permissions: OwnedPermissionCoordinator;
  overview: Pick<OwnedOverview, "refresh"> &
    Partial<Pick<OwnedOverview, "currentSnapshot" | "revalidatingSnapshot">>;
  isClaudeAgent?: (agent: string) => boolean;
}
export class OwnedSessionRepository implements PublicSessionRepository {
  disconnected = $state(false);
  readonly agents: PublicAgentRepository;
  readonly emitter = new EventTarget();
  private claimsRegistered = false;
  private recency = new Map<string, number>();
  private sequence = 0;
  private sessions = new SvelteMap<string, OwnedChatSession>();
  private claims = new Map<string, number>();
  private readonly api: HostScope["api"];
  private services: SessionServices;
  constructor(private opts: OwnedRepositoryOptions) {
    const { api, appState } = getHostScope();
    this.api = api;
    this.agents = opts.agents;
    this.services = {
      api,
      appState,
      draftTitleReset: opts.draftTitleReset,
      get debug() {
        return opts.debug;
      },
      port: opts.port,
      agents: opts.agents,
      emitter: this.emitter,
      localCompletion: (binding, seq) => opts.status.markOwnedLocalCompletion(binding, seq),
      permissions: (id, agent) => opts.permissions.unboundPermissionRequestsFor(id, agent),
      isClaudeAgent: opts.isClaudeAgent,
    };
  }
  private knownIds?: Set<string>;
  prunePreviews(ids: string[]) {
    if (!this.opts.port.boundedTail) return;
    const next = new Set(ids);
    if (!this.knownIds) pruneViewports(this.opts.port.storeId, next);
    else
      for (const id of this.knownIds) if (!next.has(id)) forgetViewport(this.opts.port.storeId, id);
    this.knownIds = next;
  }
  get revalidatingOverview() {
    return !this.disconnected && this.opts.overview.revalidatingSnapshot;
  }
  previewIdentity(id: string) {
    if (this.disconnected) return;
    const summary = this.opts.overview.currentSnapshot?.summaries.find(
      (row) => row.conversationId === id,
    );
    if (
      !summary?.headSeq ||
      !summary.headAt ||
      !summary.binding ||
      (summary.liveStatus !== "idle" && summary.liveStatus !== "interrupted")
    )
      return;
    return {
      store: this.opts.port.storeId,
      conversation: id,
      seq: summary.headSeq,
      at: summary.headAt,
      binding: JSON.stringify([
        summary.binding.agentServer,
        summary.binding.sessionId,
        summary.binding.legId,
      ]),
    };
  }
  getSessionByConversationId(id: string | null | undefined) {
    return id ? (this.sessions.get(id) ?? null) : null;
  }
  getSessionById(id: string, agent = DEFAULT_AGENT_SERVER) {
    agent = normalizeAgentServerName(agent);
    return (
      Array.from(this.sessions.values()).find(
        (s) => s.sessionId === id && s.agentServer === agent && !s.localDebug,
      ) ?? null
    );
  }
  createSession(
    cwd: string,
    agent: string,
    id: string | null = null,
    options: {
      isChat?: boolean;
      isPendingConversationPersisted?: boolean;
      moveDraft?: boolean;
    } = {},
  ) {
    id ??= newConversationID();
    agent = normalizeAgentServerName(agent);
    const old = this.sessions.get(id);
    // Only an explicit picker change can move a draft. Restoring a stale tab
    // or sidebar row must never overwrite another window's selection.
    const move = old && options.moveDraft && (old.cwd !== cwd || old.isChat !== options.isChat);
    if (
      old &&
      (old.sessionId || (!move && old.agentServer === agent && old.cwd === (cwd || "/")))
    ) {
      if (options.isChat !== undefined) old.isChat = options.isChat;
      if (options.isPendingConversationPersisted && !old.sessionId)
        old.persistPendingConversation();
      this.recency.set(id, ++this.sequence);
      return old;
    }
    const switchAgent = old?.persistenceStarted && old.agentServer !== agent;
    const switchDirectory = move && old.persistenceStarted;
    const previousOpen = switchAgent || switchDirectory ? old.open() : null;
    const s = new OwnedChatSession(
      this.services,
      {
        conversationId: id,
        intent: "draft",
        agentServer: agent,
        cwd: cwd || "/",
        ...(switchAgent ? { expectedDraftAgentServer: old.agentServer } : {}),
        ...(switchDirectory ? { expectedDraftCwd: old.cwd } : {}),
      },
      options.isChat ?? old?.isChat,
    );
    this.register(s);
    if (previousOpen) {
      s.predecessor = previousOpen
        .then(
          () => true,
          () => false,
        )
        .finally(() => old?.close());
      s.persistPendingConversation();
    } else {
      old?.close();
      if (options.isPendingConversationPersisted) s.persistPendingConversation();
    }
    s.applyCache();
    void this.agents
      .loadOrInitCachedConfig(agent, s.cwd)
      .then(() => {
        s.applyCache();
        return this.agents.ensureConfigProbe(agent, s.cwd);
      })
      .then(() => s.applyCache())
      .catch(() => {});
    return s;
  }
  async loadSessionRecord(...args: Parameters<PublicSessionRepository["loadSessionRecord"]>) {
    const [sessionId, cwd, seed, agent, options] = args;
    const seedId = seed?.conversationId ?? (seed as { id?: string } | undefined)?.id;
    const id =
      (seedId === sessionId ? undefined : seedId) ??
      this.getSessionById(sessionId, agent)?.conversationId ??
      (await this.api.camberAcpNavList({})).conversations?.find(
        (row) =>
          row.sessionId === sessionId &&
          normalizeAgentServerName(row.agentServer) === normalizeAgentServerName(agent),
      )?.id ??
      (
        await inspectProviderHistory(
          normalizeAgentServerName(agent),
          sessionId,
          options?.isChat ? "CHAT" : cwd || "IDE",
          cwd,
          this.opts.port.methods.open,
        )
      ).conversationId;
    let session = this.sessions.get(id);
    const intent = options?.readOnlyInspection ? "inspect" : "view";
    if (!session) {
      session = new OwnedChatSession(
        this.services,
        { conversationId: id, intent, cwd, agentServer: agent },
        options?.isChat,
      );
      session.model.sessionInfo = mergeSeedSessionInfo(sessionId, cwd, seed);
      this.register(session);
    }
    if (options?.isChat !== undefined) session.isChat = options.isChat;
    try {
      if (session.needsIntent(intent)) await session.reopen(intent);
      else await session.open();
    } catch {
      return null;
    }
    this.recency.set(id, ++this.sequence);
    this.trimInactive();
    return session;
  }
  async reloadLiveSession(id: string, agent: string) {
    const s = this.getSessionById(id, agent);
    if (!s) return false;
    try {
      await s.reopen();
      return true;
    } catch {
      return false;
    }
  }
  async handoffSession(id: string, target: string) {
    const s = this.sessions.get(id);
    if (!s) throw new Error("Conversation is not open");
    const binding = s.model.binding;
    const live = binding && this.getConversationStatus(binding.sessionId, binding.agentServer);
    if (
      s.isPromptActive ||
      s.isSending ||
      s.isRemoteWorking ||
      s.handoffTargetAgentServer ||
      s.queuedPrompts.length ||
      s.pendingPermissionRequests.length ||
      live?.working ||
      live?.waitingForUser
    ) {
      throw new Error("Wait for the current turn and any approval request to finish first");
    }
    await s.handoff(normalizeAgentServerName(target));
    return s;
  }
  private register(s: OwnedChatSession) {
    this.sessions.set(s.conversationId, s);
    this.recency.set(s.conversationId, ++this.sequence);
    this.presence(s.conversationId);
  }
  private presence(id: string) {
    const claimed = (this.claims.get(id) ?? 0) > 0;
    const visible = claimed && (typeof document === "undefined" || !document.hidden);
    const session = this.sessions.get(id);
    if (!session || session.localDebug) return;
    session.setVisible(visible, !this.claimsRegistered || visible);
    // The selected pane keeps its session when the app is hidden. Focus only
    // controls whether a completion counts as read.
    session.stream.setPresence(
      claimed,
      visible && (typeof document === "undefined" || document.hasFocus()),
    );
  }
  private refreshPresence = () => {
    for (const id of this.claims.keys()) this.presence(id);
  };
  private trimInactive() {
    if (!this.claimsRegistered) return;
    const inactive = [...this.sessions.values()]
      .filter((s) => {
        if (
          (!s.sessionId && !s.evictableDraft) ||
          this.claims.has(s.conversationId) ||
          s.isSending ||
          s.isPromptActive ||
          s.isRemoteWorking ||
          s.promptError ||
          s.loadState.status === "loading" ||
          s.historyReloadPending ||
          s.hasPendingConfig ||
          s.queuedPrompts.length ||
          s.pendingPermissionRequests.length ||
          s.compacting ||
          s.localDebug
        )
          return false;
        if (!s.sessionId) return true;
        const status = this.getConversationStatus(s.sessionId, s.agentServer);
        return !status.working && !status.waitingForUser;
      })
      .sort(
        (a, b) =>
          (this.recency.get(a.conversationId) ?? 0) - (this.recency.get(b.conversationId) ?? 0),
      );
    for (const s of inactive.slice(0, Math.max(0, inactive.length - 3))) {
      s.close();
      this.sessions.delete(s.conversationId);
      this.recency.delete(s.conversationId);
    }
  }
  claimVisibleConversation(id: string) {
    const firstClaim = !this.claimsRegistered;
    this.claimsRegistered = true;
    this.recency.set(id, ++this.sequence);
    if (!this.claims.size && typeof window !== "undefined") {
      window.addEventListener("focus", this.refreshPresence);
      window.addEventListener("blur", this.refreshPresence);
      document.addEventListener("visibilitychange", this.refreshPresence);
    }
    this.claims.set(id, (this.claims.get(id) ?? 0) + 1);
    if (firstClaim) {
      for (const sessionId of this.sessions.keys()) this.presence(sessionId);
    } else this.presence(id);
    let held = true;
    return () => {
      if (!held) return;
      held = false;
      const count = this.claims.get(id) ?? 0;
      if (count <= 1) {
        this.claims.delete(id);
        if (this.sessions.has(id)) this.recency.set(id, ++this.sequence);
        else this.recency.delete(id);
      } else this.claims.set(id, count - 1);
      this.presence(id);
      if (!this.claims.size) this.stopPresence();
      this.trimInactive();
    };
  }
  private stopPresence() {
    if (typeof window === "undefined") return;
    window.removeEventListener("focus", this.refreshPresence);
    window.removeEventListener("blur", this.refreshPresence);
    document.removeEventListener("visibilitychange", this.refreshPresence);
  }
  async loadDebugDump(input: unknown, agent: string) {
    const dump = materializeLocalDebugDump(normalizeDumpEntries(input), agent);
    const s = new OwnedChatSession(this.services, {
      conversationId: dump.conversationId,
      intent: "inspect",
      cwd: "/",
      agentServer: dump.agentServer,
    });
    s.installDebug(dump);
    this.register(s);
    this.emitter.dispatchEvent(
      new CustomEvent(ACP_DEBUG_DUMP_LOADED_EVENT, { detail: debugDumpLoadedDetail(s) }),
    );
    return s;
  }
  promptingSessionsForAgent(agent: string) {
    return [...this.sessions.values()].filter(
      (s) =>
        s.agentServer === normalizeAgentServerName(agent) &&
        (s.isPromptActive ||
          s.isRemoteWorking ||
          s.isSending ||
          (!!s.sessionId && this.getConversationStatus(s.sessionId, s.agentServer).working)),
    );
  }
  hasActiveConversationsForAgent(agent: string) {
    return (
      this.opts.status.hasWorkingConversationForAgent(agent) ||
      !!this.promptingSessionsForAgent(agent).length ||
      [...this.sessions.values()].some(
        (s) =>
          s.agentServer === normalizeAgentServerName(agent) &&
          (s.compacting || s.queuedPrompts.length > 0),
      )
    );
  }
  get hasActiveConversations() {
    return (
      this.opts.status.hasWorkingConversation ||
      [...this.sessions.values()].some(
        (s) =>
          s.isPromptActive ||
          s.isRemoteWorking ||
          s.isSending ||
          s.compacting ||
          s.queuedPrompts.length > 0,
      )
    );
  }
  get isConnected() {
    return this.agents.hasConnections();
  }
  getConversationStatus(id: string, agent = DEFAULT_AGENT_SERVER) {
    return this.opts.status.getConversationStatus(id, normalizeAgentServerName(agent));
  }
  clearUnread(id: string, agent: string) {
    this.opts.status.clearUnread(id, normalizeAgentServerName(agent));
  }
  clearDescendantUnread(id: string, children: readonly DescendantCandidate[]) {
    this.opts.status.clearDescendantUnread(id, children);
  }
  get pendingApprovals() {
    return this.opts.permissions.pendingApprovals;
  }
  selectPermissionOption(
    ...args: Parameters<OwnedPermissionCoordinator["selectPermissionOption"]>
  ) {
    this.opts.permissions.selectPermissionOption(...args);
  }
  unboundPermissionRequestsFor(id: string, agent: string) {
    return this.getSessionById(id, agent)
      ? []
      : this.opts.permissions.unboundPermissionRequestsFor(id, agent);
  }
  handleAgentServerDidExit(agent: string, error?: string) {
    agent = normalizeAgentServerName(agent);
    // The helper omits the error for a planned stop. Invalidate the old
    // process and its sessions as usual, without asking the user to reconnect.
    if (
      error &&
      (this.agents.isConnectedTo(agent) ||
        [...this.sessions.values()].some((s) => !s.localDebug && s.agentServer === agent))
    )
      this.agents.setNonSessionError(agent, new OwnedAgentExitError(agent, error));
    this.agents.invalidateAgentProcess(agent);
    for (const session of this.sessions.values()) {
      if (!session.localDebug && session.agentServer === agent) session.handleAgentExit();
    }
    void this.agents.readOwnedAgentState(agent).catch(() => {});
  }
  refreshApprovals() {
    return this.opts.overview.refresh();
  }
  applyCachedConfigToLocalSessionsForAgent(agent: string) {
    for (const s of this.sessions.values())
      if (!s.localDebug && s.agentServer === agent) s.applyCache();
  }
  refreshStaleConfigForLocalSessions(preferred?: string | null) {
    const seen = new Set<string>();
    const sessions = [...this.sessions.values()].sort(
      (a, b) => Number(b.conversationId === preferred) - Number(a.conversationId === preferred),
    );
    for (const s of sessions) {
      if (
        s.sessionId ||
        seen.has(s.agentServer) ||
        this.hasActiveConversationsForAgent(s.agentServer) ||
        this.agents.authRequiredForAgent(s.agentServer)
      )
        continue;
      seen.add(s.agentServer);
      const before = this.agents.cachedConfigFor(s.agentServer);
      void this.agents
        .ensureConfigProbe(s.agentServer, s.cwd, { quiet: true })
        .then(() => {
          if (before !== this.agents.cachedConfigFor(s.agentServer))
            this.applyCachedConfigToLocalSessionsForAgent(s.agentServer);
        })
        .catch(() => {});
    }
  }
  reconcileAgentServerConfiguration(
    change: Parameters<PublicSessionRepository["reconcileAgentServerConfiguration"]>[0],
  ) {
    if (!change.changed) return;
    for (const [id, s] of this.sessions) {
      if (change.removedAgentServers.has(s.agentServer)) {
        s.close();
        this.sessions.delete(id);
        this.recency.delete(id);
      } else s.applyCache();
    }
  }
  releaseClosedSession(closed: ACPClosedSession) {
    const s =
      this.getSessionByConversationId(closed.conversationId) ??
      (closed.sessionId ? this.getSessionById(closed.sessionId, closed.agentServer) : null);
    if (s) {
      if (!s.localDebug)
        this.opts.debug?.capture.resetConversationCollecting(
          s.agentServer,
          s.conversationId,
          s.sessionId,
        );
      s.close();
      this.sessions.delete(s.conversationId);
      this.recency.delete(s.conversationId);
    }
  }
  dispose() {
    this.stopPresence();
    for (const s of this.sessions.values()) s.close();
    this.sessions.clear();
    this.claims.clear();
    this.recency.clear();
  }
}
