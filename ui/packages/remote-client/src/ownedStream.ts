import { RemoteRpcError } from "./wsRpc";

export const OWNED_DELIVERY_METHOD = "camber/conversation/didAppend";

export interface OwnedConversationCapability {
  protocolVersion: 2;
  mode: "owned";
  storeId: string;
}

export function readOwnedConversationCapability(
  value: unknown,
): OwnedConversationCapability | undefined {
  if (value === undefined) return undefined;
  if (
    typeof value === "object" &&
    value !== null &&
    "protocolVersion" in value &&
    value.protocolVersion === 2 &&
    "mode" in value &&
    value.mode === "owned" &&
    "storeId" in value &&
    typeof value.storeId === "string" &&
    /^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/i.test(value.storeId)
  ) {
    return { protocolVersion: 2, mode: "owned", storeId: value.storeId };
  }
  throw new RemoteRpcError({
    code: -32040,
    message: "Reload with a compatible conversation client",
    data: { reason: "UNSUPPORTED_VERSION" },
  });
}
