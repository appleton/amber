import type {
  AvailableCommand,
  ContentBlock,
  Plan,
  SessionConfigOption,
  SessionModeState,
} from "@agentclientprotocol/sdk";
import type {
  ACPCompactionNotification,
  ConversationBinding,
  ConversationLegacyLeg,
  ConversationSessionState,
} from "@camber/helperapi/schemas";
import { DEFAULT_AGENT_SERVER, normalizeAgentServerName } from "../agentServers";
import { parseClaudePromptSuggestion, type ACPPromptSuggestion } from "../claudePromptSuggestions";
import { codexResumeWarningModel, handoffSnapshotEvent, isCodexServer } from "../codexNotice";
import { ACPError } from "../errors";
import {
  findModeConfigOption,
  syncModeFromConfigOptions,
  updateConfigOptionValue,
} from "../features/session/configOptions";
import { textPromptContent } from "../features/session/content";
import { AmberSessionExtensions } from "../features/session/extensions/AmberSessionExtensions.svelte";
import { materializeConversationHistory } from "../features/session/handoffHistory";
import {
  extractACPSessionMetadata,
  normalizeACPSessionMetadata,
  type ACPSessionMetadataSnapshot,
} from "../features/session/SessionMetadata";
import { parseInlineSessionTitle } from "../features/session/SessionTitles";
import { ACPSessionUsage } from "../features/session/SessionUsage.svelte";
import { ACP_USER_MESSAGE_STEER_META_KEY } from "../features/session/steering";
import { isAcpTranscriptBatchingEnabled } from "../features/session/transcriptBatching";
import type { ACPPromptError, ACPQueuedPrompt } from "../features/session/types";
import {
  parseClaudeGoalCommand,
  parseClaudeGoalUpdate,
  parseCodexGoalUpdate,
  type ACPGoalState,
} from "../goals";
import {
  applySessionInfoUpdate,
  mergeSeedSessionInfo,
  type ACPResolvedSessionInfo,
} from "../sessionInfo";
import {
  TurnMaterializer,
  getSessionUpdateMessageId,
  type SessionEvent,
  type TurnMetadata,
} from "../TurnMaterializer";
import {
  STANDARD_COMPACTION_NOTIFICATION,
  type TranscriptUpdate,
  type UserMessage,
} from "../types";
import type { SessionRow } from "./sessionEvents";
import { isRecord } from "./wire";

export class SessionProjection {
  binding = $state.raw<ConversationBinding | null>(null);
  sessionInfo = $state.raw<ACPResolvedSessionInfo | null>(null);
  events = $state<SessionEvent[]>([]);
  turns = $state<TurnMetadata[]>([]);
  plan = $state.raw<Plan | null>(null);
  activeTurnId = $state<string | null>(null);
  activeTurnStartIndex = $state<number | null>(null);
  configOptions = $state.raw<SessionConfigOption[]>([]);
  modes = $state.raw<SessionModeState | null>(null);
  availableCommands = $state.raw<AvailableCommand[]>([]);
  readOnly = $state(false);
  supportsSteer = $state<boolean | undefined>(undefined);
  restoredWithoutHistory = $state(false);
  historyReloadPending = $state(false);
  lastStateSeq = 0;
  historyFailure = $state<Error | null>(null);
  pendingHandoff = $state.raw<{
    targetAgentServer: string;
    createdAt: string;
    sourceAgentServer: string;
    sourceSessionId: string;
  } | null>(null);
  goal = $state.raw<ACPGoalState | null>(null);
  promptSuggestion = $state.raw<ACPPromptSuggestion | null>(null);
  promptError = $state.raw<ACPPromptError | null>(null);
  failedTurnId: string | null = null;
  interrupted = false;
  queueRevision = 0;
  queuedPrompts = $state.raw<ACPQueuedPrompt[]>([]);
  readonly usageState = new ACPSessionUsage();
  readonly extension = new AmberSessionExtensions();
  private standardCompacting = $state(false);
  get compacting() {
    return this.standardCompacting || (this.camberAgent() && this.extension.compacting);
  }
  // Like the legacy session, apply Amber's own extensions only to the
  // default Poolside agent. Other agents' _poolside frames stay in history.
  private camberAgent() {
    return normalizeAgentServerName(this.binding?.agentServer ?? "") === DEFAULT_AGENT_SERVER;
  }
  get usage() {
    return this.usageState.value;
  }
  private partialHistory = false;
  private summaryMetadata = $state.raw<ACPSessionMetadataSnapshot | null>(null);
  metadata = $derived.by(
    () =>
      this.summaryMetadata ??
      extractACPSessionMetadata(this.events, { projectPath: this.sessionInfo?.cwd }),
  );
  materializer = new TurnMaterializer("complete");
  private prefix = materializeConversationHistory({});
  private legs = new Map<string, ConversationLegacyLeg>();
  // Only full rows read after the seed are authoritative when an older page
  // supplies the bodies of frozen legs. Rebase replaces the entire leg list.
  private fullLegs = new Set<string>();
  private replacedLegs = false;
  private replacedTranscript = false;
  private replacedProjection = false;
  get olderHistory() {
    if (this.replacedProjection || (this.replacedTranscript && this.replacedLegs)) return "none";
    return this.replacedTranscript ? "legs" : "all";
  }
  markReplacement() {
    this.replacedProjection = true;
  }
  private seen = new Set<string>();
  private fallbackGoal = false;
  private importedLeg = false;
  private firstDraftTurn = false;
  private draftTurnStartedAt: string | undefined;
  private lastPrompt = { prompt: "", content: [] as ContentBlock[] };
  private titleParsed = false;
  // Codex reports its process default before the helper re-applies the saved
  // session model. Keep the raw notification in history and reconcile this
  // diagnostic against the provider's next configuration before the turn.
  private resumeWarning?: { model: string; update: TranscriptUpdate; confirmed: boolean };
  private reconcileResumeModel() {
    if (!this.resumeWarning) return;
    const model = this.configOptions.find(
      (option) => option.category === "model" || option.id === "model",
    );
    this.resumeWarning.confirmed = model?.currentValue === this.resumeWarning.model;
  }
  private approvalRows = new Map<number, string | undefined>();
  private lastSteer: { id: string; text: string; content: ContentBlock[] } | null = null;

  bind(b: ConversationBinding, conversationId: string) {
    this.binding = b;
    this.materializer.agentServer = b.agentServer;
    this.sessionInfo = mergeSeedSessionInfo(b.sessionId, b.cwd, {
      ...this.sessionInfo,
      sessionId: b.sessionId,
      cwd: b.cwd,
      conversationId,
      readOnly: this.readOnly,
    });
  }

  seedBoundary(rows: SessionRow[]) {
    this.partialHistory = true;
    for (const row of rows) this.reduce(row, false, undefined, true);
    this.firstDraftTurn = false;
    this.restoredWithoutHistory = false;
    this.titleParsed = true;
    this.materializer.cancelOpenCompactions();
    this.extension.endTurn();
    this.prefix.events.push(
      ...this.materializer.events.filter((event) => event.eventKind === "compaction"),
    );
    this.materializer.discardBoundaryEvents();
    this.fullLegs.clear();
    this.replacedLegs = this.replacedTranscript = false;
  }
  prependedEvents = $state(0);
  private rowIds: number[] = [];
  private nextRowId = 0;
  private firstRowId = 0;
  eventRowId(index: number) {
    return this.rowIds[index] ?? this.nextRowId + index - this.rowIds.length;
  }
  *prependFromSources(older: SessionProjection): Generator<number, void, ContentBlock> {
    if (this.replacedProjection) return;
    const destinations = this.replacedTranscript
      ? this.materializer.events.map((_, index) => index)
      : yield* this.materializer.prependFromSources(older.materializer);
    const oldPrefix = this.prefix.events;
    const oldOffset = oldPrefix.length;
    const nextRowId =
      this.nextRowId + Math.max(0, oldOffset + destinations.length - this.rowIds.length);
    if (!this.replacedLegs) {
      for (const id of this.fullLegs) older.legs.set(id, this.legs.get(id)!);
      if (this.fullLegs.size) older.rebuildPrefix();
      this.legs = older.legs;
      this.prefix = older.prefix;
      this.replacedLegs = older.replacedLegs;
      for (const id of older.fullLegs) this.fullLegs.add(id);
    }
    this.replacedTranscript ||= older.replacedTranscript;
    this.replacedProjection = older.replacedProjection;
    const offset = this.prefix.events.length;
    const length = offset + this.materializer.events.length;
    const ids = new Array<number>(length);
    // Frozen event bodies retain their identity as headers gain their older
    // contents. Dividers are recreated when materializing the merged legs.
    let previous = oldOffset - 1;
    for (let i = offset - 1; i >= 0 && previous >= 0; i--) {
      const before = oldPrefix[previous]!;
      const after = this.prefix.events[i]!;
      if (
        handoffSnapshotEvent(before) === handoffSnapshotEvent(after) ||
        (before.eventKind === "handoff" &&
          after.eventKind === "handoff" &&
          before.sourceSessionId === after.sourceSessionId &&
          before.sourceAgentServer === after.sourceAgentServer &&
          before.targetAgentServer === after.targetAgentServer &&
          before.createdAt === after.createdAt)
      ) {
        ids[i] = this.eventRowId(previous--);
      }
    }
    for (const [index, destination] of destinations.entries()) {
      ids[offset + destination] ??= this.eventRowId(oldOffset + index);
    }
    // Allocate prefix IDs backwards. The first suffix row may have moved
    // into the prefix, and rows on either side can shift by different amounts.
    for (let i = length - 1; i >= 0; i--) ids[i] ??= --this.firstRowId;
    this.rowIds = ids;
    this.nextRowId = nextRowId;
    // The renderer captures its anchor when this revision advances. Even a
    // continuation-only page can change the height or position of an existing row.
    this.prependedEvents++;
    this.partialHistory = older.partialHistory;
    if (!this.partialHistory) this.summaryMetadata = null;
    for (const id of older.seen) this.seen.add(id);
    this.publish();
  }

  private importing = false;
  private replaying = false;
  finishReplay() {
    if (!this.replaying) return;
    this.replaying = false;
    this.historyReloadPending = this.importing;
    this.publish();
  }
  setHistoryFailure(state: Pick<ConversationSessionState, "error" | "historyState" | "loadState">) {
    this.historyFailure = state.error
      ? new ACPError(state.error)
      : state.historyState === "corrupt" || state.loadState === "failed"
        ? new Error("Conversation history could not be loaded")
        : null;
  }

  setImporting(importing: boolean) {
    const wasImporting = this.importing;
    this.importing = importing;
    if (this.replaying) return;
    this.historyReloadPending = importing;
    if (wasImporting && !importing) this.publish();
  }
  private publish() {
    if (this.replaying || this.importing) return;
    this.dispose();
    const m = this.materializer;
    const offset = this.prefix.events.length;
    this.events = [...this.prefix.events, ...m.events];
    this.turns = [
      ...this.prefix.turns,
      ...m.turns
        .filter((t) => t.endIndex >= t.startIndex)
        .map((t) => ({
          ...t,
          startIndex: t.startIndex + offset,
          endIndex: t.endIndex + offset,
        })),
    ];
    this.activeTurnStartIndex =
      m.currentTurnStartIndex === null ? null : m.currentTurnStartIndex + offset;
    this.plan = m.plan ?? this.prefix.plan;
    this.standardCompacting = m.compacting;
  }

  private rebuildPrefix() {
    this.prefix = materializeConversationHistory({
      legs: Array.from(this.legs.values(), (leg) => ({
        ...leg,
        agentServer: leg.source.agentServer,
        sessionId: leg.source.sessionId,
        targetAgentServer: leg.target.agentServer,
        createdAt: leg.createdAt ?? "",
      })),
    });
  }

  private inlineTitle(final = false) {
    if (!["devin", "cursor"].includes(this.binding?.agentServer ?? "")) return;
    const message = this.materializer.events.find((e) => e.eventKind === "agent_message");
    if (!message || this.titleParsed) return;
    const block = message.content[0];
    if (block?.type !== "text") return;
    const parsed = parseInlineSessionTitle(block.text, { final });
    if (!parsed) return;
    this.titleParsed = true;
    message.content[0] = { ...block, text: parsed.message };
    if (this.sessionInfo) this.sessionInfo = { ...this.sessionInfo, title: parsed.title };
  }

  private timer: ReturnType<typeof setTimeout> | undefined;
  private frame: number | null = null;
  private visible = true;
  setVisible(visible: boolean) {
    if (visible === this.visible) return;
    this.visible = visible;
    if (this.timer === undefined) return;
    if (visible) this.publish();
    else {
      this.dispose();
      this.schedule();
    }
  }
  private schedule() {
    if (!isAcpTranscriptBatchingEnabled() || typeof requestAnimationFrame === "undefined") {
      this.publish();
      return;
    }
    if (this.timer !== undefined) return;
    if (!this.visible) this.timer = setTimeout(() => this.publish(), 1000);
    else
      this.timer = setTimeout(() => {
        this.frame = requestAnimationFrame(() => this.publish());
        this.timer = setTimeout(() => this.publish(), 250);
      }, 32);
  }
  dispose() {
    if (this.frame !== null) cancelAnimationFrame(this.frame);
    this.frame = null;
    clearTimeout(this.timer);
    this.timer = undefined;
  }
  reduce(row: SessionRow, live = false, localMessages?: readonly UserMessage[], replaying = false) {
    const m = this.materializer;
    if (replaying && !this.replaying && this.events.length) m.detachPublishedEvents();
    this.replaying = replaying;
    switch (row.kind) {
      case "sessionBound":
        this.resumeWarning = undefined;
        this.importedLeg = false;
        this.firstDraftTurn = false;
        this.bind(row.data, row.conversationId);
        return;
      case "importCompleted":
        this.setImporting(false);
        this.importedLeg = true;
        this.firstDraftTurn = false;
        return;
      case "sessionState": {
        this.lastStateSeq = row.seq;
        this.firstDraftTurn =
          row.data.historyState === "empty" && !this.importedLeg && !this.seen.size;
        this.readOnly = row.data.readOnly;
        this.supportsSteer = row.data.capabilities.steer;
        if (this.sessionInfo) this.sessionInfo = { ...this.sessionInfo, readOnly: this.readOnly };
        this.restoredWithoutHistory =
          row.data.historyState === "unavailable" ||
          (row.data.historyState === "empty" && !!this.binding);
        this.setImporting(row.data.historyState === "loading");
        this.setHistoryFailure(row.data);
        return;
      }
      case "configState":
        this.configOptions = row.data.options as SessionConfigOption[];
        this.reconcileResumeModel();
        this.availableCommands = row.data.availableCommands;
        this.modes = row.data.modes;
        return;
      case "legacyLeg":
        this.replacedTranscript = true;
        this.fullLegs.add(row.data.handoffId);
        this.legs.set(row.data.handoffId, row.data);
        this.rebuildPrefix();
        m.reset();
        this.titleParsed = false;
        this.publish();
        return;
      case "historyRebased":
        this.replacedLegs = true;
        this.fullLegs.clear();
        this.legs = new Map(row.data.legacyLegs.map((l) => [l.handoffId, l]));
        this.rebuildPrefix();
        this.publish();
        return;
      case "handoffChanged":
        this.pendingHandoff = ["staged", "redirected"].includes(row.data.phase)
          ? {
              targetAgentServer: row.data.targetAgentServer,
              createdAt: row.at,
              sourceAgentServer: this.binding?.agentServer ?? "",
              sourceSessionId: this.binding?.sessionId ?? "",
            }
          : null;
        return;
      case "summaryChanged":
        if (this.partialHistory && row.data.metadata)
          this.summaryMetadata = normalizeACPSessionMetadata(row.data.metadata) ?? null;
        if (this.sessionInfo && row.data.title !== undefined)
          this.sessionInfo = { ...this.sessionInfo, title: row.data.title };
        return;
      case "approvalRequested":
        this.approvalRows.set(row.seq, "generation" in row.data ? row.data.generation : undefined);
        return;
      case "approvalResolved":
        if (
          "generation" in row.data &&
          this.approvalRows.get(row.data.requestSeq) !== undefined &&
          this.approvalRows.get(row.data.requestSeq) !== row.data.generation
        )
          throw new Error("Stale approval generation");
        if (!this.approvalRows.delete(row.data.requestSeq))
          throw new Error("Unknown approval request");
        return;
      case "turnStarted":
        if (this.resumeWarning && !this.resumeWarning.confirmed) m.apply(this.resumeWarning.update);
        this.resumeWarning = undefined;
        this.activeTurnId = row.data.turnId;
        this.promptError = null;
        this.failedTurnId = null;
        this.interrupted = false;
        this.draftTurnStartedAt = this.firstDraftTurn ? row.at : undefined;
        this.firstDraftTurn = false;
        m.startTurn(row.at);
        this.publish();
        return;
      case "userMessage": {
        const d = row.data;
        const id = "messageId" in d ? d.messageId : d.commandId;
        const content = "content" in d ? (d.content as ContentBlock[]) : textPromptContent(d.text);
        if (
          (this.binding?.agentServer === "claude-acp" ||
            this.binding?.agentServer === "claude-native") &&
          content.length === 1 &&
          content[0]?.type === "text"
        ) {
          const action = parseClaudeGoalCommand(d.text);
          if (action?.action === "set") {
            this.goal = { source: "claude", objective: action.objective, status: "active" };
            this.fallbackGoal = true;
          } else if (action?.action === "clear") this.fallbackGoal = true;
        }
        if (d.dispatch !== "steer") this.lastPrompt = { prompt: d.text, content };
        else this.lastSteer = { id: d.commandId, text: d.text, content };
        if (this.seen.has(id)) return;
        this.seen.add(id);
        m.resetContinuation();
        // A follow-up carries both prompts to the provider after a local failure.
        // Keep the separate composer submissions visible when the ledger confirms it.
        for (const message of localMessages ?? [{ messageId: id, content }]) {
          for (const block of message.content)
            m.apply({
              sessionUpdate: "user_message_chunk",
              messageId: message.messageId,
              content: block,
              ...(d.dispatch === "steer"
                ? { _meta: { [ACP_USER_MESSAGE_STEER_META_KEY]: true } }
                : {}),
            });
        }
        // The legacy draft already displayed the initial bubble before starting
        // its provider turn. Preserve that boundary for live delivery and replay.
        if (this.draftTurnStartedAt && d.dispatch === "start") {
          m.startTurn(this.draftTurnStartedAt);
          this.draftTurnStartedAt = undefined;
        }
        this.publish();
        return;
      }
      case "operationSettled": {
        if (row.data.operation === "retry" && row.data.outcome === "succeeded") {
          this.failedTurnId = null;
          this.promptError = null;
        }
        if (
          row.data.operation === "steer" &&
          row.data.outcome !== "succeeded" &&
          this.lastSteer?.id === row.data.commandId
        ) {
          this.interrupted = row.data.outcome === "deliveryUnknown";
          this.failedTurnId = row.conversationId + "/" + this.lastSteer.id;
          this.promptError = {
            prompt: this.lastSteer.text,
            content: this.lastSteer.content,
            error: row.data.error
              ? new ACPError(row.data.error)
              : new Error("The steering prompt failed"),
          };
        }
        return;
      }
      case "turnEnded": {
        if (row.data.turnId !== this.activeTurnId) throw new Error("Unknown terminal turn");
        const { status, detail } = row.data;
        this.inlineTitle(true);
        if (this.fallbackGoal) {
          this.goal = null;
          this.fallbackGoal = false;
        }
        if (status === "completed") {
          this.restoredWithoutHistory = false;
          m.completeOpenToolCalls(row.at);
        } else m.cancelOpenToolCalls(row.at);
        m.cancelOpenCompactions();
        this.extension.endTurn();
        this.activeTurnId = null;
        if (status === "failed" || status === "interrupted") {
          this.interrupted = status === "interrupted";
          this.failedTurnId = row.data.turnId;
          this.promptError = {
            ...this.lastPrompt,
            error:
              "error" in row.data && row.data.error
                ? new ACPError(row.data.error)
                : new Error(
                    detail ??
                      (this.interrupted
                        ? "Turn interrupted. The agent may have made changes before the connection closed."
                        : "Prompt failed"),
                  ),
          };
        }
        this.publish();
        return;
      }
      case "queueChanged": {
        const d = row.data;
        const id = "itemId" in d ? d.itemId : d.commandId;
        if ("revision" in d && d.revision <= this.queueRevision)
          throw new Error("Stale queue revision");
        const previous = this.queuedPrompts.findIndex((p) => p.id === id);
        if (d.action !== "added" && previous < 0) throw new Error("Unknown queue item");
        const items = this.queuedPrompts.filter((p) => p.id !== id);
        const target =
          "beforeItemId" in d && d.beforeItemId
            ? items.findIndex((p) => p.id === d.beforeItemId)
            : items.length;
        if (target < 0) throw new Error("Unknown queue position");
        if (d.action !== "dropped" && d.action !== "started") {
          const old = this.queuedPrompts[previous];
          const content =
            "content" in d && d.content
              ? (d.content as ContentBlock[])
              : d.action === "moved" && old
                ? old.content
                : textPromptContent(d.text);
          items.splice(d.action === "edited" ? previous : target, 0, {
            ...old,
            cwd: old?.cwd ?? this.binding?.cwd ?? "",
            ...("options" in d && d.options
              ? {
                  sandboxDefinitionId: d.options.sandboxDefinitionId,
                  newSessionMeta: d.options.newSessionMeta
                    ? { ...d.options.newSessionMeta }
                    : undefined,
                }
              : {}),
            id,
            text: d.text,
            content,
          });
        }
        this.queueRevision = "revision" in d ? d.revision : row.seq;
        this.queuedPrompts = items;
        return;
      }
      case "acp": {
        const { method, params } = row.data;
        if (!isRecord(params)) return;
        if (method === "_claude/sdkMessage") {
          const goal = parseClaudeGoalUpdate(params);
          if (goal) {
            this.goal = goal.goal;
            this.fallbackGoal = false;
          }
          const hint = parseClaudePromptSuggestion(params);
          if (hint && live) this.promptSuggestion = hint;
          return;
        }
        if (method === "_poolside/compaction_update" || method === "camber/acp/compaction_update") {
          if (this.camberAgent())
            this.extension.handleCompactionUpdate(params as unknown as ACPCompactionNotification);
          return;
        }
        if (method !== "session/update" && method !== STANDARD_COMPACTION_NOTIFICATION) return;
        this.promptSuggestion = null;
        const update = params.update as TranscriptUpdate;
        if (
          update.sessionUpdate === "user_message_chunk" &&
          this.seen.has(getSessionUpdateMessageId(update) ?? "")
        )
          return;
        if (
          !this.activeTurnId &&
          this.lastStateSeq &&
          isCodexServer(this.binding?.agentServer) &&
          update.sessionUpdate === "agent_message_chunk" &&
          update.content.type === "text"
        ) {
          const model = codexResumeWarningModel(update.content.text);
          if (model) {
            this.resumeWarning = { model, update, confirmed: false };
            return;
          }
        }
        if (update.sessionUpdate !== "current_mode_update" || m.events.length) {
          // Re-read named continuations from the ledger only when their origin is paged in.
          m.apply(update, row.seq);
        }
        switch (update.sessionUpdate) {
          case "usage_update":
            this.usageState.apply(update);
            break;
          case "session_info_update": {
            const goal = parseCodexGoalUpdate(update);
            if (goal !== undefined) this.goal = goal;
            if (typeof params.sessionId === "string")
              this.sessionInfo = applySessionInfoUpdate(this.sessionInfo, params.sessionId, update);
            break;
          }
          case "agent_message_chunk":
            this.inlineTitle();
            break;
          case "config_option_update":
            this.configOptions = update.configOptions;
            this.reconcileResumeModel();
            this.modes = syncModeFromConfigOptions(this.modes, this.configOptions);
            break;
          case "available_commands_update":
            this.availableCommands = update.availableCommands;
            break;
          case "current_mode_update": {
            const mode = findModeConfigOption(this.configOptions);
            if (mode)
              this.configOptions = updateConfigOptionValue(
                this.configOptions,
                mode.id,
                update.currentModeId,
              );
            this.modes = { availableModes: [], ...this.modes, currentModeId: update.currentModeId };
            break;
          }
        }
        if (
          live &&
          (update.sessionUpdate === "agent_message_chunk" ||
            update.sessionUpdate === "agent_thought_chunk")
        ) {
          this.schedule();
        } else this.publish();
        return;
      }
    }
  }
}
