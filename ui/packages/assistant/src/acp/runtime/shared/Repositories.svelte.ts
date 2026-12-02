import {
  ACPAgentRepository,
  agentName,
  createACPWorktreeRepository,
  createAssistantTerminalCommandRunner,
  createOwnedConnectionPoolHandle,
  isClaudeAgent,
  LocalInferenceAgentSync,
  onACPAgentServersDidChange,
  ownedAgentServices,
  OwnedDebug,
  ownedDebugRequests,
  OwnedOverview,
  OwnedPermissionCoordinator,
  readStoredWorktreeSetupSurface,
  setACPAgentRegistryContext,
  setACPAgentServersContext,
  setACPAgentUpdateContext,
  setACPConnectionPoolContext,
  setACPConversationContext,
  setACPConversationStatusContext,
  setACPGithubContext,
  setACPHostActions,
  setACPHostStateStore,
  setACPLocalHistoryContext,
  setACPProjectContext,
  setACPRepositoryContext,
  setACPSetupScriptOutputContext,
  setACPWorktreeContext,
  setAssistantTerminalContext,
  setLocalInferenceContext,
  setNotificationContext,
  terminalPlacementForWorktreeSetupSurface,
  wireACPGithubSync,
  type ACPConnectionPoolHandle,
  type ACPSessionRepository,
  type Notifier,
  type WindowBindingPort,
} from "@camber/features/acp";
import { setContextRepoContext } from "@camber/features/context";
import { setElicitationContext } from "@camber/features/elicitation";
import { setSecretsContext } from "@camber/features/secrets";
import { initializeStatefulModule as initializeHelperApi } from "@camber/helperapi";
import { onDestroy, onMount } from "svelte";
import { get } from "svelte/store";

import { OwnedSessionRepository, sessionMethods } from "@camber/features/acp/owned";
import { acpDebugRPCHandlers } from "../../../lib/rpc/acpDebugRPC";
import { createHelperApiClient, rpc } from "../../../lib/rpc/client";
import { installDebugRPC } from "../../../lib/rpc/debugRPC";
import { appState } from "../../../lib/store";
import { trackClick } from "../../../lib/telemetry/interactions";
import { OwnedEndpoint } from "./ownedEndpoint";
import type { RuntimeProps } from "./types";

interface RepositoriesOptions {
  conversationCapability?: RuntimeProps["conversationCapability"];
  notifier?: Notifier;
  onACPDebugReady?: RuntimeProps["onACPDebugReady"];
}

// Install Svelte contexts during component initialization, before starting endpoint delivery.
export class Repositories {
  readonly acpRegistry = setACPAgentRegistryContext();
  readonly assistantTerminals = setAssistantTerminalContext();
  readonly setupScriptOutputs = setACPSetupScriptOutputContext();
  readonly helperApiClient = createHelperApiClient();
  readonly acpProjectRepo = setACPProjectContext();
  readonly acpGithubRepo: ReturnType<typeof setACPGithubContext>;
  readonly acpConversationRepo: ReturnType<typeof setACPConversationContext>;
  readonly acpLocalHistoryRepo = setACPLocalHistoryContext();
  readonly acpContextRepo = setContextRepoContext();
  readonly notificationRepo: ReturnType<typeof setNotificationContext>;
  readonly acpConversationStatusRepo: ReturnType<typeof setACPConversationStatusContext>;
  readonly elicitation: ReturnType<typeof setElicitationContext>;
  readonly acpRepo: ACPSessionRepository;
  readonly ownedEndpoint: OwnedEndpoint;
  readonly overview: OwnedOverview;
  readonly acpConnectionPool: ACPConnectionPoolHandle;
  readonly acpAgentServers: ReturnType<typeof setACPAgentServersContext>;
  readonly acpAgentUpdates: ReturnType<typeof setACPAgentUpdateContext>;
  readonly localInference = setLocalInferenceContext();
  readonly localInferenceAgentSync: LocalInferenceAgentSync | undefined;
  readonly secrets: ReturnType<typeof setSecretsContext>;
  readonly acpWorktreeRepo: ReturnType<typeof setACPWorktreeContext>;

  constructor({ conversationCapability, notifier, onACPDebugReady }: RepositoriesOptions) {
    if (!conversationCapability?.storeId) throw new Error("Missing helper conversation store ID");
    initializeHelperApi(this.helperApiClient);
    const windowBinding: WindowBindingPort = {
      isRemote: () => get(appState).environment.isRemote === true,
    };
    this.acpGithubRepo = setACPGithubContext(windowBinding);
    this.secrets = setSecretsContext({ rpc });
    this.acpWorktreeRepo = setACPWorktreeContext(
      createACPWorktreeRepository(
        createAssistantTerminalCommandRunner(this.assistantTerminals, this.setupScriptOutputs, {
          setupInVisibleTerminal: get(appState).environment.assistantHost === "desktop",
          setupPlacement: () =>
            terminalPlacementForWorktreeSetupSurface(readStoredWorktreeSetupSurface()),
        }),
      ),
    );
    this.notificationRepo = setNotificationContext(
      (agentServer, sessionId) => {
        const session = this.acpRepo.getSessionById(sessionId, agentServer);
        void rpc.openAcpChat({ conversationId: session?.conversationId, agentServer, sessionId });
      },
      (agentServer) => agentName(this.acpRegistry, agentServer),
      () => !!get(appState).userSettings.notifyOnApproval,
      () => get(appState).isEditorFocused,
      notifier,
    );
    const overview = (this.overview = new OwnedOverview());
    this.acpConversationStatusRepo = setACPConversationStatusContext(
      this.notificationRepo.publicAPI(),
      overview,
    );
    this.elicitation = setElicitationContext();
    const claude = (agent: string) => isClaudeAgent(this.acpRegistry, agent);
    const endpoint = (this.ownedEndpoint = new OwnedEndpoint());
    const agents = new ACPAgentRepository(
      ownedAgentServices,
      conversationCapability.storeId,
      windowBinding,
    );
    const permissions = new OwnedPermissionCoordinator(overview);
    const debug = new OwnedDebug({
      transport: {
        ...ownedDebugRequests,
        onDidChange: endpoint.debug.subscribe,
        onReconnect: (listener) =>
          endpoint.reconnect.subscribe((id) => {
            if (!id) listener();
          }),
      },
      defaultAgentServer: () => agents.defaultAgentServer,
      isConversationPersisted: (id) =>
        this.acpConversationRepo.sessions.some((row) => row.id === id),
      loadLocalDump: (entries, agent) => this.acpRepo.loadDebugDump(entries, agent),
      reportError: (error) => console.error("Conversation capture failed", error),
    });
    const repo = new OwnedSessionRepository({
      draftTitleReset: (id) => this.acpConversationRepo.draftTitleReset(id),
      port: {
        storeId: conversationCapability.storeId,
        turnPaging: conversationCapability.turnPaging,
        packedTail: conversationCapability.packedTail,
        boundedTail:
          get(appState).environment.assistantHost === "desktop" &&
          conversationCapability.boundedTail,
        batchDelivery: conversationCapability.batchDelivery,
        methods: sessionMethods,
        onAppend: endpoint.append.subscribe,
        onReconnect: endpoint.reconnect.subscribe,
        onDisconnect: endpoint.disconnect.subscribe,
      },
      agents,
      permissions,
      overview,
      debug,
      isClaudeAgent: claude,
      status: this.acpConversationStatusRepo.publicAPI(),
    });
    this.acpRepo = setACPRepositoryContext(repo);
    this.acpConnectionPool = createOwnedConnectionPoolHandle(debug);
    const refreshAgent = (agent: string, revision?: number) => {
      void agents
        .readOwnedAgentState(agent, revision)
        .then(() => repo.applyCachedConfigToLocalSessionsForAgent(agent))
        .catch(console.error);
    };
    onDestroy(
      endpoint.agent.subscribe(({ agentServer, revision }) => refreshAgent(agentServer, revision)),
    );
    onDestroy(
      endpoint.disconnect.subscribe(() => {
        repo.disconnected = true;
        overview.disconnect();
        agents.resetOwnedAgentState();
        this.notificationRepo.syncOwnedAttention([], false);
      }),
    );
    onDestroy(
      endpoint.reconnect.subscribe((id) => {
        if (id) return;
        repo.disconnected = false;
        overview.reconnect();
        agents.resetOwnedAgentState();
        agents.agentServerNames.forEach((agent) => refreshAgent(agent));
      }),
    );
    onMount(() =>
      overview.start(endpoint.overview.subscribe, (snapshot, live) => {
        repo.prunePreviews(snapshot.summaries.map((row) => row.conversationId));
        this.acpConversationStatusRepo.syncOwnedOverview(snapshot, live);
        for (const state of snapshot.agentStates) {
          agents.applyOwnedOverviewState(state);
          repo.applyCachedConfigToLocalSessionsForAgent(state.agentServer);
        }
        permissions.reconcile(snapshot.pending);
        this.elicitation.reconcileOwnedApprovals(snapshot.pending, overview);
      }),
    );
    onDestroy(() => {
      repo.dispose();
      debug.dispose();
      agents.resetOwnedAgentState();
      this.notificationRepo.syncOwnedAttention([], false);
    });
    this.acpConversationRepo = setACPConversationContext(overview, windowBinding);
    // Renaming a worktree renames its git branch: refresh the cached branch
    // whichever surface (UI, deferred rename, CLI) performed the rename.
    onDestroy(
      wireACPGithubSync({ emitter: this.acpProjectRepo.emitter, github: this.acpGithubRepo }),
    );

    setACPHostStateStore(appState);
    setACPHostActions({ trackClick });

    setACPConnectionPoolContext(this.acpConnectionPool);
    onACPDebugReady?.(debug);

    this.acpAgentServers = setACPAgentServersContext({ appState, sessionRepo: this.acpRepo });
    this.acpAgentUpdates = setACPAgentUpdateContext({
      appState,
      registryRepo: this.acpRegistry,
      sessionRepo: this.acpRepo,
    });
    // The helper broadcasts every agent server store change, including ones
    // made by another surface or a `camber` CLI action: re-read the store and
    // the update badges derived from it.
    onDestroy(this.acpAgentServers.onDidChange(() => this.acpAgentUpdates.refresh()));
    onDestroy(
      onACPAgentServersDidChange(() => {
        void this.acpAgentServers.handleDidChange();
      }),
    );
    if (get(appState).environment.assistantHost === "desktop") {
      this.localInferenceAgentSync = new LocalInferenceAgentSync(this.localInference, this.acpRepo);
      onDestroy(() => this.localInferenceAgentSync?.dispose());
    }
  }

  // Install the helper debug bridge for the lifetime of this surface.
  initialize() {
    onDestroy(installDebugRPC(acpDebugRPCHandlers(this.acpConnectionPool.debug)));
  }
}
