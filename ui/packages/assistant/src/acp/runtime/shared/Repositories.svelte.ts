import {
  ACP_DESKTOP_CONVERSATIONS_EVENT,
  ACPAgentRepository,
  ACPConnectionPool,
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
  setACPContext,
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
  type ACPConversationsState,
  type ACPSessionRepository,
  type ACPTransport,
  type Notifier,
} from "@camber/features/acp";
import { setContextRepoContext } from "@camber/features/context";
import { setElicitationContext } from "@camber/features/elicitation";
import { setSecretsContext } from "@camber/features/secrets";
import { initializeStatefulModule as initializeHelperApi } from "@camber/helperapi";
import { onDestroy, onMount } from "svelte";
import { get } from "svelte/store";

import { createOwnedSessionRepository, sessionMethods } from "@camber/features/acp/owned";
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
  onACPConnectionPoolReady?: RuntimeProps["onACPConnectionPoolReady"];
}

// Builds and provides the ACP repositories, helper API client, connection pool, and notifications.
// The constructor provides every context (which must happen during component init); initialize()
// installs the debug RPC bridge. Construction order matters: notification → conversation-status →
// elicitation → session repo (see #175); the task repo feeds the connection pool (see #130).
export class Repositories {
  readonly acpRegistry = setACPAgentRegistryContext();
  readonly assistantTerminals = setAssistantTerminalContext();
  readonly setupScriptOutputs = setACPSetupScriptOutputContext();
  readonly helperApiClient = createHelperApiClient();
  readonly acpProjectRepo = setACPProjectContext();
  readonly acpGithubRepo = setACPGithubContext();
  readonly acpConversationRepo: ReturnType<typeof setACPConversationContext>;
  readonly acpLocalHistoryRepo = setACPLocalHistoryContext();
  readonly acpContextRepo = setContextRepoContext();
  readonly notificationRepo: ReturnType<typeof setNotificationContext>;
  readonly acpConversationStatusRepo: ReturnType<typeof setACPConversationStatusContext>;
  readonly elicitation: ReturnType<typeof setElicitationContext>;
  readonly acpRepo: ACPSessionRepository;
  readonly ownedEndpoint?: OwnedEndpoint;
  readonly overview?: OwnedOverview;
  readonly transport: ACPTransport;
  readonly acpConnectionPool: ACPConnectionPoolHandle;
  readonly acpAgentServers: ReturnType<typeof setACPAgentServersContext>;
  readonly acpAgentUpdates: ReturnType<typeof setACPAgentUpdateContext>;
  readonly localInference = setLocalInferenceContext();
  readonly localInferenceAgentSync: LocalInferenceAgentSync | undefined;
  readonly secrets: ReturnType<typeof setSecretsContext>;
  readonly acpWorktreeRepo: ReturnType<typeof setACPWorktreeContext>;

  constructor({ conversationCapability, notifier, onACPConnectionPoolReady }: RepositoriesOptions) {
    initializeHelperApi(this.helperApiClient);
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
    const overview = (this.overview = conversationCapability ? new OwnedOverview() : undefined);
    this.acpConversationStatusRepo = setACPConversationStatusContext(
      this.notificationRepo.publicAPI(),
      overview,
    );
    this.elicitation = setElicitationContext(this.acpConversationStatusRepo.publicAPI());
    const claude = (agent: string) => isClaudeAgent(this.acpRegistry, agent);
    if (conversationCapability && overview) {
      const endpoint = (this.ownedEndpoint = new OwnedEndpoint());
      const agents = new ACPAgentRepository(ownedAgentServices);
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
      const repo = createOwnedSessionRepository({
        port: {
          storeId: conversationCapability.storeId,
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
      this.acpRepo = setACPRepositoryContext(repo.publicAPI());
      this.acpConnectionPool = createOwnedConnectionPoolHandle(debug);
      this.transport = {
        receive(payload) {
          if (
            !payload ||
            typeof payload !== "object" ||
            !("message" in payload) ||
            !("agentServer" in payload) ||
            typeof payload.agentServer !== "string"
          )
            return;
          const msg = payload.message;
          if (
            msg &&
            typeof msg === "object" &&
            "method" in msg &&
            (msg.method === "_authenticate/update" || msg.method === "authenticate/update") &&
            "params" in msg &&
            msg.params &&
            typeof msg.params === "object"
          )
            agents.handleAuthenticateUpdate({ ...msg.params }, payload.agentServer);
        },
        async sendRequest() {
          throw new Error("Agent requests are handled by the helper");
        },
      };
      const refreshAgent = (agent: string, revision?: number) => {
        void agents
          .readOwnedAgentState(agent, revision)
          .then(() => repo.applyCachedConfigToLocalSessionsForAgent(agent))
          .catch(console.error);
      };
      onDestroy(
        endpoint.agent.subscribe(({ agentServer, revision }) =>
          refreshAgent(agentServer, revision),
        ),
      );
      onDestroy(
        endpoint.disconnect.subscribe(() => {
          overview.disconnect();
          agents.resetOwnedAgentState();
          this.notificationRepo.syncOwnedAttention([], false);
        }),
      );
      onDestroy(
        endpoint.reconnect.subscribe((id) => {
          if (id) return;
          overview.reconnect();
          agents.resetOwnedAgentState();
          agents.agentServerNames.forEach((agent) => refreshAgent(agent));
        }),
      );
      onMount(() =>
        overview.start(endpoint.overview.subscribe, (snapshot, live) => {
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
    } else {
      const repo = setACPContext(
        this.acpConversationStatusRepo.publicAPI(),
        this.elicitation,
        claude,
      );
      this.acpRepo = repo;
      const pool = new ACPConnectionPool(this.helperApiClient, repo);
      this.transport = this.acpConnectionPool = pool;
      repo.agents.setConnectionPool(pool);
    }
    this.acpConversationRepo = setACPConversationContext(overview);
    // Feed the helper-pushed per-conversation liveStatus into the status
    // repository: it is the only signal for turns driven on another surface,
    // and the session repository's eviction / idle-close protection consults
    // the status repository.
    if (!overview)
      this.acpConversationRepo.emitter.addEventListener(
        ACP_DESKTOP_CONVERSATIONS_EVENT,
        (event) => {
          const detail = (event as CustomEvent<ACPConversationsState>).detail;
          this.acpConversationStatusRepo.syncRemoteStatuses(detail?.sessions ?? []);
        },
      );

    // Renaming a worktree renames its git branch: refresh the cached branch
    // whichever surface (UI, deferred rename, CLI) performed the rename.
    onDestroy(
      wireACPGithubSync({ emitter: this.acpProjectRepo.emitter, github: this.acpGithubRepo }),
    );

    setACPHostStateStore(appState);
    setACPHostActions({ trackClick });

    this.acpRepo.agents.setHelperApiClient(this.helperApiClient);
    setACPConnectionPoolContext(this.acpConnectionPool);
    onACPConnectionPoolReady?.(this.acpConnectionPool);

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

  // Installs the debug RPC bridge over the connection pool; torn down on unmount.
  initialize() {
    onDestroy(installDebugRPC(acpDebugRPCHandlers(this.acpConnectionPool.debug)));
  }
}
