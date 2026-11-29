// Wire types for the helper-owned conversation stream (SPIKE.md, "Frozen
// JSON-RPC 2.0 contract, version 1"). Request/reply shapes that the generated
// helperapi schemas express exactly are type-only imports. Event, its payload
// union and the approval types stay local: the generated Event carries
// `data: unknown` (the decoder below narrows it), there is no ACPApproval
// schema, and ACPApprovalsRespondParams is looser than the contract.
import type {
  ConversationAck,
  ConversationCancel,
  ConversationListResult,
  ConversationSend,
  ConversationSubscribe,
  ConversationSummary,
  ConversationUnsubscribe,
} from "@camber/helperapi/schemas";

export const OWNED_METHOD_PREFIX = "camber/conversation/";
export const OWNED_METHODS = {
  list: "camber/conversation/list",
  subscribe: "camber/conversation/subscribe",
  unsubscribe: "camber/conversation/unsubscribe",
  send: "camber/conversation/send",
  cancel: "camber/conversation/cancel",
  respond: "camber/conversation/respond",
  didAppend: "camber/conversation/didAppend",
} as const;

/** JSON-RPC code for domain failures; `data.reason` carries the reason below. */
export const OWNED_DOMAIN_ERROR_CODE = -32040;
export type OwnedErrorReason =
  | "NOT_FOUND"
  | "BUSY"
  | "STALE_TURN"
  | "ALREADY_RESOLVED"
  | "CURSOR_AHEAD"
  | "ID_CONFLICT"
  | "FORBIDDEN"
  | "UNSUPPORTED"
  | "AGENT_REJECTED"
  | "DELIVERY_UNKNOWN";

// Mirrors methods.ACPApproval / ACPApprovalsRespondParams.
export type ACPApproval = {
  agentServer: string;
  sessionId: string;
  kind: "permission" | "elicitation" | (string & {});
  id: string;
  permission?: { toolCall: unknown; options: unknown };
  elicitation?: Record<string, unknown>;
  createdAt?: string;
};
export type ACPApprovalsRespondParams = {
  agentServer: string;
  sessionId: string;
  kind: string;
  id: string;
  optionId?: string;
  overrideRules?: string[];
  action?: "accept" | "decline" | "cancel";
  content?: Record<string, unknown>;
};

export type Empty = Record<string, never>;
export type Summary = ConversationSummary;
export type ListResult = ConversationListResult;
export type Subscribe = ConversationSubscribe;
export type Subscription = { subscriptionId: string; headSeq: number; events: Event[] };
export type Unsubscribe = ConversationUnsubscribe;
export type Delivery = { subscriptionId: string; event: Event };
export type Command = { conversationId: string; commandId: string };
export type Dispatch = "start" | "queue" | "steer";
export type Send = ConversationSend;
export type Cancel = ConversationCancel;
export type Respond = Command & { requestSeq: number; answer: ACPApprovalsRespondParams };
export type Ack = ConversationAck;
export type AgentNotification = {
  jsonrpc: "2.0";
  method: string;
  params: Record<string, unknown>;
};
export type UserMessagePayload = {
  turnId: string;
  commandId: string;
  text: string;
  dispatch: Dispatch;
};
export type TurnStarted = { turnId: string };
export type TurnEnded = {
  turnId: string;
  status: "completed" | "cancelled" | "failed" | "interrupted";
  detail?: string;
};
export type ApprovalRequested = { approval: ACPApproval };
export type ApprovalResolved = {
  requestSeq: number;
  reason: "answered" | "abandoned" | "replaced";
};
export type QueueChanged = {
  commandId: string;
  text: string;
  action: "added" | "started" | "dropped";
};
export type Payloads = {
  acp: AgentNotification;
  userMessage: UserMessagePayload;
  turnStarted: TurnStarted;
  turnEnded: TurnEnded;
  approvalRequested: ApprovalRequested;
  approvalResolved: ApprovalResolved;
  queueChanged: QueueChanged;
  cancelRequested: TurnStarted;
};
export type Event = {
  [K in keyof Payloads]: {
    conversationId: string;
    seq: number;
    at: string;
    kind: K;
    data: Payloads[K];
  };
}[keyof Payloads];

/** An event whose envelope is valid but whose kind this client does not know. */
export type UnknownEvent = {
  conversationId: string;
  seq: number;
  at: string;
  kind: string;
  data: unknown;
};

/**
 * Validates the envelope and the discriminated payload. Returns null for a
 * malformed envelope, `{known: false}` for an unknown kind or a payload that
 * fails validation (the cursor still advances past it).
 */
export function decodeEvent(
  raw: unknown,
): { known: true; event: Event } | { known: false; event: UnknownEvent } | null {
  if (!isRecord(raw)) return null;
  const { conversationId, seq, at, kind, data } = raw;
  if (
    typeof conversationId !== "string" ||
    typeof seq !== "number" ||
    !Number.isSafeInteger(seq) ||
    seq < 1 ||
    typeof at !== "string" ||
    typeof kind !== "string"
  ) {
    return null;
  }
  const envelope = { conversationId, seq, at, kind, data };
  return payloadValid(kind, data)
    ? { known: true, event: envelope as Event }
    : { known: false, event: envelope };
}

function payloadValid(kind: string, data: unknown): boolean {
  if (!isRecord(data)) return false;
  switch (kind) {
    case "acp":
      return typeof data.method === "string" && isRecord(data.params);
    case "userMessage":
      return (
        typeof data.turnId === "string" &&
        typeof data.commandId === "string" &&
        typeof data.text === "string" &&
        typeof data.dispatch === "string"
      );
    case "turnStarted":
    case "cancelRequested":
      return typeof data.turnId === "string";
    case "turnEnded":
      return typeof data.turnId === "string" && typeof data.status === "string";
    case "approvalRequested":
      return isRecord(data.approval) && typeof data.approval.id === "string";
    case "approvalResolved":
      return typeof data.requestSeq === "number";
    case "queueChanged":
      return (
        typeof data.commandId === "string" &&
        typeof data.text === "string" &&
        typeof data.action === "string"
      );
    default:
      return false;
  }
}

export function isRecord(value: unknown): value is Record<string, unknown> {
  return value != null && typeof value === "object" && !Array.isArray(value);
}

/** Reads `data.reason` from a JSON-RPC error shaped like `{code, data}`. */
export function ownedErrorReason(error: unknown): OwnedErrorReason | null {
  if (!isRecord(error) && !(error instanceof Error)) return null;
  const { code, data } = error as { code?: unknown; data?: unknown };
  if (code !== OWNED_DOMAIN_ERROR_CODE || !isRecord(data)) return null;
  return typeof data.reason === "string" ? (data.reason as OwnedErrorReason) : null;
}

/** True when the error is a JSON-RPC reply (the server decided), not a lost connection. */
export function isRpcReply(error: unknown): boolean {
  return (
    (isRecord(error) || error instanceof Error) &&
    typeof (error as { code?: unknown }).code === "number"
  );
}
