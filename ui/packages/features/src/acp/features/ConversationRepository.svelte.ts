import type { SessionId } from "@agentclientprotocol/sdk";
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
import { getHostScope, type HostScope } from "../hostScope";
import {
  ACP_DESKTOP_CONVERSATIONS_EVENT,
  ACP_SESSION_CLOSE_EVENT,
  ACP_SESSION_DELETE_EVENT,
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
  private readonly api: HostScope["api"];

  private titleOverrides = new Map<string, string>();
  private clearedDraftTitles = new Map<string, { sessionId: string; expectedTitle: string }>();
  draftTitleReset(conversationId: string) {
    return this.clearedDraftTitles.get(conversationId);
  }
  private draftPromptPresence = new Map<string, boolean>();

  refreshState = $state<AsyncState<ACPConversationSummary[], ACPRequestError>>(waiting);
  deleteState = $state<AsyncState<ACPDeletedSession, ACPRequestError>>(waiting);
  emitter = new EventTarget();

  readonly sessions = $derived(
    this.refreshState.status === "success" ? this.refreshState.value : [],
  );
  // Keep the archive from the same host snapshot as the active list. Home
  // can filter by workspace without querying every agent's session history.
  archived = $state.raw<ACPNavConversation[]>([]);

  constructor(private owned?: Pick<OwnedOverview, "snapshot" | "refresh">) {
    this.api = getHostScope().api;
  }

  async refresh({ showLoading = true }: ACPRefreshOptions = {}): Promise<void> {
    const result = await fromPromise(
      async () => {
        const state = await this.api.camberAcpNavList({});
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
    if (session.sessionId) {
      return this.sessions.find((candidate) => candidate.id === session.id);
    }
    // Pending drafts should appear with the view switch, not after the helper
    // round trip. The response reconciles this preview by the same stable id.
    this.setSessions(
      this.applySessionOverrides(dedupeConversationSummaries([...this.sessions, session])),
    );
    await this.api.camberConversationOpen({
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

  async restoreConversation(
    workspacePath: string,
    session: ACPConversationSummary,
  ): Promise<ACPConversationSummary | undefined> {
    let id = session.id;
    if (session.sessionId && id === session.sessionId) {
      const agent = normalizeAgentServerName(session.agentServer);
      const known = (await this.api.camberAcpNavList({})).conversations?.find(
        (row) =>
          row.sessionId === session.sessionId &&
          normalizeAgentServerName(row.agentServer) === agent,
      );
      id =
        known?.id ??
        (
          await inspectProviderHistory(
            agent,
            session.sessionId,
            workspacePath,
            session.cwd,
            this.api.camberConversationOpen,
          )
        ).conversationId;
    }
    await this.manageOwned("restore", id, session, workspacePath);
    await this.refresh({ showLoading: false });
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

  // Front-end-only preview of a draft's title from the text being composed, so the
  // sidebar row reads back what the user is typing. Rides the local titleOverrides
  // map (no backend write per keystroke; survives nav refreshes) and is overwritten
  // once the agent titles the session. Nicknames are explicit user labels and
  // always stay ahead of this preview.
  setDraftTitle(conversationId: string, text: string): void {
    const session = this.sessions.find((candidate) => candidate.id === conversationId);
    const draftPromptPresent = text.trim().length > 0;
    this.draftPromptPresence.set(conversationId, draftPromptPresent);
    if (!draftPromptPresent && session?.sessionId && session.workspacePath === "CHAT") {
      // An editor clear can arrive after the first turn binds. Keep its server-derived label.
      this.setDraftPromptPresence(conversationId, false);
      return;
    }
    if (session?.nickname) {
      if (session.draftPromptPresent === draftPromptPresent) return;
      this.setSessions(
        this.sessions.map((session) =>
          session.id === conversationId ? { ...session, draftPromptPresent } : session,
        ),
      );
      return;
    }
    const title = text.trim()
      ? titleFromPrompt(text, session?.workspacePath === "CHAT" ? 80 : undefined)
      : "New conversation";
    if (session?.sessionId && !draftPromptPresent && session.title && session.title !== title) {
      this.clearedDraftTitles.set(conversationId, {
        sessionId: session.sessionId,
        expectedTitle: session.title,
      });
    }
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

  async archiveSession(
    _workspacePath: string,
    sessionId: SessionId | null,
    agentServer = DEFAULT_AGENT_SERVER,
    conversationId?: string,
  ): Promise<string[]> {
    agentServer = normalizeAgentServerName(agentServer);
    // Older archive receipts lack cascade IDs. Keep the pre-command tree for those receipts.
    const before = await this.api.camberAcpNavList({});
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
    const after = await this.api.camberAcpNavList({}).catch((error) => {
      console.debug("acp: nav refresh after archive failed", error);
      return undefined;
    });
    // Each archived tab can have its own live session, even on another agent.
    // Keep the pre-command bindings when the refresh fails or omits archived rows.
    const bindings = new Map((before.conversations ?? []).map((row) => [row.id, row]));
    for (const row of after?.conversations ?? []) bindings.set(row.id, row);
    const archived = new Set([id, ...(ack.archivedIds ?? [])]);
    if (!ack.archivedIds) {
      for (const child of candidates) {
        if (bindings.get(child.id)?.archived) archived.add(child.id);
      }
    }
    if (after) this.applyNavState(after);
    else this.setSessions(this.sessions.filter((item) => !archived.has(item.id)));
    for (const conversationId of archived) {
      const row = bindings.get(conversationId);
      this.emitClosedSession({
        conversationId,
        agentServer:
          conversationId === id
            ? agentServer
            : normalizeAgentServerName(row?.agentServer ?? agentServer),
        sessionId: conversationId === id ? sessionId : (row?.sessionId ?? null),
      });
    }
    return [...archived];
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
    const { conversations } = await this.api.camberAcpNavList({});
    const target = (conversations ?? []).find(
      (item) =>
        item.sessionId === sessionId && normalizeAgentServerName(item.agentServer) === agentServer,
    );
    const id =
      target?.id ??
      (
        await inspectProviderHistory(
          agentServer,
          sessionId,
          "IDE",
          undefined,
          this.api.camberConversationOpen,
        )
      ).conversationId;
    await this.deleteConversation(id, sessionId, agentServer);
    return;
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
      await this.manageOwned("delete", conversationId, { sessionId, agentServer });
      await this.refresh({ showLoading: false });
      return;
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
    const session = this.sessions.find((item) => item.id === conversationId);
    this.titleOverrides.delete(conversationId);
    this.setSessions(
      this.sessions.map((session) =>
        session.id === conversationId ? { ...session, title: trimmed, nickname: trimmed } : session,
      ),
    );
    try {
      const expectedBinding = await this.ownedBinding(conversationId, session);
      await this.api.camberConversationRename({
        commandId: crypto.randomUUID(),
        conversationId,
        expectedBinding,
        ...(!expectedBinding && session?.sessionId ? { expectedSessionId: session.sessionId } : {}),
        title: trimmed,
      });
      await this.refresh({ showLoading: false });
      return this.sessions.find((item) => item.id === conversationId);
    } catch (error) {
      await this.refresh({ showLoading: false });
      throw error;
    }
  }

  replaceConversations(conversations: ACPNavConversation[]): void {
    this.applyConversations(conversations);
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
    return this.api.camberConversationManage({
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
    this.archived = conversations.filter((row) => row.archived && row.sessionId);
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
    return sessions.map((session) => {
      const reset = this.clearedDraftTitles.get(session.id);
      const draftPromptPresent = this.draftPromptPresence.get(session.id);
      // The helper can bind the session before it projects the first user message.
      // Keep the submitted preview across that intermediate navigation snapshot.
      const keepOverride = reset
        ? reset.sessionId === session.sessionId && reset.expectedTitle === session.title
        : draftPromptPresent === false &&
          (!session.title ||
            session.title === "New conversation" ||
            session.title === "Untitled Conversation");
      if (session.sessionId && (session.nickname || !keepOverride)) {
        this.clearedDraftTitles.delete(session.id);
        this.titleOverrides.delete(session.id);
      }
      const title = this.titleOverrides.get(session.id);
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
