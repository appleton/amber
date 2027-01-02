<script lang="ts">
  import PaneProvider from "../PaneProvider.svelte";
  import { setElicitationContext, type ElicitationRepository } from "../../../../elicitation";
  import { setNotificationContext } from "../../../features/NotificationRepository.svelte";
  import { setACPConversationStatusContext } from "../../../features/ConversationStatusRepository.svelte";
  import ElicitationPrompt from "./ElicitationPrompt.svelte";

  import type { ComponentProps } from "svelte";

  interface Props {
    questions?: ComponentProps<typeof ElicitationPrompt>["questions"];
    onReady: (repo: ElicitationRepository) => void;
    /**
     * Unmount the prompt while leaving this harness — and so the repository —
     * in place. That is what a conversation switch does to it: the pane is
     * rebuilt, the app-level repository is not.
     */
    mounted?: boolean;
    shortcutsActive?: boolean;
  }

  const { questions, onReady, mounted = true, shortcutsActive = true }: Props = $props();

  const notificationRepo = setNotificationContext(
    () => {},
    (agentServer: string) => agentServer,
    () => false,
    () => true,
  );
  setACPConversationStatusContext(notificationRepo.publicAPI());
  const repo = setElicitationContext();
  onReady(repo);
</script>

{#if mounted}
  <PaneProvider isSurfaceVisible isActiveConversation isSelected isFocused={shortcutsActive}>
    <div data-acp-composer>
      <ElicitationPrompt {questions} />
      {#if questions}
        <div data-has-prompt-content="true">
          <div data-editor contenteditable="true">Draft</div>
        </div>
      {/if}
    </div>
  </PaneProvider>
{/if}
