import type { ACPConversationLiveStatus, ACPConversationSummary } from "../../navTypes";

export type DesktopChatTabStatusKind = "default" | "unread" | "waiting" | "working";

export interface DesktopChatStatusSession {
  sessionId: string | null;
  agentServer: string;
  isPrompting: boolean;
  isSending: boolean;
  pendingPermissionRequests: readonly unknown[];
}

export type DesktopChatConversationStatusGetter = (
  sessionId: string,
  agentServer: string,
) => ACPConversationLiveStatus;

export const emptyDesktopChatLiveStatus: ACPConversationLiveStatus = {
  working: false,
  waitingForUser: false,
  unread: false,
};

export function desktopChatLiveStatusForSession(
  session: DesktopChatStatusSession | null | undefined,
  getConversationStatus: DesktopChatConversationStatusGetter,
  row?: Pick<ACPConversationSummary, "sessionId" | "agentServer" | "liveStatus">,
): ACPConversationLiveStatus {
  if (!session && !row) return emptyDesktopChatLiveStatus;
  // An unselected restored tab may only have the helper's navigation row.
  // This also covers prompts started from a different device.
  const source = session?.sessionId ? session : row;
  const repository = source?.sessionId
    ? getConversationStatus(source.sessionId, source.agentServer)
    : emptyDesktopChatLiveStatus;
  return {
    working: !!(
      row?.liveStatus?.working ||
      repository.working ||
      session?.isPrompting ||
      session?.isSending
    ),
    waitingForUser: !!(
      row?.liveStatus?.waitingForUser ||
      repository.waitingForUser ||
      session?.pendingPermissionRequests.length
    ),
    unread: row?.liveStatus?.unread ?? repository.unread,
  };
}

export function desktopChatTabStatusKind(
  status: ACPConversationLiveStatus | null | undefined,
): DesktopChatTabStatusKind {
  const liveStatus = status ?? emptyDesktopChatLiveStatus;
  if (liveStatus.waitingForUser) return "waiting";
  if (liveStatus.working) return "working";
  if (liveStatus.unread) return "unread";
  return "default";
}
