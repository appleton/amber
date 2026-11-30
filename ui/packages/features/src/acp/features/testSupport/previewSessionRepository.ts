import { OwnedSessionRepository } from "../../owned/sessionRepository.svelte";
import { sessionMethods } from "../../owned/sessionTransport";
import { ACPAgentRepository } from "../AgentRepository.svelte";
import { ACPConversationStatusRepositoryWriter } from "../ConversationStatusRepository.svelte";
import { OwnedPermissionCoordinator } from "../PermissionCoordinator";

export function previewSessionRepository() {
  const detached = async (): Promise<never> => {
    throw new Error("No helper attached to preview");
  };
  const overview = { refresh: detached, respond: detached, approvalHidden: () => false };
  return new OwnedSessionRepository({
    port: {
      storeId: "preview",
      methods: {
        ...sessionMethods,
        open: async ({ intent }) => ({
          binding: null,
          readOnly: intent === "inspect",
          revision: 1,
          state: {
            legId: null,
            loadState: "idle",
            historyState: "empty",
            readOnly: intent === "inspect",
            capabilities: { delete: false, goal: false, mcp: false, rename: false, steer: false },
          },
        }),
        subscribeV2: async ({ subscriptionId }) => ({
          storeId: "preview",
          subscriptionId,
          headSeq: 0,
          revision: 1,
          events: [],
        }),
        activateSubscription: async () => ({}),
        unsubscribe: async () => ({}),
      },
      onAppend: () => () => {},
      onReconnect: () => () => {},
    },
    agents: new ACPAgentRepository({
      state: async ({ agentServer }) => ({
        agentServer,
        revision: 1,
        readiness: "idle",
        capabilities: { delete: false, goal: false, mcp: false, rename: false, steer: false },
        availableCommands: [],
        options: [],
        modes: null,
        authMethods: [],
      }),
      refreshConfig: detached,
      history: detached,
      authenticate: detached,
      logout: detached,
      restart: detached,
      mcpSettings: detached,
      mcpChange: detached,
    }),
    permissions: new OwnedPermissionCoordinator(overview),
    overview,
    status: new ACPConversationStatusRepositoryWriter(),
  });
}
