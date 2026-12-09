<script lang="ts" module>
  /** Mirrors `AppIconVariant` in src-tauri/src/app_icon.rs. */
  export type AppIconVariant = "default" | "plain";
</script>

<script lang="ts">
  import defaultURL from "./assets/app-icons/default.png?url";
  import plainURL from "./assets/app-icons/plain.png?url";

  interface Props {
    disabled?: boolean;
    value: AppIconVariant;
    onChange?: (value: AppIconVariant) => void;
  }

  const options = [
    { value: "default", label: "Default", icon: defaultURL },
    { value: "plain", label: "Alternate", icon: plainURL },
  ] as const;

  let { disabled = false, value, onChange }: Props = $props();
</script>

<div class="grid grid-cols-2 gap-1 self-start" role="radiogroup" aria-label="App icon">
  {#each options as option (option.value)}
    <label
      class={[
        "flex cursor-pointer flex-col items-center justify-center rounded-lg px-3 pb-2 pt-1 transition-colors",
        "hover:bg-psx-menu-hover-background has-[:checked]:bg-psx-highlight-background",
        "has-[:checked]:shadow-[inset_0_0_0_1px_var(--psx-highlight-border)]",
        "has-[:focus-visible]:outline-psx-focus has-[:focus-visible]:outline has-[:focus-visible]:outline-2 has-[:focus-visible]:outline-offset-2",
        disabled && "pointer-events-none opacity-60",
      ]}
    >
      <input
        class="sr-only"
        type="radio"
        name="appIconVariant"
        {disabled}
        value={option.value}
        checked={value === option.value}
        onchange={() => onChange?.(option.value)}
      />
      <img class="size-16" src={option.icon} alt="" />
      <span class="text-psx-foreground-primary text-xs">{option.label}</span>
    </label>
  {/each}
</div>
