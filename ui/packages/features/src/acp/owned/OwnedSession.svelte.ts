import type { Plan } from "@agentclientprotocol/sdk";
import { ACP_USER_MESSAGE_STEER_META_KEY } from "../features/session/steering";
import { TurnMaterializer, type TurnMetadata } from "../TurnMaterializer";
import {
  STANDARD_COMPACTION_NOTIFICATION,
  type SessionEvent,
  type TranscriptUpdate,
} from "../types";
import {
  decodeEvent,
  isRecord,
  isRpcReply,
  ownedErrorReason,
  type ACPApproval,
  type ACPApprovalsRespondParams,
  type Ack,
  type Cancel,
  type Delivery,
  type Dispatch,
  type Event,
  type Respond,
  type Send,
  type Subscribe,
  type Subscription,
  type Unsubscribe,
} from "./wire";

/**
 * What OwnedSession needs from a connection to the owning helper. The
 * WebSocket implementation lives in the desktop app; tests use a fake.
 */
export interface OwnedTransport {
  subscribe(params: Subscribe): Promise<Subscription>;
  unsubscribe(params: Unsubscribe): Promise<unknown>;
  send(params: Send): Promise<Ack>;
  cancel(params: Cancel): Promise<Ack>;
  respond(params: Respond): Promise<Ack>;
  /** Registers a didAppend listener; returns an unregister function. */
  onEvent(listener: (delivery: Delivery) => void): () => void;
  /**
   * Optional: notified when the underlying connection reopens after a drop.
   * Server-side subscriptions die with the socket, so the session
   * resubscribes from its cursor.
   */
  onReconnect?(listener: () => void): () => void;
}

export type OwnedSessionStatus = "subscribing" | "live" | "closed" | "error";

export type PendingApproval = { requestSeq: number; approval: ACPApproval };
export type QueuedPrompt = { commandId: string; text: string };

export type CommandState =
  /** Request in flight; no reply yet. */
  | "sending"
  /** Server accepted; waiting for its event to reach the stream cursor. */
  | "acked"
  /** Reply lost or DELIVERY_UNKNOWN: retry reuses the same commandId. */
  | "uncertain"
  /** Server rejected the command definitively. */
  | "failed";

export type PendingCommand = {
  commandId: string;
  method: "send" | "cancel" | "respond";
  label: string;
  state: CommandState;
  ackSeq?: number;
  error?: string;
  requestSeq?: number;
};

type CommandRequest =
  | { method: "send"; params: Send }
  | { method: "cancel"; params: Cancel }
  | { method: "respond"; params: Respond };

/**
 * A pure view of one helper-owned conversation. Subscribes from a cursor,
 * reduces every durable event through TurnMaterializer, and exposes reactive
 * snapshots. Commands never touch the transcript optimistically: a prompt
 * appears only once its userMessage event arrives.
 */
export class OwnedSession {
  readonly conversationId: string;

  status = $state<OwnedSessionStatus>("subscribing");
  error = $state<string | null>(null);
  cursor = $state(0);
  headSeq = $state(0);
  events = $state.raw<SessionEvent[]>([]);
  plan = $state.raw<Plan | null>(null);
  turns = $state.raw<readonly TurnMetadata[]>([]);
  activeTurnId = $state<string | null>(null);
  cancelRequested = $state(false);
  approvals = $state.raw<PendingApproval[]>([]);
  queue = $state.raw<QueuedPrompt[]>([]);
  commands = $state.raw<PendingCommand[]>([]);

  #transport: OwnedTransport;
  #materializer = new TurnMaterializer();
  #approvals = new Map<number, ACPApproval>();
  #queue = new Map<string, string>();
  #commands = new Map<string, PendingCommand & { request: CommandRequest }>();
  #subscriptionId: string | null = null;
  /** Deliveries that arrive for the current subscription before its reply. */
  #buffer: Event[] | null = null;
  #generation = 0;
  #closed = false;
  #disposers: (() => void)[] = [];
  #newId: () => string;

  constructor(
    conversationId: string,
    transport: OwnedTransport,
    options: { newId?: () => string } = {},
  ) {
    this.conversationId = conversationId;
    this.#transport = transport;
    this.#newId = options.newId ?? (() => crypto.randomUUID());
    this.#disposers.push(transport.onEvent((delivery) => this.#onDelivery(delivery)));
    if (transport.onReconnect) {
      this.#disposers.push(transport.onReconnect(() => void this.resubscribe()));
    }
  }

  /** Starts (or restarts) the stream from the current cursor. A cold view starts at 0. */
  async resubscribe(): Promise<void> {
    if (this.#closed) return;
    const generation = ++this.#generation;
    const previous = this.#subscriptionId;
    const subscriptionId = this.#newId();
    this.#subscriptionId = subscriptionId;
    this.#buffer = [];
    this.status = "subscribing";
    if (previous) this.#transport.unsubscribe({ subscriptionId: previous }).catch(() => {});

    let reply: Subscription;
    try {
      reply = await this.#transport.subscribe({
        conversationId: this.conversationId,
        subscriptionId,
        afterSeq: this.cursor,
      });
    } catch (error) {
      if (generation !== this.#generation) return;
      this.#subscriptionId = null;
      this.#buffer = null;
      this.status = "error";
      this.error = errorMessage(error);
      return;
    }
    if (generation !== this.#generation || this.#closed) return;

    const buffered = this.#buffer ?? [];
    this.#buffer = null;
    this.headSeq = Math.max(this.headSeq, reply.headSeq);
    this.status = "live";
    this.error = null;
    // Reply page first, then anything delivered while the reply was in flight.
    this.#ingest([...reply.events, ...buffered]);
  }

  close(): void {
    if (this.#closed) return;
    this.#closed = true;
    this.#generation++;
    for (const dispose of this.#disposers) dispose();
    this.#disposers = [];
    if (this.#subscriptionId) {
      this.#transport.unsubscribe({ subscriptionId: this.#subscriptionId }).catch(() => {});
    }
    this.#subscriptionId = null;
    this.status = "closed";
  }

  /** Sends a prompt. `start` when idle, `queue` to wait, `steer` into the active turn. */
  sendPrompt(text: string, dispatch: Dispatch = this.activeTurnId ? "queue" : "start"): string {
    const commandId = this.#newId();
    const params: Send = { conversationId: this.conversationId, commandId, dispatch, text };
    if (dispatch === "steer" && this.activeTurnId) params.turnId = this.activeTurnId;
    this.#issue(commandId, `${dispatch}: ${text}`, { method: "send", params });
    return commandId;
  }

  cancelTurn(): string | null {
    const turnId = this.activeTurnId;
    if (!turnId) return null;
    const commandId = this.#newId();
    this.#issue(commandId, "cancel", {
      method: "cancel",
      params: { conversationId: this.conversationId, commandId, turnId },
    });
    return commandId;
  }

  respond(
    requestSeq: number,
    answer: Pick<ACPApprovalsRespondParams, "optionId" | "action" | "content" | "overrideRules">,
  ): string | null {
    const approval = this.#approvals.get(requestSeq);
    if (!approval) return null;
    const commandId = this.#newId();
    this.#issue(
      commandId,
      `respond #${requestSeq}`,
      {
        method: "respond",
        params: {
          conversationId: this.conversationId,
          commandId,
          requestSeq,
          answer: {
            agentServer: approval.agentServer,
            sessionId: approval.sessionId,
            kind: approval.kind,
            id: approval.id,
            ...answer,
          },
        },
      },
      requestSeq,
    );
    return commandId;
  }

  /** Re-issues an uncertain command with its original commandId. */
  retry(commandId: string): void {
    const command = this.#commands.get(commandId);
    if (!command || command.state !== "uncertain") return;
    command.state = "sending";
    command.error = undefined;
    this.#publishCommands();
    void this.#dispatch(command);
  }

  dismiss(commandId: string): void {
    if (this.#commands.delete(commandId)) this.#publishCommands();
  }

  #issue(commandId: string, label: string, request: CommandRequest, requestSeq?: number): void {
    const command = {
      commandId,
      method: request.method,
      label,
      state: "sending" as CommandState,
      request,
      ...(requestSeq !== undefined ? { requestSeq } : {}),
    };
    this.#commands.set(commandId, command);
    this.#publishCommands();
    void this.#dispatch(command);
  }

  async #dispatch(command: PendingCommand & { request: CommandRequest }): Promise<void> {
    const { request } = command;
    try {
      const ack =
        request.method === "send"
          ? await this.#transport.send(request.params)
          : request.method === "cancel"
            ? await this.#transport.cancel(request.params)
            : await this.#transport.respond(request.params);
      if (!this.#commands.has(command.commandId)) return;
      command.state = "acked";
      command.ackSeq = ack.seq;
      // Already seen in the stream: nothing left to wait for.
      if (ack.seq <= this.cursor) this.#commands.delete(command.commandId);
    } catch (error) {
      if (!this.#commands.has(command.commandId)) return;
      const reason = ownedErrorReason(error);
      if (reason === "DELIVERY_UNKNOWN" || !isRpcReply(error)) {
        command.state = "uncertain";
        command.error =
          reason === "DELIVERY_UNKNOWN"
            ? "The helper restarted before confirming delivery. The agent may or may not have received it."
            : `No reply: ${errorMessage(error)}`;
      } else {
        command.state = "failed";
        command.error = reason ? `${reason}: ${errorMessage(error)}` : errorMessage(error);
      }
    }
    this.#publishCommands();
  }

  #onDelivery(delivery: Delivery): void {
    if (this.#closed || delivery.subscriptionId !== this.#subscriptionId) return;
    if (this.#buffer) {
      this.#buffer.push(delivery.event);
      return;
    }
    this.#ingest([delivery.event]);
  }

  /** Applies a batch in order; stops and resubscribes from the cursor on a gap. */
  #ingest(raw: unknown[]): void {
    let changed = false;
    for (const item of raw) {
      const decoded = decodeEvent(item);
      if (!decoded) continue;
      const { seq } = decoded.event;
      if (seq <= this.cursor) continue;
      if (seq !== this.cursor + 1) {
        if (changed) this.#publish();
        void this.resubscribe();
        return;
      }
      if (decoded.known) this.#reduce(decoded.event);
      this.cursor = seq;
      this.headSeq = Math.max(this.headSeq, seq);
      changed = true;
    }
    if (changed) this.#publish();
  }

  #reduce(event: Event): void {
    const m = this.#materializer;
    switch (event.kind) {
      case "acp": {
        const { method, params } = event.data;
        if (
          (method === "session/update" || method === STANDARD_COMPACTION_NOTIFICATION) &&
          isRecord(params.update) &&
          typeof params.update.sessionUpdate === "string"
        ) {
          m.apply(params.update as TranscriptUpdate);
        }
        return;
      }
      case "userMessage": {
        const { commandId, text, dispatch } = event.data;
        m.resetContinuation();
        m.apply({
          sessionUpdate: "user_message_chunk",
          messageId: commandId,
          content: { type: "text", text },
          ...(dispatch === "steer" ? { _meta: { [ACP_USER_MESSAGE_STEER_META_KEY]: true } } : {}),
        } as TranscriptUpdate);
        this.#confirm(commandId);
        return;
      }
      case "turnStarted":
        m.startTurn(event.at);
        this.activeTurnId = event.data.turnId;
        this.cancelRequested = false;
        return;
      case "cancelRequested":
        if (event.data.turnId === this.activeTurnId) this.cancelRequested = true;
        return;
      case "turnEnded":
        if (event.data.status === "completed") m.completeOpenToolCalls(event.at);
        else m.cancelOpenToolCalls(event.at);
        m.cancelOpenCompactions();
        if (this.activeTurnId === event.data.turnId) this.activeTurnId = null;
        this.cancelRequested = false;
        return;
      case "approvalRequested":
        this.#approvals.set(event.seq, event.data.approval);
        return;
      case "approvalResolved":
        this.#approvals.delete(event.data.requestSeq);
        return;
      case "queueChanged":
        if (event.data.action === "added") this.#queue.set(event.data.commandId, event.data.text);
        else this.#queue.delete(event.data.commandId);
        this.#confirm(event.data.commandId);
        return;
    }
  }

  /** The stream shows this command's effect even if its Ack was lost. */
  #confirm(commandId: string): void {
    this.#commands.delete(commandId);
  }

  #publish(): void {
    const m = this.#materializer;
    // The materializer mutates events in place; shallow copies give the view
    // fresh identities for anything that may have changed.
    this.events = m.events.map((event) => ({ ...event }));
    this.plan = m.plan;
    this.turns = [...m.turns];
    this.approvals = [...this.#approvals].map(([requestSeq, approval]) => ({
      requestSeq,
      approval,
    }));
    this.queue = [...this.#queue].map(([commandId, text]) => ({ commandId, text }));
    for (const [id, command] of this.#commands) {
      if (
        command.state === "acked" &&
        command.ackSeq !== undefined &&
        command.ackSeq <= this.cursor
      )
        this.#commands.delete(id);
    }
    this.#publishCommands();
  }

  #publishCommands(): void {
    this.commands = [...this.#commands.values()].map(({ request: _, ...command }) => ({
      ...command,
    }));
  }
}

function errorMessage(error: unknown): string {
  return error instanceof Error ? error.message : String(error);
}
