import type {
  AvailableCommand,
  ContentBlock,
  PermissionOption,
  Plan,
  RequestPermissionRequest,
  SessionConfigOption,
  SessionId,
  SessionModeState,
} from "@agentclientprotocol/sdk";
import type { ACPRequestError } from "../../errors";
import type { ACPResolvedSessionInfo } from "../../sessionInfo";
import type { SessionEvent } from "../../TurnMaterializer";

export const ACP_SESSION_NEW_EVENT = "session:new";
export const ACP_SESSION_TURN_EVENT = "session:turn";
export const ACP_SESSION_TURN_COMPLETED_EVENT = "session:turn-completed";
export const ACP_SESSION_TITLE_EVENT = "session:title";

export const ACP_PLAN_MODE_ID = "plan";
export const ACP_DEFAULT_MODE_ID = "default";

/**
 * Category agents use for the option that says how the agent works
 * (build vs plan) as opposed to what it is allowed to do without asking —
 * Codex publishes it as `collaboration_mode`, Amber as `agent_mode`. It is
 * not part of the SDK's category union yet, so it travels as a plain string
 * and is matched by category rather than by id.
 */
export const ACP_COLLABORATION_MODE_CATEGORY = "collaboration_mode";

/**
 * How a collaboration option should be surfaced.
 *
 * - `plan-toggle`: two values, one of them plan (Amber's build/plan, Codex's
 *   default/plan). It reduces to on/off, so it rides on `/plan` and the plan
 *   chip rather than costing a picker in the promptbox footer.
 * - `picker`: an agent offering modes a two-way toggle could not reach, so the
 *   option gets its own dropdown beside the permission mode.
 * - `none`: the agent publishes no collaboration option.
 */
export type ACPCollaborationModeSurface = "none" | "plan-toggle" | "picker";

export type StringSelectSessionConfigOption = SessionConfigOption & {
  type: "select";
  currentValue: string;
};

export interface ACPPendingPermissionRequest {
  id: string;
  agentServer: string;
  sessionId: SessionId;
  toolCall: RequestPermissionRequest["toolCall"];
  options: PermissionOption[];
}

export interface ACPPendingConfigOption {
  configId: string;
  value: string;
  requestId: number;
  error: ACPRequestError | null;
}

export type ACPGoalAction = "pause" | "resume" | "clear";

export interface ACPConversationLiveStatus {
  working: boolean;
  waitingForUser: boolean;
  unread: boolean;
}

export interface ACPPromptError {
  error: ACPRequestError;
  prompt: string;
  content?: ContentBlock[];
}

export interface ACPQueuedPrompt {
  /** Stable only for the lifetime of the local queue. */
  id?: string;
  text: string;
  content: ContentBlock[];
  sandboxDefinitionId?: string;
  newSessionMeta?: Record<string, unknown>;
  cwd: string;
}

export interface ACPSessionCancelOptions {
  declinedForm?: boolean;
  sendQueuedPrompt?: boolean;
}

export type ACPSessionSendArgs = [
  text: string,
  sandboxDefinitionId: string | undefined,
  newSessionMeta?: Record<string, unknown>,
  cwd?: string,
  content?: ContentBlock[],
  routed?: {
    commandId: string;
    draftConfig: import("@camber/helperapi/schemas").ConversationDraftConfig;
  },
  onHandoff?: () => void,
];

export interface ACPSessionLoadState {
  sessionId: SessionId;
  agentServer: string;
  sessionInfo: ACPResolvedSessionInfo | null;
  events: SessionEvent[];
  plan: Plan | null;
  configOptions: SessionConfigOption[];
  availableCommands: AvailableCommand[];
  modes: SessionModeState | null;
}
