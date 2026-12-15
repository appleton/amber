import type { ACPConversationSummary } from "../../navTypes";
import type { WorkspaceHost } from "../hosts/federatedProjects";
import { hasAttentionDescendant } from "./conversationTree";

export interface RemoteConversationTarget {
  host: WorkspaceHost;
  activeId?: string;
  onOpen: (id: string) => Promise<void>;
}

export interface RemoteSearchItem {
  session: ACPConversationSummary;
  remote: RemoteConversationTarget;
  project?: string;
}

export function remoteConversationKey(hostId: string, id: string): string {
  return JSON.stringify(["conversation", hostId, id]);
}

export function remoteRowState(session: ACPConversationSummary, activeId?: string) {
  return {
    selected: session.id === activeId,
    working: !!session.liveStatus?.working,
    waitingForUser: !!session.liveStatus?.waitingForUser,
    unread: !!session.liveStatus?.unread,
  };
}

export function remoteNeedsAttention(
  session: ACPConversationSummary,
  descendants: readonly ACPConversationSummary[],
  activeId?: string,
) {
  return hasAttentionDescendant([session, ...descendants], (item) =>
    remoteRowState(item, activeId),
  );
}
