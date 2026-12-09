<script lang="ts">
  import Icon from "@camber/components/icon";
  import { appState } from "../../hostAdapter";
  import { supportsNativeMenus } from "../chat/desktopContextMenu";
  import { presentNativeMenu, type MenuSpecItem } from "../ui/menuSpec";
  import { systemSymbolDataUri } from "../ui/systemSymbolDataUri";
  import HostAppIcon from "./HostAppIcon.svelte";
  import { HOST_ICONS, type HostIconId } from "./remoteHosts";

  interface Props {
    value: HostIconId;
    /** Tints the trigger's preview tile. */
    color: string;
    disabled?: boolean;
    /** Fires after the user picks an icon (not for programmatic changes). */
    onchange?: (value: HostIconId) => void;
  }

  let { value = $bindable(), color, disabled = false, onchange }: Props = $props();

  // macOS presents an OS-native menu (icons + checkmark); elsewhere a plain
  // <select> keeps the picker usable without a custom dropdown.
  const native = $derived(supportsNativeMenus($appState.environment));
  let triggerEl = $state<HTMLButtonElement>();
  let menuOpen = $state(false);

  const selected = $derived(HOST_ICONS.find((icon) => icon.id === value) ?? HOST_ICONS[0]);
  // Rows show the real SF Symbols (masked in the menu's glyph colour), with
  // the product icon for any symbol the OS cannot provide.
  async function menuItems(): Promise<MenuSpecItem[]> {
    const symbols = await Promise.all(HOST_ICONS.map((icon) => systemSymbolDataUri(icon.symbol)));
    return HOST_ICONS.map((icon, index) => {
      const uri = symbols[index];
      return {
        kind: "action",
        id: icon.id,
        label: icon.label,
        icon: uri ? { url: uri } : icon.id,
        checked: icon.id === value,
      };
    });
  }

  const triggerClass =
    "border-psx-border bg-psx-input-background text-psx-foreground-primary outline-hidden focus-visible:outline-psx-focus flex h-9 min-w-44 items-center gap-2 rounded-[6px] border pl-1.5 pr-2 text-left text-[13px]/[18px] focus-visible:outline-2 disabled:cursor-not-allowed disabled:opacity-60";

  async function openMenu() {
    if (!triggerEl || menuOpen || disabled) return;
    const rect = triggerEl.getBoundingClientRect();
    menuOpen = true;
    try {
      const id = await presentNativeMenu(await menuItems(), { x: rect.left, y: rect.bottom + 4 });
      const icon = HOST_ICONS.find((candidate) => candidate.id === id);
      if (icon && icon.id !== value) {
        value = icon.id;
        onchange?.(icon.id);
      }
    } finally {
      menuOpen = false;
    }
  }
</script>

{#if native}
  <button
    type="button"
    bind:this={triggerEl}
    class={triggerClass}
    aria-label="Host icon"
    aria-haspopup="menu"
    aria-expanded={menuOpen}
    {disabled}
    onclick={openMenu}
  >
    <HostAppIcon icon={selected.id} {color} size={24} />
    <span class="min-w-0 flex-1 truncate">{selected.label}</span>
    <Icon name="chevron" size={14} class="shrink-0 opacity-70" aria-hidden="true" />
  </button>
{:else}
  <label class={[triggerClass, "relative"]}>
    <HostAppIcon icon={selected.id} {color} size={24} />
    <span class="min-w-0 flex-1 truncate">{selected.label}</span>
    <Icon name="chevron" size={14} class="shrink-0 opacity-70" aria-hidden="true" />
    <select
      class="absolute inset-0 opacity-0"
      aria-label="Host icon"
      bind:value
      onchange={() => onchange?.(value)}
      {disabled}
    >
      {#each HOST_ICONS as icon (icon.id)}
        <option value={icon.id}>{icon.label}</option>
      {/each}
    </select>
  </label>
{/if}
