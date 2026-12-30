<script lang="ts">
  import type { ACPConversationSummary } from "../../navTypes";
  import { getAcpSidebarController } from "./SidebarController.svelte";
  import ConversationStatus from "./ConversationStatus.svelte";
  import { remoteRowState } from "./remoteConversations";

  let { sessions, remote }: { sessions: ACPConversationSummary[]; remote: boolean } = $props();
  const sidebar = getAcpSidebarController();
  const status = $derived.by(() => {
    const result = { waitingForUser: false, working: false, unread: false };
    for (const session of sessions) {
      const row = remote ? remoteRowState(session) : sidebar.rowState(session);
      result.waitingForUser ||= row.waitingForUser;
      result.working ||= row.working;
      result.unread ||= row.unread;
      if (result.waitingForUser) break;
    }
    return result;
  });
</script>

<ConversationStatus {...status} workingLabel="Workspace responding" />
