import type { ACPConversationRepositoryWriter } from "./ConversationRepository.svelte";
import type { ACPProjectRepositoryWriter } from "./ProjectRepository.svelte";

export async function refreshACPNavState(
  projects: Pick<ACPProjectRepositoryWriter, "applyNavState" | "readNavState" | "refresh">,
  conversations: Pick<ACPConversationRepositoryWriter, "applyNavState" | "refresh">,
): Promise<void> {
  try {
    const state = await projects.readNavState();
    projects.applyNavState(state);
    conversations.applyNavState(state);
  } catch {
    await Promise.allSettled([
      projects.refresh({ showLoading: false }),
      conversations.refresh({ showLoading: false }),
    ]);
  }
}
