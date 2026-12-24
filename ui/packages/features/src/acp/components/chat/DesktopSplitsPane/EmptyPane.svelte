<script module lang="ts">
  import type { IconName } from "@camber/components/icon";
  export interface DesktopNewTabAction {
    label: string;
    icon: IconName;
    disabled?: boolean;
    disabledReason?: string;
    onSelect: () => void;
  }
</script>

<script lang="ts">
  import Icon from "@camber/components/icon";
  let { actions }: { actions: DesktopNewTabAction[] } = $props();
</script>

<div class="desktop-empty-pane" aria-label="Open tab">
  <div class="desktop-empty-pane-content">
    <div class="desktop-empty-pane-title">Create new tab</div>
    <div class="desktop-empty-pane-actions">
      {#each actions as action (action.label)}
        <button
          type="button"
          class="desktop-empty-pane-button"
          data-tauri-drag-region="false"
          disabled={action.disabled}
          aria-disabled={action.disabled}
          title={action.disabled ? action.disabledReason : undefined}
          onclick={() => {
            if (action.disabled) return;
            action.onSelect();
          }}
        >
          <Icon name={action.icon} size={15} aria-hidden="true" />
          <span>{action.label}</span>
        </button>
      {/each}
    </div>
  </div>
</div>

<style lang="postcss">
  .desktop-empty-pane {
    --desktop-empty-pane-action-width: 210px;
    --desktop-empty-pane-action-rows: 5;
    --desktop-empty-pane-actions-width: min(100%, var(--desktop-empty-pane-action-width));

    box-sizing: border-box;
    container-type: size;
    display: flex;
    height: 100%;
    min-width: 0;
    min-height: 0;
    align-items: center;
    justify-content: center;
    overflow: hidden;
    padding: 16px;

    /* Negative margin to account for blank tabs above */
    margin-top: -17px;
  }

  .desktop-empty-pane-content {
    display: flex;
    width: var(--desktop-empty-pane-actions-width);
    max-width: 100%;
    max-height: 100%;
    min-width: 0;
    flex-direction: column;
    align-items: flex-start;
    justify-content: center;
    gap: 10px;
  }

  .desktop-empty-pane-title {
    width: 100%;
    color: var(--psx-foreground-secondary);
    font-size: 12px;
    font-weight: 600;
    line-height: 16px;
    text-align: left;
  }

  .desktop-empty-pane-actions {
    display: grid;
    width: 100%;
    max-width: 100%;
    min-width: 0;
    grid-auto-columns: minmax(0, min(var(--desktop-empty-pane-action-width), 100%));
    grid-auto-flow: column;
    grid-template-rows: repeat(var(--desktop-empty-pane-action-rows), 34px);
    gap: 8px 10px;
  }

  @container (max-height: 227px) and (min-width: 430px) {
    .desktop-empty-pane-content {
      --desktop-empty-pane-actions-width: min(
        100%,
        calc(var(--desktop-empty-pane-action-width) * 2 + 10px)
      );
    }

    .desktop-empty-pane-actions {
      --desktop-empty-pane-action-rows: 3;
    }
  }

  @container (max-height: 143px) and (min-width: 650px) {
    .desktop-empty-pane-content {
      --desktop-empty-pane-actions-width: min(
        100%,
        calc(var(--desktop-empty-pane-action-width) * 3 + 20px)
      );
    }

    .desktop-empty-pane-actions {
      --desktop-empty-pane-action-rows: 2;
    }
  }

  .desktop-empty-pane-button {
    display: inline-flex;
    box-sizing: border-box;
    height: 34px;
    width: 100%;
    max-width: 100%;
    min-width: 0;
    align-items: center;
    justify-content: flex-start;
    gap: 10px;
    border: 1px solid color-mix(in srgb, var(--psx-border) 78%, transparent);
    border-radius: 6px;
    padding: 0 14px;
    background: color-mix(in srgb, var(--psx-panel) 98%, var(--psx-foreground-primary));
    color: var(--psx-foreground-secondary);
    font-size: 12px;
    font-weight: 500;
    line-height: 1;
    cursor: pointer;
  }

  .desktop-empty-pane-button span {
    min-width: 0;
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }

  .desktop-empty-pane-button:hover:not(:disabled) {
    background: var(--psx-menu-hover-background);
    color: var(--psx-foreground-primary);
  }

  .desktop-empty-pane-button:focus-visible {
    outline: 2px solid var(--psx-focus);
    outline-offset: 2px;
  }

  .desktop-empty-pane-button:disabled {
    opacity: 0.45;
    cursor: default;
  }
</style>
