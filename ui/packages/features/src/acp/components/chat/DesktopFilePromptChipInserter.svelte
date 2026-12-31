<script lang="ts">
  import { getChips, getPrompt } from "@camber/components/prompt";
  import { get } from "svelte/store";
  import { getContextRepoContext } from "../../../context";
  import { attachFilePathToContext } from "../../prompt/menus/files/fileContextAttachment";
  import {
    DESKTOP_FILE_PROMPT_CHIP_EVENT,
    type DesktopFilePromptChipEventDetail,
  } from "./desktopFilePromptChip";
  import { handleDesktopFilePromptChipEvent } from "./desktopFilePromptChipInserter";
  import { getHostScope } from "../../hostScope";

  const { appState, rpc, hostId } = getHostScope();

  interface Props {
    enabled?: boolean;
    dropTarget?: HTMLElement;
  }

  let { enabled = true, dropTarget }: Props = $props();

  const { editor } = getPrompt();
  const chips = getChips();
  const contextRepo = getContextRepoContext();

  $effect(() => {
    const target = dropTarget;
    const onInsertFileChip = (event: Event) => {
      const detail = (event as CustomEvent<DesktopFilePromptChipEventDetail>).detail;
      if ((detail?.hostId ?? "local") !== hostId) return;
      handleDesktopFilePromptChipEvent(event, {
        enabled:
          event.currentTarget === target ? target?.hasAttribute("data-attachment-prompt") : enabled,
        editor: get(editor),
        chips,
        onInsertFile: (path) =>
          attachFilePathToContext(path, {
            contextRepo,
            helperSupported: Boolean($appState.isHelperSupported),
            rpc,
          }),
        onRemoveFile: (path) => {
          contextRepo.removeFile(path);
        },
      });
    };

    window.addEventListener(DESKTOP_FILE_PROMPT_CHIP_EVENT, onInsertFileChip);
    target?.addEventListener(DESKTOP_FILE_PROMPT_CHIP_EVENT, onInsertFileChip);
    return () => {
      window.removeEventListener(DESKTOP_FILE_PROMPT_CHIP_EVENT, onInsertFileChip);
      target?.removeEventListener(DESKTOP_FILE_PROMPT_CHIP_EVENT, onInsertFileChip);
    };
  });
</script>
