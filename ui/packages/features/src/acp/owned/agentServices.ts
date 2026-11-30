import {
  camberConversationAgentAuthenticate,
  camberConversationAgentHistory,
  camberConversationAgentLogout,
  camberConversationAgentRefreshConfig,
  camberConversationAgentRestart,
  camberConversationAgentState,
  camberConversationMcpChange,
  camberConversationMcpSettings,
} from "@camber/helperapi";
import type {
  ConversationAgentStateResult,
  ConversationAvailableCommand,
} from "@camber/helperapi/schemas";

export const ownedAgentServices = {
  state: camberConversationAgentState,
  refreshConfig: camberConversationAgentRefreshConfig,
  history: camberConversationAgentHistory,
  authenticate: camberConversationAgentAuthenticate,
  logout: camberConversationAgentLogout,
  restart: camberConversationAgentRestart,
  mcpSettings: camberConversationMcpSettings,
  mcpChange: camberConversationMcpChange,
};

export type OwnedAgentServices = typeof ownedAgentServices;

export type OwnedAgentSnapshot = ConversationAgentStateResult & {
  availableCommands?: ConversationAvailableCommand[];
};
