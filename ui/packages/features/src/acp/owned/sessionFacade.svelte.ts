import type {
  ConversationAck,
  ConversationBinding,
  ConversationEventV2,
  ConversationOpen,
  ConversationUpdateQueueAction,
  ConversationUpdateQueueDispatchPolicy,
} from "@camber/helperapi/schemas";
import { failure, loading, success, waiting } from "@camber/lib/async-state";
import { isEqual } from "lodash";
import { SvelteMap } from "svelte/reactivity";
import { get } from "svelte/store";
import { handoffSnapshotEvent } from "../codexNotice";
import { RejectedFirstPrompt } from "../components/hosts/firstPromptRouter";
import { ACPError, normalizeACPError } from "../errors";
import {
  applyDefaultConfigOptions,
  collaborationModeSurface,
  exitModeForConfigOption,
  exitModeForModes,
  findCollaborationModeConfigOption,
  findModeConfigOption,
  mergeConfigSelections,
  optionHasValue,
  planValueForConfigOption,
  shouldPersistConfigSelection,
  syncModeFromConfigOptions,
  updateBooleanConfigOptionValue,
  updateConfigOptionValue,
  updateSessionModeValue,
} from "../features/session/configOptions";
import { textPromptContent } from "../features/session/content";
import { isAuthRequiredError } from "../features/session/errors";
import { handoffContextContent } from "../features/session/handoffContext";
import { withoutHostContextBlocks } from "../features/session/hostContext";
import type { PublicAgentRepository, PublicSession } from "../features/session/public";
import type { ACPSteerOutcome } from "../features/session/steering";
import type {
  ACPGoalAction,
  ACPPendingConfigOption,
  ACPPendingPermissionRequest,
  ACPQueuedPrompt,
  ACPSessionCancelOptions,
} from "../features/session/types";
import {
  ACP_SESSION_NEW_EVENT,
  ACP_SESSION_TITLE_EVENT,
  ACP_SESSION_TURN_COMPLETED_EVENT,
  ACP_SESSION_TURN_EVENT,
} from "../features/session/types";
import type { HostScope } from "../hostScope";
import type { UserMessage } from "../types";
import { ACP_CHAT_WORKSPACE_PATH } from "../workspaceScope";
import type { OwnedDebug } from "./debug";
import { sessionRow } from "./sessionEvents";
import { draftScope, firstPrompt } from "./sessionHost";
import { SessionProjection } from "./sessionProjection.svelte";
import { HistoryBoundaryChanged, SessionStream } from "./sessionStream.svelte";
import { prepareContent, type sessionMethods, type SessionTransport } from "./sessionTransport";
import { isRpcReply, ownedErrorReason } from "./wire";

// A live process exit offers Reconnect even when the failed turn also has a retryable error.
export class OwnedAgentExitError extends ACPError {
  constructor(agentServer: string, error?: string) {
    super({ code: -32603, message: "ACP agent server exited", data: { agentServer, error } });
  }
}

export interface SessionServices extends Pick<HostScope, "api" | "appState"> {
  draftTitleReset?(
    conversationId: string,
  ): { sessionId: string; expectedTitle: string } | undefined;
  debug?: Pick<OwnedDebug, "prepareConversation" | "refreshAfterTurn"> & {
    capture: Pick<OwnedDebug["capture"], "bindConversationSession" | "resetConversationCollecting">;
  };
  port: SessionTransport;
  agents: PublicAgentRepository;
  emitter: EventTarget;
  localCompletion(binding: ConversationBinding, seq: number): void;
  isClaudeAgent?: (agent: string) => boolean;
  permissions(sessionId: string, agent: string): ACPPendingPermissionRequest[];
}

export class OwnedChatSession implements PublicSession {
  readonly stream: SessionStream;
  model = $state.raw(new SessionProjection());
  private staging = $state.raw<SessionProjection | null>(null);
  private visible = false;
  private suspended = false;
  private transcriptVisible = true;
  setVisible(visible: boolean, transcriptVisible = visible) {
    this.transcriptVisible = transcriptVisible;
    this.visible = visible;
    this.model.setVisible(transcriptVisible);
    this.staging?.setVisible(transcriptVisible);
    this.reattachIfVisible();
  }
  private reattachIfVisible() {
    if (this.visible && this.suspended && this.intent === "view" && !this.model.readOnly)
      void this.open().catch(() => {});
  }
  readonly conversationId: string;
  private readonly draftAgent: string;
  private readonly draftCwd: string;
  isChat = $state(false);
  isSending = $state(false);
  promptFocusRequested = $state(false);
  pendingGoalAction = $state<ACPGoalAction | null>(null);
  goalActionError = $state<Error | null>(null);
  private setup = $state(false);
  private steering = $state(0);
  private localTurn: string | null = null;
  private turnOwner = $state<"local" | "remote" | null>(null);
  private localQueue = new Set<string>();
  private opening = $state(false);
  private openError = $state<Error | null>(null);
  restoringAgentExit = $state.raw<OwnedAgentExitError | null>(null);
  private opened = false;
  private openTask: Promise<void> | null = null;
  private closed = false;
  private serial = Promise.resolve();
  private priority: { id: string } | null = null;
  private pending = new SvelteMap<string, ACPPendingConfigOption>();
  private selected = new SvelteMap<string, string | boolean>();
  private selectedMode = $state<string | null>(null);
  private configRequest = 0;
  private failedDraft: string | null = null;
  private echoes = $state.raw<UserMessage[]>([]);
  private retryUnsent: (() => Promise<string | null>) | null = null;

  private uncertain: { id: string; finish: () => Promise<void> } | null = null;
  private attempts = new Map<string, { turn: string | null; ended: boolean; queued: boolean }>();
  private intent: ConversationOpen["intent"];
  private retryingOpen = $state(false);
  private busyRetry?: ReturnType<typeof setTimeout>;
  private expectedAgent?: string;
  private expectedCwd?: string;
  constructor(
    readonly services: SessionServices,
    input: ConversationOpen,
    isChat = false,
  ) {
    this.conversationId = input.conversationId;
    this.intent = input.intent;
    this.draftAgent = input.agentServer ?? "";
    this.draftCwd = input.cwd ?? "/";
    this.isChat = isChat;
    this.expectedAgent = input.expectedDraftAgentServer;
    this.expectedCwd = input.expectedDraftCwd;
    this.stream = new SessionStream(
      services.port,
      input.conversationId,
      (row, live) => this.reduce(row, live),
      (atHead) => {
        this.model.finishReplay();
        this.staging?.finishReplay();
        if (atHead) this.publishTurnOwner();
      },
      (storeChanged) => {
        this.model.dispose();
        this.staging?.dispose();
        // Same-store replay must still correlate pending commands with their rows.
        if (storeChanged) {
          this.echoes = [];
          this.retryUnsent = null;
          this.uncertain = null;
          this.localTurn = null;
          this.localQueue.clear();
          this.failedDraft = null;
          this.attempts.clear();
        }
        this.turnOwner = null;
        this.suspended = false;
        this.model = new SessionProjection();
        this.model.setVisible(this.transcriptVisible);
        this.staging = null;
      },
      (events) => {
        const rows = events.map(sessionRow);
        const model = new SessionProjection();
        model.seedBoundary(rows);
        model.setVisible(this.transcriptVisible);
        this.model.dispose();
        this.model = model;
        const state = rows.findLast((row) => row.kind === "sessionState");
        if (state?.kind === "sessionState") this.suspended = state.data.loadState === "idle";
      },
      (rows) => {
        if (!rows.length) {
          this.tailEvents = [];
          return;
        }
        const excerpt = new SessionProjection();
        excerpt.materializer.agentServer = this.model.binding?.agentServer;
        for (const row of rows) excerpt.reduce(sessionRow(row), false, undefined, true);
        excerpt.finishReplay();
        this.tailEvents = excerpt.events;
        excerpt.dispose();
      },
      () => this.model.olderHistory,
      () => {
        let older = new SessionProjection();
        let staged: SessionProjection | undefined;
        const target = this.model;
        return {
          seed: (rows) => older.seedBoundary(rows.map(sessionRow)),
          reduce: (event) => {
            const row = sessionRow(event);
            if (row.kind === "sessionBound" && row.data.legId === older.binding?.legId)
              staged = new SessionProjection();
            (staged ?? older).reduce(row, false, undefined, true);
            if (staged && (row.kind === "importCompleted" || row.kind === "historyRebased")) {
              staged.markReplacement();
              older = staged;
              staged = undefined;
            }
          },
          prepend: () => {
            if (target !== this.model) throw new Error("Conversation history replaced");
            return target.prependFromSources(older);
          },
        };
      },
      services.appState,
    );
  }

  private reduce(event: ConversationEventV2, live: boolean) {
    const row = sessionRow(event);
    if (
      row.kind === "sessionBound" &&
      row.data.legId === this.model.binding?.legId &&
      row.seq > 1
    ) {
      this.staging = new SessionProjection();
      this.staging.setVisible(this.transcriptVisible);
    }
    if (
      this.stream.hasOlder &&
      (live || !this.stream.pagedHistory) &&
      (row.kind === "legacyLeg" ||
        (this.staging && (row.kind === "historyRebased" || row.kind === "importCompleted")))
    )
      throw new HistoryBoundaryChanged("Partial history crossed a leg boundary");
    const model = this.staging ?? this.model;
    const oldTitle = model.sessionInfo?.title;
    const previousTarget = model.pendingHandoff?.targetAgentServer;
    const lastEcho = this.echoes.at(-1);
    const confirmsEcho =
      row.kind === "userMessage" &&
      lastEcho &&
      (row.data.commandId === lastEcho.messageId ||
        ("messageId" in row.data && row.data.messageId === lastEcho.messageId));
    model.reduce(row, live && !this.staging, confirmsEcho ? this.echoes : undefined, !live);
    if (confirmsEcho) this.echoes = [];
    if (
      live &&
      this.retryUnsent &&
      (row.kind === "turnStarted" ||
        row.kind === "sessionBound" ||
        previousTarget !== model.pendingHandoff?.targetAgentServer)
    ) {
      this.retryUnsent = null;
      this.echoes = [];
    }

    if (row.kind === "sessionState") {
      this.suspended = row.data.loadState === "idle";
      if (live && !this.staging) this.reattachIfVisible();
    }
    if (row.kind === "turnStarted" || row.kind === "sessionBound") {
      this.attachedPermissions.clear();
      this.waitingAfterInteraction = false;
      this.interruptedFormTurn = null;
    }
    // On a tab attached to a remote turn already waiting on permission, the
    // oracle retains the yellow tab indicator when that permission settles.
    // The card and the shared sidebar continue to follow the actual waiter.
    if (row.kind === "approvalRequested" && !live && row.data.approval.kind === "permission")
      this.attachedPermissions.add(row.seq);
    if (row.kind === "approvalResolved" && this.attachedPermissions.delete(row.data.requestSeq))
      this.waitingAfterInteraction = live && row.data.reason === "answered";
    if (row.kind === "turnEnded" && this.interruptedFormTurn === row.data.turnId) {
      this.waitingAfterInteraction = row.data.status === "cancelled";
      this.interruptedFormTurn = null;
    }
    if (live && row.kind === "turnStarted") this.clearAgentExit();

    if (row.kind === "sessionBound" || previousTarget !== model.pendingHandoff?.targetAgentServer) {
      this.selected.clear();
      this.selectedMode = null;
    }
    if (this.staging && (row.kind === "historyRebased" || row.kind === "importCompleted")) {
      this.model.dispose();
      this.staging.markReplacement();
      this.model = this.staging;
      this.staging = null;
    }
    if (row.kind === "userMessage" || row.kind === "queueChanged") {
      const attempt = this.attempts.get(row.data.commandId);
      if (row.kind === "queueChanged" && row.data.action === "added" && attempt) {
        attempt.queued = true;
        this.localQueue.add(row.data.commandId);
      }
      if (row.kind === "queueChanged" && row.data.action === "dropped")
        this.localQueue.delete(row.data.commandId);
      if (row.kind === "userMessage") {
        if (attempt) attempt.turn = row.data.turnId;
        const localQueued = this.localQueue.delete(row.data.commandId);
        if ((attempt || localQueued) && row.data.dispatch !== "steer")
          this.localTurn = row.data.turnId;
      }
    }
    if (row.kind === "turnEnded" && this.localTurn === row.data.turnId) {
      if (live && model.promptError && isAuthRequiredError(model.promptError.error)) {
        this.services.agents.markAuthRequired(this.agentServer);
        model.promptError = null;
      }
      this.localTurn = null;
      if (
        live &&
        !this.staging &&
        row.data.status === "completed" &&
        !this.queuedPrompts.length &&
        model.binding
      )
        this.services.localCompletion(model.binding, row.seq);
    }
    if (row.kind === "turnEnded")
      for (const attempt of this.attempts.values())
        if (attempt.turn === row.data.turnId) attempt.ended = true;
    if (row.kind === "sessionBound" && this.intent === "draft") this.intent = "view";
    if (row.kind === "sessionBound")
      this.services.debug?.capture.bindConversationSession(
        row.data.agentServer,
        this.conversationId,
        row.data.sessionId,
      );
    if (!live || this.staging) return;
    this.publishTurnOwner();
    if (row.kind === "turnEnded" && !("queuePending" in row.data && row.data.queuePending))
      void this.services.debug?.refreshAfterTurn(this.agentServer, this.conversationId);
    const detail = {
      sessionId: this.sessionId,
      conversationId: this.conversationId,
      agentServer: this.agentServer,
      cwd: this.cwd,
      workspacePath: this.isChat
        ? ACP_CHAT_WORKSPACE_PATH
        : draftScope(get(this.services.appState), this.cwd, this.isChat).workspace,
    };
    const emit = (name: string, extra = {}) =>
      this.services.emitter.dispatchEvent(
        new CustomEvent(name, { detail: { ...detail, ...extra } }),
      );
    if (row.kind === "sessionBound")
      emit(ACP_SESSION_NEW_EVENT, { workingDirectories: row.data.workingDirectories });
    if (row.kind === "turnStarted") emit(ACP_SESSION_TURN_EVENT);
    if (row.kind === "turnEnded" && row.data.status === "completed" && !this.queuedPrompts.length)
      emit(ACP_SESSION_TURN_COMPLETED_EVENT);
    if (oldTitle !== this.sessionInfo?.title && this.sessionInfo?.title)
      emit(ACP_SESSION_TITLE_EVENT, { title: this.sessionInfo.title });
  }

  localDebug = false;
  private debugPermissions: ACPPendingPermissionRequest[] = [];
  installDebug(dump: ReturnType<typeof import("./debugReplay").materializeLocalDebugDump>) {
    this.localDebug = true;
    this.opened = true;
    this.model.readOnly = true;
    this.model.sessionInfo = dump.sessionInfo;
    this.model.events = dump.events;
    this.model.turns = dump.turns;
    this.model.plan = dump.plan;
    this.debugPermissions = dump.pendingPermissionRequests;
  }
  predecessor?: Promise<boolean>;
  private precedingOpenFailed = false;
  needsIntent(intent: ConversationOpen["intent"]) {
    return (
      intent !== this.intent &&
      !this.localDebug &&
      !(this.intent === "view" && intent === "inspect")
    );
  }
  async open(): Promise<void> {
    if (this.closed) throw new Error("Session closed");
    if (this.openTask) return this.openTask;
    if (this.opened && (!this.suspended || this.intent === "inspect")) return;
    this.opening = true;
    const exit = this.services.agents.nonSessionErrorFor(this.agentServer);
    this.restoringAgentExit =
      this.intent === "view" && exit instanceof OwnedAgentExitError ? exit : null;
    this.openError = null;
    this.openTask = this.performOpen()
      .catch((e) => {
        if (ownedErrorReason(e) === "BUSY" && !this.closed) {
          this.retryingOpen = true;
          clearTimeout(this.busyRetry);
          this.busyRetry = setTimeout(() => {
            if (!this.closed) void this.reopen().catch(() => {});
          }, 1000);
        } else this.openError = normalizeACPError(e);
        throw e;
      })
      .finally(() => {
        this.openTask = null;
        this.restoringAgentExit = null;
        this.opening = false;
      });
    return this.openTask;
  }
  private async performOpen() {
    const generation = this.providerGeneration;
    const exit = this.restoringAgentExit;
    if ((await this.predecessor) === false) this.precedingOpenFailed = true;
    this.predecessor = undefined;
    if (this.closed) throw new Error("Session closed");
    const beforeOpen = this.stream.cursor;
    const draft = this.intent === "draft";
    if (!draft)
      await this.services.debug?.prepareConversation(this.agentServer, this.conversationId);
    const params: ConversationOpen = {
      conversationId: this.conversationId,
      intent: this.intent,
    };
    if (draft) {
      params.agentServer = this.draftAgent;
      if (!this.expectedAgent || this.precedingOpenFailed) {
        params.cwd = this.draftCwd;
        Object.assign(params, draftScope(get(this.services.appState), this.cwd, this.isChat));
      }
      if (!this.precedingOpenFailed) {
        if (this.expectedAgent) params.expectedDraftAgentServer = this.expectedAgent;
        if (this.expectedCwd) params.expectedDraftCwd = this.expectedCwd;
      }
    }
    const reply = await this.services.port.methods.open(params).catch(async (error) => {
      // A lost response may have left the old draft in storage. Creation is
      // guarded by the helper, then switching compares the original agent or directory.
      if (
        !this.precedingOpenFailed ||
        (!this.expectedAgent && !this.expectedCwd) ||
        ownedErrorReason(error) !== "ID_CONFLICT"
      )
        throw error;
      if (this.expectedCwd)
        return this.services.port.methods.open({ ...params, expectedDraftCwd: this.expectedCwd });
      return this.services.port.methods.open({
        conversationId: this.conversationId,
        intent: "draft",
        agentServer: this.draftAgent,
        expectedDraftAgentServer: this.expectedAgent,
      });
    });
    this.precedingOpenFailed = false;
    this.expectedAgent = undefined;
    this.expectedCwd = undefined;
    if (this.closed) throw new Error("Session closed");
    if (draft)
      await this.services.debug?.prepareConversation(this.agentServer, this.conversationId);
    await this.stream.connect();
    await this.stream.waitFor(() => this.stream.ready);
    if (this.model.binding) this.intent = this.intent === "inspect" ? "inspect" : "view";
    if (!this.model.binding && reply.binding) this.model.bind(reply.binding, this.conversationId);
    if (this.model.lastStateSeq <= beforeOpen) {
      this.model.setHistoryFailure(reply.state);
      this.model.setImporting(reply.state.historyState === "loading");
      this.model.readOnly = reply.readOnly;
      this.model.supportsSteer = reply.state.capabilities.steer;
      this.suspended = reply.state.loadState === "idle";
    }
    if (this.sessionInfo)
      this.model.sessionInfo = { ...this.sessionInfo, readOnly: this.model.readOnly };
    if (
      params.intent === "view" &&
      reply.binding &&
      reply.state.loadState === "ready" &&
      !reply.readOnly &&
      exit instanceof OwnedAgentExitError &&
      this.services.agents.nonSessionErrorFor(reply.binding.agentServer) === exit
    ) {
      this.services.agents.clearNonSessionError(reply.binding.agentServer);
    }
    this.opened = generation === this.providerGeneration;
    clearTimeout(this.busyRetry);
    this.retryingOpen = false;
  }
  async reopen(intent = this.intent) {
    if (this.localDebug) return;
    if (this.openTask) await this.openTask.catch(() => {});
    this.intent = intent;
    this.opened = false;
    await this.open();
  }
  get persisted() {
    return this.opened || this.intent !== "draft";
  }
  get evictableDraft() {
    return (
      this.intent === "draft" &&
      this.opened &&
      !this.selected.size &&
      !this.selectedMode &&
      !this.pendingHandoff
    );
  }
  get persistenceStarted() {
    return this.persisted || !!this.openTask;
  }
  // A failed save may already have committed. Preserve that distinction
  // from a draft that has never been sent to the helper.
  draftSaveResult(): Promise<boolean> | undefined {
    if (this.openTask)
      return this.openTask.then(
        () => true,
        () => false,
      );
    if (this.persisted) return Promise.resolve(true);
    if (this.openError || this.retryingOpen) return Promise.resolve(false);
  }
  copyDraftSelectionsFrom(previous: OwnedChatSession) {
    for (const [key, value] of previous.selected) this.selected.set(key, value);
    this.selectedMode = previous.selectedMode;
  }
  persistPendingConversation() {
    if (this.persistenceStarted) return;
    void this.open().catch(() => {});
  }
  get sessionId() {
    return this.pendingHandoff
      ? null
      : (this.model.binding?.sessionId ?? this.model.sessionInfo?.sessionId ?? null);
  }
  get agentServer() {
    return (
      this.pendingHandoff?.targetAgentServer ?? this.model.binding?.agentServer ?? this.draftAgent
    );
  }
  get cwd() {
    return this.model.binding?.cwd ?? this.draftCwd;
  }
  get pendingConversationId() {
    return this.sessionId ? null : this.conversationId;
  }
  get pendingCwd() {
    return this.sessionId ? null : this.cwd;
  }
  get sessionInfo() {
    if (this.pendingHandoff) return null;
    if (this.intent === "inspect" && this.model.sessionInfo && !this.model.sessionInfo.readOnly)
      return { ...this.model.sessionInfo, readOnly: true };
    return this.model.sessionInfo;
  }
  get loadState(): PublicSession["loadState"] {
    const err = this.stream.error ?? this.openError ?? this.model.historyFailure;
    if (err) return failure(err);
    // Saving a local draft while typing leaves the composer mounted.
    if (this.blockingHistory || this.setup || (this.opening && this.intent !== "draft"))
      return loading;
    if (!this.sessionId) return this.promptError ? failure(this.promptError.error) : waiting;
    return success({
      sessionId: this.sessionId,
      sessionInfo: this.sessionInfo,
      agentServer: this.agentServer,
      events: this.events,
      plan: this.plan,
      configOptions: this.configOptions,
      availableCommands: this.availableCommands,
      modes: this.modes,
    });
  }
  get setupStatus() {
    return this.setup ? "Starting ACP agent..." : null;
  }
  get isPromptActive() {
    return this.isPrompting || this.steering > 0;
  }
  // Keep replay-local turn and command bookkeeping off the composer until the head.
  private publishTurnOwner() {
    const turn = this.model.activeTurnId;
    this.turnOwner = turn === null ? null : turn === this.localTurn ? "local" : "remote";
  }
  get isRemoteWorking() {
    return this.turnOwner === "remote";
  }
  get isPrompting() {
    return this.turnOwner === "local";
  }
  get canEnqueuePrompt() {
    return (
      this.stream.ready &&
      this.turnOwner !== null &&
      this.model.activeTurnId !== null &&
      !this.staging &&
      !this.model.readOnly &&
      !this.model.historyFailure &&
      this.intent !== "inspect"
    );
  }
  get canSteerPrompt() {
    return (
      this.canEnqueuePrompt &&
      (this.model.supportsSteer ?? this.services.agents.supportsSteering(this.agentServer))
    );
  }
  get handoffTargetAgentServer() {
    return this.handoffBusy;
  }
  private handoffBusy = $state<string | null>(null);
  get pendingPermissionRequests() {
    if (this.localDebug) return this.debugPermissions;
    return this.sessionId ? this.services.permissions(this.sessionId, this.agentServer) : [];
  }
  get queuedPrompt() {
    return this.queuedPrompts[0] ?? null;
  }
  requestPromptFocus() {
    this.promptFocusRequested = true;
  }
  consumePromptFocusRequest() {
    const value = this.promptFocusRequested;
    this.promptFocusRequested = false;
    return value;
  }
  clearPromptSuggestion() {
    this.model.promptSuggestion = null;
  }
  setGoal(goal: PublicSession["goal"]) {
    this.model.goal = goal;
  }
  get usage() {
    return this.model.usage;
  }
  get metadata() {
    return this.model.metadata;
  }
  get compacting() {
    return this.model.compacting;
  }
  private get blockingHistory() {
    return this.stream.loadingHistory || this.model.historyReloadPending;
  }
  get historyStart() {
    return this.stream.historyStart;
  }
  get fillingInitialWindow() {
    return this.stream.fillingInitialWindow || this.tailEvents.length > 0;
  }
  get hasOlder() {
    return this.stream.hasOlder;
  }
  get appliedLeg() {
    return this.model.binding?.legId;
  }
  get appliedAt() {
    return this.stream.appliedAt;
  }
  get initialWindowPublished() {
    return this.stream.publishedHead;
  }
  get appliedSeq() {
    // Local debug transcripts have no subscription or applied cursor.
    if (this.localDebug) return undefined;
    return this.stream.ready ? this.stream.cursor : 0;
  }
  private tailEvents = $state.raw<PublicSession["events"]>([]);
  get events(): PublicSession["events"] {
    if (this.blockingHistory) return this.tailEvents;
    const staged = this.pendingHandoff;
    const events = staged
      ? [
          ...this.model.events,
          {
            eventKind: "handoff" as const,
            sourceAgentServer: staged.sourceAgentServer,
            sourceSessionId: staged.sourceSessionId,
            targetAgentServer: staged.targetAgentServer,
            createdAt: staged.createdAt,
          },
        ]
      : this.model.events;
    return this.echoes.length ? [...events, ...this.echoes] : events;
  }
  get loadingOlder() {
    return this.stream.loadingOlder;
  }
  get activeTurnId() {
    return this.model.activeTurnId;
  }
  eventRowId(index: number) {
    return this.model.eventRowId(index);
  }
  get prependedEvents() {
    return this.model.prependedEvents;
  }
  loadOlder() {
    return this.stream.loadOlder();
  }
  get turns() {
    return this.model.turns;
  }
  get plan() {
    return this.model.plan;
  }
  get pendingHandoff() {
    return this.model.pendingHandoff;
  }
  get configOptions() {
    return this.pendingHandoff
      ? this.draftConfigOptions(
          this.services.agents.cachedConfigFor(this.agentServer)?.configOptions ?? [],
        )
      : this.model.configOptions;
  }
  get modes() {
    if (!this.pendingHandoff) return this.model.modes;
    const modes = syncModeFromConfigOptions(
      this.services.agents.cachedConfigFor(this.agentServer)?.modes ?? null,
      this.configOptions,
    );
    return this.selectedMode ? updateSessionModeValue(modes, this.selectedMode) : modes;
  }
  get availableCommands() {
    return this.pendingHandoff
      ? this.services.agents.cachedAvailableCommands(this.agentServer)
      : this.model.availableCommands;
  }
  get activeTurnStartIndex() {
    return this.model.activeTurnStartIndex;
  }
  get goal() {
    return this.model.goal;
  }
  get promptSuggestion() {
    return this.model.promptSuggestion;
  }
  private clearAgentExit() {
    if (this.services.agents.nonSessionErrorFor(this.agentServer) instanceof OwnedAgentExitError)
      this.services.agents.clearNonSessionError(this.agentServer);
  }
  get promptError() {
    if (this.services.agents.nonSessionErrorFor(this.agentServer) instanceof OwnedAgentExitError)
      return null;
    return this.model.promptError;
  }
  get restoredWithoutHistory() {
    return this.model.restoredWithoutHistory;
  }
  get historyReloadPending() {
    return this.retryingOpen || this.model.historyReloadPending;
  }
  get queuedPrompts() {
    return this.model.queuedPrompts;
  }
  send(...args: Parameters<PublicSession["send"]>) {
    return this.scheduleSend(true, ...args);
  }
  async sendFollowUp(text: string) {
    // A child composer can queue more input as soon as this turn is admitted.
    // Subsequent turn failures are still projected on the parent session.
    return (await this.scheduleSend(false, text, undefined)) !== null;
  }
  private scheduleSend(waitForTurn: boolean, ...args: Parameters<PublicSession["send"]>) {
    const result = this.serial.then(() => this.sendCore(waitForTurn, ...args));
    this.serial = result.then(
      () => {},
      () => {},
    );
    return result;
  }
  private command() {
    return { conversationId: this.conversationId, commandId: crypto.randomUUID() };
  }
  private async submit(
    call: (command: ReturnType<OwnedChatSession["command"]>) => Promise<ConversationAck>,
  ) {
    await this.writable();
    const command = this.command();
    await this.receipt(command.commandId, () => call(command));
  }
  private async writable(retryingFailedTurn = false) {
    if (this.closed) throw new Error("Session closed");
    if (this.stream.error) throw this.stream.error;
    if (this.localDebug) throw new Error("Read-only local transcript");
    // A retry restores its failed turn itself. Reopening a still-subscribed
    // view here would load the provider immediately before retry restarts it.
    if (!(retryingFailedTurn && this.model.failedTurnId && this.stream.ready)) await this.open();
    await this.stream.waitFor(() => this.stream.ready);
    if (this.model.readOnly || this.intent === "inspect")
      throw new Error("Conversation is read-only");
    if (this.model.historyFailure) throw this.model.historyFailure;
  }
  private async receipt(id: string, call: () => Promise<ConversationAck>, signal?: AbortSignal) {
    if (this.closed) throw new Error("Session closed");
    if (this.stream.error || !this.stream.ready)
      throw this.stream.error ?? new Error("Conversation is reconnecting");
    const ack = await call();
    if (signal?.aborted || this.closed) return;
    if (ack.commandId !== id || !Number.isSafeInteger(ack.seq) || ack.seq < 1)
      throw new Error("Invalid command receipt");
    await this.stream.waitFor(() => this.stream.cursor >= ack.seq, signal);
  }
  private async sendCore(
    waitForTurn: boolean,
    text: string,
    sandboxDefinitionId: string | undefined,
    newSessionMeta?: Record<string, unknown>,
    cwd = "",
    content = textPromptContent(text),
    routed?: Parameters<PublicSession["send"]>[5],
  ): Promise<string | null> {
    if (this.closed || this.localDebug || this.model.readOnly || this.stream.error) return null;
    const draft = !this.sessionId;
    const displayContent = withoutHostContextBlocks(content);
    const store = this.services.port.storeId;
    const leg = this.model.binding?.legId;
    const target = this.pendingHandoff?.targetAgentServer;
    const checkDestination = () => {
      if (
        store !== this.services.port.storeId ||
        leg !== this.model.binding?.legId ||
        target !== this.pendingHandoff?.targetAgentServer
      )
        throw new Error("Conversation changed. Send a new message to continue.");
    };
    const send = async (): Promise<string | null> => {
      // A definitive rejection can have a durable error receipt and an
      // expired upload. An explicit resend starts a fresh command for the
      // same content. Unknown delivery still replays the original receipt.
      const cmd = routed
        ? { conversationId: this.conversationId, commandId: routed.commandId }
        : this.command();
      this.echoes = [
        { eventKind: "user_message", messageId: cmd.commandId, content: displayContent },
      ];
      // A new explicit prompt supersedes the previous prompt's retry.
      // Its delayed receipt must never be replayed for the new echo.
      if (this.uncertain) {
        this.attempts.delete(this.uncertain.id);
        this.uncertain = null;
      }
      let submitted = false;
      this.failedDraft = null;
      this.isSending = true;
      this.setup = draft;
      this.retryUnsent = null;

      this.model.promptError = null;
      this.model.promptSuggestion = null;
      try {
        await this.writable();
        // A disconnected pane may have closed after admission but before its acknowledgement.
        const prior =
          routed &&
          this.model.events.find(
            (event): event is UserMessage =>
              event.eventKind === "user_message" && event.messageId === cmd.commandId,
          );
        if (prior) {
          this.echoes = this.echoes.filter((echo) => echo.messageId !== cmd.commandId);
          if (!isEqual(withoutHostContextBlocks(prior.content), displayContent)) {
            throw new Error(
              "The original prompt was accepted. Open the destination conversation to send your edits.",
            );
          }
          return this.conversationId;
        }
        checkDestination();
        const first = draft
          ? await firstPrompt(
              this.services,
              this.services.agents,
              this.services.isClaudeAgent,
              this,
              content,
              newSessionMeta,
            )
          : { content, newSessionMeta };
        const payload = await prepareContent(
          this.services.port,
          this.conversationId,
          first.content,
          this.services.appState,
        );
        checkDestination();
        const args = {
          ...cmd,
          ...payload,
          text,
          dispatch: "start" as const,
          draftTitleReset:
            !draft && !this.isChat
              ? this.services.draftTitleReset?.(this.conversationId)
              : undefined,
          cwd: cwd || this.cwd,
          sandboxDefinitionId,
          newSessionMeta: first.newSessionMeta,
          ...(draft && (this.selected.size || this.selectedMode)
            ? {
                draftConfig: {
                  selections: Object.fromEntries(this.selected),
                  ...(this.selectedMode ? { modeId: this.selectedMode } : {}),
                },
              }
            : {}),
          ...(routed && { draftConfig: routed.draftConfig }),
        };
        this.setup = false;
        submitted = true;
        await this.sendPrepared(args, first.content, waitForTurn && !routed, (id) => {
          // This can be the first reply or a rejection discovered while
          // recovering a lost reply. Both belong to this prompt alone.
          if (!this.echoes.some((e) => e.messageId === id)) return;
          if (draft) this.failedDraft = id;
          else this.retryUnsent = send;
        });
        return routed || !waitForTurn ? this.conversationId : draft ? this.sessionId : null;
      } catch (error) {
        if (routed && ownedErrorReason(error) === "AGENT_REJECTED") {
          this.echoes = this.echoes.filter((echo) => echo.messageId !== cmd.commandId);
          throw new RejectedFirstPrompt(cmd.commandId, normalizeACPError(error).message);
        }
        if (isAuthRequiredError(normalizeACPError(error))) {
          this.services.agents.markAuthRequired(this.agentServer);
          this.model.promptError = null;
          return null;
        }
        if (!submitted) this.retryUnsent = send;
        this.model.promptError = { error: normalizeACPError(error), prompt: text, content };
        return null;
      } finally {
        this.isSending = false;
        this.setup = false;
      }
    };
    return send();
  }

  private sendPrepared(
    args: Parameters<typeof sessionMethods.sendBlocks>[0],
    content: Parameters<typeof prepareContent>[2],
    settle: boolean,
    onRejected?: (id: string) => void,
  ) {
    return this.promptAttempt(
      args.commandId,
      () => this.services.port.methods.sendBlocks(args),
      settle,
      args.uploadHandle
        ? async () => {
            const upload = await prepareContent(
              this.services.port,
              this.conversationId,
              content,
              this.services.appState,
            );
            const commandId = crypto.randomUUID();
            this.echoes = this.echoes.map((echo) =>
              echo.messageId === args.commandId ? { ...echo, messageId: commandId } : echo,
            );
            this.uncertain = null;
            await this.sendPrepared(
              { ...args, uploadHandle: undefined, ...upload, commandId },
              content,
              settle,
              onRejected,
            );
          }
        : undefined,
      onRejected,
    );
  }

  private async promptAttempt(
    id: string,
    call: () => Promise<ConversationAck>,
    settle: boolean,
    renewUpload?: () => Promise<void>,
    onRejected?: (id: string) => void,
  ) {
    const attempt = { turn: null as string | null, ended: false, queued: false };
    this.attempts.set(id, attempt);
    const store = this.services.port.storeId;
    const finish = async () => {
      if (store !== this.services.port.storeId) throw new Error("Conversation store changed");
      const stop = new AbortController();
      const rewinds = this.stream.cursorRewinds;
      // A restored ledger may have rolled back the admitted turn itself.
      // Wait for replay to finish before deciding its terminal row is gone.
      const settled = () =>
        attempt.ended ||
        (attempt.turn !== null &&
          this.stream.cursorRewinds !== rewinds &&
          this.stream.ready &&
          this.activeTurnId !== attempt.turn);
      try {
        const ack = this.receipt(id, call, stop.signal);
        // A correlated terminal row also proves admission. A delayed RPC
        // reply must not keep the composer busy after the turn has settled.
        if (settle) await Promise.race([ack, this.stream.waitFor(settled, stop.signal)]);
        else await ack;
      } catch (error) {
        if (isRpcReply(error) && ownedErrorReason(error) !== "DELIVERY_UNKNOWN") {
          if (this.uncertain?.finish === finish) {
            this.attempts.delete(id);
            this.uncertain = null;
            if (
              renewUpload &&
              ownedErrorReason(error) === "NOT_FOUND" &&
              !attempt.turn &&
              !attempt.queued
            ) {
              // The helper checked the command receipt before looking up the
              // endpoint-owned upload. Only now is a new command safe.
              this.uncertain = {
                id,
                finish: async () => {
                  if (store !== this.services.port.storeId)
                    throw new Error("Conversation store changed");
                  await renewUpload();
                },
              };
              await this.uncertain.finish();
              return;
            }
          }
          if (!attempt.turn && !attempt.queued) onRejected?.(id);
          throw error;
        }
        if (!attempt.turn && !attempt.queued) {
          this.uncertain = { id, finish };
          throw error;
        }
      } finally {
        stop.abort();
      }
      if (settle) {
        await this.stream.waitFor(settled);
        if (!attempt.ended) {
          attempt.turn = null;
          this.uncertain = { id, finish };
          throw new Error("Conversation history changed before the turn settled");
        }
      }
      this.attempts.delete(id);
      if (this.uncertain?.finish === finish) this.uncertain = null;
    };
    try {
      await finish();
    } catch (error) {
      if (this.uncertain?.finish !== finish) this.attempts.delete(id);
      throw error;
    }
    return attempt;
  }

  private async sendBusy(
    dispatch: "queue" | "steer",
    p: ACPQueuedPrompt,
  ): Promise<ACPSteerOutcome | null> {
    const turn = this.model.activeTurnId;
    if (!turn || (dispatch === "steer" && this.model.supportsSteer === false)) return null;
    const generation = this.providerGeneration;
    try {
      await this.writable();
      const cmd = this.command();
      const payload = await prepareContent(
        this.services.port,
        this.conversationId,
        p.content,
        this.services.appState,
      );
      const params = {
        ...cmd,
        ...payload,
        dispatch,
        text: p.text,
        cwd: p.cwd || this.cwd,
        sandboxDefinitionId: p.sandboxDefinitionId,
        newSessionMeta: p.newSessionMeta,
        ...(dispatch === "steer" ? { turnId: turn } : {}),
        ...(p.id ? { itemId: p.id } : {}),
      };
      const attempt = await this.sendPrepared(params, p.content, false);
      if (generation !== this.providerGeneration) return null;
      return attempt.queued
        ? "promptRequired"
        : attempt.turn !== turn
          ? "startedNewTurn"
          : "injected";
    } catch (error) {
      if (generation !== this.providerGeneration) return null;
      this.model.promptError = {
        error: normalizeACPError(error),
        prompt: p.text,
        content: p.content,
      };
      return null;
    }
  }
  enqueuePrompt(p: ACPQueuedPrompt) {
    if (!this.canEnqueuePrompt) throw new Error("Cannot enqueue prompt");
    this.clearPromptSuggestion();
    return this.sendBusy("queue", p).then((outcome) => outcome !== null);
  }
  async steerPrompt(text: string, content = textPromptContent(text)) {
    const generation = this.providerGeneration;
    this.steering++;
    try {
      return await this.sendBusy("steer", { text, content, cwd: this.cwd });
    } finally {
      if (generation === this.providerGeneration) this.steering--;
    }
  }
  private async updateQueue(
    id: string | undefined,
    action: ConversationUpdateQueueAction,
    dispatchPolicy?: ConversationUpdateQueueDispatchPolicy,
  ) {
    const item = this.queuedPrompts.find((p) => p.id === (id ?? this.queuedPrompt?.id));
    if (!item?.id) return null;
    const cmd = this.command();
    const params = {
      ...cmd,
      itemId: item.id,
      expectedQueueRevision: this.model.queueRevision,
      action,
      dispatchPolicy,
      ...(action === "move" ? { beforeItemId: this.queuedPrompt?.id } : {}),
    };
    if (action === "move" && params.beforeItemId === item.id) return null;
    try {
      await this.writable();
      await this.receipt(cmd.commandId, () => this.services.port.methods.updateQueue(params));
      return item;
    } catch (error) {
      this.model.promptError = {
        error: normalizeACPError(error),
        prompt: item.text,
        content: item.content,
      };
      return null;
    }
  }
  clearQueuedPrompt(id?: string) {
    void this.updateQueue(id, "remove");
  }
  prioritizeQueuedPrompt(id?: string) {
    if (!id) return;
    // ChatPane pairs prioritization and interrupt synchronously. Submit the
    // pair as one checked mutation before promotion can select another item.
    const priority = { id };
    this.priority = priority;
    queueMicrotask(() => {
      if (this.priority !== priority) return;
      this.priority = null;
      void this.updateQueue(id, "move");
    });
  }
  sendQueuedPrompt(id?: string) {
    if (this.model.activeTurnId || this.isPromptActive || this.isSending || this.model.readOnly)
      throw new Error("Cannot send queued prompt while the session is busy");
    void this.updateQueue(id, "dispatch", "idle");
  }
  async steerQueuedPrompt(id?: string): Promise<ACPSteerOutcome | null> {
    if (this.model.supportsSteer === false) return null;
    const turn = this.model.activeTurnId;
    const item = await this.updateQueue(id, "dispatch", "steer");
    if (!item) return null;
    if (this.queuedPrompts.some((p) => p.id === item.id)) return "promptRequired";
    return turn === this.model.activeTurnId ? "injected" : "startedNewTurn";
  }
  private attachedPermissions = new Set<number>();
  private interruptedFormTurn: string | null = null;
  waitingAfterInteraction = $state(false);
  async cancel(options?: ACPSessionCancelOptions) {
    if (options?.declinedForm) this.interruptedFormTurn = this.model.activeTurnId;
    if (options?.sendQueuedPrompt && this.priority) {
      const { id } = this.priority;
      this.priority = null;
      await this.updateQueue(id, "dispatch", "interrupt");
      return;
    }
    const turnId = this.model.activeTurnId;
    if (!turnId) return;
    await this.submit((cmd) =>
      this.services.port.methods.cancelTurn({
        ...cmd,
        turnId,
        queuePolicy: options?.sendQueuedPrompt ? "drain" : "drop",
      }),
    );
  }

  private retryTask?: Promise<void>;
  private retry(intent: "restore" | "resend") {
    return (this.retryTask ??= this.performRetry(intent).finally(() => {
      this.retryTask = undefined;
    }));
  }

  private async performRetry(intent: "restore" | "resend") {
    if (intent === "restore" && (this.stream.error || this.model.historyFailure)) {
      await this.reopen();
      return;
    }
    if (this.retryUnsent && (intent === "resend" || !this.sessionId)) {
      await this.retryUnsent();
      return;
    }
    await this.writable(true);
    if (this.uncertain) {
      const previous = this.model.promptError;
      try {
        await this.uncertain.finish();
        if (this.model.promptError === previous) this.model.promptError = null;
      } catch (error) {
        if (!previous || this.model.promptError !== previous) throw error;
        this.model.promptError = { ...previous, error: normalizeACPError(error) };
      }
      return;
    }
    const failedTurnId = this.model.failedTurnId;
    const draftAttemptId = this.failedDraft;
    if (!failedTurnId && !draftAttemptId) {
      await this.reopen();
      return;
    }
    const cmd = this.command();
    const params = {
      ...cmd,
      intent,
      ...(draftAttemptId ? { draftAttemptId } : { failedTurnId: failedTurnId! }),
    };
    await this.promptAttempt(
      cmd.commandId,
      () => this.services.port.methods.retry(params),
      intent === "resend" || !!draftAttemptId,
    );
    this.failedDraft = null;
  }
  retryLastPrompt() {
    return this.retry("resend");
  }
  async retryAfterError() {
    const exit = this.services.agents.nonSessionErrorFor(this.agentServer);
    await this.retry("restore");
    if (exit === this.services.agents.nonSessionErrorFor(this.agentServer)) this.clearAgentExit();
  }

  private draftConfigOptions(options: PublicSession["configOptions"]) {
    const defaults = this.services.agents.defaultConfigOptionsFor(this.agentServer);
    const model = this.selected.get("model");
    const opts = applyDefaultConfigOptions(
      options,
      typeof model === "string" ? { ...defaults, model } : defaults,
    );
    return mergeConfigSelections(opts, this.selected);
  }
  applyCache() {
    if (this.model.binding) return;
    const cache = this.services.agents.cachedConfigFor(this.agentServer);
    if (!cache) return;
    const opts = this.draftConfigOptions(cache.configOptions);
    this.model.configOptions = opts;
    this.model.modes = syncModeFromConfigOptions(cache.modes ?? null, opts);
    this.model.availableCommands = cache.availableCommands ?? [];
    if (this.selectedMode) this.model.modes = updateSessionModeValue(this.modes, this.selectedMode);
    const target = this.planTarget;
    if (
      this.isPlanModeActive &&
      target?.exit &&
      !this.selected.has(target.id ?? "") &&
      !this.selectedMode
    ) {
      if (target.id)
        this.model.configOptions = updateConfigOptionValue(
          this.configOptions,
          target.id,
          target.exit,
        );
      else this.model.modes = updateSessionModeValue(this.modes, target.exit);
    }
  }
  private get planTarget() {
    for (const opt of [
      findCollaborationModeConfigOption(this.configOptions),
      findModeConfigOption(this.configOptions),
    ]) {
      const plan = opt && planValueForConfigOption(opt);
      if (opt && plan)
        return { id: opt.id, plan, exit: exitModeForConfigOption(opt), current: opt.currentValue };
    }
    return this.modes?.availableModes.some((m) => m.id === "plan")
      ? { id: null, plan: "plan", exit: exitModeForModes(this.modes), current: this.currentModeId }
      : null;
  }
  get currentModeId() {
    return (
      findModeConfigOption(this.configOptions)?.currentValue ?? this.modes?.currentModeId ?? null
    );
  }
  get availableModes() {
    return this.modes?.availableModes ?? [];
  }
  get isPlanModeActive() {
    const p = this.planTarget;
    return !!p && p.current === p.plan;
  }
  get canTogglePlanMode() {
    return this.planTarget !== null;
  }
  get planModeViaCollaboration() {
    const p = this.planTarget;
    return !!p?.id && p.id === findCollaborationModeConfigOption(this.configOptions)?.id;
  }
  get collaborationModeSurface() {
    return collaborationModeSurface(this.configOptions);
  }
  get hasPendingConfig() {
    return [...this.pending.values()].some((option) => !option.error);
  }
  pendingConfigOption(id: string) {
    return this.pending.get(id) ?? null;
  }
  private async configure(
    optionId: string | null,
    value: string | boolean,
    recordSelection = true,
  ) {
    const leg = this.model.binding?.legId;
    if (this.localDebug || this.model.readOnly) return;
    if (!leg || this.pendingHandoff) {
      if (recordSelection && optionId) {
        const option = this.configOptions.find((o) => o.id === optionId);
        this.services.agents.recordUserConfigSelection(this.agentServer, optionId, value, {
          persist: !!option && shouldPersistConfigSelection(option),
        });
      } else if (recordSelection && !optionId)
        this.services.agents.recordUserModeSelection(this.agentServer, String(value));
      if (optionId) {
        this.selected.set(optionId, value);
        if (optionId === "model" && typeof value === "string") {
          const defaults = this.services.agents.defaultConfigOptionsFor(this.agentServer);
          const options = applyDefaultConfigOptions(this.configOptions, {
            model: value,
            effort: defaults.effort ?? "",
            reasoning_effort: defaults.reasoning_effort ?? "",
          });
          for (const id of ["effort", "reasoning_effort"]) {
            const selection = this.selected.get(id);
            if (
              typeof selection === "string" &&
              !options.some((o) => o.id === id && optionHasValue(o, selection))
            )
              this.selected.delete(id);
          }
          this.model.configOptions = mergeConfigSelections(options, this.selected);
          return;
        }
        this.model.configOptions =
          typeof value === "boolean"
            ? updateBooleanConfigOptionValue(this.configOptions, optionId, value)
            : updateConfigOptionValue(this.configOptions, optionId, value);
      } else {
        this.selectedMode = String(value);
        this.model.modes = updateSessionModeValue(this.modes, String(value));
      }
      return;
    }
    const key = optionId ?? "mode";
    const pending = {
      configId: key,
      value: String(value),
      requestId: ++this.configRequest,
      error: null,
    };
    this.pending.set(key, pending);
    try {
      await this.submit((cmd) =>
        this.services.port.methods.configure({
          ...cmd,
          expectedLeg: leg,
          ...(optionId ? { optionId, value } : { modeId: String(value) }),
        }),
      );
      if (this.pending.get(key)?.requestId === pending.requestId) this.pending.delete(key);
    } catch (error) {
      if (this.pending.get(key)?.requestId === pending.requestId)
        this.pending.set(key, { ...pending, error: normalizeACPError(error) });
    }
  }
  setConfigOption(id: string, value: string, options?: { recordSelection?: boolean }) {
    return this.configure(id, value, options?.recordSelection);
  }
  setBooleanConfigOption(id: string, value: boolean, options?: { recordSelection?: boolean }) {
    return this.configure(id, value, options?.recordSelection);
  }
  setMode(mode: string) {
    return this.configure(null, mode);
  }
  async togglePlanMode() {
    const p = this.planTarget;
    if (!p) return;
    const next = this.isPlanModeActive ? p.exit : p.plan;
    if (next) await this.configure(p.id, next);
  }
  private providerGeneration = 0;
  handleAgentExit() {
    if (this.intent === "view") this.opened = false;
    ++this.providerGeneration;
    this.steering = 0;
    this.model.goal = null;
    this.pendingGoalAction = null;
    this.goalActionError = null;
  }
  private async goalAction(action: ACPGoalAction) {
    const leg = this.model.binding?.legId;
    if (!leg || this.pendingGoalAction) return;
    const generation = this.providerGeneration;
    this.pendingGoalAction = action;
    this.goalActionError = null;
    try {
      await this.submit((cmd) =>
        this.services.port.methods.goalAction({ ...cmd, expectedLeg: leg, action }),
      );
    } catch (e) {
      if (generation === this.providerGeneration) this.goalActionError = normalizeACPError(e);
      throw e;
    } finally {
      if (generation === this.providerGeneration) this.pendingGoalAction = null;
    }
  }
  pauseGoal() {
    return this.goalAction("pause");
  }
  resumeGoal() {
    return this.goalAction("resume");
  }
  clearGoal() {
    return this.goalAction("clear");
  }
  async handoff(target: string) {
    await this.writable();
    const b = this.model.binding;
    if (!b) throw new Error("Only a bound session can hand off");
    this.handoffBusy = target;
    try {
      if (target !== b.agentServer) {
        const staged = this.pendingHandoff;
        await this.services.agents.ensureCachedConfig(target, this.cwd);
        if (this.closed || this.model.binding?.legId !== b.legId || this.pendingHandoff !== staged)
          throw new Error("The active conversation changed while preparing the handoff");
      }
      while (this.stream.hasOlder) await this.stream.loadOlder("handoff");
      if (this.model.binding?.legId !== b.legId) throw new Error("Conversation binding changed");
      const cmd = this.command();
      const context = handoffContextContent(
        {
          ...b,
          title: this.sessionInfo?.title,
          events: this.events,
          plan: this.plan,
          metadata: this.metadata,
        },
        target,
        !!this.services.agents.promptCapabilitiesFor(target)?.embeddedContext,
      );
      const snapshot = JSON.parse(
        JSON.stringify({
          schemaVersion: 1,
          events: this.model.materializer.events.map(handoffSnapshotEvent),
          turns: this.model.materializer.turns.filter((t) => t.endIndex >= t.startIndex),
          plan: this.model.materializer.plan,
          context,
        }),
      );
      const sourceHeadSeq = this.stream.cursor;
      await this.receipt(cmd.commandId, () =>
        this.services.port.methods.stageHandoff({
          ...cmd,
          targetAgentServer: target,
          expectedLeg: b.legId,
          sourceHeadSeq,
          snapshot: snapshot as Parameters<
            typeof this.services.port.methods.stageHandoff
          >[0]["snapshot"],
        }),
      );
    } finally {
      this.handoffBusy = null;
    }
  }
  close() {
    clearTimeout(this.busyRetry);
    this.model.dispose();
    this.staging?.dispose();
    this.attempts.clear();
    this.uncertain = null;
    this.closed = true;
    this.stream.close();
  }
}
