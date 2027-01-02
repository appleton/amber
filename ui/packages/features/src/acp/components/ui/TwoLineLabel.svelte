<script lang="ts" module>
  export type LabelIconStyle = "inline" | "app" | "indented";
</script>

<script lang="ts">
  import type { Snippet } from "svelte";

  let {
    iconStyle = "inline",
    icon,
    primary,
    secondary,
  }: {
    iconStyle?: LabelIconStyle;
    icon: Snippet<[number]>;
    primary: Snippet;
    secondary: Snippet;
  } = $props();
</script>

<span class="grid min-w-0 flex-1 grid-cols-[auto_minmax(0,1fr)] items-center gap-x-2">
  {#if iconStyle === "app"}
    <span class="app-icon row-span-2 self-start" aria-hidden="true">
      {@render icon(22)}
    </span>
  {:else}
    <span class="flex size-4 items-center justify-center" aria-hidden="true">
      {@render icon(16)}
    </span>
  {/if}
  <span class="min-w-0 leading-[18px]">{@render primary()}</span>
  <span class={["min-w-0 text-[12px]/4", iconStyle === "inline" ? "col-span-full" : "col-start-2"]}>
    {@render secondary()}
  </span>
</span>

<style>
  .app-icon {
    display: grid;
    place-items: center;
    width: 34px;
    height: 34px;
    border-radius: 9px;
    color: var(--psx-foreground-secondary);
    background: linear-gradient(to bottom, rgb(255 255 255 / 0.08), transparent), var(--psx-panel);
    box-shadow:
      inset 0 0 0 1px color-mix(in srgb, currentColor 24%, transparent),
      0 1px 2px rgb(0 0 0 / 0.06);
  }
</style>
