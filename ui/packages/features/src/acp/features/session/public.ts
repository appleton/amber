import type { ACPAgentRepository } from "../AgentRepository.svelte";
import type { ACPSessionRepositoryWriter } from "../SessionRepository.svelte";
import type { ACPSession } from "./Session.svelte";

// Keep legacy signatures while excluding the ACP driver, queues and replay internals.
export interface PublicSession
  extends Pick<
    ACPSession,
    | "sessionId"
    | "agentServer"
    | "cwd"
    | "conversationId"
    | "isChat"
    | "sessionInfo"
    | "pendingConversationId"
    | "pendingCwd"
    | "events"
    | "turns"
    | "plan"
    | "activeTurnStartIndex"
    | "usage"
    | "metadata"
    | "compacting"
    | "loadState"
    | "setupStatus"
    | "isPromptActive"
    | "isPrompting"
    | "isSending"
    | "restoredWithoutHistory"
    | "historyReloadPending"
    | "handoffTargetAgentServer"
    | "configOptions"
    | "availableModes"
    | "availableCommands"
    | "modes"
    | "currentModeId"
    | "isPlanModeActive"
    | "canTogglePlanMode"
    | "planModeViaCollaboration"
    | "collaborationModeSurface"
    | "queuedPrompt"
    | "queuedPrompts"
    | "promptError"
    | "promptSuggestion"
    | "goal"
    | "pendingGoalAction"
    | "goalActionError"
    | "pendingPermissionRequests"
    | "promptFocusRequested"
    | "persistPendingConversation"
    | "requestPromptFocus"
    | "consumePromptFocusRequest"
    | "enqueuePrompt"
    | "clearQueuedPrompt"
    | "prioritizeQueuedPrompt"
    | "sendQueuedPrompt"
    | "steerPrompt"
    | "steerQueuedPrompt"
    | "clearPromptSuggestion"
    | "cancel"
    | "retryLastPrompt"
    | "retryAfterError"
    | "setConfigOption"
    | "setBooleanConfigOption"
    | "setMode"
    | "togglePlanMode"
    | "pauseGoal"
    | "resumeGoal"
    | "clearGoal"
    | "pendingConfigOption"
    | "setGoal"
    | "serialize"
    | "sendCore"
  > {
  readonly persisted?: boolean;
  readonly isRemoteWorking?: boolean;
  readonly pendingHandoff: { targetAgentServer: string } | null;
}

export type PublicAgentRepository = Pick<ACPAgentRepository, keyof ACPAgentRepository>;

type Legacy = ACPSessionRepositoryWriter;
type WithSession<K extends keyof Legacy, Result> = Legacy[K] extends (
  ...args: infer Args
) => unknown
  ? (...args: Args) => Result
  : never;

export interface PublicSessionRepository
  extends Pick<
    Legacy,
    | "emitter"
    | "claimVisibleConversation"
    | "hasActiveConversations"
    | "hasActiveConversationsForAgent"
    | "getConversationStatus"
    | "clearUnread"
    | "clearDescendantUnread"
    | "unboundPermissionRequestsFor"
    | "pendingApprovals"
    | "selectPermissionOption"
    | "handleAgentServerDidExit"
    | "reconcileApprovals"
    | "refreshApprovals"
    | "refreshMCPServersForAllSessions"
    | "applyCachedConfigToLocalSessionsForAgent"
    | "applyLocalInferenceModelConfigToSessionsForAgent"
    | "refreshStaleConfigForLocalSessions"
    | "reconcileAgentServerConfiguration"
    | "releaseClosedSession"
    | "dispose"
    | "reloadLiveSession"
    | "supportsSessionHistory"
    | "isConnected"
  > {
  readonly agents: PublicAgentRepository;
  getSessionByConversationId: WithSession<"getSessionByConversationId", PublicSession | null>;
  getSessionById: WithSession<"getSessionById", PublicSession | null>;
  createSession: WithSession<"createSession", PublicSession>;
  handoffSession: WithSession<"handoffSession", Promise<PublicSession>>;
  loadSessionRecord: WithSession<"loadSessionRecord", Promise<PublicSession | null>>;
  loadDebugDump: WithSession<"loadDebugDump", Promise<PublicSession>>;
  promptingSessionsForAgent: WithSession<"promptingSessionsForAgent", PublicSession[]>;
  publicAPI(): PublicSessionRepository;
}
