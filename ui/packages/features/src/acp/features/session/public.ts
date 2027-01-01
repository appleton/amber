import type {
  AvailableCommand,
  ContentBlock,
  PermissionOptionId,
  Plan,
  SessionConfigOption,
  SessionId,
  SessionModeState,
} from "@agentclientprotocol/sdk";
import type { AsyncState } from "@camber/lib/async-state";
import type { ACPPromptSuggestion } from "../../claudePromptSuggestions";
import type { ACPRequestError } from "../../errors";
import type { ACPGoalState } from "../../goals";
import type { ACPClosedSession } from "../../navTypes";
import type { ACPResolvedSessionInfo } from "../../sessionInfo";
import type { SessionEvent, TurnMetadata } from "../../TurnMaterializer";
import type {
  ACPAgentRepository,
  ACPAgentServerConfigurationChange,
} from "../AgentRepository.svelte";
import type { DescendantCandidate } from "../ConversationStatusRepository.svelte";
import type { ACPSessionMetadataSnapshot } from "./SessionMetadata";
import type { ACPTokenUsage } from "./SessionUsage.svelte";
import type { ACPSteerOutcome } from "./steering";
import type {
  ACPCollaborationModeSurface,
  ACPConversationLiveStatus,
  ACPGoalAction,
  ACPPendingConfigOption,
  ACPPendingPermissionRequest,
  ACPPromptError,
  ACPQueuedPrompt,
  ACPSessionCancelOptions,
  ACPSessionLoadState,
  ACPSessionSendArgs,
} from "./types";

export type PublicAgentRepository = Pick<ACPAgentRepository, keyof ACPAgentRepository>;

export interface PublicSession {
  readonly historyStart?: number;
  readonly fillingInitialWindow?: boolean;
  readonly hasOlder?: boolean;
  readonly appliedAt?: string;
  readonly appliedSeq?: number;
  readonly initialWindowPublished?: boolean;
  readonly appliedLeg?: string;
  sessionId: SessionId | null;
  agentServer: string;
  cwd: string;
  conversationId: string;
  isChat: boolean;
  sessionInfo: ACPResolvedSessionInfo | null;
  pendingConversationId: string | null;
  pendingCwd: string | null;
  events: SessionEvent[];
  turns: TurnMetadata[];
  plan: Plan | null;
  readonly activeTurnId: string | null;
  activeTurnStartIndex: number | null;
  usage: ACPTokenUsage;
  metadata: ACPSessionMetadataSnapshot;
  compacting: boolean;
  loadState: AsyncState<ACPSessionLoadState, ACPRequestError>;
  readonly restoringAgentExit?: ACPRequestError | null;
  setupStatus: string | null;
  isPromptActive: boolean;
  isPrompting: boolean;
  readonly canEnqueuePrompt: boolean;
  readonly canSteerPrompt: boolean;
  readonly waitingAfterInteraction?: boolean;
  isSending: boolean;
  restoredWithoutHistory: boolean;
  historyReloadPending: boolean;
  eventRowId?(index: number): number;
  readonly prependedEvents?: number;
  readonly loadingOlder?: boolean;
  loadOlder?(): Promise<void>;
  handoffTargetAgentServer: string | null;
  configOptions: SessionConfigOption[];
  availableModes: { id: string; name: string }[];
  availableCommands: AvailableCommand[];
  modes: SessionModeState | null;
  currentModeId: string | null;
  isPlanModeActive: boolean;
  canTogglePlanMode: boolean;
  planModeViaCollaboration: boolean;
  collaborationModeSurface: ACPCollaborationModeSurface;
  queuedPrompt: ACPQueuedPrompt | null;
  queuedPrompts: ACPQueuedPrompt[];
  promptError: ACPPromptError | null;
  promptSuggestion: ACPPromptSuggestion | null;
  goal: ACPGoalState | null;
  pendingGoalAction: ACPGoalAction | null;
  goalActionError: ACPRequestError | null;
  pendingPermissionRequests: ACPPendingPermissionRequest[];
  promptFocusRequested: boolean;
  persistPendingConversation(): void;
  requestPromptFocus(): void;
  consumePromptFocusRequest(): boolean;
  sendFollowUp(text: string): Promise<boolean>;
  enqueuePrompt(prompt: ACPQueuedPrompt): Promise<boolean>;
  clearQueuedPrompt(id?: string): void;
  prioritizeQueuedPrompt(id?: string): void;
  sendQueuedPrompt(id?: string): void;
  steerPrompt(text: string, content?: ContentBlock[]): Promise<ACPSteerOutcome | null>;
  steerQueuedPrompt(id?: string): Promise<ACPSteerOutcome | null>;
  clearPromptSuggestion(): void;
  cancel(options?: ACPSessionCancelOptions): Promise<void>;
  retryLastPrompt(): Promise<void>;
  retryAfterError(): Promise<void>;
  setConfigOption(
    configId: string,
    value: string,
    options?: { recordSelection?: boolean },
  ): Promise<void>;
  setBooleanConfigOption(
    configId: string,
    value: boolean,
    options?: { recordSelection?: boolean },
  ): Promise<void>;
  setMode(modeId: string): Promise<void>;
  togglePlanMode(): Promise<void>;
  pauseGoal(): Promise<void>;
  resumeGoal(): Promise<void>;
  clearGoal(): Promise<void>;
  pendingConfigOption(configId: string): ACPPendingConfigOption | null;
  setGoal(goal: ACPGoalState | null): void;
  send(...args: ACPSessionSendArgs): Promise<string | null>;
  readonly persisted?: boolean;
  readonly isRemoteWorking?: boolean;
  readonly pendingHandoff: { targetAgentServer: string } | null;
}

export interface PublicSessionRepository {
  readonly revalidatingOverview?: boolean;
  previewIdentity?(id: string): import("../../owned/viewportPreview").ViewIdentity | undefined;
  readonly disconnected?: boolean;
  readonly agents: PublicAgentRepository;
  emitter: EventTarget;
  claimVisibleConversation(conversationId: string): () => void;
  hasActiveConversations: boolean;
  hasActiveConversationsForAgent(agentServer: string): boolean;
  getConversationStatus(sessionId: SessionId, agentServer?: string): ACPConversationLiveStatus;
  clearUnread(sessionId: SessionId, agentServer: string): void;
  clearDescendantUnread(
    conversationId: string,
    conversations: readonly DescendantCandidate[],
  ): void;
  unboundPermissionRequestsFor(
    sessionId: SessionId,
    agentServer: string,
  ): ACPPendingPermissionRequest[];
  pendingApprovals: ACPPendingPermissionRequest[];
  selectPermissionOption(
    requestId: string,
    optionId: PermissionOptionId,
    overrideRules?: string[],
  ): void;
  handleAgentServerDidExit(agentServer: string, error?: string): void;
  refreshApprovals(): Promise<void>;
  applyCachedConfigToLocalSessionsForAgent(agentServer: string): void;
  refreshStaleConfigForLocalSessions(preferredConversationId?: string | null): void;
  reconcileAgentServerConfiguration(change: ACPAgentServerConfigurationChange): void;
  releaseClosedSession(closed: ACPClosedSession): void;
  dispose(): void;
  reloadLiveSession(sessionId: SessionId, agentServer: string): Promise<boolean>;
  isConnected: boolean;
  getSessionByConversationId(conversationId: string | null | undefined): PublicSession | null;
  getSessionById(sessionId: SessionId, agentServer?: string): PublicSession | null;
  createSession(
    cwd: string,
    agentServer: string,
    conversationId?: string | null,
    options?: { isChat?: boolean; isPendingConversationPersisted?: boolean; moveDraft?: boolean },
  ): PublicSession;
  handoffSession(conversationId: string, targetAgentServer: string): Promise<PublicSession>;
  loadSessionRecord(
    sessionId: SessionId,
    cwd: string,
    seedInfo: Partial<ACPResolvedSessionInfo> | undefined,
    agentServer: string,
    options?: {
      isChat?: boolean;
      readOnlyInspection?: boolean;
    },
  ): Promise<PublicSession | null>;
  loadDebugDump(entries: unknown, agentServer: string): Promise<PublicSession>;
  promptingSessionsForAgent(agentServer: string): PublicSession[];
}
