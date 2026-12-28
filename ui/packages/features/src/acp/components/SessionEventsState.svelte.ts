import { getContext, setContext } from "svelte";
import type { TurnMetadata } from "../TurnMaterializer";
import type { SessionEvent, ToolCall } from "../types";
import { toolRunRows } from "./events/tool/toolActivity";
import { isToolFinished } from "./shared/toolStatus";

const COMPACT_ACTIVITY_ROWS = 3;

export type SessionEventGroupItem = { event: SessionEvent; index: number };

/**
 * User expand/collapse choices for a transcript's tool-call blocks, keyed by
 * `toolCallId` so they survive the remounts streaming causes: a tool's row is
 * re-keyed when it moves between standalone and grouped rendering, and
 * virtualization unmounts off-screen rows, either of which would reset
 * component-local state back to collapsed (PE-2402).
 *
 * A standalone expand pins that tool outside its live group. In Compact it
 * also holds the tail boundary. Expanding within a group never pins a tool.
 *
 * Both collections are plain immutable values reassigned on change, never
 * deep-reactive: `SessionEventsState`'s deriveds read `pinnedToolCallIds`, and
 * reading a reactive collection from inside a derived has caused infinite
 * reactive loops in this codebase before (see `interruptedFoldCache`).
 */
export class ToolCallExpansionState {
  private openById = $state<ReadonlyMap<string, boolean>>(new Map());
  private pinned = $state<ReadonlySet<string>>(new Set());

  /** The user's last explicit open/closed choice for a tool, if any. */
  openStateFor(toolCallId: string): boolean | undefined {
    return this.openById.get(toolCallId);
  }

  get pinnedToolCallIds(): ReadonlySet<string> {
    return this.pinned;
  }

  setOpen(toolCallId: string, open: boolean, options: { pin?: boolean } = {}): void {
    if (this.openById.get(toolCallId) !== open) {
      const nextOpen = new Map(this.openById);
      nextOpen.set(toolCallId, open);
      this.openById = nextOpen;
    }
    const pin = open && (options.pin ?? false);
    if (pin !== this.pinned.has(toolCallId)) {
      const nextPinned = new Set(this.pinned);
      if (pin) nextPinned.add(toolCallId);
      else nextPinned.delete(toolCallId);
      this.pinned = nextPinned;
    }
  }
}

const EXPANSION_CONTEXT_KEY = Symbol("acp-tool-call-expansion");
const IN_GROUP_CONTEXT_KEY = Symbol("acp-tool-call-in-group");

/**
 * Provides the transcript's expansion state to every tool block below. Set by
 * `SessionEventsRenderer` with the state owned by whichever
 * `SessionEventsState` produced the rendered rows, so user pins reach that
 * instance's fold logic. A getter rather than the instance itself: the
 * producing state can switch (the pane's timeline state vs the renderer's
 * fallback) after the context is set.
 */
export function setToolCallExpansionContext(get: () => ToolCallExpansionState): void {
  setContext(EXPANSION_CONTEXT_KEY, get);
}

/** Undefined outside a transcript (stories, previews): tools fall back to local state. */
export function getToolCallExpansionContext(): (() => ToolCallExpansionState) | undefined {
  return getContext(EXPANSION_CONTEXT_KEY);
}

/** Marks a subtree as rendered inside a ToolCallGroup, so expanding there does not pin. */
export function markInsideToolCallGroup(): void {
  setContext(IN_GROUP_CONTEXT_KEY, true);
}

export function isInsideToolCallGroup(): boolean {
  return getContext<boolean | undefined>(IN_GROUP_CONTEXT_KEY) ?? false;
}

/**
 * Detailed shows all live tools. Grouped shows a disclosure per tool run
 * between messages, then folds the work above the final reply. Compact
 * absorbs interim messages and keeps three recent activity rows visible.
 */
export type ToolActivityMode = "detailed" | "grouped" | "compact";

/**
 * Resolves the activity mode from host state: VS Code persists the setting in
 * its configuration (`userSettings`), the desktop app in its own settings
 * file surfaced through `environment`. Unknown or missing values fall back to
 * the product default, "grouped". Typed structurally so state modules don't
 * depend on the host adapter.
 */
export function toolActivityFrom(state: {
  userSettings: unknown;
  environment: { desktopToolActivity?: unknown };
}): ToolActivityMode {
  const userSettings = state.userSettings as { toolActivity?: unknown };
  const mode = userSettings.toolActivity ?? state.environment.desktopToolActivity;
  return mode === "detailed" || mode === "grouped" || mode === "compact" ? mode : "grouped";
}

export type GroupedItem =
  | { id: string; kind: "event"; event: SessionEvent; index: number; liveThought?: boolean }
  | {
      id: string;
      kind: "event_group";
      events: SessionEventGroupItem[];
      turn?: TurnMetadata;
      /**
       * Set on groups formed while the turn streams and kept on interrupted
       * turns' groups; absent on end-of-turn summaries.
       */
      live?: boolean;
    };

export interface SessionEventsProps {
  rowId?(index: number): number;
  readonly events: SessionEvent[];
  readonly turns?: readonly TurnMetadata[];
  readonly activeTurnStartIndex?: number | null;
  readonly isPrompting?: boolean;
  readonly toolActivity?: ToolActivityMode;
}

type GroupMode = {
  turn?: TurnMetadata;
  live?: boolean;
};

type CurrentGroup = GroupMode & {
  events: SessionEventGroupItem[];
};

/**
 * Compact's visible activity at the bottom of the transcript.
 */
type LiveTail = {
  /** Live-turn tools before this index may fold; the rest are the tail. */
  foldBoundary: number;
  /** First live-turn index — one past the latest user message. */
  start: number;
  /** `visibleAfter[i - start]`: whether a rendered event follows index `i`. */
  visibleAfter: boolean[];
};

export class SessionEventsState {
  /**
   * Events that can appear between collapsible tools without breaking the
   * group. Explicitly tagged steer messages are bufferable in settled turns;
   * live steers remain visible chronological boundaries (see `grouped`).
   * Ordinary user messages are always hard turn boundaries. Thoughts fold on
   * their own terms (see `grouped`); they stay listed here so
   * look-ahead can still see *through* them to a following tool.
   */
  private static readonly BUFFERABLE_KINDS = new Set<SessionEvent["eventKind"]>([
    "agent_message",
    "agent_thought",
  ]);

  private static isBufferable(event: SessionEvent): boolean {
    return SessionEventsState.BUFFERABLE_KINDS.has(event.eventKind) || isSteerMessage(event);
  }

  constructor(private readonly props: SessionEventsProps) {}

  /**
   * Expand/collapse choices for this transcript's tool calls. The fold logic
   * below reads its pins: a user-expanded standalone tool holds the fold
   * boundary so streaming cannot collapse the block being read (PE-2402).
   */
  readonly expansion = new ToolCallExpansionState();

  private rowId(index: number) {
    return this.props.rowId?.(index) ?? index;
  }

  readonly grouped = $derived.by(() => {
    const result: GroupedItem[] = [];
    const events = this.props.events;
    const latestUserMessageIndex = this.latestUserMessageIndex(events);
    const isPrompting = !!this.props.isPrompting;
    const activeStart = this.props.activeTurnStartIndex ?? latestUserMessageIndex + 1;
    const grouped = this.props.toolActivity === "grouped";
    const replies = grouped ? this.lastReplies(events, activeStart) : null;
    const liveTail = this.liveTailFor(events, latestUserMessageIndex, isPrompting);
    const compactFolds = this.compactFoldsFor(events, liveTail);
    const interruptedCompactFolds = this.interruptedCompactFoldsFor(events);
    let currentGroup: CurrentGroup | null = null;

    // Every thought renders — standalone or inside a fold. The latest one,
    // while it is still trailing and a prompt is in flight, renders live
    // (streaming); every earlier thought is settled. Locate the live one here.
    let lastThoughtIndex = -1;
    let lastRealEventIndex = -1;
    for (let i = events.length - 1; i >= 0; i--) {
      if (lastThoughtIndex === -1 && events[i].eventKind === "agent_thought") {
        lastThoughtIndex = i;
      }
      if (lastRealEventIndex === -1 && !isTransientForThoughtVisibility(events[i])) {
        lastRealEventIndex = i;
      }
      if (lastThoughtIndex !== -1 && lastRealEventIndex !== -1) break;
    }

    const pushGroup = (groupEvents: SessionEventGroupItem[], { turn, live }: GroupMode) => {
      const tools = groupEvents.filter((item) => item.event.eventKind === "tool_call");
      const summary = grouped && !live;
      if (summary || tools.length >= 2) {
        result.push({
          // A completed summary starts collapsed even if its first run was open.
          id: summary
            ? `work-${this.rowId(groupEvents[0].index)}`
            : `group-${this.rowId(tools[0].index)}`,
          kind: "event_group",
          events: groupEvents,
          turn,
          live,
        });
      } else {
        for (const item of groupEvents) {
          result.push({
            id: `event-${this.rowId(item.index)}`,
            kind: "event",
            event: item.event,
            index: item.index,
            // A thought only joins a group once it has settled; if the group
            // was too small to render, it falls out as a settled row.
            ...(item.event.eventKind === "agent_thought" ? { liveThought: false } : {}),
          });
        }
      }
    };

    const flushGroup = () => {
      if (!currentGroup) return;
      if (grouped && currentGroup.live) {
        for (const row of toolRunRows(currentGroup.events)) pushGroup(row, currentGroup);
      } else {
        pushGroup(currentGroup.events, currentGroup);
      }
      currentGroup = null;
    };

    const addToGroup = (item: SessionEventGroupItem, mode: GroupMode) => {
      if (currentGroup && (currentGroup.turn !== mode.turn || currentGroup.live !== mode.live)) {
        flushGroup();
      }
      currentGroup ??= { ...mode, events: [] };
      currentGroup.events.push(item);
    };

    // A steer can be the last event in a settled tool sequence when the agent
    // interrupts its active tool instead of continuing with another one. Keep
    // that terminal steer inside the completed fold too. The active turn is
    // handled separately below: its steers must stay at their chronological
    // position in the visible transcript.
    const addSteerToExistingGroup = (item: SessionEventGroupItem): boolean => {
      if (currentGroup) {
        currentGroup.events.push(item);
        return true;
      }
      for (let j = result.length - 1; j >= 0; j--) {
        const previous = result[j];
        if (
          previous.kind === "event" &&
          (isTranscriptBoundary(previous.event) ||
            (previous.event.eventKind === "user_message" && !previous.event.steer))
        ) {
          return false;
        }
        if (previous.kind === "event_group") {
          previous.events.push(item);
          return true;
        }
      }
      return false;
    };

    // Agents echo the session's starting mode (the one the user just picked
    // in the composer) as a mode update at session start — sometimes before
    // the first prompt, sometimes just after it — so a "Mode switched to" row
    // before any agent activity is noise. A genuine mid-chat switch always
    // follows some agent output, so those still render.
    const firstAgentActivityIndex = events.findIndex(
      (e) =>
        e.eventKind === "tool_call" ||
        e.eventKind === "agent_thought" ||
        (e.eventKind === "agent_message" && !isBlankAgentMessage(e)),
    );

    for (let i = 0; i < events.length; i++) {
      const event = events[i];

      if (event.eventKind === "compaction" && event.status === "in_progress") continue;

      if (
        event.eventKind === "mode_change" &&
        (firstAgentActivityIndex === -1 || i < firstAgentActivityIndex)
      ) {
        continue;
      }

      if (isBlankAgentMessage(event)) continue;

      if (replies) {
        const turn = this.findTurnForIndex(i);
        const active = !turn && isPrompting && i >= activeStart;
        const live = active || !!turn?.interrupted;
        const liveThought = active && i === lastThoughtIndex && i > lastRealEventIndex;
        // User input (including steers), notices, compactions and other
        // transcript markers always stay in chronological order outside folds.
        const foldable =
          (event.eventKind === "tool_call" &&
            !(live && this.expansion.pinnedToolCallIds.has(event.toolCallId))) ||
          (event.eventKind === "agent_thought" && !liveThought) ||
          (event.eventKind === "agent_message" &&
            !live &&
            !replies.has(i) &&
            !this.postTurnMessages.has(i));
        if (foldable) {
          addToGroup({ event, index: i }, { turn, live: live || undefined });
        } else {
          flushGroup();
          result.push({
            id: `event-${this.rowId(i)}`,
            kind: "event",
            event,
            index: i,
            ...(event.eventKind === "agent_thought" ? { liveThought } : {}),
          });
        }
        continue;
      }

      // A steer is appended to the active turn immediately. Render it at that
      // exact position instead of moving it backward into an existing fold;
      // tools arriving later then render below it and naturally push it up.
      // Once the turn settles, its summary may absorb the steer as before.
      if (
        isPrompting &&
        i > latestUserMessageIndex &&
        isSteerMessage(event) &&
        !this.findTurnForIndex(i)
      ) {
        flushGroup();
        result.push({ id: `event-${this.rowId(i)}`, kind: "event", event, index: i });
        continue;
      }

      if (this.postTurnMessages.has(i)) {
        flushGroup();
        result.push({ id: `event-${this.rowId(i)}`, kind: "event", event, index: i });
        continue;
      }

      // "compact": each live span between steer prompts folds its tools and
      // interim narration into a group anchored where that span's first tool
      // sits. Check membership before the thought path below so completed
      // reasoning between tools folds too.
      const compactFold = compactFolds.get(i);
      if (compactFold) {
        if (!compactFold.pushed) {
          flushGroup();
          result.push(compactFold.item);
          compactFold.pushed = true;
        }
        continue;
      }

      if (event.eventKind === "agent_thought") {
        const live = isPrompting && i === lastThoughtIndex && i > lastRealEventIndex;
        // Settled thoughts fold with the tools around them; only the live
        // (streaming) thought always renders standalone.
        const mode = live ? null : this.settledMode(i, latestUserMessageIndex);
        if (mode) {
          addToGroup({ event, index: i }, mode);
        } else {
          flushGroup();
          result.push({
            id: `event-${this.rowId(i)}`,
            kind: "event",
            event,
            index: i,
            liveThought: live,
          });
        }
        continue;
      }

      // Interrupted "compact" turns keep one membership-based fold per turn,
      // pushed at its first member. When the interrupt settles the automatic
      // tail joins that fold without re-keying it; interleaved thoughts still
      // do not split it, and folded interim messages stay absorbed.
      const interruptedFold = interruptedCompactFolds.get(i);
      if (interruptedFold) {
        if (!interruptedFold.pushed) {
          flushGroup();
          result.push(interruptedFold.item);
          interruptedFold.pushed = true;
        }
        continue;
      }

      const mode =
        event.eventKind === "tool_call" && isToolFinished(event)
          ? this.settledMode(i, latestUserMessageIndex)
          : null;

      if (mode) {
        addToGroup({ event, index: i }, mode);
      } else if (SessionEventsState.isBufferable(event)) {
        const nextMode = this.nextGroupModeForTool(events, i, latestUserMessageIndex);
        if (nextMode) {
          addToGroup({ event, index: i }, nextMode);
        } else if (isSteerMessage(event) && addSteerToExistingGroup({ event, index: i })) {
          continue;
        } else {
          flushGroup();
          result.push({ id: `event-${this.rowId(i)}`, kind: "event", event, index: i });
        }
      } else {
        flushGroup();
        result.push({ id: `event-${this.rowId(i)}`, kind: "event", event, index: i });
      }
    }

    flushGroup();
    return result;
  });

  // ACP does not require an explicit final-answer phase. Find the last
  // nonblank message per turn, even when tools or empty chunks follow it.
  // Without metadata, ordinary prompts delimit turns.
  private lastReplies(events: SessionEvent[], activeStart: number): Set<number> {
    const replies = new Set<number>();
    let found = false;
    let nextTurn: TurnMetadata | undefined;
    for (let i = events.length - 1; i >= 0; i--) {
      const event = events[i];
      const turn = this.findTurnForIndex(i);
      if (
        turn !== nextTurn ||
        i + 1 === activeStart ||
        (event.eventKind === "user_message" && !event.steer)
      ) {
        found = false;
      }
      if (!found && event.eventKind === "agent_message" && !isBlankAgentMessage(event)) {
        replies.add(i);
        found = true;
      }
      nextTurn = turn;
    }
    return replies;
  }

  // Detailed and Compact share the same finished-tool summaries. Compact's
  // live and interrupted groups are handled separately by membership.
  private settledMode(index: number, latestUserMessageIndex: number): GroupMode | null {
    const turn = this.findTurnForIndex(index);
    if (turn) return turn.interrupted ? null : { turn };
    return this.props.isPrompting && index >= latestUserMessageIndex ? null : {};
  }

  private liveTailFor(
    events: SessionEvent[],
    latestUserMessageIndex: number,
    isPrompting: boolean,
  ): LiveTail | null {
    if (!isPrompting || this.props.toolActivity !== "compact") return null;
    const start = latestUserMessageIndex + 1;
    // Whether a rendered event follows each live-turn index, in one backward
    // pass — the per-"think" checks would otherwise rescan the suffix each
    // time, going quadratic on think-heavy turns. Blank streaming placeholders
    // render nothing, so they never count.
    const visibleAfter: boolean[] = new Array(Math.max(0, events.length - start));
    let seenVisible = false;
    for (let i = events.length - 1; i >= start; i--) {
      visibleAfter[i - start] = seenVisible;
      const event = events[i];
      if (event.eventKind === "compaction" && event.status === "in_progress") continue;
      if (!isBlankAgentMessage(event) && !isSteerMessage(event)) seenVisible = true;
    }

    // Count only steps that will render standalone. A completed "think"
    // (e.g. Guardian Review) folds as soon as another visible event follows.
    // Until then it occupies a slot, as does a review still in progress.
    const toolIndices: number[] = [];
    let trailingThoughts = 0;
    for (let i = start; i < events.length; i++) {
      const event = events[i];
      if (event.eventKind !== "agent_thought" && event.eventKind !== "tool_call") continue;
      if (this.findTurnForIndex(i)) continue;
      if (event.eventKind === "agent_thought") {
        trailingThoughts++;
        continue;
      }
      trailingThoughts = 0;
      if (isSettledThink(event) && visibleAfter[i - start]) continue;
      toolIndices.push(i);
    }
    const keepTools = Math.max(0, COMPACT_ACTIVITY_ROWS - trailingThoughts);
    const foldBoundary = keepTools === 0 ? events.length : (toolIndices.at(-keepTools) ?? -1);
    return {
      foldBoundary: this.clampFoldBoundaryToPinned(events, toolIndices, foldBoundary),
      start,
      visibleAfter,
    };
  }

  /**
   * Freezes the fold boundary at the earliest pinned (user-expanded
   * standalone) tool: it and every tool after it stay out of the fold until
   * the user collapses it, at which point the boundary jumps forward to
   * wherever the tail computation has advanced. Tools already folded when
   * pinning happens (expanded from inside an open group) never appear here —
   * `ToolCallExpansionState` only pins standalone expands — so the boundary
   * still never moves backward.
   */
  private clampFoldBoundaryToPinned(
    events: SessionEvent[],
    toolIndices: number[],
    foldBoundary: number,
  ): number {
    const pinned = this.expansion.pinnedToolCallIds;
    if (foldBoundary === -1 || pinned.size === 0) return foldBoundary;
    for (const index of toolIndices) {
      if (index >= foldBoundary) break;
      const event = events[index];
      if (event.eventKind === "tool_call" && pinned.has(event.toolCallId)) return index;
    }
    return foldBoundary;
  }

  /**
   * Settled "think" steps fold when superseded. All other visible tools
   * (including in-flight reviews in compact mode) use the row boundary.
   */
  private foldsBehindTail(event: ToolCall, index: number, tail: LiveTail): boolean {
    if (this.expansion.pinnedToolCallIds.has(event.toolCallId)) return false;
    if (isSettledThink(event)) return tail.visibleAfter[index - tail.start];
    return index < tail.foldBoundary;
  }

  /**
   * Each interrupted turn's settled fold boundary and trailing-visibility map.
   * The live tail is an automatic layout-stability affordance, so once
   * the interrupt settles every finished tool becomes foldable. Explicitly
   * expanded tools still clamp the boundary: the earliest pin and every tool
   * after it remain visible (PE-2401, PE-2402). `visibleAfter` keeps trailing
   * thoughts and "think" steps on their existing streaming visibility rules.
   */
  private readonly interruptedTurnFolds = $derived.by(() => {
    const folds = new Map<TurnMetadata, LiveTail>();
    const turns = this.props.turns;
    if (!turns || this.props.toolActivity !== "compact") return folds;
    const events = this.props.events;
    for (const turn of turns) {
      if (!turn.interrupted) continue;
      const start = turn.startIndex;
      const end = Math.min(turn.endIndex, events.length - 1);
      const realToolIndices: number[] = [];
      for (let i = start; i <= end; i++) {
        const event = events[i];
        if (event.eventKind !== "tool_call") continue;
        if (event.kind !== "think") realToolIndices.push(i);
      }
      const visibleAfter: boolean[] = new Array(Math.max(0, end - start + 1));
      let seenVisible = false;
      for (let i = end; i >= start; i--) {
        visibleAfter[i - start] = seenVisible;
        if (!isBlankAgentMessage(events[i]) && !isSteerMessage(events[i])) seenVisible = true;
      }
      // Every real tool is behind the settled boundary unless an explicit pin
      // pulls it back. `end + 1` is outside the turn, so every in-range index
      // satisfies `index < foldBoundary`.
      const foldBoundary = end + 1;
      folds.set(turn, {
        foldBoundary: this.clampFoldBoundaryToPinned(events, realToolIndices, foldBoundary),
        start,
        visibleAfter,
      });
    }
    return folds;
  });

  /**
   * Membership and shared group items for "compact" mode: each live span
   * between steer prompts folds into a summary line above the visible tools.
   * Unlike "grouped" it absorbs interim messages and allows single-tool folds;
   * steer prompts remain visible chronological boundaries between the spans.
   */
  private compactFoldsFor(
    events: SessionEvent[],
    liveTail: LiveTail | null,
  ): Map<number, { item: Extract<GroupedItem, { kind: "event_group" }>; pushed: boolean }> {
    const folds = new Map<
      number,
      { item: Extract<GroupedItem, { kind: "event_group" }>; pushed: boolean }
    >();
    if (!liveTail || this.props.toolActivity !== "compact") return folds;

    // A live steer is a visible chronological boundary. Build an independent
    // compact fold on each side so no later tool can be rendered above it.
    let segmentStart = liveTail.start;
    for (let i = segmentStart; i <= events.length; i++) {
      const isBoundary =
        i === events.length ||
        isTranscriptBoundary(events[i]) ||
        this.postTurnMessages.has(i) ||
        (isSteerMessage(events[i]) && !this.findTurnForIndex(i));
      if (!isBoundary) continue;
      this.addCompactFoldForRange(folds, events, liveTail, segmentStart, i - 1);
      segmentStart = i + 1;
    }
    return folds;
  }

  private addCompactFoldForRange(
    folds: Map<number, { item: Extract<GroupedItem, { kind: "event_group" }>; pushed: boolean }>,
    events: SessionEvent[],
    liveTail: LiveTail,
    start: number,
    end: number,
  ): void {
    const foldedTools = new Set<number>();
    let firstToolIndex: number | undefined;
    let lastToolIndex = -1;
    let hasPinnedTool = false;
    let visibleTools = 0;
    let thoughts = 0;
    for (let i = start; i <= end; i++) {
      if (this.findTurnForIndex(i)) continue;
      const event = events[i];
      if (event.eventKind === "agent_thought") thoughts++;
      if (event.eventKind !== "tool_call") continue;
      firstToolIndex ??= i;
      lastToolIndex = i;
      if (this.expansion.pinnedToolCallIds.has(event.toolCallId)) hasPinnedTool = true;
      if (this.foldsBehindTail(event, i, liveTail)) foldedTools.add(i);
      else visibleTools++;
    }

    // Before any tool folds, interleaved thoughts can already overflow the
    // three rows. Keep the newest ones that fit and make the rest expandable.
    // Explicitly pinned tools may stretch the tail while the user reads.
    const overflow = hasPinnedTool ? 0 : thoughts + visibleTools - COMPACT_ACTIVITY_ROWS;
    if (!foldedTools.size && overflow <= 0) return;

    const items: SessionEventGroupItem[] = [];
    let thoughtNumber = 0;
    for (let i = start; i <= end; i++) {
      if (this.findTurnForIndex(i)) continue;
      const event = events[i];
      if (event.eventKind === "agent_thought") thoughtNumber++;
      // A tool summary also absorbs interim narration and reasoning. Keep
      // trailing replies and the current thought outside it.
      const interim =
        foldedTools.size > 0 && i < lastToolIndex && SessionEventsState.isBufferable(event);
      const olderThought = event.eventKind === "agent_thought" && thoughtNumber <= overflow;
      if (!foldedTools.has(i) && !interim && !olderThought) continue;
      if (isBlankAgentMessage(event)) continue;
      items.push({ event, index: i });
    }
    if (items.length === 0) return;
    // Keep an open reasoning fold mounted when the first tool joins it.
    const idIndex = firstToolIndex ?? items[0].index;
    const fold = {
      item: {
        id: `group-${this.rowId(idIndex)}`,
        kind: "event_group" as const,
        events: items,
        live: true,
      },
      pushed: false,
    };
    for (const { index } of items) folds.set(index, fold);
  }

  /**
   * Per-turn cache for `interruptedCompactFoldsFor`, keyed by the turn's
   * `startIndex`. `Session.svelte.ts`'s `flushTranscript` rebuilds `turns`
   * (and every `TurnMetadata` object in it) on every transcript flush —
   * up to every `VISIBLE_TRANSCRIPT_FLUSH_MS` while a reply streams — so
   * caching by object reference would never hit; `startIndex` is the stable,
   * effectively-unique stand-in (turns don't overlap and offsets are
   * preserved across history rotation). An interrupted turn's own event range
   * is frozen the moment it finishes (`TurnMaterializer.finishCurrentTurn`
   * never revisits a pushed turn), so once computed, a fold never needs to
   * change — except if this `SessionEventsState` instance outlives a session
   * switch (it does; see `ChatSessionScope.svelte.ts`) and a new session's
   * turn reuses the same small `startIndex`. `startedAt`/`endIndex` are
   * stored alongside the fold to detect that case and recompute instead of
   * serving a stale fold. The fold also depends on the user's pins (a pinned
   * tool stays out of it), so the pinned set — reassigned wholesale on every
   * change — is stored by reference and any pin change recomputes. A plain
   * `Map`, not reactive state: reading a reactive collection from inside a
   * derived has caused infinite reactive loops in this codebase before.
   */
  private readonly interruptedFoldCache = new Map<
    number,
    {
      startedAt: string;
      endIndex: number;
      pinned: ReadonlySet<string>;
      items: Extract<GroupedItem, { kind: "event_group" }>[];
    }
  >();

  /**
   * Each interrupted "compact" turn's settled folds include the automatic
   * tail once streaming ends. Finished tools before the earliest explicit pin
   * and interim messages with a later tool form groups on each side of a
   * compaction, anchored on each group's first tool. Membership rather
   * than contiguity means interleaved thoughts render beside the fold without
   * splitting it into re-keyed groups, and folded interim messages stay in it.
   *
   * Folds are computed once per turn and cached in `interruptedFoldCache`
   * (see its doc comment): an interrupted turn's event range never changes,
   * so re-scanning it on every transcript flush would be O(interrupted turns
   * × their event ranges) on every flush during streaming, for turns whose
   * answer can never change. Steady state is an O(1) cache lookup per turn.
   */
  private interruptedCompactFoldsFor(
    events: SessionEvent[],
  ): Map<number, { item: Extract<GroupedItem, { kind: "event_group" }>; pushed: boolean }> {
    const folds = new Map<
      number,
      { item: Extract<GroupedItem, { kind: "event_group" }>; pushed: boolean }
    >();
    if (this.props.toolActivity !== "compact") return folds;
    const liveKeys = new Set<number>();
    for (const [turn, foldPlan] of this.interruptedTurnFolds) {
      const key = turn.startIndex;
      liveKeys.add(key);
      const pinned = this.expansion.pinnedToolCallIds;
      let cached = this.interruptedFoldCache.get(key);
      if (
        !cached ||
        cached.startedAt !== turn.startedAt ||
        cached.endIndex !== turn.endIndex ||
        cached.pinned !== pinned
      ) {
        const items: Extract<GroupedItem, { kind: "event_group" }>[] = [];
        const end = Math.min(turn.endIndex, events.length - 1);
        let start = turn.startIndex;
        for (let i = start; i <= end + 1; i++) {
          if (i <= end && !isTranscriptBoundary(events[i])) continue;
          const item = this.computeInterruptedFold(events, turn, foldPlan, start, i - 1);
          if (item) items.push(item);
          start = i + 1;
        }
        cached = { startedAt: turn.startedAt, endIndex: turn.endIndex, pinned, items };
        this.interruptedFoldCache.set(key, cached);
      }
      for (const item of cached.items) {
        const fold = { item, pushed: false };
        for (const { index } of item.events) folds.set(index, fold);
      }
    }
    // Drop entries for turns no longer among the interrupted folds (a full
    // transcript rewrite removed one, or this instance moved to a different
    // session) so the cache cannot grow unboundedly over the component's
    // lifetime.
    for (const key of this.interruptedFoldCache.keys()) {
      if (!liveKeys.has(key)) this.interruptedFoldCache.delete(key);
    }
    return folds;
  }

  private computeInterruptedFold(
    events: SessionEvent[],
    turn: TurnMetadata,
    foldPlan: LiveTail,
    start: number,
    end: number,
  ): Extract<GroupedItem, { kind: "event_group" }> | null {
    let lastToolIndex = -1;
    for (let i = start; i <= end; i++) {
      if (events[i].eventKind === "tool_call") lastToolIndex = i;
    }
    if (lastToolIndex === -1) return null;
    const items: SessionEventGroupItem[] = [];
    for (let i = start; i <= end; i++) {
      const event = events[i];
      if (event.eventKind !== "tool_call" || !isToolFinished(event)) continue;
      if (!this.foldsBehindTail(event, i, foldPlan)) continue;
      items.push({ event, index: i });
    }
    if (items.length === 0) return null;
    const idIndex = items[0].index;
    for (let i = start; i <= end; i++) {
      const event = events[i];
      if (i >= lastToolIndex && !isSteerMessage(event)) continue;
      if (
        (event.eventKind !== "agent_message" && !isSteerMessage(event)) ||
        isBlankAgentMessage(event)
      ) {
        continue;
      }
      items.push({ event, index: i });
    }
    items.sort((a, b) => a.index - b.index);
    return {
      id: `group-${this.rowId(idIndex)}`,
      kind: "event_group",
      events: items,
      turn,
      live: true,
    };
  }

  private nextGroupModeForTool(
    events: SessionEvent[],
    from: number,
    latestUserMessageIndex: number,
  ): GroupMode | null {
    const turn = this.findTurnForIndex(from);
    for (let j = from + 1; j < events.length; j++) {
      // Late tool calls may arrive after the prompt response without a new
      // user message. They must not pull the completed reply into their fold.
      if (this.findTurnForIndex(j) !== turn || this.postTurnMessages.has(j)) return null;
      const e = events[j];
      if (SessionEventsState.isBufferable(e)) continue;
      return e.eventKind === "tool_call" && isToolFinished(e)
        ? this.settledMode(j, latestUserMessageIndex)
        : null;
    }
    return null;
  }

  private readonly turnByIndex = $derived.by(() => {
    const turns = this.props.turns;
    const lookup = new Map<number, TurnMetadata>();
    if (!turns) return lookup;
    for (const turn of turns) {
      for (let i = turn.startIndex; i <= turn.endIndex; i++) {
        if (!lookup.has(i)) lookup.set(i, turn); // preserve first-match semantics of .find()
      }
    }
    return lookup;
  });

  private findTurnForIndex(index: number): TurnMetadata | undefined {
    return this.turnByIndex.get(index);
  }

  // ACP v1 has no turn boundaries for unsolicited follow-ups. Keep their
  // message rows visible between tool runs until the next ordinary prompt.
  private readonly postTurnMessages = $derived.by(() => {
    const messages = new Set<number>();
    if (!this.props.turns?.length) return messages;
    const { events, activeTurnStartIndex } = this.props;
    const end = Math.min(activeTurnStartIndex ?? events.length, events.length);
    let afterRecordedTurn = false;
    for (let index = 0; index < end; index++) {
      const event = events[index];
      if (this.findTurnForIndex(index)) {
        afterRecordedTurn = true;
      } else if (event.eventKind === "user_message" && !event.steer) {
        afterRecordedTurn = false;
      } else if (
        afterRecordedTurn &&
        event.eventKind === "agent_message" &&
        !isBlankAgentMessage(event)
      ) {
        messages.add(index);
      }
    }
    return messages;
  });

  private latestUserMessageIndex(events: readonly SessionEvent[]): number {
    for (let i = events.length - 1; i >= 0; i--) {
      const event = events[i];
      if (event.eventKind === "user_message" && !event.steer) return i;
    }
    return -1;
  }
}

function isSettledThink(event: ToolCall): boolean {
  return event.kind === "think" && isToolFinished(event);
}

function isTranscriptBoundary(event: SessionEvent): boolean {
  return event.eventKind === "agent_notice" || event.eventKind === "compaction";
}

function isSteerMessage(event: SessionEvent): boolean {
  return event.eventKind === "user_message" && event.steer === true;
}

function isBlankAgentMessage(event: SessionEvent | undefined): boolean {
  if (event?.eventKind !== "agent_message") return false;
  if (event.content.length === 0) return true;
  return event.content.every((block) => block.type === "text" && block.text.trim().length === 0);
}

/** Events that never count as "real" content following a thought. */
function isTransientForThoughtVisibility(event: SessionEvent): boolean {
  return (
    event.eventKind === "agent_thought" ||
    event.eventKind === "mode_change" ||
    (event.eventKind === "compaction" && event.status === "in_progress") ||
    isBlankAgentMessage(event)
  );
}
