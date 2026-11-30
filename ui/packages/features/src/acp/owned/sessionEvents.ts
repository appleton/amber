import type { ConversationEventV2, ConversationExternalPayload } from "@camber/helperapi/schemas";
import { isRecord } from "./wire";

type Inline<E> = E extends { data: infer D }
  ? Omit<E, "data"> & { data: Exclude<D, ConversationExternalPayload> }
  : never;
export type SessionRow = Inline<ConversationEventV2>;
export const sessionRowKinds = new Set<string>([
  "acp",
  "sessionBound",
  "sessionState",
  "configState",
  "importCompleted",
  "historyRebased",
  "legacyLeg",
  "handoffChanged",
  "summaryChanged",
  "operationSettled",
  "turnStarted",
  "turnEnded",
  "cancelRequested",
  "userMessage",
  "queueChanged",
  "approvalRequested",
  "approvalResolved",
] satisfies SessionRow["kind"][]);
const string = (v: unknown) => typeof v === "string" && v.length > 0;
const integer = (v: unknown) => typeof v === "number" && Number.isSafeInteger(v) && v >= 0;
const choices = (v: unknown, ...values: string[]) => typeof v === "string" && values.includes(v);
const records = (v: unknown) => Array.isArray(v) && v.every(isRecord);
const optionalFailure = (v: unknown) =>
  v === undefined || (isRecord(v) && Number.isSafeInteger(v.code) && string(v.message));
function block(v: unknown): boolean {
  if (!isRecord(v)) return false;
  switch (v.type) {
    case "text":
      return typeof v.text === "string";
    case "audio":
    case "image":
      return typeof v.data === "string" && string(v.mimeType);
    case "resource_link":
      return string(v.uri) && typeof v.name === "string";
    case "resource":
      return (
        isRecord(v.resource) &&
        string(v.resource.uri) &&
        (typeof v.resource.text === "string" || typeof v.resource.blob === "string")
      );
    default:
      return false;
  }
}
function configOptions(v: unknown): boolean {
  const value = (o: unknown) =>
    isRecord(o) && typeof o.value === "string" && typeof o.name === "string";
  return (
    Array.isArray(v) &&
    v.every(
      (o) =>
        isRecord(o) &&
        string(o.id) &&
        typeof o.name === "string" &&
        (o.type === "boolean"
          ? typeof o.currentValue === "boolean"
          : o.type === "select" &&
            typeof o.currentValue === "string" &&
            Array.isArray(o.options) &&
            o.options.every(
              (option: unknown) =>
                value(option) ||
                (isRecord(option) && Array.isArray(option.options) && option.options.every(value)),
            )),
    )
  );
}
function commands(v: unknown): boolean {
  return (
    Array.isArray(v) &&
    v.every((c) => isRecord(c) && string(c.name) && typeof c.description === "string")
  );
}
function validUpdate(v: unknown) {
  if (!isRecord(v) || !string(v.sessionUpdate)) return false;
  switch (v.sessionUpdate) {
    case "agent_message_chunk":
    case "user_message_chunk":
    case "agent_thought_chunk":
      return block(v.content);
    case "compaction_summary_chunk":
      return string(v.compactionId) && block(v.content);
    case "tool_call":
    case "tool_call_update":
      return string(v.toolCallId) && (v.content == null || records(v.content));
    case "plan":
      return records(v.entries);
    case "current_mode_update":
      return string(v.currentModeId);
    case "available_commands_update":
      return commands(v.availableCommands);
    case "config_option_update":
      return configOptions(v.configOptions);
    case "compaction_update":
      return (
        string(v.compactionId) &&
        string(v.status) &&
        (v.summary == null || (Array.isArray(v.summary) && v.summary.every(block)))
      );
    default:
      return true;
  }
}
const binding = (v: unknown) =>
  isRecord(v) && string(v.legId) && string(v.agentServer) && string(v.sessionId);
const leg = (v: unknown) =>
  isRecord(v) &&
  string(v.handoffId) &&
  integer(v.ordinal) &&
  integer(v.schemaVersion) &&
  binding(v.source) &&
  binding(v.target) &&
  Array.isArray(v.events) &&
  Array.isArray(v.turns);
function valid(kind: string, d: Record<string, unknown>): boolean {
  switch (kind) {
    case "acp":
      return (
        string(d.method) &&
        isRecord(d.params) &&
        (!choices(d.method, "session/update", "camber/acp/standard_compaction") ||
          validUpdate(d.params.update))
      );
    case "sessionBound":
      return (
        binding(d) &&
        string(d.cwd) &&
        Array.isArray(d.workingDirectories) &&
        d.workingDirectories.every(string)
      );
    case "sessionState":
      return (
        optionalFailure(d.error) &&
        choices(d.loadState, "idle", "loading", "ready", "failed") &&
        choices(d.historyState, "empty", "loading", "ready", "unavailable", "corrupt") &&
        typeof d.readOnly === "boolean" &&
        (d.legId === null || string(d.legId)) &&
        isRecord(d.capabilities)
      );
    case "approvalRequested":
    case "approvalResolved":
      return d.generation === undefined || string(d.generation);
    case "configState":
      return (
        string(d.legId) &&
        configOptions(d.options) &&
        commands(d.availableCommands) &&
        (d.modes === null ||
          (isRecord(d.modes) && string(d.modes.currentModeId) && records(d.modes.availableModes)))
      );
    case "importCompleted":
      return (
        string(d.legId) &&
        integer(d.replayCount) &&
        choices(d.historyState, "ready", "empty", "unavailable")
      );
    case "handoffChanged":
      return (
        string(d.handoffId) &&
        string(d.sourceLeg) &&
        string(d.targetAgentServer) &&
        integer(d.sourceHeadSeq) &&
        choices(d.phase, "staged", "redirected", "reverted", "committed")
      );
    case "legacyLeg":
      return leg(d);
    case "historyRebased":
      return (
        integer(d.revision) &&
        integer(d.previousRevision) &&
        Array.isArray(d.legacyLegs) &&
        d.legacyLegs.every(leg) &&
        (d.stagedReplayRange === null ||
          (isRecord(d.stagedReplayRange) &&
            integer(d.stagedReplayRange.firstSeq) &&
            integer(d.stagedReplayRange.lastSeq) &&
            Number(d.stagedReplayRange.firstSeq) <= Number(d.stagedReplayRange.lastSeq))) &&
        string(d.activeLegId)
      );
    case "summaryChanged":
      return (
        Array.isArray(d.changedFields) && (d.title === undefined || typeof d.title === "string")
      );
    case "operationSettled":
      return (
        optionalFailure(d.error) &&
        string(d.commandId) &&
        string(d.operation) &&
        choices(d.outcome, "succeeded", "failed", "deliveryUnknown")
      );
    case "turnEnded":
      return optionalFailure(d.error);
    case "userMessage":
      return (
        string(d.turnId) &&
        string(d.commandId) &&
        typeof d.text === "string" &&
        choices(d.dispatch, "start", "steer", "queue") &&
        (d.content === undefined ||
          (Array.isArray(d.content) && d.content.every(block) && string(d.messageId)))
      );
    case "queueChanged":
      return (
        string(d.commandId) &&
        typeof d.text === "string" &&
        choices(d.action, "added", "edited", "moved", "started", "dropped") &&
        (d.itemId === undefined
          ? choices(d.action, "added", "started", "dropped")
          : string(d.itemId) && integer(d.revision)) &&
        (d.content === undefined || (Array.isArray(d.content) && d.content.every(block)))
      );
    default:
      return true;
  }
}

const fieldChecks: Partial<
  Record<SessionRow["kind"], (data: Record<string, unknown>) => string | null>
> = {
  turnStarted: (data) => (string(data.turnId) ? null : "turnId"),
  cancelRequested: (data) => (string(data.turnId) ? null : "turnId"),
  turnEnded: (data) => {
    if (!string(data.turnId)) return "turnId";
    if (!choices(data.status, "completed", "cancelled", "failed", "interrupted")) return "status";
    if (data.detail !== undefined && typeof data.detail !== "string") return "detail";
    return null;
  },
  approvalRequested: (data) => {
    if (!isRecord(data.approval)) return "approval";
    const { approval } = data;
    for (const field of ["agentServer", "sessionId", "kind", "id"] as const) {
      if (!string(approval[field])) return `approval.${field}`;
    }
    return null;
  },
  approvalResolved: (data) => {
    if (typeof data.requestSeq !== "number" || !Number.isSafeInteger(data.requestSeq)) {
      return "requestSeq";
    }
    if (data.requestSeq < 1) return "requestSeq";
    if (!choices(data.reason, "answered", "abandoned", "replaced")) return "reason";
    return null;
  },
};

export function sessionRow(event: ConversationEventV2): SessionRow {
  // Older helper builds stored a nil SDK slice after a mode-only replay.
  if (
    event.kind === "configState" &&
    "modes" in event.data &&
    event.data.modes?.availableModes === null
  ) {
    event = {
      ...event,
      data: { ...event.data, modes: { ...event.data.modes, availableModes: [] } },
    };
  }
  const d: unknown = event.data;
  if (!isRecord(d) || !valid(event.kind, d)) throw new Error("Invalid " + event.kind + " payload");
  const field = fieldChecks[event.kind]?.(d);
  if (field) throw new Error(`invalid ${event.kind} payload: ${field}`);
  return event as SessionRow;
}
