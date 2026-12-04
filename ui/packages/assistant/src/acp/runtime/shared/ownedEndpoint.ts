import type { Assistant } from "@camber/rpc/assistant";

function signal<T extends unknown[]>() {
  const listeners = new Set<(...args: T) => void>();
  return {
    subscribe(listener: (...args: T) => void) {
      listeners.add(listener);
      return () => {
        listeners.delete(listener);
      };
    },
    emit(...args: T) {
      for (const listener of listeners) listener(...args);
    },
  };
}

// Each runtime owns its endpoint. Subscription IDs are only meaningful within it.
export class OwnedEndpoint {
  readonly #appendListeners = new Set<Assistant["conversationDidAppend"]>();
  readonly append = {
    subscribe: (listener: Assistant["conversationDidAppend"]) => {
      this.#appendListeners.add(listener);
      return () => this.#appendListeners.delete(listener);
    },
  };
  readonly disconnect = signal<[]>();
  readonly reconnect = signal<[subscriptionId?: string]>();
  readonly overview = signal<Parameters<Assistant["conversationOverviewDidChange"]>>();
  readonly agent = signal<Parameters<Assistant["conversationAgentDidChange"]>>();
  readonly debug = signal<Parameters<Assistant["conversationDebugDidChange"]>>();

  async conversationDidAppend(delivery: Parameters<Assistant["conversationDidAppend"]>[0]) {
    for (const listener of this.#appendListeners) {
      const application = listener(delivery);
      if (application) return await application;
    }
  }
  conversationDisconnected = this.disconnect.emit;
  conversationResyncRequired = ({ subscriptionId }: { subscriptionId?: string }) =>
    this.reconnect.emit(subscriptionId);
  conversationOverviewDidChange = this.overview.emit;
  conversationAgentDidChange = this.agent.emit;
  conversationDebugDidChange = this.debug.emit;
}
