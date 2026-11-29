import type {
  Ack,
  Cancel,
  Delivery,
  ListResult,
  OwnedTransport,
  Respond,
  Send,
  Subscribe,
  Subscription,
  Unsubscribe,
} from "@camber/features/acp/owned";
import { OWNED_METHODS } from "@camber/features/acp/owned";
import { WsRpc, type WsRpcStatus } from "@camber/remote-client";

export type OwnedConnectionOptions = {
  /** Helper base URL, e.g. http://127.0.0.1:17874. Must be loopback. */
  baseUrl: string;
  /** CAMBER_SERVE_TOKEN. Held in memory only; sent as a bearer header, never in a URL. */
  token: string;
  fetch?: typeof fetch;
};

/**
 * WebSocket transport to a standalone `camber-helper serve` process. Each
 * (re)connect exchanges the bearer token for a fresh single-use ticket.
 */
export class OwnedWsTransport implements OwnedTransport {
  status: WsRpcStatus = "connecting";
  #rpc: WsRpc;
  #eventListeners = new Set<(delivery: Delivery) => void>();
  #reconnectListeners = new Set<() => void>();
  #statusListeners = new Set<(status: WsRpcStatus) => void>();
  #everOpened = false;

  constructor({ baseUrl, token, fetch: fetchFn = fetch }: OwnedConnectionOptions) {
    const base = parseLoopbackUrl(baseUrl);
    this.#rpc = new WsRpc({
      resolveUrl: async () => {
        const response = await fetchFn(new URL("/api/ws-ticket", base), {
          method: "POST",
          headers: { Authorization: `Bearer ${token}` },
          cache: "no-store",
        });
        if (!response.ok) throw new Error(`ticket request failed: ${response.status}`);
        const { ticket } = (await response.json()) as { ticket?: unknown };
        if (typeof ticket !== "string") throw new Error("ticket response missing ticket");
        return wsUrl(base, ticket);
      },
      onNotification: (method, params) => {
        if (method !== OWNED_METHODS.didAppend) return;
        for (const listener of this.#eventListeners) listener(params as Delivery);
      },
      onRequest: () => Promise.reject(new Error("server requests are not supported")),
      onStatusChange: (status) => {
        this.status = status;
        for (const listener of this.#statusListeners) listener(status);
        if (status !== "open") return;
        if (this.#everOpened) for (const listener of this.#reconnectListeners) listener();
        this.#everOpened = true;
      },
    });
  }

  list(): Promise<ListResult> {
    return this.#rpc.call(OWNED_METHODS.list, {}) as Promise<ListResult>;
  }
  subscribe(params: Subscribe): Promise<Subscription> {
    return this.#rpc.call(OWNED_METHODS.subscribe, params) as Promise<Subscription>;
  }
  unsubscribe(params: Unsubscribe): Promise<unknown> {
    return this.#rpc.call(OWNED_METHODS.unsubscribe, params);
  }
  send(params: Send): Promise<Ack> {
    return this.#rpc.call(OWNED_METHODS.send, params) as Promise<Ack>;
  }
  cancel(params: Cancel): Promise<Ack> {
    return this.#rpc.call(OWNED_METHODS.cancel, params) as Promise<Ack>;
  }
  respond(params: Respond): Promise<Ack> {
    return this.#rpc.call(OWNED_METHODS.respond, params) as Promise<Ack>;
  }

  onEvent(listener: (delivery: Delivery) => void): () => void {
    this.#eventListeners.add(listener);
    return () => this.#eventListeners.delete(listener);
  }
  onReconnect(listener: () => void): () => void {
    this.#reconnectListeners.add(listener);
    return () => this.#reconnectListeners.delete(listener);
  }
  onStatus(listener: (status: WsRpcStatus) => void): () => void {
    this.#statusListeners.add(listener);
    return () => this.#statusListeners.delete(listener);
  }

  close(): void {
    this.#rpc.close();
    this.#eventListeners.clear();
    this.#reconnectListeners.clear();
    this.#statusListeners.clear();
  }
}

const LOOPBACK_HOSTS = new Set(["127.0.0.1", "localhost", "[::1]"]);

/** Accepts only http(s) URLs on a loopback host. */
export function parseLoopbackUrl(input: string): URL {
  const url = new URL(input.trim());
  if (url.protocol !== "http:" && url.protocol !== "https:") {
    throw new Error("URL must be http(s)");
  }
  if (!LOOPBACK_HOSTS.has(url.hostname)) throw new Error("URL must be a loopback address");
  return url;
}

export function wsUrl(base: URL, ticket: string): string {
  const url = new URL("/api/ws", base);
  url.protocol = base.protocol === "https:" ? "wss:" : "ws:";
  url.searchParams.set("ticket", ticket);
  return url.toString();
}
