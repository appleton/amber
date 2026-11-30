import type { SessionId } from "@agentclientprotocol/sdk";
import {
  camberAcpNavDeleteConversation,
  camberAcpNavList,
  camberAcpNavRestoreConversation,
  camberAcpNavUpsertConversation,
  camberAcpSessionDelete,
  camberAppArchiveConversation,
  camberAppDeleteConversation,
  camberAppRenameConversation,
  camberConversationManage,
  camberConversationOpen,
  camberConversationRename,
} from "@camber/helperapi";
import type {
  AppRemoveAgentServerOutput,
  ConversationBindingIdentity,
  ConversationManage,
} from "@camber/helperapi/schemas";
import { failure, fromPromise, success, waiting, type AsyncState } from "@camber/lib/async-state";
import { createContext } from "svelte";
import { DEFAULT_AGENT_SERVER, normalizeAgentServerName } from "../agentServers";
import { collectSubAgentDescendants } from "../conversationDescendants";
import { normalizeACPError, type ACPRequestError } from "../errors";
import {
  ACP_DESKTOP_CONVERSATIONS_EVENT,
  ACP_SESSION_CLOSE_EVENT,
  ACP_SESSION_DELETE_EVENT,
  conversationToNav,
  dedupeConversationSummaries,
  navToConversationSummary,
  newConversationID,
  pendingConversationSummary,
  type ACPClosedSession,
  type ACPConversationSummary,
  type ACPConversationsState,
  type ACPNavConversation,
  type ACPNavState,
} from "../navTypes";
import { inspectProviderHistory } from "../owned/history";
import type { OwnedOverview } from "../owned/overview";
import { titleFromPrompt } from "./session/content";

type NoSetters<T> = { readonly [K in keyof T]: T[K] };
type ACPDeletedSession = { sessionId: SessionId; agentServer: string };
interface ACPRefreshOptions {
  showLoading?: boolean;
}

export type ACPConversationRepository = NoSetters<ACPConversationRepositoryWriter>;

export class ACPConversationRepositoryWriter {
  private titleOverrides = new Map<string, string>();
  private draftPromptPresence = new Map<string, boolean>();
  private hiddenSessions = new Set<string>();

  refreshState = $state<AsyncState<ACPConversationSummary[], ACPRequestError>>(waiting);
  deleteState = $state<AsyncState<ACPDeletedSession, ACPRequestError>>(waiting);
  emitter = new EventTarget();

  readonly sessions = $derived(
    this.refreshState.status === "success" ? this.refreshState.value : [],
  );

  constructor(private owned?: Pick<OwnedOverview, "snapshot" | "refresh">) {}

  async refresh({ showLoading = true }: ACPRefreshOptions = {}): Promise<void> {
    const result = await fromPromise(
      async () => {
        const state = await camberAcpNavList({});
        return this.conversationsFromNavState(state);
      },
      (state) => {
        if (!showLoading && state.status === "loading") return;
        this.refreshState = state;
      },
      { mapError: normalizeACPError },
    );

    if (result.status === "success") {
      this.emitState();
    }
  }

  async upsertConversation(
    workspacePath: string,
    session: ACPConversationSummary,
  ): Promise<ACPConversationSummary | undefined> {
    if (this.owned && session.sessionId) {
      return this.sessions.find((candidate) => candidate.id === session.id);
    }
    // Pending drafts should appear with the view switch, not after the helper
    // round trip. The response reconciles this preview by the same stable id.
    if (!session.sessionId) {
      this.setSessions(
        this.applySessionOverrides(dedupeConversationSummaries([...this.sessions, session])),
      );
    }
    if (this.owned) {
      await camberConversationOpen({
        intent: "draft",
        conversationId: session.id,
        agentServer: normalizeAgentServerName(session.agentServer),
        cwd: session.cwd || workspacePath,
        workspace: workspacePath,
        workingDirectories: session.workingDirectories,
      });
      await this.refresh({ showLoading: false });
      return this.sessions.find((candidate) => candidate.id === session.id);
    }
    const state = await camberAcpNavUpsertConversation({
      conversation: conversationToNav(workspacePath, session),
    });
    this.applyNavState(state);
    await this.persistPendingTitleOverride(workspacePath, session);
    return this.sessions.find((candidate) => candidate.id === session.id);
  }

  async restoreConversation(
    workspacePath: string,
    session: ACPConversationSummary,
  ): Promise<ACPConversationSummary | undefined> {
    if (this.owned) {
      let id = session.id;
      if (session.sessionId && id === session.sessionId) {
        const agent = normalizeAgentServerName(session.agentServer);
        const known = (await camberAcpNavList({})).conversations?.find(
          (row) =>
            row.sessionId === session.sessionId &&
            normalizeAgentServerName(row.agentServer) === agent,
        );
        id =
          known?.id ??
          (await inspectProviderHistory(agent, session.sessionId, workspacePath, session.cwd))
            .conversationId;
      }
      await this.manageOwned("restore", id, session, workspacePath);
      this.showSession(id);
      await this.refresh({ showLoading: false });
      return this.findRestoredSession(session);
    }
    this.applyNavState(
      await camberAcpNavRestoreConversation({
        conversation: conversationToNav(workspacePath, session),
      }),
    );
    return this.findRestoredSession(session);
  }

  async createPendingConversation(
    workspacePath: string,
    cwd: string,
    agentServer = DEFAULT_AGENT_SERVER,
    workingDirectories: string[] = [cwd || workspacePath].filter(Boolean),
  ): Promise<ACPConversationSummary> {
    agentServer = normalizeAgentServerName(agentServer);
    const session = pendingConversationSummary({
      id: newConversationID(),
      cwd: cwd || workspacePath,
      agentServer,
      workingDirectories,
    });
    try {
      return (await this.upsertConversation(workspacePath, session)) ?? session;
    } catch (error) {
      console.error("Failed to create pending ACP conversation", error);
      return session;
    }
  }

  getSession(
    sessionId: SessionId,
    agentServer = DEFAULT_AGENT_SERVER,
  ): ACPConversationSummary | undefined {
    agentServer = normalizeAgentServerName(agentServer);
    return this.sessions.find(
      (session) => session.sessionId === sessionId && session.agentServer === agentServer,
    );
  }

  updateSessionTitle(conversationId: string, title: string): void {
    if (this.owned) return;
    this.titleOverrides.set(conversationId, title);
    this.setSessions(this.sessions.map((s) => (s.id === conversationId ? { ...s, title } : s)));
    const session = this.sessions.find((s) => s.id === conversationId);
    if (session) {
      void this.upsertConversation(session.workspacePath || session.cwd, { ...session, title });
    }
  }

  // Front-end-only preview of a draft's title from the text being composed, so the
  // sidebar row reads back what the user is typing. Rides the local titleOverrides
  // map (no backend write per keystroke; survives nav refreshes) and is overwritten
  // once the agent titles the session. Nicknames are explicit user labels and
  // always stay ahead of this preview.
  setDraftTitle(conversationId: string, text: string): void {
    const session = this.sessions.find((candidate) => candidate.id === conversationId);
    const draftPromptPresent = text.trim().length > 0;
    this.draftPromptPresence.set(conversationId, draftPromptPresent);
    if (session?.nickname) {
      if (session.draftPromptPresent === draftPromptPresent) return;
      this.setSessions(
        this.sessions.map((session) =>
          session.id === conversationId ? { ...session, draftPromptPresent } : session,
        ),
      );
      return;
    }
    const title = text.trim() ? titleFromPrompt(text) : "New conversation";
    this.titleOverrides.set(conversationId, title);
    if (!session) return;
    if (session.title === title && session.draftPromptPresent === draftPromptPresent) return;
    this.setSessions(
      this.sessions.map((session) =>
        session.id === conversationId && !session.nickname
          ? { ...session, title, draftPromptPresent }
          : session,
      ),
    );
  }

  setDraftPromptPresence(conversationId: string, draftPromptPresent: boolean): void {
    const session = this.sessions.find((candidate) => candidate.id === conversationId);
    this.draftPromptPresence.set(conversationId, draftPromptPresent);
    if (!session) return;
    if (session.draftPromptPresent === draftPromptPresent) return;
    this.setSessions(
      this.sessions.map((session) =>
        session.id === conversationId ? { ...session, draftPromptPresent } : session,
      ),
    );
  }

  // Advances a conversation's updatedAt to "now" when the user sends a prompt.
  // Optimistically patches the local list and persists through upsert so the
  // sidebar reorders/relabels by last user turn. No-ops for unknown ids (e.g.
  // a brand new session whose record was just created by upsertConversation).
  touchSession(conversationId: string): void {
    if (this.owned) return;
    const session = this.sessions.find((s) => s.id === conversationId);
    if (!session) return;
    const updatedAt = new Date().toISOString();
    this.setSessions(this.sessions.map((s) => (s.id === conversationId ? { ...s, updatedAt } : s)));
    void this.upsertConversation(session.workspacePath || session.cwd, { ...session, updatedAt });
  }

  hideSession(conversationId: string): void {
    this.hiddenSessions.add(conversationId);
    this.setSessions(this.sessions.filter((s) => s.id !== conversationId));
  }

  showSession(conversationId: string): void {
    this.hiddenSessions.delete(conversationId);
  }

  async archiveSession(
    workspacePath: string,
    sessionId: SessionId | null,
    agentServer = DEFAULT_AGENT_SERVER,
    conversationId?: string,
  ): Promise<string[]> {
    agentServer = normalizeAgentServerName(agentServer);
    if (this.owned) {
      // Older archive receipts lack cascade IDs. Keep the pre-command tree for those receipts.
      const before = await camberAcpNavList({});
      const id =
        conversationId ??
        (before.conversations ?? []).find(
          (item) =>
            item.sessionId === sessionId &&
            normalizeAgentServerName(item.agentServer) === agentServer,
        )?.id;
      if (!id) return [];
      const candidates = collectSubAgentDescendants(before.conversations ?? [], id).filter(
        (item) => !item.archived,
      );
      const ack = await this.manageOwned("archive", id, { sessionId, agentServer });
      const after = await camberAcpNavList({}).catch((error) => {
        console.debug("acp: nav refresh after archive failed", error);
        return undefined;
      });
      if (!after) {
        const archived = new Set(ack.archivedIds ?? [id]);
        this.setSessions(this.sessions.filter((item) => !archived.has(item.id)));
        this.emitClosedSession({ agentServer, sessionId, conversationId: id });
        return ack.archivedIds ?? [id];
      }
      this.applyNavState(after);
      const archived = new Set(
        (after.conversations ?? []).filter((item) => item.archived).map(({ id }) => id),
      );
      this.emitClosedSession({ agentServer, sessionId, conversationId: id });
      return (
        ack.archivedIds ?? [
          id,
          ...candidates.filter((item) => archived.has(item.id)).map((item) => item.id),
        ]
      );
    }
    // The helper archives the row (cascading to the sub-agents rendered under
    // it) and then closes the agent session with cancelInFlight, logging a
    // failed close: archiving means the user is done with the work, and
    // restoring reopens the session through session/resume or session/load.
    // The camber CLI's chat archive runs the same helper code.
    const archived = await camberAppArchiveConversation({
      workspacePath,
      ...(conversationId ? { conversationId } : {}),
      agentServer,
      ...(sessionId ? { sessionId } : {}),
    });
    this.applyNavState(archived.state);
    this.emitClosedSession({ agentServer, sessionId, conversationId });
    // Every conversation the archive took: the selected ones and their sub-agents.
    return [...(archived.archived ?? []), ...(archived.descendants ?? [])];
  }

  /**
   * Apply a disabled agent's archive (Settings > Agents). `remove` runs the
   * helper's shared camber/app/removeAgentServer operation, which drops the
   * agent and archives each of its conversations as archiveSession does (the
   * camber CLI's agents remove runs the same code). The agent's conversations
   * leave the list immediately; the helper's navigation state and the closed
   * sessions are applied when it answers.
   */
  async archiveAgentServer(
    agentServer: string,
    remove: () => Promise<AppRemoveAgentServerOutput>,
  ): Promise<AppRemoveAgentServerOutput> {
    agentServer = normalizeAgentServerName(agentServer);
    this.setSessions(this.sessions.filter((session) => session.agentServer !== agentServer));
    let removed: AppRemoveAgentServerOutput;
    try {
      removed = await remove();
    } catch (error) {
      await this.refresh({ showLoading: false });
      throw error;
    }
    if (removed.navState) this.applyNavState(removed.navState);
    for (const conversation of removed.archived) {
      const sessionId = conversation.sessionId || null;
      this.emitClosedSession({
        agentServer: normalizeAgentServerName(conversation.agentServer || agentServer),
        sessionId,
        conversationId: sessionId ? undefined : conversation.conversationId,
      });
    }
    if (removed.archiveError) {
      console.error("Failed to archive ACP conversations for disabled agent", removed.archiveError);
      await this.refresh({ showLoading: false });
    }
    return removed;
  }

  async deleteSession(sessionId: SessionId, agentServer = DEFAULT_AGENT_SERVER): Promise<void> {
    agentServer = normalizeAgentServerName(agentServer);
    if (this.owned) {
      const { conversations } = await camberAcpNavList({});
      const target = (conversations ?? []).find(
        (item) =>
          item.sessionId === sessionId &&
          normalizeAgentServerName(item.agentServer) === agentServer,
      );
      const id =
        target?.id ?? (await inspectProviderHistory(agentServer, sessionId, "IDE")).conversationId;
      await this.deleteConversation(id, sessionId, agentServer);
      return;
    }
    const deleted = { sessionId, agentServer };

    this.setSessions(
      this.sessions.filter(
        (s) => !(s.sessionId === deleted.sessionId && s.agentServer === deleted.agentServer),
      ),
    );
    this.deleteState = success(deleted);
    this.emitter.dispatchEvent(new CustomEvent(ACP_SESSION_DELETE_EVENT, { detail: deleted }));
    this.emitClosedSession(deleted);

    try {
      await camberAcpNavDeleteConversation({ agentServer, sessionId });
      await camberAcpSessionDelete({ agentServer, sessionId });
    } catch (e) {
      this.deleteState = failure(normalizeACPError(e));
      console.error("Failed to delete ACP session", e);
    }
  }

  async deleteConversation(
    conversationId: string,
    sessionId: SessionId | null,
    agentServer = DEFAULT_AGENT_SERVER,
  ): Promise<void> {
    agentServer = normalizeAgentServerName(agentServer);
    this.setSessions(this.sessions.filter((s) => s.id !== conversationId));
    if (sessionId) {
      this.deleteState = success({ sessionId, agentServer });
      this.emitter.dispatchEvent(
        new CustomEvent(ACP_SESSION_DELETE_EVENT, { detail: { sessionId, agentServer } }),
      );
      this.emitClosedSession({ agentServer, sessionId, conversationId });
    }

    try {
      if (this.owned) {
        await this.manageOwned("delete", conversationId, { sessionId, agentServer });
        await this.refresh({ showLoading: false });
        return;
      }
      // Removes the nav row, then deletes the agent session (the camber CLI's
      // chat delete runs the same helper code). Passing the agent with no
      // session deletes only the row.
      await camberAppDeleteConversation({
        conversationId,
        agentServer,
        ...(sessionId ? { sessionId } : {}),
      });
    } catch (e) {
      this.deleteState = failure(normalizeACPError(e));
      console.error("Failed to delete ACP conversation", e);
      await this.refresh({ showLoading: false });
    }
  }

  async renameConversation(
    conversationId: string,
    nickname: string,
  ): Promise<ACPConversationSummary | undefined> {
    const trimmed = nickname.trim();
    if (!conversationId || !trimmed) return undefined;
    const session = this.owned
      ? this.sessions.find((item) => item.id === conversationId)
      : undefined;
    this.titleOverrides.delete(conversationId);
    this.setSessions(
      this.sessions.map((session) =>
        session.id === conversationId ? { ...session, title: trimmed, nickname: trimmed } : session,
      ),
    );
    try {
      if (this.owned) {
        const expectedBinding = await this.ownedBinding(conversationId, session);
        await camberConversationRename({
          commandId: crypto.randomUUID(),
          conversationId,
          expectedBinding,
          ...(!expectedBinding && session?.sessionId
            ? { expectedSessionId: session.sessionId }
            : {}),
          title: trimmed,
        });
        await this.refresh({ showLoading: false });
        return this.sessions.find((item) => item.id === conversationId);
      }
      // The helper sets the nickname and, when the agent advertises session
      // rename, the title and the agent-side session title (in the
      // background). The camber CLI's chat rename runs the same helper code.
      this.applyNavState(await camberAppRenameConversation({ conversationId, name: trimmed }));
    } catch (error) {
      await this.refresh({ showLoading: false });
      throw error;
    }

    return this.sessions.find((session) => session.id === conversationId);
  }

  replaceConversations(conversations: ACPNavConversation[]): void {
    this.applyConversations(conversations);
  }

  async archivedConversations(): Promise<ACPNavConversation[]> {
    const state = await camberAcpNavList({});
    return (state.conversations ?? []).filter((conversation) => conversation.archived);
  }

  publicAPI(): ACPConversationRepository {
    return this as ACPConversationRepository;
  }

  applyNavState(state: ACPNavState): void {
    this.setSessions(this.conversationsFromNavState(state));
  }

  private applyConversations(conversations: ACPNavConversation[]): void {
    this.setSessions(this.conversationsFromNavConversations(conversations));
  }

  private async manageOwned(
    action: ConversationManage["action"],
    conversationId: string,
    expected: Pick<ACPConversationSummary, "agentServer" | "sessionId">,
    restoreWorkspace?: string,
  ) {
    const expectedBinding = await this.ownedBinding(conversationId, expected);
    return camberConversationManage({
      ...(!expectedBinding && expected.sessionId ? { expectedSessionId: expected.sessionId } : {}),
      ...(restoreWorkspace ? { restoreWorkspace } : {}),
      action,
      commandId: crypto.randomUUID(),
      conversationId,
      expectedBinding,
    });
  }

  private async ownedBinding(
    conversationId: string,
    expected?: Pick<ACPConversationSummary, "agentServer" | "sessionId">,
  ): Promise<ConversationBindingIdentity | null> {
    await this.owned?.refresh();
    const binding = this.owned?.snapshot?.summaries.find(
      (item) => item.conversationId === conversationId,
    )?.binding;
    if (!binding) return null;
    const { legId, agentServer, sessionId } = binding;
    if (
      expected &&
      (expected.sessionId !== sessionId ||
        normalizeAgentServerName(expected.agentServer) !== normalizeAgentServerName(agentServer))
    ) {
      throw new Error("Conversation binding changed");
    }
    return { legId, agentServer, sessionId };
  }

  private conversationsFromNavState(state: ACPNavState): ACPConversationSummary[] {
    return this.conversationsFromNavConversations(state.conversations ?? []);
  }

  private conversationsFromNavConversations(
    conversations: ACPNavConversation[],
  ): ACPConversationSummary[] {
    return this.applySessionOverrides(
      dedupeConversationSummaries(
        conversations
          .filter((conversation) => conversation.active && !conversation.archived)
          .map((conversation) => navToConversationSummary(conversation)),
      ),
    );
  }

  private setSessions(sessions: ACPConversationSummary[]): void {
    this.refreshState = success(sessions);
    this.emitState();
  }

  private applySessionOverrides(sessions: ACPConversationSummary[]): ACPConversationSummary[] {
    return sessions
      .filter((session) => !this.hiddenSessions.has(session.id))
      .map((session) => {
        const title = this.titleOverrides.get(session.id);
        const draftPromptPresent = this.draftPromptPresence.get(session.id);
        const withDraftPromptPresence =
          draftPromptPresent === undefined ? session : { ...session, draftPromptPresent };
        return title && !session.nickname
          ? { ...withDraftPromptPresence, title }
          : withDraftPromptPresence;
      });
  }

  private emitState(): void {
    this.emitter.dispatchEvent(
      new CustomEvent<ACPConversationsState>(ACP_DESKTOP_CONVERSATIONS_EVENT, {
        detail: { sessions: this.sessions },
      }),
    );
  }

  private emitClosedSession(detail: ACPClosedSession): void {
    this.emitter.dispatchEvent(
      new CustomEvent<ACPClosedSession>(ACP_SESSION_CLOSE_EVENT, { detail }),
    );
  }

  private async persistPendingTitleOverride(
    workspacePath: string,
    session: ACPConversationSummary,
  ): Promise<void> {
    if (!session.sessionId) return;

    const title = this.titleOverrides.get(session.id);
    if (!title || session.title === title) return;

    const updatedSession =
      this.sessions.find(
        (candidate) =>
          candidate.sessionId === session.sessionId &&
          candidate.agentServer === normalizeAgentServerName(session.agentServer),
      ) ?? session;

    this.applyNavState(
      await camberAcpNavUpsertConversation({
        conversation: conversationToNav(workspacePath, { ...updatedSession, title }),
      }),
    );
  }

  private findRestoredSession(session: ACPConversationSummary): ACPConversationSummary | undefined {
    const agentServer = normalizeAgentServerName(session.agentServer);
    if (session.sessionId) {
      return this.sessions.find(
        (candidate) =>
          candidate.sessionId === session.sessionId && candidate.agentServer === agentServer,
      );
    }
    return this.sessions.find(
      (candidate) => candidate.id === session.id && candidate.agentServer === agentServer,
    );
  }
}

const [getACPConversationContext, setACPConversationRepositoryContext] =
  createContext<ACPConversationRepository>();

export { getACPConversationContext };

export function setACPConversationContext(
  owned?: Pick<OwnedOverview, "snapshot" | "refresh">,
): ACPConversationRepositoryWriter {
  const repo = new ACPConversationRepositoryWriter(owned);
  setACPConversationRepositoryContext(repo.publicAPI());
  return repo;
}

export { setACPConversationRepositoryContext as _setACPConversationContextForTests };

export function getACPConversationRepo(): ACPConversationRepository {
  return getACPConversationContext();
}
