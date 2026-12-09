<script lang="ts">
  import { Button } from "@camber/components/button";
  import Icon from "@camber/components/icon";
  import { untrack } from "svelte";
  import ConfirmationDialog from "../ui/ConfirmationDialog.svelte";
  import HostColorPicker from "./HostColorPicker.svelte";
  import HostIconPicker from "./HostIconPicker.svelte";
  import {
    hostConnectionLabel,
    hostSettings,
    type RemoteHost,
    type RemoteHostSettings,
  } from "./remoteHosts";

  // The body behind a host panel's "Show settings" disclosure. Edits save
  // automatically: HostsView persists each change (debouncing the name while
  // typing) and implements "Revert Changes" by remounting this form so the
  // fields pick the reverted values back up.
  interface Props {
    host: RemoteHost;
    /** Latest save failure for this host, if any. */
    error?: string;
    /** The host differs from how it was when the Hosts panel opened. */
    changed?: boolean;
    /** `debounce` while the name is mid-typing; picker changes save immediately. */
    onEdit: (settings: RemoteHostSettings, options: { debounce: boolean }) => void;
    onDelete: () => Promise<void>;
    onRevert: () => void;
  }

  let { host, error = "", changed = false, onEdit, onDelete, onRevert }: Props = $props();

  // Seeded once; the form is the source of truth for its own fields while open.
  let draft = $state<RemoteHostSettings>(untrack(() => hostSettings(host)));
  let deleteConfirmOpen = $state(false);
  const nameMissing = $derived(draft.name.trim().length === 0);

  const fieldId = $props.id();
  const labelClass = "text-psx-foreground-primary text-[13px]/[18px] font-medium";

  function emit(debounce: boolean) {
    // Never persist an empty name; the previous one stays saved until it is fixed.
    if (nameMissing) return;
    onEdit({ ...draft, name: draft.name.trim() }, { debounce });
  }
</script>

<div
  class="flex min-w-0 flex-col gap-4 px-3 py-3"
  role="group"
  aria-label="Settings for {host.name}"
>
  <div class="flex flex-col gap-1.5">
    <label for="{fieldId}-name" class={labelClass}>Name</label>
    <input
      id="{fieldId}-name"
      class="border-psx-border bg-psx-input-background text-psx-foreground-primary outline-hidden focus:border-psx-focus w-full max-w-3xl rounded-[6px] border px-3 py-2 text-[13px]/[19px]"
      aria-invalid={nameMissing}
      bind:value={draft.name}
      oninput={() => emit(true)}
      onblur={() => emit(false)}
      maxlength="128"
      spellcheck="false"
      autocorrect="off"
      autocapitalize="off"
      autocomplete="off"
    />
    {#if nameMissing}
      <p class="text-psx-foreground-secondary text-[12px]/[16px]">Enter a name to save it.</p>
    {/if}
  </div>

  <div class="flex flex-col gap-1.5">
    <span class={labelClass}>Icon</span>
    <div class="flex flex-wrap items-center gap-x-4 gap-y-3">
      <HostIconPicker bind:value={draft.icon} color={draft.color} onchange={() => emit(false)} />
      <HostColorPicker bind:value={draft.color} onchange={() => emit(false)} />
    </div>
  </div>

  {#if error}
    <p class="text-psx-error-foreground text-[12px]/[16px]" role="alert">{error}</p>
  {/if}

  <div class="flex items-center gap-5">
    <Button
      type="button"
      prominence="increased"
      size="sm"
      class="ui-increased:bg-psx-error-background ui-increased:hover:bg-psx-error-background/80 ui-increased:text-psx-error-foreground"
      onclick={() => (deleteConfirmOpen = true)}
    >
      <Icon name="trash" size={12} />
      Delete Host…
    </Button>
    {#if changed}
      <Button
        type="button"
        appearance="ghost"
        size="sm"
        aria-label="Revert changes to {host.name}"
        onclick={onRevert}
      >
        Revert Changes
      </Button>
    {/if}
  </div>
</div>

{#if deleteConfirmOpen}
  <ConfirmationDialog
    destructive
    title="Delete host?"
    description={`Delete ${host.name} from Amber. You will need a new one-time code to add it again.`}
    detail={hostConnectionLabel(host)}
    confirmLabel="Delete Host"
    onCancel={() => (deleteConfirmOpen = false)}
    onConfirm={async () => {
      await onDelete();
      deleteConfirmOpen = false;
    }}
  />
{/if}
