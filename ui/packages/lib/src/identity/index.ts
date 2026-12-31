/** Reserved protocol identifiers only; user text and arbitrary string values stay intact. */
export function amberMethod(method: string): string {
  return method.startsWith("camber/") ? `amber/${method.slice(7)}` : method;
}

export function legacyMethod(method: string): string {
  return method.startsWith("amber/") ? `camber/${method.slice(6)}` : method;
}

export function protocolValue<T>(value: T, legacy = false): T {
  const method = legacy ? legacyMethod : amberMethod;
  if (Array.isArray(value)) return value.map((item) => protocolValue(item, legacy)) as T;
  if (value === null || typeof value !== "object") return value;
  const from = legacy ? "amber-" : "camber-";
  const to = legacy ? "camber-" : "amber-";
  return Object.fromEntries(
    Object.entries(value)
      .filter(([key]) => amberMethod(key) === key || !(amberMethod(key) in value))
      .map(([key, item]) => {
        if (key === "rawInput" || key === "rawOutput") return [key, item];
        if (typeof item === "string") {
          if (key === "method") return [key, method(item)];
          if (key === "methodId" || (key === "id" && "name" in value)) {
            for (const suffix of ["claude-account", "codex-account", "codex-device"]) {
              if (item === from + suffix) return [key, to + suffix];
            }
          }
        }
        return [method(key), protocolValue(item, legacy)];
      }),
  ) as T;
}

export class ProtocolPeer {
  legacy = false;

  async call<T>(
    call: (method: string, params: object) => Promise<T>,
    method: string,
    params: object,
  ): Promise<T> {
    const canonical = amberMethod(method);
    return protocolValue(
      await call(
        this.legacy ? legacyMethod(canonical) : canonical,
        protocolValue(params, this.legacy),
      ),
    );
  }
}
