export function isRecord(value: unknown): value is Record<string, unknown> {
  return value != null && typeof value === "object" && !Array.isArray(value);
}

/** Reads `data.reason` from a JSON-RPC error shaped like `{code, data}`. */
export function ownedErrorReason(error: unknown): string | null {
  if (!isRecord(error)) return null;
  const { code, data } = error;
  if (code !== -32040 || !isRecord(data)) return null;
  return typeof data.reason === "string" ? data.reason : null;
}

/** True when the error is a JSON-RPC reply (the server decided), not a lost connection. */
export function isRpcReply(error: unknown): boolean {
  return isRecord(error) && typeof error.code === "number";
}
