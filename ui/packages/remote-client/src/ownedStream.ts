import { RemoteRpcError } from "./wsRpc";

export const OWNED_DELIVERY_METHOD = "camber/conversation/didAppend";

export interface OwnedConversationCapability {
  protocolVersion: 2;
  batchDelivery?: boolean;
  turnPaging?: boolean;
  packedTail?: boolean;
  pagedHistory?: boolean;
  deferSettledTools?: boolean;
  boundedTail?: boolean;
  mode: "owned";
  storeId: string;
}

export function readOwnedConversationCapability(value: unknown): OwnedConversationCapability {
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
    return {
      protocolVersion: 2,
      mode: "owned",
      storeId: value.storeId,
      ...("pagedHistory" in value && value.pagedHistory === true && { pagedHistory: true }),
      ...("deferSettledTools" in value &&
        value.deferSettledTools === true && { deferSettledTools: true }),
      ...("packedTail" in value && value.packedTail === true && { packedTail: true }),
      ...("boundedTail" in value && value.boundedTail === true && { boundedTail: true }),
      ...("turnPaging" in value && value.turnPaging === true && { turnPaging: true }),
      ...("batchDelivery" in value && value.batchDelivery === true && { batchDelivery: true }),
    };
  }
  throw new RemoteRpcError({
    code: -32040,
    message: "Reload with a compatible conversation client",
    data: { reason: "UNSUPPORTED_VERSION" },
  });
}

// Old helpers validate request shapes strictly. Intersect the mounted client's
// opt-ins with the capabilities of the currently connected helper.
export function negotiateSubscription(
  params: unknown,
  capability: Pick<OwnedConversationCapability, "pagedHistory" | "deferSettledTools"> | undefined,
) {
  if (!params || typeof params !== "object") return params;
  const request = { ...params } as Record<string, unknown>;
  if (!capability?.pagedHistory) delete request.pagedHistory;
  if (!capability?.deferSettledTools) delete request.deferSettledTools;
  return request;
}
