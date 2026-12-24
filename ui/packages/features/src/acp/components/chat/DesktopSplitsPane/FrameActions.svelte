<script lang="ts">
  import Icon from "@camber/components/icon";
  import { shortcutHint, type CommandId } from "../../../../keybindings";
  import DesktopGithubControl from "../DesktopGithubControl.svelte";
  import DesktopOpenTargetControl from "../DesktopOpenTargetControl.svelte";
  import type { DesktopAuxiliarySurface } from "./desktopSurfaceFocusHistory";
  let {
    terminalWorktreePath,
    desktopOpenTargetKind,
    bottomVisible,
    rightVisible,
    captureFocusBeforeDesktopSurfaceToggle,
    toggleRightSidebar,
    toggleBottomPanel,
  }: {
    terminalWorktreePath: string;
    desktopOpenTargetKind: "workspace" | "project";
    bottomVisible: boolean;
    rightVisible: boolean;
    captureFocusBeforeDesktopSurfaceToggle: (surface: DesktopAuxiliarySurface) => void;
    toggleRightSidebar: () => void;
    toggleBottomPanel: () => void;
  } = $props();
  const desktopFrameActionButtonClass =
    "outline-hidden focus-visible:outline-psx-focus text-psx-icon hover:bg-psx-menu-hover-background flex h-[22px] w-[22px] shrink-0 items-center justify-center rounded-[6px] focus-visible:outline-2";

  function shortcutTitle(label: string, command: CommandId): string {
    const hint = shortcutHint(command);
    return hint ? `${label} ${hint}` : label;
  }
  const rightLabel = $derived(rightVisible ? "Hide secondary sidebar" : "Show secondary sidebar");
  const bottomLabel = $derived(bottomVisible ? "Hide panel" : "Show panel");
</script>

<div class="desktop-frame-actions" data-tauri-drag-region="false">
  <!-- Unlike AcpConversationHeader, the tab strip is never painted with the
       desktop instance color, so the controls keep their themed tone (the
       white-on-color treatment would be invisible on the light theme). -->
  <DesktopGithubControl compact targetPath={terminalWorktreePath} />
  <DesktopOpenTargetControl
    compact
    targetKind={desktopOpenTargetKind}
    targetPath={terminalWorktreePath}
  />
  <button
    type="button"
    aria-label={bottomLabel}
    title={shortcutTitle(bottomLabel, "toggleBottomPanel")}
    class={desktopFrameActionButtonClass}
    data-tauri-drag-region="false"
    onpointerdown={() => captureFocusBeforeDesktopSurfaceToggle("bottomPanel")}
    onclick={toggleBottomPanel}
  >
    <Icon
      name={bottomVisible ? "panel-bottom-open" : "panel-bottom-closed"}
      size={16}
      aria-hidden="true"
    />
  </button>
  <button
    type="button"
    aria-label={rightLabel}
    title={shortcutTitle(rightLabel, "toggleRightPanel")}
    class={desktopFrameActionButtonClass}
    data-tauri-drag-region="false"
    onpointerdown={() => captureFocusBeforeDesktopSurfaceToggle("rightSidebar")}
    onclick={toggleRightSidebar}
  >
    <Icon
      name={rightVisible ? "sidebar-right-open" : "sidebar-right-closed"}
      size={16}
      aria-hidden="true"
    />
  </button>
</div>

<style lang="postcss">
  .desktop-frame-actions {
    position: absolute;
    top: calc(var(--desktop-splits-shadow-gutter) + 6px);
    right: calc(var(--desktop-splits-shadow-gutter) + 8px);
    z-index: 60;
    display: flex;
    align-items: center;
    gap: 4px;
    pointer-events: none;
  }

  .desktop-frame-actions :global(button) {
    pointer-events: auto;
    /* Match the left sidebar toggle: native arrow cursor, not a pointer. */
    cursor: default;
  }
</style>
