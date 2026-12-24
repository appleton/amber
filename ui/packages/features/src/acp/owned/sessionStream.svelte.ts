import type { ContentBlock } from "@agentclientprotocol/sdk";
import type { ConversationEventV2, ConversationPayloadReference } from "@camber/helperapi/schemas";
import type { AppStore } from "../hostAdapter";
import { sessionRow, sessionRowKinds } from "./sessionEvents";
import { hydratePayload, PayloadReadError, type SessionTransport } from "./sessionTransport";
import { isRecord, ownedErrorReason } from "./wire";

export class HistoryBoundaryChanged extends Error {}

export class SessionStream {
  cursor = $state(0);
  appliedAt = "";
  cursorRewinds = 0;
  ready = $state(false);
  error = $state<Error | null>(null);
  #id: string | null = null;
  #store = "";
  #closed = false;
  #head = 0;
  #initialTailHead = 0;
  #caughtUp = false;
  loadingHistory = $state(false);
  // The reducer publishes the head before the activation round trip. The
  // retained-view identity still uses the connected, acknowledged cursor.
  get publishedHead() {
    return this.cursor > 0 && this.cursor >= this.#head && !this.loadingHistory && !this.error;
  }
  pagedHistory = false;
  private previous = "";
  private frozenHeaders: ConversationEventV2[] = [];
  olderError = $state<Error | null>(null);
  private fillFailures = 0;
  private firstSeq = 1;
  get historyStart() {
    return this.firstSeq;
  }
  private fillTurns = 0;
  fillingInitialWindow = $state(false);

  private olderRetryAt = 0;
  private olderRetryDelay = 250;
  private fillTimer?: ReturnType<typeof setTimeout>;
  private olderRead?: Promise<void>;
  loadingOlder = $state(false);
  get hasOlder() {
    return !!this.previous;
  }
  #corrupt = false;
  #activated = false;
  #disposers: (() => void)[] = [];
  #delivery = Promise.resolve();
  #visible = false;
  #focused = false;
  #waiters = new Set<() => void>();

  constructor(
    private port: SessionTransport,
    readonly conversationId: string,
    private reduce: (event: ConversationEventV2, live: boolean) => void,
    private finishReplay: (atHead: boolean) => void,
    private reset: (storeChanged: boolean) => void,
    private seed: (rows: ConversationEventV2[]) => void,
    private showExcerpt: (events: ConversationEventV2[]) => void,
    private olderHistory: () => "all" | "legs" | "none",
    private beginOlder: () => {
      seed(rows: ConversationEventV2[]): void;
      reduce(row: ConversationEventV2): void;
      prepend(): Generator<number, void, ContentBlock>;
    },
    private readonly appState: AppStore,
  ) {}

  async connect(): Promise<void> {
    if (this.#closed) throw new Error("Session closed");
    if (!this.#disposers.length) {
      this.#disposers.push(
        this.port.onAppend((delivery) => {
          const { subscriptionId } = delivery;
          if (subscriptionId !== this.#id) return;
          const batch = "events" in delivery;
          const applied = this.#delivery.then(async () => {
            const events = batch ? delivery.events : [delivery.event];
            if (!Array.isArray(events) || !events.length || events.length > 128)
              throw new Error("Invalid delivery batch");
            await this.apply(subscriptionId, events);
            if (subscriptionId !== this.#id) throw new Error("Conversation subscription retired");
            return { appliedSeq: events[events.length - 1]!.seq };
          });
          this.#delivery = applied.then(
            () => {},
            (error) => this.recover(subscriptionId, error),
          );
          if (batch) return applied;
        }),
        this.port.onReconnect((id) => {
          if ((!id || id === this.#id) && (!this.#corrupt || this.port.storeId !== this.#store))
            void this.connect().catch(() => {});
        }),
      );
      if (this.port.onDisconnect)
        this.#disposers.push(
          this.port.onDisconnect(() => {
            this.#id = null;
            this.ready = false;
            this.#activated = false;
          }),
        );
    }
    clearTimeout(this.#retryTimer);
    const store = this.port.storeId;
    if (this.#store && this.#store !== store) {
      this.restartHistory(true);
    }
    this.#store = store;
    this.error = null;
    this.#corrupt = false;
    this.release();
    const subscriptionId = crypto.randomUUID();
    this.#id = subscriptionId;
    this.#delivery = Promise.resolve();
    this.#activated = false;
    this.ready = false;
    let reading = false;
    let activating = false;
    try {
      const page = await this.port.methods.subscribeV2({
        conversationId: this.conversationId,
        storeId: store,
        subscriptionId,
        afterSeq: this.cursor,
        pagedHistory: true,
        ...(!this.cursor &&
          this.port.turnPaging && {
            tailTurns: 20,
            deferSettledTools: true,
            ...(this.port.boundedTail && {
              boundedTail: true,
              ...(this.port.packedTail &&
                typeof DecompressionStream !== "undefined" && { packedTail: true }),
            }),
          }),
        ...(this.port.batchDelivery && { batchDelivery: true }),
      });
      if (this.#id !== subscriptionId) {
        void this.port.methods.unsubscribe({ subscriptionId }).catch(() => {});
        return;
      }
      reading = true;
      if (
        page.subscriptionId !== subscriptionId ||
        page.storeId !== store ||
        !Number.isSafeInteger(page.headSeq) ||
        page.headSeq < this.cursor ||
        !Array.isArray(page.events) ||
        page.events.length > 128
      )
        throw new Error("Invalid subscription page");
      this.pagedHistory = page.pagedHistory === true;
      let events = page.events;
      if (page.packedEvents) {
        if (
          !this.port.packedTail ||
          page.events.length ||
          !page.firstSeq ||
          page.packedEvents.length > 400 * 1024
        )
          throw new Error("Invalid packed tail");
        events = await unpackEvents(page.packedEvents);
        if (this.#id !== subscriptionId) return;
        if (
          !events.length ||
          events[0]?.seq !== page.firstSeq ||
          events.length !== page.headSeq - page.firstSeq + 1
        )
          throw new Error("Incomplete packed tail");
      }
      if (page.headSeq > this.cursor && !events.length)
        throw new Error("Invalid subscription page");
      if (page.firstSeq !== undefined) {
        if (
          this.cursor ||
          !Number.isSafeInteger(page.firstSeq) ||
          page.firstSeq < 1 ||
          page.firstSeq > page.headSeq + 1 ||
          !!page.previousCursor !== page.firstSeq > 1
        )
          throw new Error("Invalid turn boundary");
        const boundary = this.checkBoundary(page.boundary, page.firstSeq);
        if (page.firstSeq > 1) this.seed(boundary);
        this.cursor = page.firstSeq - 1;
        this.firstSeq = page.firstSeq;
        this.#initialTailHead = page.headSeq;
        this.previous = page.previousCursor ?? "";
        this.frozenHeaders = this.legHeaders(boundary);
        this.fillTurns = this.port.boundedTail && this.previous ? 20 : 0;
        this.showExcerpt(page.tailPreview ?? []);
      }
      this.#head = page.headSeq;
      // A short resume keeps the mounted transcript, including an empty draft.
      this.loadingHistory =
        this.cursor < this.#head &&
        (this.loadingHistory || !this.#caughtUp || this.#head - this.cursor > 128);
      if (events.some((event) => event.seq > this.#head)) throw new Error("Event beyond page head");
      await this.apply(subscriptionId, events);
      if (this.#id !== subscriptionId) return;
      reading = false;
      activating = true;
      await this.port.methods.activateSubscription({ subscriptionId });
      if (this.#id !== subscriptionId) return;
      this.#activated = true;
      if (this.cursor >= this.#head) this.#caughtUp = true;
      this.update();
      this.publishPresence();
    } catch (error) {
      if (subscriptionId !== this.#id) return;
      if (ownedErrorReason(error) === "CURSOR_AHEAD" && this.cursor > 0) {
        this.cursorRewinds++;
        this.restartHistory();
        await this.connect();
        return;
      }
      if (activating && ownedErrorReason(error) === "NOT_FOUND") {
        this.retryConnection();
        return;
      }
      if (reading) await this.recover(subscriptionId, error);
      else {
        this.error = error instanceof Error ? error : new Error(String(error));
        this.release();
        this.update();
      }
    }
  }

  private readTurns(cursor: string, turns: number) {
    return this.port.methods.readTurns({
      conversationId: this.conversationId,
      storeId: this.port.storeId,
      turns,
      ...(this.pagedHistory && { pagedHistory: true }),
      cursor,
    });
  }

  private checkSlice(
    page: Awaited<ReturnType<SessionStream["readTurns"]>>,
    first: number,
    end: number,
  ) {
    const hasMore = first + page.events.length <= end;
    if (
      !Number.isSafeInteger(first) ||
      first < 1 ||
      !Number.isSafeInteger(end) ||
      end < first ||
      page.firstSeq !== first ||
      page.throughSeq !== end ||
      page.events.length > 128 ||
      (first <= end && !page.events.length) ||
      page.events.some(
        (row, i) =>
          row.seq !== first + i || row.conversationId !== this.conversationId || row.seq > end,
      ) ||
      Boolean(page.nextCursor) !== hasMore
    )
      throw new Error("Invalid conversation turn page");
  }

  private checkBoundary(rows: ConversationEventV2[] | null | undefined, first: number) {
    const boundary = rows ?? [];
    if (
      !Array.isArray(boundary) ||
      boundary.some(
        (row) =>
          !row ||
          row.conversationId !== this.conversationId ||
          !Number.isSafeInteger(row.seq) ||
          row.seq < 1 ||
          row.seq >= first,
      )
    )
      throw new Error("Invalid conversation boundary");
    return boundary;
  }

  loadOlder(reason: "scroll" | "fill" | "handoff" = "scroll"): Promise<void> {
    if (!this.previous) return Promise.resolve();
    if (!this.ready)
      return reason === "handoff"
        ? Promise.reject(new Error("Conversation disconnected"))
        : Promise.resolve();
    if (this.olderRead) return this.olderRead;
    if (reason !== "handoff" && Date.now() < this.olderRetryAt) return Promise.resolve();
    const id = this.#id;
    const read = this.fetchOlder(
      this.fillTurns || 20,
      reason === "fill" || this.fillingInitialWindow,
    )
      .then(
        () => {
          if (this.#id !== id) return;
          this.fillTurns = 0;
          this.olderError = null;
          this.fillFailures = 0;
          this.olderRetryDelay = 250;
          this.olderRetryAt = 0;
        },
        (error) => {
          if (this.#id === id) {
            const delay = this.olderRetryDelay;
            this.olderRetryAt = Date.now() + delay;
            this.olderRetryDelay = Math.min(delay * 2, 5000);
            if (this.fillTurns && ++this.fillFailures >= 3) {
              this.fillTurns = 0;
              this.olderError = error instanceof Error ? error : new Error(String(error));
              console.warn("Loading earlier turns failed", this.olderError);
            } else if (this.fillTurns) {
              clearTimeout(this.fillTimer);
              this.fillTimer = setTimeout(() => {
                if (this.#id === id && this.fillTurns) {
                  this.olderRetryAt = 0;
                  void this.loadOlder("fill").catch(() => {});
                }
              }, delay);
            }
          }
          throw error;
        },
      )
      .finally(() => {
        if (this.olderRead !== read) return;
        this.olderRead = undefined;
        this.fillingInitialWindow = false;
        this.loadingOlder = false;
      });
    this.olderRead = read;
    return read;
  }

  private legHeaders(rows: ConversationEventV2[]) {
    const lastRebase = rows.findLastIndex((row) => row.kind === "historyRebased");
    return rows.filter(
      (row, i) => i >= lastRebase && (row.kind === "historyRebased" || row.kind === "legacyLeg"),
    );
  }

  private trimOlder() {
    if (!this.pagedHistory) return;
    const mode = this.olderHistory();
    if (mode === "none" || (mode === "legs" && !this.frozenHeaders.length)) {
      this.previous = "";
      this.fillTurns = 0;
    }
  }

  private async fetchOlder(turns: number, background: boolean) {
    const id = this.#id;
    if (!id || !this.ready) throw new Error("Conversation disconnected");
    this.loadingOlder = !background;
    const end = this.firstSeq - 1;
    let cursor = this.previous;
    const model = this.beginOlder();
    let expected: number | undefined;
    let previous = "";
    let first = 0;
    let headers = this.frozenHeaders;
    if (this.pagedHistory && this.olderHistory() === "legs") {
      // Only frozen bodies can contribute before a leg that replaced the transcript.
      const header = headers.at(-1)!;
      const [body] = await this.readSourcePage(header.seq);
      if (id !== this.#id) throw new Error("Conversation subscription retired");
      if (body?.kind !== header.kind) throw new Error("Invalid frozen leg source");
      const hydrated = await this.hydrate(body);
      if (id !== this.#id) throw new Error("Conversation subscription retired");
      headers = headers.slice(0, -1);
      model.seed(headers);
      model.reduce(hydrated);
      first = header.seq;
      previous = this.previous;
    } else {
      do {
        const page = await this.readTurns(cursor, turns);
        if (id !== this.#id) throw new Error("Conversation subscription retired");
        this.checkSlice(page, expected ?? page.firstSeq, end);
        if (expected === undefined) {
          if (!!page.previousCursor !== page.firstSeq > 1)
            throw new Error("Invalid previous turn cursor");
          first = page.firstSeq;
          previous = page.previousCursor ?? "";
          const boundary = this.checkBoundary(page.boundary, first);
          headers = this.legHeaders(boundary);
          if (first > 1) model.seed(boundary);
        }
        for (const row of page.events) {
          if (id !== this.#id) throw new Error("Conversation subscription retired");
          if (sessionRowKinds.has(row.kind)) {
            const hydrated = this.hydrate(row);
            model.reduce(hydrated instanceof Promise ? await hydrated : hydrated);
          }
        }
        expected = page.firstSeq + page.events.length;
        cursor = page.nextCursor ?? "";
      } while (cursor);
    }
    if (id !== this.#id || this.firstSeq !== end + 1)
      throw new Error("Conversation history changed");
    const merge = model.prepend();
    let step = merge.next();
    let sourcePage: ConversationEventV2[] = [];
    while (!step.done) {
      const seq = step.value;
      let source = sourcePage.find((row) => row.seq === seq);
      if (!source) {
        sourcePage = await this.readSourcePage(seq);
        source = sourcePage[0];
      }
      if (!source || source.conversationId !== this.conversationId || source.seq !== seq)
        throw new Error("Missing continuation source");
      if (id !== this.#id) throw new Error("Conversation subscription retired");
      const row = sessionRow(await this.hydrate(source));
      const update = row.kind === "acp" && isRecord(row.data.params) && row.data.params.update;
      if (
        !isRecord(update) ||
        !["agent_thought_chunk", "agent_message_chunk", "user_message_chunk"].includes(
          String(update.sessionUpdate),
        ) ||
        !isRecord(update.content)
      )
        throw new Error("Invalid continuation source");
      if (id !== this.#id || this.firstSeq !== end + 1)
        throw new Error("Conversation history changed");
      step = merge.next(update.content as ContentBlock);
    }
    this.firstSeq = first;
    this.previous = previous;
    this.frozenHeaders = headers;
    this.trimOlder();
  }

  private async readSourcePage(seq: number) {
    if (this.pagedHistory) {
      const page = await this.port.methods.readTurns({
        conversationId: this.conversationId,
        storeId: this.#store,
        turns: 1,
        startSeq: seq,
      });
      this.checkSlice(page, seq, page.throughSeq);
      return page.events;
    }
    // Older helpers expose fixed-position reads only through an inactive subscription.
    const subscriptionId = crypto.randomUUID();
    const page = await this.port.methods.subscribeV2({
      subscriptionId,
      storeId: this.#store,
      conversationId: this.conversationId,
      afterSeq: seq - 1,
    });
    try {
      if (
        page.storeId !== this.#store ||
        page.subscriptionId !== subscriptionId ||
        !Array.isArray(page.events) ||
        page.events.length > 128 ||
        page.events[0]?.seq !== seq
      )
        throw new Error("Invalid continuation source page");
      return page.events;
    } finally {
      await this.port.methods.unsubscribe({ subscriptionId }).catch(() => {});
    }
  }

  private hydrate(event: ConversationEventV2) {
    if (!sessionRowKinds.has(event.kind) || !isRecord(event.data) || !("payloadRef" in event.data))
      return event;
    return hydratePayload(
      this.port,
      this.conversationId,
      event.seq,
      event.data.payloadRef as ConversationPayloadReference,
      this.pagedHistory ? (this.#id ?? undefined) : undefined,
      this.appState,
    ).then((data) => ({ ...event, data }) as ConversationEventV2);
  }

  #retryTimer?: ReturnType<typeof setTimeout>;
  #retryDelay = 250;
  #badCursor: number | null = null;
  private restartHistory(storeChanged = false) {
    this.fillingInitialWindow = false;
    this.#badCursor = null;
    this.#caughtUp = false;
    this.showExcerpt([]);
    this.fillTurns = 0;
    this.loadingHistory = true;
    this.previous = "";
    this.firstSeq = 1;
    this.olderError = null;
    this.frozenHeaders = [];
    this.reset(storeChanged);
    this.cursor = 0;
  }

  private retryConnection() {
    this.ready = false;
    this.release();
    this.#retryTimer = setTimeout(() => void this.connect().catch(() => {}), this.#retryDelay);
    this.#retryDelay = Math.min(this.#retryDelay * 2, 5000);
  }

  private async recover(id: string, error: unknown) {
    if (id !== this.#id) return;
    // A fresh tail already includes changes through its snapshot head. Repeating
    // a malformed snapshot must take the ordinary bounded recovery path.
    if (error instanceof HistoryBoundaryChanged && this.cursor >= this.#initialTailHead) {
      this.restartHistory();
      await this.connect();
      return;
    }
    if (error instanceof PayloadReadError) {
      this.retryConnection();
      return;
    }
    if (this.#badCursor !== this.cursor) {
      this.#badCursor = this.cursor;
      await this.connect();
      return;
    }
    this.finishReplay(false);
    this.loadingHistory = false;
    this.showExcerpt([]);
    this.fillingInitialWindow = false;
    this.#corrupt = true;
    this.error = new Error(
      `${this.conversationId} seq ${this.cursor + 1}: ${error instanceof Error ? error.message : String(error)}`,
    );
    this.ready = false;
    this.release();
    this.update();
  }

  private async apply(id: string, events: ConversationEventV2[]) {
    // Resolve references before mutating the projection. Losing the subscription
    // during a payload read leaves the entire batch available for redelivery.
    const hydrated: ConversationEventV2[] = [];
    if (id !== this.#id) return;
    let expected = this.cursor;
    let previous: number | undefined;
    for (const event of events) {
      if (
        !isRecord(event) ||
        event.conversationId !== this.conversationId ||
        !Number.isSafeInteger(event.seq) ||
        event.seq < 1 ||
        typeof event.kind !== "string" ||
        !event.kind ||
        typeof event.at !== "string" ||
        !event.at
      )
        throw new Error("Invalid event envelope");
      if (previous !== undefined && event.seq !== previous + 1) throw new Error("Gap in history");
      previous = event.seq;
      if (event.seq <= this.cursor) continue;
      if (event.seq !== ++expected) throw new Error("Gap in history");
      const row = this.hydrate(event);
      hydrated.push(row instanceof Promise ? await row : row);
      if (id !== this.#id) return;
    }
    if (id !== this.#id) return;
    let applied = this.cursor;
    try {
      for (const event of hydrated) {
        if (this.fillTurns && event.seq <= this.#head && event.kind === "turnStarted")
          this.fillTurns--;
        if (sessionRowKinds.has(event.kind)) this.reduce(event, event.seq > this.#head);
        applied = event.seq;
        this.appliedAt = event.at;
        if (applied === this.#head) {
          this.#caughtUp = true;
          this.trimOlder();
          this.fillingInitialWindow = !!this.fillTurns;
          this.finishReplay(true);
          this.showExcerpt([]);
          this.loadingHistory = false;
        }
      }
    } finally {
      if (applied !== this.cursor) {
        this.cursor = applied;
        this.#retryDelay = 250;
        this.#badCursor = null;
        this.update();
      }
    }
  }

  private update() {
    const wasReady = this.ready;
    this.ready = !!this.#id && this.#activated && this.cursor >= this.#head;
    if (!wasReady && this.ready && this.fillTurns && this.previous) {
      const id = this.#id;
      const fill = () => {
        if (this.#id === id && this.fillTurns && this.ready)
          void this.loadOlder("fill").catch(() => {});
      };
      // Give the newly published window a paint opportunity before the
      // background RPC competes with its first render.
      if (typeof requestAnimationFrame === "function" && document.visibilityState === "visible")
        requestAnimationFrame(() => requestAnimationFrame(fill));
      else setTimeout(fill, 0);
    }
    for (const notify of this.#waiters) notify();
  }

  waitFor(predicate: () => boolean, signal?: AbortSignal): Promise<void> {
    const store = this.#store;
    return new Promise((resolve, reject) => {
      const check = () => {
        const changed = store && store !== this.#store;
        const failure = changed
          ? new Error("Conversation store changed")
          : (this.error ?? (this.#closed ? new Error("Session closed") : null));
        if (!signal?.aborted && !failure && !predicate()) return;
        this.#waiters.delete(check);
        signal?.removeEventListener("abort", check);
        if (signal?.aborted) reject(signal.reason);
        else if (failure) reject(failure);
        else resolve();
      };
      this.#waiters.add(check);
      signal?.addEventListener("abort", check, { once: true });
      check();
    });
  }

  setPresence(visible: boolean, focused: boolean) {
    this.#visible = visible;
    this.#focused = focused;
    this.publishPresence();
  }
  private publishPresence() {
    if (this.#id && this.#activated)
      void this.port.methods
        .setPresence({ subscriptionId: this.#id, visible: this.#visible, focused: this.#focused })
        .catch(() => {});
  }
  private release() {
    clearTimeout(this.fillTimer);
    this.fillFailures = 0;
    this.olderRead = undefined;
    this.loadingOlder = false;
    this.olderRetryAt = 0;
    this.olderRetryDelay = 250;
    if (this.#id) void this.port.methods.unsubscribe({ subscriptionId: this.#id }).catch(() => {});
    this.#id = null;
  }
  close() {
    clearTimeout(this.#retryTimer);
    this.#closed = true;
    this.release();
    this.update();
    for (const dispose of this.#disposers) dispose();
    this.#disposers = [];
  }
}

// Bound the decoded size while inflating, even for a malformed peer reply.
async function unpackEvents(encoded: string): Promise<ConversationEventV2[]> {
  const binary = atob(encoded);
  const bytes = new Uint8Array(binary.length);
  for (let i = 0; i < binary.length; i++) bytes[i] = binary.charCodeAt(i);
  const reader = new Response(bytes).body!.pipeThrough(new DecompressionStream("gzip")).getReader();
  const decoder = new TextDecoder("utf-8", { fatal: true });
  let size = 0;
  let json = "";
  for (;;) {
    const { value, done } = await reader.read();
    if (done) break;
    size += value.length;
    if (size > 4 * 1024 * 1024) {
      await reader.cancel();
      throw new Error("Oversized packed tail");
    }
    json += decoder.decode(value, { stream: true });
  }
  const events: unknown = JSON.parse(json + decoder.decode());
  if (!Array.isArray(events) || events.length > 8192) throw new Error("Invalid packed events");
  // apply() validates each event envelope and its sequence before reducing.
  return events as ConversationEventV2[];
}
