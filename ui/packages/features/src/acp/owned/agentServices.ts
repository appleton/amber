import {
  amberConversationAgentAuthenticate,
  amberConversationAgentHistory,
  amberConversationAgentLogout,
  amberConversationAgentRefreshConfig,
  amberConversationAgentRestart,
  amberConversationAgentState,
  amberConversationMcpChange,
  amberConversationMcpSettings,
} from "@amber/helperapi";
import type {
  ConversationAgentStateResult,
  ConversationAvailableCommand,
} from "@amber/helperapi/schemas";

export const ownedAgentServices = {
  state: amberConversationAgentState,
  refreshConfig: amberConversationAgentRefreshConfig,
  history: amberConversationAgentHistory,
  authenticate: amberConversationAgentAuthenticate,
  logout: amberConversationAgentLogout,
  restart: amberConversationAgentRestart,
  mcpSettings: amberConversationMcpSettings,
  mcpChange: amberConversationMcpChange,
};

export type OwnedAgentServices = typeof ownedAgentServices;

export type OwnedAgentSnapshot = ConversationAgentStateResult & {
  availableCommands?: ConversationAvailableCommand[];
};
