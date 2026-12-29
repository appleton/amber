import { protocolValue } from "@amber/lib/identity";

type CallFn = (method: string, req: object) => Promise<any>;
type NotifyFn = (method: string, req: object) => Promise<void>;

type Initialize = Pick<Runtime, "jsonrpcNotify" | "jsonrpcCall">;

// Runtime is a singleton which is initialized with the implementation
class Runtime {
  private next?: Initialize;
  dispatch<T>(client: Initialize, invoke: () => T): T {
    const previous = this.next;
    this.next = client;
    try {
      return invoke();
    } finally {
      this.next = previous;
    }
  }
  jsonrpcCall: CallFn = (method, req) => {
    const client = this.next;
    this.next = undefined;
    return Promise.resolve(client ? client.jsonrpcCall(method, req) : this._call(method, req)).then(
      (value) => protocolValue(value),
    );
  };
  jsonrpcNotify: NotifyFn = (method, req) => {
    const client = this.next;
    this.next = undefined;
    return client ? client.jsonrpcNotify(method, req) : this._notify(method, req);
  };

  _notify: NotifyFn = () => {
    throw Error("uninitialized");
  };
  _call: CallFn = () => {
    throw Error("uninitialized");
  };

  setImplementation = (runtime: Initialize) => {
    this._notify = runtime.jsonrpcNotify;
    this._call = runtime.jsonrpcCall;
  };
}

export const runtime = new Runtime();

export function toJsonrpcMethod(path: string): string {
  return path.slice(1);
}

// Generated bindings synchronously hand their arguments to runtime before
// awaiting the reply. Capture that one dispatch, never the asynchronous turn.
export function bindMethods<T extends object>(client: Initialize, methods: T): T {
  return Object.fromEntries(
    Object.entries(methods).map(([name, method]) => {
      if (typeof method !== "function") return [name, method];
      return [name, (...args: unknown[]) => runtime.dispatch(client, () => method(...args))];
    }),
  ) as T;
}
