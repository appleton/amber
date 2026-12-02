import type { ConversationEventV2, ConversationPayloadReference } from "@camber/helperapi/schemas";
import { sessionRowKinds } from "./sessionEvents";
import { hydratePayload, PayloadReadError, type SessionTransport } from "./sessionTransport";
import { isRecord, ownedErrorReason } from "./wire";

export class SessionStream {
  cursor = $state(0);
  ready = $state(false);
  error = $state<Error | null>(null);
  #id: string | null = null;
  #store = "";
  #closed = false;
  #head = 0;
  #caughtUp = false;
  loadingHistory = $state(false);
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
    private reset: () => void,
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
      this.restartHistory();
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
    try {
      const page = await this.port.methods.subscribeV2({
        conversationId: this.conversationId,
        storeId: store,
        subscriptionId,
        afterSeq: this.cursor,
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
        page.events.length > 128 ||
        (page.headSeq > this.cursor && !page.events.length)
      )
        throw new Error("Invalid subscription page");
      this.#head = page.headSeq;
      // A short resume keeps the mounted transcript, including an empty draft.
      this.loadingHistory =
        this.cursor < this.#head &&
        (this.loadingHistory || !this.#caughtUp || this.#head - this.cursor > 128);
      if (page.events.some((event) => event.seq > this.#head))
        throw new Error("Event beyond page head");
      await this.apply(subscriptionId, page.events);
      if (this.#id !== subscriptionId) return;
      reading = false;
      await this.port.methods.activateSubscription({ subscriptionId });
      if (this.#id !== subscriptionId) return;
      this.#activated = true;
      if (this.cursor >= this.#head) this.#caughtUp = true;
      this.update();
      this.publishPresence();
    } catch (error) {
      if (subscriptionId !== this.#id) return;
      if (ownedErrorReason(error) === "CURSOR_AHEAD" && this.cursor > 0) {
        this.restartHistory();
        await this.connect();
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

  #retryTimer?: ReturnType<typeof setTimeout>;
  #retryDelay = 250;
  #badCursor: number | null = null;
  private restartHistory() {
    this.#badCursor = null;
    this.#caughtUp = false;
    this.loadingHistory = true;
    this.reset();
    this.cursor = 0;
  }

  private async recover(id: string, error: unknown) {
    if (id !== this.#id) return;
    if (error instanceof PayloadReadError) {
      this.ready = false;
      this.release();
      this.#retryTimer = setTimeout(() => void this.connect().catch(() => {}), this.#retryDelay);
      this.#retryDelay = Math.min(this.#retryDelay * 2, 5000);
      return;
    }
    if (this.#badCursor !== this.cursor) {
      this.#badCursor = this.cursor;
      await this.connect();
      return;
    }
    this.finishReplay(false);
    this.loadingHistory = false;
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
      if (sessionRowKinds.has(event.kind) && isRecord(event.data) && "payloadRef" in event.data) {
        const data = await hydratePayload(
          this.port,
          this.conversationId,
          event.seq,
          event.data.payloadRef as ConversationPayloadReference,
        );
        if (id !== this.#id) return;
        hydrated.push({ ...event, data } as ConversationEventV2);
      } else hydrated.push(event);
    }
    if (id !== this.#id) return;
    let applied = this.cursor;
    try {
      for (const event of hydrated) {
        if (sessionRowKinds.has(event.kind)) this.reduce(event, event.seq > this.#head);
        applied = event.seq;
        if (applied === this.#head) {
          this.#caughtUp = true;
          this.finishReplay(true);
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
    this.ready = !!this.#id && this.#activated && this.cursor >= this.#head;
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
