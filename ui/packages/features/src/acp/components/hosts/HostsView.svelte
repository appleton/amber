<script lang="ts">
  import Icon from "@camber/components/icon";
  import { Spinner } from "@camber/components/spinner";
  import { onDestroy, onMount } from "svelte";
  import { extractErrorMessage } from "../../errors";
  import DesktopSettingsPanelFrame from "../settings/DesktopSettingsPanelFrame.svelte";
  import SettingsSection from "../settings/SettingsSection.svelte";
  import { catalogCardClass } from "../settings/catalogCardStyles";
  import { secondaryPillButtonClass, successPillButtonClass } from "../settings/pillButtonStyles";
  import ConfirmationDialog from "../ui/ConfirmationDialog.svelte";
  import HostAppIcon from "./HostAppIcon.svelte";
  import HostDialog from "./HostDialog.svelte";
  import HostSettingsForm from "./HostSettingsForm.svelte";
  import HostSetupWizard from "./HostSetupWizard.svelte";
  import {
    HOST_DEFAULT_COLOR,
    HOST_DEFAULT_ICON,
    hostConnectionLabel,
    type HostIconId,
    hostSettings,
    type RemoteHost,
    type RemoteHostSettings,
    type RemoteHostsApi,
  } from "./remoteHosts";

  // Hosts is a standalone desktop destination laid out like Connectors: one
  // full-height panel listing one host per row, each with Edit (its settings
  // in a dialog) and Connect (a window on it), then a row that sets up a new
  // host over SSH. File > Open Remote Server… opens this page.
  interface Props {
    api: RemoteHostsApi;
    onProfilesChange?: (forgottenId?: string) => void;
    // Drives the panel frame's traffic-light spacer while the sidebar is collapsed.
    sidebarCollapsed?: boolean;
  }

  let { api, onProfilesChange, sidebarCollapsed = false }: Props = $props();

  // Name edits save once typing pauses; picker changes save immediately.
  const NAME_SAVE_DELAY_MS = 500;

  let hosts = $state<RemoteHost[]>([]);
  // Each host's settings as they were when this page opened (or when the host
  // was added). "Revert Changes" restores them.
  const baselines = new Map<string, RemoteHostSettings>();
  let saveErrors = $state<Record<string, string>>({});
  // Bumped on revert to remount that host's form with the restored values.
  let formRevisions = $state<Record<string, number>>({});
  const pendingSaves = new Map<
    string,
    { timer: ReturnType<typeof setTimeout>; settings: RemoteHostSettings }
  >();
  // One queue per host so saves land in the order they were made.
  const saveQueues = new Map<string, Promise<void>>();
  let loaded = $state(false);
  let loadError = $state("");
  // The host whose settings dialog is open, if any.
  let editingHostId = $state<string>();
  const editingHost = $derived(hosts.find((host) => host.id === editingHostId));

  let adding = $state(false);
  // The host whose window is being opened from its Connect button, and the
  // last failure to open one.
  let connectingHostId = $state<string>();
  let connectError = $state<{ id: string; message: string }>();
  let setupWizard = $state<HostSetupWizard>();
  // The new host's look, chosen in the wizard and previewed in the dialog header.
  let addingIcon = $state<HostIconId>(HOST_DEFAULT_ICON);
  let addingColor = $state(HOST_DEFAULT_COLOR);
  // The SSH target whose running setup the user is being asked to stop.
  let confirmStopTarget = $state<string>();

  // Grid cards share the Connectors catalog's blue hover.
  const rowLayoutClass =
    "flex min-h-[58px] w-full min-w-0 items-center gap-3 rounded-xl px-3 py-2.5";
  // Host rows are static; only the add row is a button, with the Connectors
  // catalog's blue hover.
  const hostRowClass = `${rowLayoutClass} border-psx-border border`;
  const addRowClass = `${catalogCardClass} ${rowLayoutClass} outline-hidden focus-visible:outline-psx-focus text-left focus-visible:outline-2`;

  async function reload() {
    try {
      const listed = await api.list();
      for (const host of listed) {
        if (!baselines.has(host.id)) baselines.set(host.id, hostSettings(host));
      }
      hosts = listed;
      loadError = "";
    } catch (cause) {
      loadError = extractErrorMessage(cause, "Could not load remote hosts.");
    } finally {
      loaded = true;
    }
  }

  function sameSettings(a: RemoteHostSettings, b: RemoteHostSettings) {
    return a.name === b.name && a.icon === b.icon && a.color === b.color;
  }

  function hasChanges(host: RemoteHost) {
    const baseline = baselines.get(host.id);
    return baseline !== undefined && !sameSettings(hostSettings(host), baseline);
  }

  // Applies an edit to the panel right away, then persists it.
  function editHost(id: string, settings: RemoteHostSettings, { debounce = false } = {}) {
    hosts = hosts.map((host) => (host.id === id ? { ...host, ...settings } : host));
    cancelPendingSave(id);
    if (!debounce) {
      void persist(id, settings);
      return;
    }
    const timer = setTimeout(() => {
      pendingSaves.delete(id);
      void persist(id, settings);
    }, NAME_SAVE_DELAY_MS);
    pendingSaves.set(id, { timer, settings });
  }

  function cancelPendingSave(id: string) {
    const pending = pendingSaves.get(id);
    if (!pending) return;
    clearTimeout(pending.timer);
    pendingSaves.delete(id);
  }

  function persist(id: string, settings: RemoteHostSettings): Promise<void> {
    const queued = (saveQueues.get(id) ?? Promise.resolve()).then(async () => {
      try {
        await api.update(id, settings);
        onProfilesChange?.();
        if (saveErrors[id]) {
          const rest = { ...saveErrors };
          delete rest[id];
          saveErrors = rest;
        }
      } catch (cause) {
        saveErrors = {
          ...saveErrors,
          [id]: extractErrorMessage(cause, "Could not save the host."),
        };
      }
    });
    saveQueues.set(id, queued);
    return queued;
  }

  function revertHost(id: string) {
    const baseline = baselines.get(id);
    if (!baseline) return;
    editHost(id, baseline);
    formRevisions = { ...formRevisions, [id]: (formRevisions[id] ?? 0) + 1 };
  }

  async function deleteHost(id: string) {
    cancelPendingSave(id);
    await saveQueues.get(id);
    await api.forget(id);
    onProfilesChange?.(id);
    hosts = hosts.filter((host) => host.id !== id);
    if (editingHostId === id) editingHostId = undefined;
    baselines.delete(id);
  }

  async function connect(host: RemoteHost) {
    if (connectingHostId) return;
    connectingHostId = host.id;
    connectError = undefined;
    try {
      await api.open(host.id);
    } catch (cause) {
      connectError = {
        id: host.id,
        message: extractErrorMessage(cause, `Could not connect to ${host.name}.`),
      };
    } finally {
      connectingHostId = undefined;
    }
  }

  function openAdding() {
    addingIcon = HOST_DEFAULT_ICON;
    addingColor = HOST_DEFAULT_COLOR;
    adding = true;
  }

  // Closing the add dialog mid-setup cancels the run on the server, so ask first.
  function requestCloseAdding() {
    const running = setupWizard?.runningTarget();
    if (running) confirmStopTarget = running;
    else closeAdding();
  }

  function closeAdding() {
    confirmStopTarget = undefined;
    setupWizard?.stop();
    adding = false;
  }

  onMount(() => {
    void reload();
  });

  // Leaving the page mid-typing still saves the name.
  onDestroy(() => {
    for (const [id, pending] of pendingSaves) {
      clearTimeout(pending.timer);
      void persist(id, pending.settings);
    }
    pendingSaves.clear();
  });
</script>

<DesktopSettingsPanelFrame title="Hosts" rootLabel="Hosts" breadcrumbs={[]} {sidebarCollapsed}>
  <div class="settings-section-stack hosts-panel-stack">
    <SettingsSection
      class="hosts-panel"
      title="Hosts"
      subtitle="Remote machines running Amber that you can open."
    >
      <div class="hosts-panel-scroller flex flex-col gap-3 px-5 py-4" aria-busy={!loaded}>
        {#if !loaded}
          <p class="text-psx-foreground-secondary flex items-center gap-2 px-3 text-[13px]/[18px]">
            <Spinner size={12} /> Loading hosts…
          </p>
        {:else if loadError}
          <p class="text-psx-error-foreground px-3 text-[13px]/[18px]" role="alert">
            {loadError}
          </p>
        {:else if hosts.length === 0}
          <p class="text-psx-foreground-secondary px-3 text-[13px]/[18px]">No remote hosts yet.</p>
        {/if}

        <ul class="hosts-list" aria-label="Remote hosts">
          {#each hosts as host (host.id)}
            {@const failed = connectError?.id === host.id ? connectError.message : undefined}
            <li class={hostRowClass}>
              <HostAppIcon
                icon={hostSettings(host).icon}
                color={hostSettings(host).color}
                size={32}
              />
              <span class="flex min-w-0 flex-1 flex-col">
                <span class="text-psx-foreground-primary truncate text-[13px]/[18px] font-medium">
                  {host.name}
                </span>
                {#if failed}
                  <span
                    class="text-psx-error-foreground mt-0.5 truncate text-[12px]/[16px]"
                    title={failed}>{failed}</span
                  >
                {:else}
                  <span
                    class="text-psx-foreground-secondary mt-0.5 truncate font-mono text-[12px]/[16px]"
                  >
                    {hostConnectionLabel(host)}
                  </span>
                {/if}
              </span>
              <button
                type="button"
                class={secondaryPillButtonClass}
                aria-label="Edit {host.name}"
                aria-haspopup="dialog"
                onclick={() => (editingHostId = host.id)}
              >
                Edit
              </button>
              <button
                type="button"
                class={successPillButtonClass}
                aria-label="Connect to {host.name}"
                disabled={connectingHostId !== undefined}
                onclick={() => void connect(host)}
              >
                {connectingHostId === host.id ? "Connecting…" : "Connect"}
              </button>
            </li>
          {/each}
          <li class="flex min-w-0">
            <button type="button" class={addRowClass} aria-haspopup="dialog" onclick={openAdding}>
              <span
                class="border-psx-border text-psx-foreground-secondary flex size-8 shrink-0 items-center justify-center rounded-lg border bg-white dark:bg-white/10"
                aria-hidden="true"
              >
                <Icon name="plus" size={16} />
              </span>
              <span class="text-psx-foreground-primary min-w-0 flex-1 truncate text-[13px]/[18px]">
                Add Remote Host…
              </span>
            </button>
          </li>
        </ul>
      </div>
    </SettingsSection>
  </div>
</DesktopSettingsPanelFrame>

{#if editingHost}
  {@const host = editingHost}
  <HostDialog title={host.name} onClose={() => (editingHostId = undefined)}>
    {#key formRevisions[host.id] ?? 0}
      <HostSettingsForm
        {host}
        error={saveErrors[host.id]}
        changed={hasChanges(host)}
        onRevert={() => revertHost(host.id)}
        onEdit={(settings, { debounce }) => editHost(host.id, settings, { debounce })}
        onDelete={() => deleteHost(host.id)}
      />
    {/key}
  </HostDialog>
{/if}

{#if adding}
  <HostDialog title="Add Remote Host" dismissOnBackdrop={false} onClose={requestCloseAdding}>
    {#snippet icon()}
      <HostAppIcon icon={addingIcon} color={addingColor} size={22} />
    {/snippet}
    <HostSetupWizard
      bind:this={setupWizard}
      bind:icon={addingIcon}
      bind:color={addingColor}
      onCustomise={(id, settings) => api.update(id, settings)}
      setup={api.setup}
      onClose={requestCloseAdding}
      onReady={() => {
        void reload();
        onProfilesChange?.();
      }}
      onOpen={(host) => api.open(host.id)}
    />
  </HostDialog>
  {#if confirmStopTarget}
    <ConfirmationDialog
      destructive
      title="Stop setting up this host?"
      description="Setup is still running. Steps already finished on the server are kept, so you can set it up again later."
      detail={confirmStopTarget}
      confirmLabel="Stop Setup"
      onCancel={() => (confirmStopTarget = undefined)}
      onConfirm={closeAdding}
    />
  {/if}
{/if}

<style lang="postcss">
  /* Fill the pane like Connectors: the section stretches to the bottom and its
     list scrolls inside it, rather than the section hugging its content. */
  .hosts-panel-stack {
    height: 100%;
    min-height: 0;
    padding-bottom: 0;
  }

  :global(.desktop-settings-pane:has(.hosts-panel-stack)) {
    overflow: visible;
    -webkit-mask-image: none;
    mask-image: none;
  }

  :global(.hosts-panel) {
    display: flex;
    min-height: 0;
    flex: 1 1 0;
    flex-direction: column;
  }

  :global(.hosts-panel > .settings-section-header) {
    flex: 0 0 auto;
  }

  :global(.hosts-panel > .settings-section-content) {
    min-height: 0;
    flex: 1 1 0;
    overflow: hidden;
  }

  /* Controls keep the arrow cursor, as native macOS controls do (see
     ui/AGENTS.md); this overrides the pointer the base reset gives buttons. */
  :global(.hosts-panel :is(button, [role="button"], summary, select, label):not(:disabled)) {
    cursor: default;
  }

  /* One centred column that grows with the panel between 420px and 640px. */
  .hosts-panel-scroller > :global(*) {
    align-self: center;
    width: 100%;
    min-width: 420px;
    max-width: 640px;
  }

  /* One host per row. */
  .hosts-list {
    display: flex;
    flex-direction: column;
    gap: 8px;
  }

  .hosts-panel-scroller {
    box-sizing: border-box;
    height: 100%;
    min-height: 0;
    overflow-y: auto;
    overscroll-behavior: contain;
  }
</style>
