<script lang="ts">
  import { untrack } from "svelte";
  import { createDropdownMenu, melt } from "@melt-ui/svelte";
  import Icon, { type IconName } from "@camber/components/icon";
  import { appState } from "../../hostAdapter";
  import { supportsNativeMenus } from "../chat/desktopContextMenu";
  import "../chat/desktopEmptyStateControl.css";
  import { presentNativeMenu, type MenuSpecItem } from "../ui/menuSpec";
  import { systemSymbolDataUri } from "../ui/systemSymbolDataUri";
  import HostAppIcon from "./HostAppIcon.svelte";
  import {
    hostStatusLabel,
    LOCAL_WORKSPACE_HOST,
    type RemoteWorkspaceCatalog,
  } from "./federatedProjects";
  import {
    HOST_DEFAULT_COLOR,
    HOST_DEFAULT_ICON,
    hostIconSymbol,
    hostSettings,
    type HostIconId,
  } from "./remoteHosts";

  interface Props {
    catalogs: readonly RemoteWorkspaceCatalog[];
    value: string;
    label: string;
    missingLabel?: string;
    compact?: boolean;
    /** Run an action even when the user picks the default host. */
    actionButton?: { icon: IconName; class: string; title: string };
    disabled?: boolean;
    onAddHost: () => void;
    onchange: (id: string) => void;
  }
  interface Choice {
    id: string;
    label: string;
    icon: HostIconId;
    color: string;
    unavailable?: boolean;
  }

  let {
    catalogs,
    value,
    label,
    missingLabel = "Unavailable host",
    compact = false,
    actionButton,
    disabled = false,
    onAddHost,
    onchange,
  }: Props = $props();
  const choices = $derived.by(() => {
    const items: Choice[] = [
      { id: LOCAL_WORKSPACE_HOST, label: "This Mac", icon: "laptop", color: HOST_DEFAULT_COLOR },
    ];
    for (const catalog of catalogs) {
      const { icon, color } = hostSettings(catalog.host);
      const status = hostStatusLabel(catalog);
      items.push({
        id: catalog.host.id,
        label: catalog.online
          ? catalog.host.name
          : `${catalog.host.name} (${status.toLowerCase()})`,
        icon,
        color,
        unavailable: !catalog.online,
      });
    }
    if (!items.some((item) => item.id === value)) {
      items.push({
        id: value,
        label: missingLabel,
        icon: HOST_DEFAULT_ICON,
        color: HOST_DEFAULT_COLOR,
        unavailable: true,
      });
    }
    return items;
  });
  const selected = $derived(choices.find((item) => item.id === value)!);
  $effect.pre(() => {
    const current = catalogs.find(({ host }) => host.id === value);
    if (
      !disabled &&
      current &&
      !current.online &&
      current.status !== "checking" &&
      current.status !== "authorizing"
    ) {
      untrack(() => onchange(LOCAL_WORKSPACE_HOST));
    }
  });
  const native = $derived(supportsNativeMenus($appState.environment));
  const {
    elements: { trigger, menu, item },
    states: { open },
  } = createDropdownMenu({
    // Center the first row over the 24px sidebar button (12px + 4px padding + 16px).
    positioning: untrack(() => actionButton)
      ? { placement: "bottom", gutter: -32, flip: false, fitViewport: true }
      : { placement: "bottom-start" },
    forceVisible: true,
  });
  let nativeOpen = $state(false);

  const ADD_HOST = "action:add-host";

  function choose(id: string) {
    $open = false;
    if (disabled) return;
    if (id === ADD_HOST) onAddHost();
    else if (
      (actionButton || id !== value) &&
      choices.some((choice) => choice.id === id && !choice.unavailable)
    )
      onchange(id);
  }

  async function openNative(event: MouseEvent) {
    if (nativeOpen || disabled) return;
    const button = event.currentTarget as HTMLButtonElement;
    const rect = button.getBoundingClientRect();
    // Leave the pointer inside the first native row (28pt plus menu insets).
    const anchor = actionButton
      ? {
          x: (event.detail ? event.clientX : rect.left + rect.width / 2) - 24,
          y: (event.detail ? event.clientY : rect.top + rect.height / 2) - 20,
        }
      : { x: rect.left, y: rect.bottom + 4 };
    nativeOpen = true;
    try {
      const rows = await Promise.all(
        choices.map(
          async (choice): Promise<MenuSpecItem> => ({
            kind: "action",
            id: choice.id,
            label: choice.label,
            checked: choice.id === value,
            enabled: !choice.unavailable,
            icon: {
              tile: choice.icon,
              background: choice.color,
              symbolUrl: await systemSymbolDataUri(hostIconSymbol(choice.icon)),
            },
          }),
        ),
      );
      rows.push(
        { kind: "separator" },
        { kind: "action", id: ADD_HOST, label: "Add host…", icon: "plus" },
      );
      const id = await presentNativeMenu(rows, anchor, { highlightStyle: "themed" });
      if (button.isConnected && id !== undefined) choose(id);
    } finally {
      nativeOpen = false;
    }
  }

  const triggerLabel = $derived(actionButton ? label : `${label}: ${selected.label}`);
  const triggerClass = $derived(
    actionButton?.class ?? [
      compact
        ? "bg-psx-button-secondary-background text-psx-foreground-primary flex max-w-44 items-center gap-1.5 rounded-md px-2 py-1 text-xs"
        : "desktop-empty-state-control",
      "min-w-0 cursor-default focus-visible:outline-2 focus-visible:outline-psx-focus",
    ],
  );
</script>

{#snippet triggerContent()}
  {#if actionButton}
    <Icon name={actionButton.icon} size={14} aria-hidden="true" />
  {:else}
    <HostAppIcon icon={selected.icon} color={selected.color} size={compact ? 14 : 16} />
    <span class="truncate" class:self-baseline={!compact}>{selected.label}</span>
    <Icon name="chevron" size={12} class="shrink-0 opacity-60" aria-hidden="true" />
  {/if}
{/snippet}

<div
  class={actionButton
    ? "contents"
    : compact
      ? "min-w-0"
      : "desktop-empty-state-control-wrap min-w-0 max-w-[200px]"}
  data-tauri-drag-region="false"
>
  {#if native}
    <button
      type="button"
      class={triggerClass}
      aria-label={triggerLabel}
      title={actionButton?.title}
      aria-haspopup="menu"
      aria-expanded={nativeOpen}
      data-tauri-drag-region="false"
      {disabled}
      onclick={openNative}
    >
      {@render triggerContent()}
    </button>
  {:else}
    <button
      type="button"
      use:melt={$trigger}
      class={triggerClass}
      aria-label={triggerLabel}
      title={actionButton?.title}
      data-tauri-drag-region="false"
      {disabled}
    >
      {@render triggerContent()}
    </button>
    {#if $open}
      <div
        use:melt={$menu}
        class="menu-surface z-50 max-h-72 max-w-[calc(100vw-2rem)] overflow-y-auto p-1"
      >
        {#each choices as choice (choice.id)}
          <button
            type="button"
            use:melt={$item}
            disabled={choice.unavailable}
            data-disabled={choice.unavailable ? "" : undefined}
            class="text-psx-foreground-primary data-[highlighted]:bg-psx-menu-hover-background flex w-full cursor-default items-center gap-2 rounded-md px-2 py-1.5 text-left text-sm disabled:opacity-50"
            onclick={() => choose(choice.id)}
          >
            <HostAppIcon icon={choice.icon} color={choice.color} size={16} />
            <span class="min-w-0 flex-1 truncate">{choice.label}</span>
            {#if choice.id === value}<Icon name="checkmark" size={12} aria-hidden="true" />{/if}
          </button>
        {/each}
        <div class="menu-separator"></div>
        <button
          type="button"
          use:melt={$item}
          class="text-psx-foreground-primary data-[highlighted]:bg-psx-menu-hover-background flex w-full cursor-default items-center gap-2 rounded-md px-2 py-1.5 text-left text-sm"
          onclick={() => choose(ADD_HOST)}
        >
          <Icon name="plus" size={16} aria-hidden="true" />
          Add host…
        </button>
      </div>
    {/if}
  {/if}
</div>
