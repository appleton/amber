<script lang="ts">
  import Icon from "@camber/components/icon";
  import { HOST_COLORS } from "./remoteHosts";

  interface Props {
    value: string;
    disabled?: boolean;
    /** Fires after the user picks a different colour. */
    onchange?: (value: string) => void;
  }

  let { value = $bindable(), disabled = false, onchange }: Props = $props();

  function pick(color: string) {
    if (color === value) return;
    value = color;
    onchange?.(color);
  }
</script>

<div class="flex flex-wrap items-center gap-1.5" role="radiogroup" aria-label="Host colour">
  {#each HOST_COLORS as color (color.value)}
    {@const checked = color.value === value}
    <button
      type="button"
      role="radio"
      aria-checked={checked}
      aria-label={color.label}
      title={color.label}
      class={[
        "outline-hidden focus-visible:outline-psx-focus flex size-[22px] cursor-default items-center justify-center rounded-full text-white transition-transform duration-150 focus-visible:outline-2 focus-visible:outline-offset-2 active:scale-95 disabled:cursor-not-allowed disabled:opacity-50",
        checked &&
          "ring-psx-foreground-primary/45 ring-2 ring-offset-2 ring-offset-[var(--psx-editor-background)]",
      ]}
      style:background-color={color.value}
      style:box-shadow="inset 0 0 0 0.5px rgb(0 0 0 / 0.18)"
      {disabled}
      onclick={() => pick(color.value)}
    >
      {#if checked}<Icon name="checkmark" size={12} aria-hidden="true" />{/if}
    </button>
  {/each}
</div>
