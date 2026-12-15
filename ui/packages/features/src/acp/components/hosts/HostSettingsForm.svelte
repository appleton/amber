<script lang="ts">
  import Icon from "@camber/components/icon";
  import { untrack } from "svelte";
  import { primaryPillButtonClass } from "../settings/pillButtonStyles";
  import ConfirmationDialog from "../ui/ConfirmationDialog.svelte";
  import { projectsFolder, validFolder } from "./checkoutPath";
  import HostColorPicker from "./HostColorPicker.svelte";
  import HostIconPicker from "./HostIconPicker.svelte";
  import {
    hostConnectionLabel,
    hostSettings,
    type RemoteHost,
    type RemoteHostSettings,
  } from "./remoteHosts";

  interface Props {
    host: RemoteHost;
    /** Latest save failure for this host, if any. */
    error?: string;
    finishing: boolean;
    /** `debounce` while the name is mid-typing; picker changes save immediately. */
    onEdit: (settings: RemoteHostSettings, options: { debounce: boolean }) => void;
    onDelete: () => Promise<void>;
    onFinish: (settings: RemoteHostSettings, folder?: string) => void;
  }

  let { host, error = "", finishing, onEdit, onDelete, onFinish }: Props = $props();

  // Autosaves update the host prop. Cancel restores this dialog’s opening values.
  const original = untrack(() => hostSettings(host));
  let folder = $state(untrack(() => projectsFolder(host.id)));
  const invalidFolder = $derived(!!folder.trim() && !validFolder(folder.trim()));
  let draft = $state({ ...original });
  let deleteConfirmOpen = $state(false);
  const nameMissing = $derived(draft.name.trim().length === 0);

  const fieldId = $props.id();
  const labelClass = "text-psx-foreground-primary text-[13px]/[18px] font-medium";

  const linkClass =
    "outline-hidden focus-visible:outline-psx-focus inline-flex cursor-default items-center gap-1 rounded-sm py-1 text-xs underline-offset-2 hover:underline focus-visible:outline-2 disabled:opacity-50";

  function emit(debounce: boolean) {
    // Never persist an empty name; the previous one stays saved until it is fixed.
    if (nameMissing || finishing) return;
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
      disabled={finishing}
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
    <label for="{fieldId}-projects" class={labelClass}>Projects folder</label>
    <input
      id="{fieldId}-projects"
      class="border-psx-border bg-psx-input-background text-psx-foreground-primary outline-hidden focus:border-psx-focus w-full rounded-[6px] border px-3 py-2 text-[13px]/[19px]"
      disabled={finishing}
      aria-invalid={invalidFolder}
      bind:value={folder}
      placeholder="~/projects"
      spellcheck="false"
      autocomplete="off"
    />
    {#if invalidFolder}<p role="alert" class="text-psx-error-foreground text-xs">
        Enter an absolute path or a folder under ~/.
      </p>{/if}
  </div>
  <div class="flex flex-col gap-1.5">
    <span class={labelClass}>Icon</span>
    <div class="flex flex-wrap items-center gap-x-4 gap-y-3">
      <HostIconPicker
        bind:value={draft.icon}
        color={draft.color}
        disabled={finishing}
        onchange={() => emit(false)}
      />
      <HostColorPicker bind:value={draft.color} disabled={finishing} onchange={() => emit(false)} />
    </div>
  </div>

  {#if error}
    <p class="text-psx-error-foreground text-[12px]/[16px]" role="alert">{error}</p>
  {/if}

  <div class="flex items-center gap-4">
    <button
      type="button"
      class={[linkClass, "text-psx-error-foreground mr-auto"]}
      disabled={finishing}
      onclick={() => (deleteConfirmOpen = true)}
    >
      <Icon name="trash" size={12} />
      Delete Host…
    </button>
    <button
      type="button"
      class={[linkClass, "text-psx-foreground-primary"]}
      disabled={finishing}
      onclick={() => onFinish(original)}
    >
      Cancel
    </button>
    <button
      type="button"
      class={[primaryPillButtonClass, "cursor-default"]}
      disabled={nameMissing || invalidFolder || finishing}
      onclick={() => onFinish({ ...draft, name: draft.name.trim() }, folder)}
    >
      Done
    </button>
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
