import type { ContentBlock, Plan, SessionUpdate } from "@agentclientprotocol/sdk";
import { codexConnectorNotice, codexNotice } from "./codexNotice";
import { isHandoffContextBlock } from "./features/session/handoffContext";
import { isHostContextBlock, stripInjectedContextBlock } from "./features/session/hostContext";
import { ACP_USER_MESSAGE_STEER_META_KEY } from "./features/session/steering";
import { unwrapUserMessageBlock } from "./features/session/userMessageBoundary";
import { applyShellToolOverride } from "./shellToolOverride";
import type {
  AgentMessage,
  AgentThought,
  CompactionUpdate,
  SessionCompaction,
  SessionEvent,
  ToolCall,
  TranscriptUpdate,
  UserMessage,
} from "./types";

export type { SessionEvent } from "./types";

type MessageKind = "user_message" | "agent_message" | "agent_thought";
const STEP_ID_META_KEY = "camber/step_id";
const CLAUDE_PARENT_TOOL_USE_ID_META_KEY = "parentToolUseId";

// Reasoning can stream indefinitely. Keep enough recent context to remain
// useful while bounding both the canonical event and its rendered snapshots.
export const MAX_AGENT_THOUGHT_TEXT_CHARS = 64 * 1024;
export const MAX_AGENT_THOUGHT_CONTENT_BYTES = 256 * 1024;
const ESTIMATED_CONTENT_BLOCK_OVERHEAD_BYTES = 256;

export type TurnMetadata = {
  startedAt: string;
  endedAt: string;
  startIndex: number;
  endIndex: number;
  interrupted?: boolean;
};

type CurrentTurnMetadata = {
  startedAt: string;
  startIndex: number;
};

const chunkKindMap: Record<string, MessageKind> = {
  user_message_chunk: "user_message",
  agent_message_chunk: "agent_message",
  agent_thought_chunk: "agent_thought",
};

/**
 * Incrementally materializes a stream of SessionUpdates into SessionEvents.
 * Call `apply()` for each new update; read `events` for the current snapshot.
 * The plan is tracked separately since it's a single evolving entity, not a sequential event.
 */
export class TurnMaterializer {
  private _events: SessionEvent[] = [];
  private _turns: TurnMetadata[] = [];
  private _plan: Plan | null = null;
  private messageIndex = new Map<string, number>();
  // Partial windows may receive named continuations before their original row
  // arrives. Reduction loses intermediate metadata and discarded thought blocks.
  private messageChunks?: {
    index: number;
    key: string;
    content: ContentBlock | number;
    throughSeq?: number;
    meta: Message["_meta"];
    steer: boolean;
  }[] = [];
  // Full-history consumers never prepend and need no replay journal.
  constructor(
    history: "page" | "complete" = "page",
    public agentServer?: string,
  ) {
    if (history === "complete") this.messageChunks = undefined;
  }
  private explicitMessageRelationships = new Map<string, string>();
  private toolCallIndex = new Map<string, number>();
  // A live update can refer to a call in a page the reader has not opened.
  // Keep its merged fields until prepend brings the original call into view.
  private missingTools?: Map<string, Partial<ToolCall>>;
  private compactionIndex = new Map<string, number>();
  private activeCompactions = new Set<string>();
  private lastMessageKey: string | null = null;
  private currentTurn: CurrentTurnMetadata | null = null;

  get events(): readonly SessionEvent[] {
    return this._events;
  }

  get plan(): Plan | null {
    return this._plan;
  }

  get turns(): readonly TurnMetadata[] {
    return this._turns;
  }

  get currentTurnStartIndex(): number | null {
    return this.currentTurn?.startIndex ?? null;
  }

  get compacting(): boolean {
    return this.activeCompactions.size > 0;
  }

  apply(update: TranscriptUpdate, sourceSeq?: number): void {
    const eventKind = chunkKindMap[update.sessionUpdate];
    if (eventKind) {
      this.applyMessageChunk(
        eventKind,
        update as SessionUpdate & { content: ContentBlock; messageId?: string | null },
        sourceSeq,
      );
      return;
    }

    switch (update.sessionUpdate) {
      case "tool_call":
        this.applyToolCall(update);
        break;
      case "tool_call_update":
        this.applyToolCallUpdate(update);
        break;
      case "plan":
        this.applyPlan(update);
        break;
      case "current_mode_update":
        this.applyModeChange(update);
        break;
      case "compaction_summary_chunk":
      case "compaction_update":
        this.applyCompaction(update);
        break;
      case "session_info_update": {
        const notice = codexConnectorNotice(update._meta, this.agentServer);
        if (notice) {
          this._events.push(notice);
          this.resetContinuation();
        }
        break;
      }
      case "config_option_update":
      case "usage_update":
      case "available_commands_update":
        break;
    }
  }

  // A resume may extend a message or update an existing tool call while its
  // previous version is still on screen. Those two reducers mutate in place.
  detachPublishedEvents(): void {
    this._events = this._events.map((event) => {
      switch (event.eventKind) {
        case "agent_message":
        case "agent_thought":
        case "user_message":
          return { ...event, content: [...event.content] };
        case "tool_call":
          return { ...event };
        default:
          return event;
      }
    });
  }

  reset(): void {
    this._events = [];
    this._plan = null;
    this.messageIndex.clear();
    this.messageChunks = undefined;
    this.explicitMessageRelationships.clear();
    this.toolCallIndex.clear();
    this.missingTools = undefined;
    this.compactionIndex.clear();
    this.activeCompactions.clear();
    this.lastMessageKey = null;
    this._turns = [];
    this.currentTurn = null;
  }

  discardBoundaryEvents() {
    const plan = this._plan;
    this.reset();
    this._plan = plan;
    this.missingTools = new Map();
    this.messageChunks = [];
  }

  *prependFromSources(older: TurnMaterializer): Generator<number, number[], ContentBlock> {
    const prefixKey = (key: string, index: number) => {
      const { eventKind, messageId } = this._events[index] as Message;
      if (key === messageKey(eventKind, null, messageId)) {
        const parent = older.explicitMessageRelationships.get(`${eventKind}|${messageId}`);
        if (parent) return messageKey(eventKind, parent, messageId);
      }
      return key;
    };
    // Only the private older page changes while a source is being read. Live
    // chunks added during that read are visited by the same ordered iterator.
    for (const chunk of this.messageChunks ?? []) {
      const index = older.messageIndex.get(prefixKey(chunk.key, chunk.index));
      if (index === undefined) continue;
      const message = older.events[index] as Message;
      mergeMessageFields(message, chunk.meta, chunk.steer);
      if (typeof chunk.content === "number") {
        for (let seq = chunk.content; seq <= (chunk.throughSeq ?? chunk.content); seq++) {
          const block = yield seq;
          appendMessageBlock(
            message,
            message.eventKind === "user_message"
              ? stripInjectedContextBlock(unwrapUserMessageBlock(block))
              : block,
          );
        }
      } else appendMessageBlock(message, chunk.content);
    }

    for (const [id, fields] of this.missingTools ?? []) older.updateTool(id, fields);
    this.missingTools = older.missingTools;
    const continuations = new Map<number, number>();
    for (const [suffixKey, index] of this.messageIndex) {
      const message = this._events[index] as Message;
      if (message.messageId === null) continue;
      const key = prefixKey(suffixKey, index);
      const existingIndex = older.messageIndex.get(key);
      if (existingIndex === undefined) continue;
      continuations.set(index, existingIndex);
      this.messageIndex.delete(suffixKey);
      if (this.lastMessageKey === suffixKey) this.lastMessageKey = key;
    }

    const events = [...older.events];
    // Turn boundaries fall between rows. A continuation updates the prefix
    // without advancing the boundary, even for a turn consisting only of updates.
    const boundaries = [events.length];
    const destinations: number[] = [];
    for (const [index, event] of this._events.entries()) {
      const original = continuations.get(index);
      destinations.push(original ?? events.length);
      if (original === undefined) events.push(event);
      boundaries.push(events.length);
    }
    if (older.messageChunks) {
      for (const chunk of this.messageChunks ?? []) {
        older.messageChunks.push({
          ...chunk,
          key: prefixKey(chunk.key, chunk.index),
          index: destinations[chunk.index]!,
        });
      }
    }
    this.messageChunks = older.messageChunks;
    this._events = events;
    this._turns = [
      ...older.turns,
      ...this._turns.map((turn) => ({
        ...turn,
        startIndex: boundaries[turn.startIndex]!,
        endIndex: boundaries[turn.endIndex + 1]! - 1,
      })),
    ];
    if (this.currentTurn) this.currentTurn.startIndex = boundaries[this.currentTurn.startIndex]!;
    for (const [id, parent] of older.explicitMessageRelationships) {
      if (!this.explicitMessageRelationships.has(id))
        this.explicitMessageRelationships.set(id, parent);
    }
    for (const [current, prefix] of [
      [this.messageIndex, older.messageIndex],
      [this.toolCallIndex, older.toolCallIndex],
      [this.compactionIndex, older.compactionIndex],
    ] as const) {
      for (const [key, index] of current) current.set(key, boundaries[index]!);
      for (const [key, index] of prefix) if (!current.has(key)) current.set(key, index);
    }
    return destinations;
  }

  resetContinuation(): void {
    this.lastMessageKey = null;
  }

  startTurn(startedAt: Date | string = new Date()): void {
    this.currentTurn = {
      startedAt: isoTimestamp(startedAt),
      startIndex: this._events.length,
    };
  }

  completeOpenToolCalls(endedAt?: Date | string): void {
    this.settleMissingTools("completed");
    for (const event of this._events) {
      if (
        event.eventKind === "tool_call" &&
        event.status !== "completed" &&
        event.status !== "failed" &&
        event.status !== "cancelled"
      ) {
        event.status = "completed";
      }
    }
    if (endedAt !== undefined) {
      this.finishCurrentTurn(endedAt);
    }
  }

  cancelOpenToolCalls(endedAt?: Date | string): void {
    this.settleMissingTools("cancelled");
    for (const event of this._events) {
      if (
        event.eventKind === "tool_call" &&
        event.status !== "completed" &&
        event.status !== "failed" &&
        event.status !== "cancelled"
      ) {
        event.status = "cancelled";
      }
    }
    if (endedAt !== undefined) {
      this.finishCurrentTurn(endedAt, { interrupted: true });
    }
  }

  cancelOpenCompactions(): boolean {
    const interrupted = this.compacting;
    for (const id of this.activeCompactions) {
      this.applyCompaction({
        sessionUpdate: "compaction_update",
        compactionId: id,
        status: "cancelled",
      });
    }
    return interrupted;
  }

  private applyMessageChunk(
    eventKind: MessageKind,
    chunk: {
      content: ContentBlock;
      messageId?: string | null;
      _meta?: Record<string, unknown> | null;
    },
    sourceSeq?: number,
  ): void {
    const isSteer =
      eventKind === "user_message" && chunk._meta?.[ACP_USER_MESSAGE_STEER_META_KEY] === true;
    if (
      eventKind === "user_message" &&
      (isHostContextBlock(chunk.content) || isHandoffContextBlock(chunk.content))
    ) {
      return;
    }
    const content =
      eventKind === "user_message"
        ? stripInjectedContextBlock(unwrapUserMessageBlock(chunk.content))
        : chunk.content;
    if (eventKind === "user_message" && content.type === "text" && content.text.length === 0) {
      return;
    }

    const messageId = getSessionUpdateMessageId(chunk);
    const parentToolUseId = getClaudeParentToolUseId(chunk._meta);
    const explicitMessageKey = messageId !== null ? `${eventKind}|${messageId}` : null;
    const relationshipKey =
      parentToolUseId ??
      (explicitMessageKey ? this.explicitMessageRelationships.get(explicitMessageKey) : null);
    if (explicitMessageKey && parentToolUseId) {
      this.explicitMessageRelationships.set(explicitMessageKey, parentToolUseId);
    }
    const key = messageKey(eventKind, relationshipKey, messageId);

    let idx: number | undefined;
    if (messageId !== null) {
      idx = this.messageIndex.get(key);
    } else {
      idx = this.lastMessageKey === key ? this.messageIndex.get(key) : undefined;
    }

    if (idx !== undefined) {
      const msg = this._events[idx] as UserMessage | AgentMessage | AgentThought;
      mergeMessageFields(msg, chunk._meta, isSteer);
      appendMessageBlock(msg, content);
    } else {
      idx = this._events.length;
      const message = {
        eventKind,
        messageId,
        content: [content],
        ...(chunk._meta ? { _meta: chunk._meta } : {}),
        ...(isSteer ? { steer: true as const } : {}),
      } as UserMessage | AgentMessage | AgentThought;
      if (message.eventKind === "agent_message") {
        const notice = codexNotice(message, this.agentServer);
        if (notice) {
          this._events.push(notice);
          this.resetContinuation();
          return;
        }
      }
      this.messageIndex.set(key, idx);
      if (message.eventKind === "agent_thought") capAgentThoughtContent(message);
      this._events.push(message);
    }
    if (messageId !== null && this.messageChunks) {
      const last = this.messageChunks.at(-1);
      if (
        sourceSeq !== undefined &&
        last &&
        last.index === idx &&
        typeof last.content === "number" &&
        (last.throughSeq ?? last.content) + 1 === sourceSeq &&
        !chunk._meta &&
        !last.meta
      ) {
        last.throughSeq = sourceSeq;
      } else
        this.messageChunks.push({
          index: idx,
          key,
          content: sourceSeq ?? content,
          meta: chunk._meta,
          steer: isSteer,
        });
    }
    this.lastMessageKey = key;
  }

  private applyToolCall(update: SessionUpdate & { sessionUpdate: "tool_call" }): void {
    const normalizedUpdate = applyShellToolOverride(update);
    const { sessionUpdate: _, ...rest } = normalizedUpdate;
    const idx = this._events.length;
    this.toolCallIndex.set(normalizedUpdate.toolCallId, idx);
    this._events.push({
      eventKind: "tool_call",
      ...rest,
    } as ToolCall);
    this.lastMessageKey = null;
  }

  private applyToolCallUpdate(update: SessionUpdate & { sessionUpdate: "tool_call_update" }): void {
    const { sessionUpdate: _, toolCallId, ...fields } = update;
    this.updateTool(toolCallId, fields);
  }

  private settleMissingTools(status: "completed" | "cancelled") {
    for (const patch of this.missingTools?.values() ?? []) {
      if (
        patch.status &&
        patch.status !== "completed" &&
        patch.status !== "failed" &&
        patch.status !== "cancelled"
      )
        patch.status = status;
    }
  }

  private updateTool(id: string, fields: Record<string, unknown>) {
    const idx = this.toolCallIndex.get(id);
    let existing: Partial<ToolCall>;
    if (idx === undefined) {
      if (!this.missingTools) return;
      existing = this.missingTools.get(id) ?? {};
      this.missingTools.set(id, existing);
    } else existing = this._events[idx] as ToolCall;
    for (const [k, v] of Object.entries(fields)) {
      if (v == null) continue;
      // Status updates can carry partial metadata, so preserve keys set on the
      // initial frame, including nested agent metadata such as
      // `claudeCode.toolName`.
      if (k === "_meta" && isRecord(existing._meta) && isRecord(v)) {
        existing._meta = mergeRecordFields(existing._meta, v);
      } else {
        (existing as Record<string, unknown>)[k] = v;
      }
    }
  }

  private applyPlan(update: SessionUpdate & { sessionUpdate: "plan" }): void {
    const { sessionUpdate: _, ...rest } = update;
    this._plan = reconcilePlan(this._plan, rest as Plan);
    this.lastMessageKey = null;
  }

  private applyModeChange(update: SessionUpdate & { sessionUpdate: "current_mode_update" }): void {
    this._events.push({
      eventKind: "mode_change",
      currentModeId: update.currentModeId,
    });
    this.lastMessageKey = null;
  }

  private applyCompaction(update: CompactionUpdate): void {
    const id = update.compactionId;
    let index = this.compactionIndex.get(id);
    if (index === undefined) {
      index = this._events.length;
      this.compactionIndex.set(id, index);
      this._events.push({
        eventKind: "compaction",
        compactionId: id,
        status: "in_progress",
        summary: [],
      });
      this.activeCompactions.add(id);
      this.lastMessageKey = null;
    }

    const event = this._events[index] as SessionCompaction;
    if (update.sessionUpdate === "compaction_summary_chunk") {
      const content = update.content;
      const last = event.summary.at(-1);
      const summary =
        last?.type === "text" && content.type === "text"
          ? [...event.summary.slice(0, -1), { ...last, text: last.text + content.text }]
          : [...event.summary, content];
      this._events[index] = { ...event, summary };
    } else {
      this._events[index] = {
        ...event,
        status: update.status,
        summary: update.summary === undefined ? event.summary : (update.summary ?? []),
        error: update.error === undefined ? event.error : update.error,
      };
      if (update.status === "in_progress") this.activeCompactions.add(id);
      else this.activeCompactions.delete(id);
    }
  }

  private finishCurrentTurn(
    endedAt: Date | string,
    { interrupted = false }: { interrupted?: boolean } = {},
  ): void {
    if (!this.currentTurn) return;
    this._turns.push({
      startedAt: this.currentTurn.startedAt,
      endedAt: isoTimestamp(endedAt),
      startIndex: this.currentTurn.startIndex,
      endIndex: this._events.length - 1,
      ...(interrupted ? { interrupted } : {}),
    });
    this.currentTurn = null;
  }
}

type Message = UserMessage | AgentMessage | AgentThought;

function messageKey(kind: MessageKind, parent: string | null | undefined, id: string | null) {
  return `${kind}|${parent ?? "__root__"}|${id ?? "__null__"}`;
}

function mergeMessageFields(msg: Message, meta: Message["_meta"], steer?: boolean) {
  if (steer && msg.eventKind === "user_message") msg.steer = true;
  if (meta) msg._meta = isRecord(msg._meta) ? mergeRecordFields(msg._meta, meta) : meta;
}

function appendMessageBlock(msg: Message, block: ContentBlock) {
  const lastBlock = msg.content[msg.content.length - 1];
  if (block.type === "text" && lastBlock?.type === "text") {
    if (msg.eventKind === "agent_thought") {
      const keepFromPrevious = Math.max(MAX_AGENT_THOUGHT_TEXT_CHARS - block.text.length, 0);
      const nextText =
        block.text.length >= MAX_AGENT_THOUGHT_TEXT_CHARS
          ? block.text.slice(-MAX_AGENT_THOUGHT_TEXT_CHARS)
          : lastBlock.text.slice(-keepFromPrevious) + block.text;
      if (lastBlock.text.length + block.text.length > MAX_AGENT_THOUGHT_TEXT_CHARS) {
        msg.truncated = true;
      }
      msg.content[msg.content.length - 1] = { ...lastBlock, text: nextText };
    } else {
      msg.content[msg.content.length - 1] = { ...lastBlock, text: lastBlock.text + block.text };
    }
  } else {
    msg.content.push(block);
  }
  if (msg.eventKind === "agent_thought") capAgentThoughtContent(msg);
}

function getClaudeParentToolUseId(meta: Record<string, unknown> | null | undefined): string | null {
  if (!isRecord(meta?.claudeCode)) return null;
  const parentToolUseId = meta.claudeCode[CLAUDE_PARENT_TOOL_USE_ID_META_KEY];
  return typeof parentToolUseId === "string" && parentToolUseId !== "" ? parentToolUseId : null;
}

/** Keep the newest bounded tail across every kind of thought content. */
function capAgentThoughtContent(thought: AgentThought): void {
  let remaining = MAX_AGENT_THOUGHT_TEXT_CHARS;

  for (let index = thought.content.length - 1; index >= 0; index--) {
    const block = thought.content[index];
    if (block?.type !== "text" || block.text.length === 0) continue;

    if (remaining === 0) {
      thought.content.splice(index, 1);
      thought.truncated = true;
    } else if (block.text.length > remaining) {
      thought.content[index] = { ...block, text: block.text.slice(-remaining) };
      remaining = 0;
      thought.truncated = true;
    } else {
      remaining -= block.text.length;
    }
  }

  let remainingBytes = MAX_AGENT_THOUGHT_CONTENT_BYTES;
  for (let index = thought.content.length - 1; index >= 0; index--) {
    const block = thought.content[index];
    if (!block) continue;
    const blockBytes = estimatedContentBlockBytes(block);
    if (blockBytes > remainingBytes) {
      thought.content.splice(index, 1);
      thought.truncated = true;
    } else {
      remainingBytes -= blockBytes;
    }
  }
}

function estimatedContentBlockBytes(block: ContentBlock): number {
  try {
    return JSON.stringify(block).length * 2 + ESTIMATED_CONTENT_BLOCK_OVERHEAD_BYTES;
  } catch {
    return Number.POSITIVE_INFINITY;
  }
}

export function getSessionUpdateMessageId(update: {
  messageId?: string | null;
  _meta?: Record<string, unknown> | null;
}): string | null {
  if (typeof update.messageId === "string") {
    return update.messageId;
  }

  const stepId = update._meta?.[STEP_ID_META_KEY];
  return typeof stepId === "string" ? stepId : null;
}

/**
 * The updates that stream incrementally from the remote agent during a turn.
 * Drives both the "last remote message id" bookkeeping and the coalesced
 * (cadence- and frame-batched) transcript publish — keep the two in step by
 * asking here rather than re-listing the kinds.
 */
export function isStreamingChunk(update: TranscriptUpdate): boolean {
  switch (update.sessionUpdate) {
    case "agent_message_chunk":
    case "agent_thought_chunk":
    case "compaction_summary_chunk":
    case "tool_call":
    case "tool_call_update":
      return true;
    default:
      return false;
  }
}

function isoTimestamp(value: Date | string): string {
  return typeof value === "string" ? value : value.toISOString();
}

// Agents may reorder plan entries between updates (e.g. moving completed items
// around). Keep entries at their first-seen position so the rendered todo list
// stays stable; a zero-overlap update means a new plan, taken as-is.
function reconcilePlan(previous: Plan | null, next: Plan): Plan {
  if (!previous) return next;
  const previousOrder = new Map(previous.entries.map((e, i) => [e.content, i]));
  const hasOverlap = next.entries.some((e) => previousOrder.has(e.content));
  if (!hasOverlap) return next;

  const entries = [...next.entries].sort((a, b) => {
    const ai = previousOrder.get(a.content) ?? Number.POSITIVE_INFINITY;
    const bi = previousOrder.get(b.content) ?? Number.POSITIVE_INFINITY;
    return ai - bi;
  });
  return { ...next, entries };
}

function isRecord(value: unknown): value is Record<string, unknown> {
  return value != null && typeof value === "object" && !Array.isArray(value);
}

function mergeRecordFields(
  existing: Record<string, unknown>,
  update: Record<string, unknown>,
): Record<string, unknown> {
  const merged = { ...existing };
  for (const [key, value] of Object.entries(update)) {
    merged[key] = isRecord(merged[key]) && isRecord(value) ? { ...merged[key], ...value } : value;
  }
  return merged;
}
