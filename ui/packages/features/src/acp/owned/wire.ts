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

export type DecodedEvent =
  /** Valid envelope and a valid payload for a kind this client knows. */
  | { status: "known"; event: Event }
  /** Valid envelope, a kind this client does not know: safe to advance past. */
  | { status: "unknown"; event: UnknownEvent }
  /** Unusable row. The reader must stop before it; it is never skipped. */
  | { status: "malformed"; reason: string; seq?: number };

const DISPATCHES: readonly string[] = ["start", "queue", "steer"];
const TURN_STATUSES: readonly string[] = ["completed", "cancelled", "failed", "interrupted"];
const RESOLVED_REASONS: readonly string[] = ["answered", "abandoned", "replaced"];
const QUEUE_ACTIONS: readonly string[] = ["added", "started", "dropped"];

/**
 * Validates the envelope and the discriminated payload. An unknown kind with a
 * valid envelope is `unknown` (the cursor may advance). An invalid envelope, or
 * a known kind whose payload fails validation, is `malformed`: the caller must
 * stop before the row rather than skip it. `expectedConversationId` rejects a
 * row from another conversation.
 */
export function decodeEvent(raw: unknown, expectedConversationId?: string): DecodedEvent {
  if (!isRecord(raw)) return { status: "malformed", reason: "event is not an object" };
  const { conversationId, seq, at, kind, data } = raw;
  const validSeq = typeof seq === "number" && Number.isSafeInteger(seq) && seq >= 1;
  const knownSeq = validSeq ? seq : undefined;
  if (!validSeq) {
    return { status: "malformed", reason: "seq is not a safe positive integer" };
  }
  if (typeof conversationId !== "string" || conversationId === "") {
    return { status: "malformed", reason: "conversationId is missing", seq: knownSeq };
  }
  if (expectedConversationId !== undefined && conversationId !== expectedConversationId) {
    return {
      status: "malformed",
      reason: `event belongs to conversation ${conversationId}`,
      seq: knownSeq,
    };
  }
  if (typeof at !== "string" || at === "") {
    return { status: "malformed", reason: "at is missing", seq: knownSeq };
  }
  if (typeof kind !== "string" || kind === "") {
    return { status: "malformed", reason: "kind is missing", seq: knownSeq };
  }
  const envelope = { conversationId, seq, at, kind, data };
  if (!Object.hasOwn(PAYLOAD_VALIDATORS, kind)) return { status: "unknown", event: envelope };
  const problem = PAYLOAD_VALIDATORS[kind as keyof Payloads](data);
  return problem
    ? { status: "malformed", reason: `invalid ${kind} payload: ${problem}`, seq: knownSeq }
    : { status: "known", event: envelope as Event };
}

/** Each validator returns a description of the first problem, or null. */
const PAYLOAD_VALIDATORS: { [K in keyof Payloads]: (data: unknown) => string | null } = {
  acp: (data) => {
    if (!isRecord(data)) return "not an object";
    if (typeof data.method !== "string" || data.method === "") return "method";
    if (!isRecord(data.params)) return "params";
    // Standard updates must carry a discriminated update. Unknown variants and
    // extension methods keep their original params untouched.
    if (data.method === "session/update") {
      const { update } = data.params;
      if (!isRecord(update) || typeof update.sessionUpdate !== "string") return "update";
    }
    return null;
  },
  userMessage: (data) => {
    if (!isRecord(data)) return "not an object";
    if (!nonEmpty(data.turnId)) return "turnId";
    if (!nonEmpty(data.commandId)) return "commandId";
    if (typeof data.text !== "string") return "text";
    if (!oneOf(data.dispatch, DISPATCHES)) return "dispatch";
    return null;
  },
  turnStarted: (data) => (isRecord(data) && nonEmpty(data.turnId) ? null : "turnId"),
  cancelRequested: (data) => (isRecord(data) && nonEmpty(data.turnId) ? null : "turnId"),
  turnEnded: (data) => {
    if (!isRecord(data)) return "not an object";
    if (!nonEmpty(data.turnId)) return "turnId";
    if (!oneOf(data.status, TURN_STATUSES)) return "status";
    if (data.detail !== undefined && typeof data.detail !== "string") return "detail";
    return null;
  },
  approvalRequested: (data) => {
    if (!isRecord(data) || !isRecord(data.approval)) return "approval";
    const { approval } = data;
    for (const field of ["agentServer", "sessionId", "kind", "id"] as const) {
      if (!nonEmpty(approval[field])) return `approval.${field}`;
    }
    return null;
  },
  approvalResolved: (data) => {
    if (!isRecord(data)) return "not an object";
    if (typeof data.requestSeq !== "number" || !Number.isSafeInteger(data.requestSeq)) {
      return "requestSeq";
    }
    if (data.requestSeq < 1) return "requestSeq";
    if (!oneOf(data.reason, RESOLVED_REASONS)) return "reason";
    return null;
  },
  queueChanged: (data) => {
    if (!isRecord(data)) return "not an object";
    if (!nonEmpty(data.commandId)) return "commandId";
    if (typeof data.text !== "string") return "text";
    if (!oneOf(data.action, QUEUE_ACTIONS)) return "action";
    return null;
  },
};

function nonEmpty(value: unknown): value is string {
  return typeof value === "string" && value !== "";
}

function oneOf(value: unknown, allowed: readonly string[]): boolean {
  return typeof value === "string" && allowed.includes(value);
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
