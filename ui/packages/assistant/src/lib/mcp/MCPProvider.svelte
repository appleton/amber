<script lang="ts">
  import { type Snippet } from "svelte";
  import {
    ACPMCPSettingsRepositoryWriter,
    setACPMCPSettingsContext,
    type ACPSessionRepository,
  } from "@camber/features/acp";

  interface Props {
    children: Snippet;
    acp?: ACPSessionRepository | null;
    activeConversationId?: string | null;
  }

  let { children, acp = null, activeConversationId = null }: Props = $props();

  if (acp) {
    const repo = new ACPMCPSettingsRepositoryWriter(acp, {
      getActiveSession: () => {
        const session = acp.getSessionByConversationId(activeConversationId);
        return session
          ? {
              agentServer: session.agentServer,
              sessionId: session.sessionId,
              conversationId:
                session.sessionId || session.persisted ? session.conversationId : undefined,
            }
          : null;
      },
    });
    setACPMCPSettingsContext(repo.publicAPI());
  }
</script>

{@render children()}
