import { getUnknownErrorMessage } from "@camber/lib/errors";
import { negotiateSubscription } from "@camber/remote-client";
import { webviewCommandForHelperNotification } from "@camber/rpc/assistant";
import { Channel, invoke } from "@tauri-apps/api/core";

const WEBVIEW_RESPONSE_EVENT = "camber:desktop:webview-response";
// Fail before the native ACK timeout. Owned subscription batches with an
// abort signal instead use the renewable idle deadline managed by native.
export const HELPER_NOTIFICATION_WEBVIEW_TIMEOUT_MS = 10_000;

export type RemoteSession = {
  id: string;
  paneId: string;
};

export interface WebviewMessage {
  command: string;
  payload: unknown[];
  requestId: string;
}

export interface HelperNotificationBatchApplyResult {
  applied: number;
  error?: string;
}

interface HelperBridgeOptions {
  remoteSession?: RemoteSession;
  responseTarget?: EventTarget;
  onNotification?: (method: string, params: unknown) => boolean;
  onReconnect?: () => void;
  onStoreChanged?: () => void;
}

type HelperBridgeCommand =
  | "helper_jsonrpc"
  | "helper_jsonrpc_notify"
  | "helper_jsonrpc_notification_batch_ack"
  | "helper_jsonrpc_notification_bridge_ready";

export class HelperBridge {
  private bridge: PrimaryConversationBridge | null = null;
  private startupError?: HelperJsonRpcError;
  private bindingEndpoint?: string;
  private disconnected = false;
  private connecting?: Promise<ConversationCapability>;
  private storeId?: string;
  private disposed = false;
  private reconnectTimer?: number;
  private finishSetup!: () => void;
  private readonly setup = new Promise<void>((resolve) => {
    this.finishSetup = resolve;
  });
  private finishWebviewSetup!: () => void;
  private readonly webviewReady = new Promise<void>((resolve) => {
    this.finishWebviewSetup = resolve;
  });
  private readonly deliveries = new Map<string, AbortController>();
  private readonly cancelWebviewCalls = new Set<() => void>();
  private readonly responseTarget: EventTarget;

  constructor(
    private readonly postWebviewMessage: (message: WebviewMessage) => void,
    private readonly options: HelperBridgeOptions,
  ) {
    this.responseTarget = options.responseTarget ?? window;
  }

  ready(): void {
    this.finishWebviewSetup();
  }

  async request(method: string, params: object): Promise<unknown> {
    try {
      this.checkOpen();
      if (method.startsWith("camber/conversation/")) {
        // A fresh state read can discover a closed channel before the shell
        // receives its resync notification. Reattach before issuing that read.
        const bridge = await this.requireBridge(
          method === "camber/conversation/subscribeV2" ||
            method === "camber/conversation/agent/state",
        );
        if (
          method === "camber/conversation/unsubscribe" &&
          "subscriptionId" in params &&
          typeof params.subscriptionId === "string"
        )
          this.retireDeliveries(params.subscriptionId);
        return await this.invoke("helper_jsonrpc", {
          method,
          params:
            method === "camber/conversation/subscribeV2"
              ? negotiateSubscription(params, bridge.capability)
              : params,
          endpoint: bridge.endpoint,
        });
      }
      if (this.options.remoteSession) await this.requireBridge(false);
      return await this.invoke("helper_jsonrpc", { method, params });
    } catch (error) {
      throw toHelperJsonRpcError(error);
    }
  }

  async notify(method: string, params: object): Promise<void> {
    try {
      this.checkOpen();
      if (this.options.remoteSession) await this.requireBridge(false);
      await this.invoke("helper_jsonrpc_notify", { method, params });
    } catch (error) {
      throw toHelperJsonRpcError(error);
    }
  }

  async capability(): Promise<ConversationCapability> {
    return (await this.requireBridge(true)).capability;
  }

  attach(
    onNegotiated?: (capability: ConversationCapability) => void,
  ): Promise<ConversationCapability> {
    this.connecting ??= this.bind(onNegotiated).finally(() => {
      this.connecting = undefined;
    });
    return this.connecting;
  }

  retire(endpoint: string): void {
    if (this.disposed || (this.bridge?.endpoint !== endpoint && this.bindingEndpoint !== endpoint))
      return;
    this.bindingEndpoint = undefined;
    this.disconnected = true;
    this.startupError = { message: "Conversation helper disconnected" };
    this.bridge = null;
    this.retireDeliveries();
    this.signalConnection(
      "conversationDisconnected",
      [],
      () => this.disconnected && !this.disposed,
    );
    this.scheduleReconnect();
  }

  dispose = (): void => {
    if (this.disposed) return;
    this.disposed = true;
    window.removeEventListener("pagehide", this.dispose);
    window.clearTimeout(this.reconnectTimer);
    const bridge = this.bridge;
    this.bridge = null;
    this.retireDeliveries();
    for (const cancel of this.cancelWebviewCalls) cancel();
    this.finishSetup();
    this.finishWebviewSetup();
    // The remote session owner closes its native session as a unit.
    if (bridge && !this.options.remoteSession) this.detach(bridge);
  };

  async applyNotifications(
    notifications: readonly HelperJsonRpcNotificationEvent[],
    isCurrent?: () => boolean,
  ): Promise<HelperNotificationBatchApplyResult> {
    let applied = 0;
    for (const { method, params } of notifications) {
      try {
        this.checkOpen();
        if (isCurrent && !isCurrent()) throw new Error("Conversation window has expired");
        await this.dispatchNotification(method, params, isCurrent);
        applied += 1;
      } catch (error) {
        return { applied, error: getUnknownErrorMessage(error) };
      }
    }
    return { applied };
  }

  async callWebview(
    command: string,
    payload: unknown[],
    timeoutMs?: number,
    isCurrent?: () => boolean,
    signal?: AbortSignal,
  ): Promise<unknown> {
    this.checkOpen();
    return await new Promise((resolve, reject) => {
      const requestId = crypto.randomUUID();
      let timeoutId: number | undefined;
      let finished = false;
      const cleanup = () => {
        finished = true;
        this.cancelWebviewCalls.delete(abort);
        signal?.removeEventListener("abort", abort);
        this.responseTarget.removeEventListener(WEBVIEW_RESPONSE_EVENT, listener);
        window.clearTimeout(timeoutId);
      };
      const fail = (error: unknown) => {
        cleanup();
        reject(error);
      };
      const abort = () => fail(new Error("Conversation delivery retired"));
      const listener = (event: Event) => {
        const { detail } = event as CustomEvent<{
          command: string;
          payload: WebviewResponsePayload;
        }>;
        if (detail.command !== command || detail.payload.requestId !== requestId) return;
        cleanup();
        if (detail.payload.error) reject(detail.payload.error);
        else resolve(detail.payload.response);
      };

      if (signal?.aborted) {
        abort();
        return;
      }
      this.cancelWebviewCalls.add(abort);
      signal?.addEventListener("abort", abort, { once: true });
      if (timeoutMs !== undefined) {
        timeoutId = window.setTimeout(
          () => fail(new Error(`Timed out waiting for webview readiness for ${command}`)),
          timeoutMs,
        );
      }
      void this.webviewReady.then(() => {
        if (finished) return;
        window.clearTimeout(timeoutId);
        if (isCurrent && !isCurrent()) {
          fail(new Error("Conversation window has expired"));
          return;
        }
        this.responseTarget.addEventListener(WEBVIEW_RESPONSE_EVENT, listener);
        if (!signal && timeoutMs !== undefined) {
          timeoutId = window.setTimeout(
            () => fail(new Error(`Timed out waiting for webview command ${command}`)),
            timeoutMs,
          );
        }
        try {
          this.postWebviewMessage({ command, payload, requestId });
        } catch (error) {
          fail(error);
        }
      });
    });
  }

  private invoke<T>(command: HelperBridgeCommand, args?: Record<string, unknown>): Promise<T> {
    const remoteSession = this.options.remoteSession;
    if (remoteSession) return invoke(command, { ...args, remoteSession });
    return args ? invoke(command, args) : invoke(command);
  }

  private checkOpen(): void {
    if (this.disposed) throw new Error("Conversation window has expired");
  }

  private async requireBridge(canReconnect: boolean): Promise<PrimaryConversationBridge> {
    await this.setup;
    this.checkOpen();
    if (this.disconnected && canReconnect) await this.attach();
    this.checkOpen();
    if (this.startupError) throw this.startupError;
    if (!this.bridge) throw new Error("Conversation endpoint is unavailable");
    return this.bridge;
  }

  private scheduleReconnect(): void {
    if (this.disposed || !this.disconnected || this.reconnectTimer !== undefined) return;
    // Overview and agent state need to reconnect even without an open chat.
    this.reconnectTimer = window.setTimeout(() => {
      this.reconnectTimer = undefined;
      void this.requireBridge(true).catch(() => this.scheduleReconnect());
    }, 1000);
  }

  private detach(bridge: PrimaryConversationBridge): void {
    void this.invoke("helper_jsonrpc", {
      method: "camber/primary/detach",
      params: {},
      endpoint: bridge.endpoint,
    }).catch(() => {});
  }

  private async bind(
    onNegotiated?: (capability: ConversationCapability) => void,
  ): Promise<ConversationCapability> {
    try {
      this.checkOpen();
      if (!this.options.remoteSession)
        window.addEventListener("pagehide", this.dispose, { once: true });

      const negotiated = await this.invoke<PrimaryConversationBridge | null>(
        "helper_jsonrpc_notification_bridge_ready",
      );
      if (!negotiated) throw new Error("Owned conversation transport is unavailable");
      if (this.disposed) {
        if (!this.options.remoteSession) this.detach(negotiated);
        this.checkOpen();
      }
      this.checkStore(negotiated.capability.storeId);
      // Local startup can mount the shell now. Its conversation calls await
      // setup while native binds the channel.
      this.bindingEndpoint = negotiated.endpoint;
      this.storeId = negotiated.capability.storeId;
      onNegotiated?.(negotiated.capability);

      let closed = false;
      const binding: { bridge?: PrimaryConversationBridge } = {};
      const pending: HelperJsonRpcNotificationBatchEvent[] = [];
      const channel = new Channel<HelperJsonRpcNotificationBatchEvent | { closed: true }>(
        (payload) => {
          if (closed || this.disposed) return;
          const bound = binding.bridge;
          if ("closed" in payload) {
            closed = true;
            pending.length = 0;
            if (bound && this.bridge === bound) this.retire(bound.endpoint);
          } else if (bound) {
            this.applyBatch(payload, bound);
          } else {
            // Independent subscriptions can arrive before bind returns.
            pending.push(payload);
          }
        },
      );
      const bridge = await this.invoke<PrimaryConversationBridge>(
        "helper_jsonrpc_notification_bridge_ready",
        { channel, endpoint: negotiated.endpoint },
      );
      binding.bridge = bridge;
      if (this.disposed) {
        if (!this.options.remoteSession) this.detach(bridge);
        this.checkOpen();
      }
      if (closed || this.bindingEndpoint !== negotiated.endpoint)
        throw new Error("Conversation helper disconnected during attach");

      this.checkStore(bridge.capability.storeId);
      this.bindingEndpoint = undefined;
      const reattached = this.disconnected;
      this.disconnected = false;
      this.startupError = undefined;
      this.bridge = bridge;
      for (const batch of pending.splice(0)) this.applyBatch(batch, bridge);
      if (reattached) {
        this.options.onReconnect?.();
        this.signalConnection("conversationResyncRequired", [{}], () => this.bridge === bridge);
      }
      return bridge.capability;
    } catch (error) {
      if (this.bindingEndpoint || this.disconnected) {
        this.bindingEndpoint = undefined;
        this.disconnected = true;
        this.scheduleReconnect();
      }
      this.startupError = toHelperJsonRpcError(error);
      throw this.startupError;
    } finally {
      this.finishSetup();
    }
  }

  private checkStore(storeId: string): void {
    if (this.storeId && this.storeId !== storeId) {
      this.dispose();
      this.options.onStoreChanged?.();
      throw new Error("Conversation store changed");
    }
  }

  private applyBatch(
    batch: HelperJsonRpcNotificationBatchEvent,
    bridge: PrimaryConversationBridge,
  ): void {
    const isCurrent = () => this.bridge === bridge;
    if (!isCurrent()) return;
    void this.applyNotifications(batch.notifications, isCurrent)
      .then(({ applied }) => {
        if (!isCurrent()) return;
        return this.invoke("helper_jsonrpc_notification_batch_ack", {
          id: batch.id,
          endpoint: bridge.endpoint,
          applied,
        });
      })
      .catch((error) => console.warn("Unable to acknowledge conversation delivery", error));
  }

  private signalConnection(command: string, payload: unknown[], isCurrent: () => boolean): void {
    void this.callWebview(
      command,
      payload,
      HELPER_NOTIFICATION_WEBVIEW_TIMEOUT_MS,
      isCurrent,
    ).catch(() => {});
  }

  private retireDeliveries(subscriptionId?: string): void {
    for (const [id, call] of this.deliveries) {
      if (subscriptionId === undefined || subscriptionId === id) {
        this.deliveries.delete(id);
        call.abort();
      }
    }
  }

  private async dispatchNotification(
    method: string,
    params: unknown,
    isCurrent?: () => boolean,
  ): Promise<void> {
    if (this.options.onNotification?.(method, params)) return;
    if (method === "camber/conversation/didAppend" || method === "camber/primary/resync") {
      // Owned stream traffic belongs to the private endpoint.
      if (isCurrent) await this.deliverConversation(method, params, isCurrent);
      return;
    }
    const command = webviewCommandForHelperNotification(method, params);
    if (!command) {
      console.debug("desktop host: unhandled helper notification", method);
      return;
    }
    await this.callWebview(command, [params], HELPER_NOTIFICATION_WEBVIEW_TIMEOUT_MS, isCurrent);
  }

  private async deliverConversation(
    method: string,
    params: unknown,
    isCurrent: () => boolean,
  ): Promise<void> {
    const isResync = method === "camber/primary/resync";
    const data = params as { subscriptionId?: unknown; events?: unknown } | null | undefined;
    const isBatch = !isResync && data !== null && typeof data === "object" && "events" in data;
    const subscriptionId =
      typeof data?.subscriptionId === "string" ? data.subscriptionId : undefined;
    if (isResync || subscriptionId) this.retireDeliveries(subscriptionId);
    const delivery = isBatch && subscriptionId ? new AbortController() : undefined;
    if (delivery && subscriptionId) this.deliveries.set(subscriptionId, delivery);
    let ack: unknown;
    try {
      ack = await this.callWebview(
        isResync ? "conversationResyncRequired" : "conversationDidAppend",
        [params],
        HELPER_NOTIFICATION_WEBVIEW_TIMEOUT_MS,
        isCurrent,
        delivery?.signal,
      );
    } finally {
      if (subscriptionId && this.deliveries.get(subscriptionId) === delivery)
        this.deliveries.delete(subscriptionId);
    }
    if (isBatch) {
      const events = data.events;
      if (
        !Array.isArray(events) ||
        !events.length ||
        !ack ||
        typeof ack !== "object" ||
        !("appliedSeq" in ack) ||
        ack.appliedSeq !== events.at(-1)?.seq
      )
        throw new Error("Conversation batch was not applied");
    }
  }
}

export function createWebviewResponseSender(target: EventTarget = window): WebviewResponseSender {
  return (command, payload) => {
    target.dispatchEvent(new CustomEvent(WEBVIEW_RESPONSE_EVENT, { detail: { command, payload } }));
  };
}

export interface HelperJsonRpcError {
  message: string;
  code?: number;
  data?: unknown;
}

export interface HelperJsonRpcNotificationEvent {
  method: string;
  params: unknown;
}

export interface HelperJsonRpcNotificationBatchEvent {
  id: number;
  notifications: HelperJsonRpcNotificationEvent[];
}

interface PrimaryConversationBridge {
  endpoint: string;
  capability: {
    batchDelivery?: boolean;
    turnPaging?: boolean;
    packedTail?: boolean;
    pagedHistory?: boolean;
    deferSettledTools?: boolean;
    boundedTail?: boolean;
    protocolVersion: 2;
    storeId: string;
    mode: "owned";
  };
}

export type ConversationCapability = PrimaryConversationBridge["capability"];

type WebviewResponsePayload = {
  requestId: string;
  response?: unknown;
  error?: unknown;
};

export type WebviewResponseSender = (command: string, payload: WebviewResponsePayload) => void;

export function toHelperJsonRpcError(error: unknown): HelperJsonRpcError {
  // Any Error is already an object with a string message, so isHelperJsonRpcError
  // covers it; everything else falls through to the same normalization.
  if (isHelperJsonRpcError(error)) {
    return { ...error, message: getUnknownErrorMessage(error) };
  }
  return { message: getUnknownErrorMessage(error) };
}

function isHelperJsonRpcError(error: unknown): error is HelperJsonRpcError {
  return (
    typeof error === "object" &&
    error !== null &&
    "message" in error &&
    typeof (error as { message: unknown }).message === "string"
  );
}
