import {
  camberConversationAgentRestart,
  camberConversationDebugClear,
  camberConversationDebugRead,
  camberConversationDebugSetCapture,
} from "@camber/helperapi";
import type { ConversationDebugTarget } from "@camber/helperapi/schemas";
import { coalesceACPTextChunkNotificationBatch } from "@camber/rpc/assistant";
import { normalizeAgentServerName } from "../agentServers";
import {
  ACPDebugLog,
  estimatedEntryBytes,
  MAX_ACP_DEBUG_LOG_BYTES_PER_AGENT,
  normalizeDumpEntries,
  type ACPDebugAPI,
  type ACPDebugCaptureAPI,
  type ACPDebugCaptureState,
  type ACPDumpEntry,
} from "../debugDump";

export interface OwnedDebugChange {
  captureId: string;
  revision: number;
}

export interface OwnedDebugTransport {
  setCapture: typeof camberConversationDebugSetCapture;
  read: typeof camberConversationDebugRead;
  clear: typeof camberConversationDebugClear;
  restart: typeof camberConversationAgentRestart;
  onDidChange(listener: (change: OwnedDebugChange) => void): () => void;
  onReconnect?(listener: () => void): () => void;
}

export const ownedDebugRequests = {
  setCapture: camberConversationDebugSetCapture,
  read: camberConversationDebugRead,
  clear: camberConversationDebugClear,
  restart: camberConversationAgentRestart,
};

interface OwnedDebugOptions {
  transport: OwnedDebugTransport;
  defaultAgentServer(): string;
  loadLocalDump(entries: ACPDumpEntry[], agentServer: string): Promise<unknown>;
  isConversationPersisted?(conversationId: string): boolean;
  reportError(error: unknown): void;
}

type OrderedEntry = ACPDumpEntry & { ordinal?: number; epoch?: number; batch?: number };
interface Capture {
  agentServer: string;
  conversationId: string;
  sessionId: string | null;
  enabled: boolean;
  applied: boolean;
  persisted: boolean;
  clearing: number;
  captureId?: string;
  // Last helper-issued page boundary and the retained entries through it.
  checkpoint?: { cursor: string; ordinal: number };
  revision: number;
  wantedRevision: number;
  entries: OrderedEntry[];
  bytes: number;
  work: Promise<void>;
  lastReadAt?: number;
  refreshTimer?: ReturnType<typeof setTimeout>;
  refreshQueued: boolean;
}

const REFRESH_INTERVAL_MS = 50;

/** Mirrors the current endpoint's captures for the synchronous dump and trajectory readers. */
export class OwnedDebug implements ACPDebugAPI {
  private readonly captures = new Map<string, Capture>();
  private readonly captureListeners = new Set<(state: ACPDebugCaptureState) => void>();
  private readonly entryListeners = new Set<(agentServer: string) => void>();
  private readonly imports = new ACPDebugLog();
  private readonly importedAgents = new Set<string>();
  private readonly unsubscribe: (() => void)[];
  private generation = 0;
  private nextBatch = 0;
  private disposed = false;

  constructor(private readonly options: OwnedDebugOptions) {
    const { transport } = options;
    this.unsubscribe = [transport.onDidChange((change) => this.didChange(change))];
    const offReconnect = transport.onReconnect?.(() => this.reconnect());
    if (offReconnect) this.unsubscribe.push(offReconnect);
  }

  readonly capture: ACPDebugCaptureAPI = {
    state: () => this.captureState(),
    subscribe: (listener) => {
      this.captureListeners.add(listener);
      listener(this.captureState());
      return () => this.captureListeners.delete(listener);
    },
    setConversationCollecting: (agent, conversation, session, enabled) =>
      this.setCollecting(agent, conversation, session, enabled),
    resetConversationCollecting: (agent, conversation, session) =>
      this.setCollecting(agent, conversation, session, false),
    isConversationCollecting: (agent, conversation) =>
      this.captures.get(this.key(agent, conversation))?.enabled ?? false,
    bindConversationSession: (agent, conversation, session) => {
      const capture = this.captures.get(this.key(agent, conversation));
      if (!capture || capture.sessionId === session) return;
      capture.sessionId = session;
      capture.persisted = true;
      this.emitCapture();
      void this.applyCapture(capture);
    },
    setSessionCollecting: (agent, session, enabled) => {
      for (const capture of this.forSession(agent, session)) {
        this.setCollecting(agent, capture.conversationId, session, enabled);
      }
    },
    resetSessionCollecting: (agent, session) => {
      this.capture.setSessionCollecting(agent, session, false);
    },
    isCollecting: (agent, session) =>
      session !== null && this.forSession(agent, session).some((capture) => capture.enabled),
  };

  /**
   * Call once nav has the draft (or an existing conversation is writable),
   * before a helper operation can create or restore its agent session.
   */
  async prepareConversation(agentServer: string, conversationId: string): Promise<void> {
    const capture = this.captures.get(this.key(agentServer, conversationId));
    if (!capture) return;
    capture.persisted = true;
    await this.applyCapture(capture);
  }

  /** A live turn can settle before the endpoint's next debug revision notification. */
  async refreshAfterTurn(agentServer: string, conversationId: string): Promise<void> {
    const capture = this.captures.get(this.key(agentServer, conversationId));
    if (capture?.enabled && capture.captureId) {
      await this.enqueue(capture, (current) => this.readCapture(capture, current));
    }
  }

  subscribeEntries(listener: (agentServer: string) => void): () => void {
    this.entryListeners.add(listener);
    return () => this.entryListeners.delete(listener);
  }

  dump(agentServer?: string): ACPDumpEntry[] {
    const agent = this.agent(agentServer);
    if (this.importedAgents.has(agent)) return this.imports.dump(agent);
    const ordered = this.forAgent(agent)
      .flatMap((capture) => capture.entries)
      .sort((a, b) => (a.epoch ?? 0) - (b.epoch ?? 0) || (a.ordinal ?? 0) - (b.ordinal ?? 0));
    const frames = ordered.filter(
      (entry, i) =>
        !entry.ordinal ||
        entry.epoch !== ordered[i - 1]?.epoch ||
        entry.ordinal !== ordered[i - 1]?.ordinal,
    );
    // Use the desktop notification coalescer on each newly observed burst.
    // Keep revision, routing and sequence boundaries out of the exported ACP.
    const envelopes = frames.map(({ ordinal, epoch, batch, ...message }) => ({
      epoch,
      batch,
      sessionSeq: ordinal,
      message,
    }));
    const { notifications } = coalesceACPTextChunkNotificationBatch(envelopes);
    return structuredClone(
      notifications.map((item) => (item as (typeof envelopes)[number]).message),
    );
  }

  dumpJSON(agentServer?: string): string {
    return JSON.stringify(this.dump(agentServer), null, 2);
  }

  clear(agentServer?: string): void {
    const agent = this.agent(agentServer);
    this.importedAgents.delete(agent);
    this.imports.clear(agent);
    for (const capture of this.forAgent(agent)) {
      capture.checkpoint = undefined;
      capture.entries = [];
      capture.bytes = 0;
      capture.clearing++;
      void this.enqueue(capture, async (current) => {
        try {
          if (!capture.captureId) return;
          const state = await this.options.transport.clear(this.target(capture));
          if (current()) capture.revision = state.revision;
        } finally {
          if (current()) {
            capture.clearing--;
            if (!capture.clearing && capture.wantedRevision > capture.revision) {
              this.scheduleRefresh(capture, capture.wantedRevision);
            }
          }
        }
      });
    }
    this.emitEntries(agent);
  }

  async load(entries: ACPDumpEntry[] | string, agentServer?: string): Promise<void> {
    const agent = this.agent(agentServer);
    const parsed = normalizeDumpEntries(
      typeof entries === "string" ? JSON.parse(entries) : entries,
    );
    await this.options.loadLocalDump(parsed, agent);
    if (this.disposed) return;
    this.imports.replace(agent, parsed);
    this.importedAgents.add(agent);
    this.emitEntries(agent);
  }

  async restartServer(agentServer?: string): Promise<void> {
    const result = await this.options.transport.restart({
      agentServer: this.agent(agentServer),
      requestId: crypto.randomUUID(),
    });
    if (result.outcome !== "succeeded") {
      throw new Error(result.error?.message ?? "ACP server restart failed");
    }
  }

  dispose(): void {
    if (this.disposed) return;
    this.disposed = true;
    for (const stop of this.unsubscribe) stop();
    for (const capture of this.captures.values()) clearTimeout(capture.refreshTimer);
    for (const agent of this.importedAgents) this.imports.clear(agent);
    this.importedAgents.clear();
    this.captures.clear();
    this.entryListeners.clear();
    this.captureListeners.clear();
  }

  private setCollecting(
    agent: string,
    conversation: string,
    session: string | null,
    enabled: boolean,
  ): void {
    if (this.disposed) return;
    const key = this.key(agent, conversation);
    let capture = this.captures.get(key);
    if (!capture) {
      if (!enabled) return;
      const persisted = this.options.isConversationPersisted?.(conversation);
      // A local preview can display the original ACP session ID. A bound
      // session without a nav row is ineligible for helper capture.
      if (session !== null && persisted === false) return;
      capture = {
        agentServer: this.agent(agent),
        conversationId: conversation,
        sessionId: session,
        enabled: false,
        applied: false,
        persisted: session !== null || persisted === true,
        clearing: 0,
        revision: -1,
        wantedRevision: -1,
        entries: [],
        bytes: 0,
        work: Promise.resolve(),
        refreshQueued: false,
      };
      this.captures.set(key, capture);
    }
    capture.sessionId = session ?? capture.sessionId;
    capture.persisted ||= capture.sessionId !== null;
    capture.enabled = enabled;
    if (enabled && this.importedAgents.delete(capture.agentServer)) {
      this.imports.clear(capture.agentServer);
      this.emitEntries(capture.agentServer);
    }
    this.emitCapture();
    if (capture.persisted) void this.applyCapture(capture);
  }

  private applyCapture(capture: Capture): Promise<void> {
    return this.enqueue(capture, async (current) => {
      const enabled = capture.enabled;
      if (enabled === capture.applied) return;
      try {
        // The conversation ID can be resolved again after an endpoint reconnect.
        const state = await this.options.transport.setCapture({
          agentServer: capture.agentServer,
          conversationId: capture.conversationId,
          enabled,
        });
        if (!current()) return;
        capture.applied = state.enabled;
        if (capture.captureId !== state.captureId) capture.checkpoint = undefined;
        capture.captureId = state.captureId;
        // Catch frames committed before the setCapture response became visible.
        this.scheduleRefresh(capture, state.revision);
      } catch (error) {
        if (current() && capture.enabled === enabled) {
          capture.enabled = capture.applied;
          this.emitCapture();
        }
        throw error;
      }
    });
  }

  private didChange(change: OwnedDebugChange): void {
    for (const capture of this.captures.values()) {
      if (capture.captureId === change.captureId && change.revision > capture.revision) {
        this.scheduleRefresh(capture, change.revision);
        break;
      }
    }
  }

  private scheduleRefresh(capture: Capture, revision: number): void {
    capture.wantedRevision = Math.max(capture.wantedRevision, revision);
    if (capture.refreshQueued) return;
    capture.refreshQueued = true;
    // Deliver an idle capture on the next task. Throttle repeated reads during
    // a burst without adding a fixed delay to a terminal notification.
    const delay =
      capture.lastReadAt === undefined
        ? 0
        : Math.max(0, capture.lastReadAt + REFRESH_INTERVAL_MS - performance.now());
    capture.refreshTimer = setTimeout(() => {
      capture.refreshTimer = undefined;
      void this.enqueue(capture, async (current) => {
        capture.lastReadAt = performance.now();
        const requested = capture.wantedRevision;
        try {
          await this.readCapture(capture, current);
        } finally {
          if (current()) {
            capture.refreshQueued = false;
            if (
              !capture.clearing &&
              capture.wantedRevision > Math.max(requested, capture.revision)
            ) {
              this.scheduleRefresh(capture, capture.wantedRevision);
            }
          }
        }
      });
    }, delay);
  }

  private async readCapture(capture: Capture, current: () => boolean): Promise<void> {
    try {
      await this.readPages(capture, current);
    } catch (error) {
      if (!current()) return;
      // Eviction can invalidate a cursor while a page is in flight.
      if (!(error instanceof DebugCursorError)) throw error;
      capture.checkpoint = undefined;
      await this.readPages(capture, current);
    }
  }

  private async readPages(capture: Capture, current: () => boolean): Promise<void> {
    if (!capture.captureId) return;
    let checkpoint: Capture["checkpoint"];
    let cursor: string | undefined;
    let revision = -1;
    let bytes = 0;
    const previousBatches = new Map(
      capture.entries
        .filter((entry) => entry.epoch === this.generation)
        .map((entry) => [entry.ordinal, entry.batch]),
    );
    const batch = ++this.nextBatch;
    const entries: OrderedEntry[] = [];
    let firstRevision: number | undefined;
    do {
      const page = await this.options.transport
        .read({ ...this.target(capture), cursor })
        .catch((error: unknown) => {
          if (
            cursor !== undefined &&
            typeof error === "object" &&
            error !== null &&
            "message" in error &&
            String(error.message).includes("debug capture cursor expired or invalid")
          )
            throw new DebugCursorError(error);
          throw error;
        });
      if (!current()) return;
      if (page.state.captureId !== capture.captureId) {
        throw new Error("ACP debug page belongs to a different capture");
      }
      firstRevision ??= page.state.revision;
      revision = page.state.revision;
      if (!cursor && page.nextCursor && capture.checkpoint) {
        const first = page.entries.at(0)?.ordinal;
        const last = page.entries.at(-1)?.ordinal;
        if (first !== undefined && last !== undefined && last <= capture.checkpoint.ordinal) {
          checkpoint = capture.checkpoint;
          for (const entry of capture.entries) {
            if (
              entry.ordinal !== undefined &&
              entry.ordinal >= first &&
              entry.ordinal <= checkpoint.ordinal
            ) {
              entries.push(entry);
              bytes += estimatedEntryBytes(entry);
            }
          }
          cursor = checkpoint.cursor;
          continue;
        }
      }
      for (const entry of page.entries) {
        const dumpEntry = {
          ...entry,
          epoch: this.generation,
          batch: previousBatches.get(entry.ordinal) ?? batch,
        };
        entries.push(dumpEntry);
        bytes += estimatedEntryBytes(dumpEntry);
      }
      // The helper has the same per-agent wire budget. The browser estimates
      // UTF-16 storage, so a retained wire page can expand beyond its budget.
      let dropped = 0;
      while (bytes > MAX_ACP_DEBUG_LOG_BYTES_PER_AGENT && dropped < entries.length) {
        bytes -= estimatedEntryBytes(entries[dropped++]);
      }
      if (dropped > 0) entries.splice(0, dropped);
      if (page.nextCursor && page.nextCursor === cursor)
        throw new Error("ACP debug cursor stalled");
      cursor = page.nextCursor;
      const ordinal = page.entries.at(-1)?.ordinal;
      if (cursor && ordinal !== undefined) {
        checkpoint = { cursor, ordinal };
        // Publish progress even when writers continually extend the tail.
        if (revision > firstRevision) {
          capture.wantedRevision = Math.max(capture.wantedRevision, revision);
          revision = firstRevision;
          break;
        }
      }
    } while (cursor);
    if (capture.clearing) return;
    capture.checkpoint = checkpoint;
    capture.revision = revision;
    capture.entries = entries;
    capture.bytes = bytes;
    this.trimAgent(capture.agentServer);
    this.emitEntries(capture.agentServer);
  }

  private trimAgent(agent: string): void {
    const captures = this.forAgent(agent);
    let over = captures.reduce((total, capture) => total + capture.bytes, 0);
    over -= MAX_ACP_DEBUG_LOG_BYTES_PER_AGENT;
    for (const capture of captures) {
      if (over <= 0) break;
      let removed = 0;
      let count = 0;
      while (count < capture.entries.length && removed < over) {
        removed += estimatedEntryBytes(capture.entries[count++]);
      }
      capture.entries = capture.entries.slice(count);
      capture.bytes -= removed;
      over -= removed;
    }
  }

  private reconnect(): void {
    this.generation++;
    for (const capture of this.captures.values()) {
      clearTimeout(capture.refreshTimer);
      capture.refreshTimer = undefined;
      capture.checkpoint = undefined;
      capture.captureId = undefined;
      capture.applied = false;
      capture.clearing = 0;
      capture.revision = -1;
      capture.wantedRevision = -1;
      capture.refreshQueued = false;
      capture.work = Promise.resolve();
      // An acknowledged capture always has a saved nav row. Unbound local
      // drafts still wait for prepareConversation.
      if (capture.persisted) void this.applyCapture(capture);
    }
  }

  private enqueue(
    capture: Capture,
    work: (current: () => boolean) => Promise<void>,
  ): Promise<void> {
    const generation = this.generation;
    const current = () => !this.disposed && this.generation === generation;
    capture.work = capture.work
      .then(async () => {
        if (current()) await work(current);
      })
      .catch((error: unknown) => {
        if (current()) this.options.reportError(error);
      });
    return capture.work;
  }

  private captureState(): ACPDebugCaptureState {
    const pendingConversations: Array<{ agentServer: string; conversationId: string }> = [];
    const sessions: Array<{ agentServer: string; sessionId: string; collecting: boolean }> = [];
    for (const { agentServer, conversationId, sessionId, enabled } of this.captures.values()) {
      if (sessionId !== null) sessions.push({ agentServer, sessionId, collecting: enabled });
      else if (enabled) pendingConversations.push({ agentServer, conversationId });
    }
    return { collecting: false, pendingConversations, sessions };
  }

  private emitCapture(): void {
    const state = this.captureState();
    for (const listener of this.captureListeners) listener(state);
  }

  private emitEntries(agent: string): void {
    for (const listener of this.entryListeners) listener(agent);
  }

  private forAgent(agent: string): Capture[] {
    return [...this.captures.values()].filter((capture) => capture.agentServer === agent);
  }

  private forSession(agent: string, session: string): Capture[] {
    return this.forAgent(this.agent(agent)).filter((capture) => capture.sessionId === session);
  }

  private target(capture: Capture): ConversationDebugTarget {
    return { agentServer: capture.agentServer, captureId: capture.captureId };
  }

  private agent(agent?: string): string {
    return normalizeAgentServerName(agent ?? this.options.defaultAgentServer());
  }

  private key(agent: string, conversation: string): string {
    return `${this.agent(agent)}\0${conversation}`;
  }
}

class DebugCursorError extends Error {
  constructor(cause: unknown) {
    super("Unable to read the next ACP debug page", { cause });
  }
}
