<script lang="ts">
  import Icon from "@camber/components/icon";
  import { Spinner } from "@camber/components/spinner";
  import { onDestroy, onMount } from "svelte";
  import { hostStatusLabel, type RemoteWorkspaceCatalog } from "./federatedProjects";
  import { extractErrorMessage } from "../../errors";
  import DesktopSettingsPanelFrame from "../settings/DesktopSettingsPanelFrame.svelte";
  import SettingsSection from "../settings/SettingsSection.svelte";
  import { catalogCardClass } from "../settings/catalogCardStyles";
  import { secondaryPillButtonClass } from "../settings/pillButtonStyles";
  import ConfirmationDialog from "../ui/ConfirmationDialog.svelte";
  import HostAppIcon from "./HostAppIcon.svelte";
  import HostDialog from "./HostDialog.svelte";
  import { saveProjectsFolder } from "./checkoutPath";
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

  interface Props {
    api: RemoteHostsApi;
    catalogs?: readonly (Pick<RemoteWorkspaceCatalog, "online" | "status" | "error"> & {
      host: { id: string };
    })[];
    pendingReconnects?: ReadonlyMap<string, () => void>;
    onRetryConnection?: (hostId: string) => void;
    confirmForget?: (id: string) => Promise<boolean>;
    onProfilesChange?: (forgottenId?: string) => void;
    // Drives the panel frame's traffic-light spacer while the sidebar is collapsed.
    sidebarCollapsed?: boolean;
  }

  let {
    api,
    catalogs,
    pendingReconnects,
    onRetryConnection,
    confirmForget,
    onProfilesChange,
    sidebarCollapsed = false,
  }: Props = $props();

  // Name edits save once typing pauses; picker changes save immediately.
  const NAME_SAVE_DELAY_MS = 500;

  let hosts = $state<RemoteHost[]>([]);
  let finishing = $state(false);
  let saveErrors = $state<Record<string, string>>({});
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
      hosts = await api.list();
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

  async function finishEditing(host: RemoteHost, settings: RemoteHostSettings, folder?: string) {
    if (finishing) return;
    finishing = true;
    try {
      // Flush a pending name or queue the original values behind any autosave.
      if (
        pendingSaves.has(host.id) ||
        saveErrors[host.id] ||
        !sameSettings(hostSettings(host), settings)
      ) {
        editHost(host.id, settings);
      }
      await saveQueues.get(host.id);
      if (!saveErrors[host.id]) {
        if (folder !== undefined) saveProjectsFolder(host.id, folder);
        editingHostId = undefined;
      }
    } finally {
      finishing = false;
    }
  }

  async function deleteHost(id: string) {
    if (confirmForget && !(await confirmForget(id))) return;
    cancelPendingSave(id);
    await saveQueues.get(id);
    await api.forget(id);
    saveProjectsFolder(id, "");
    onProfilesChange?.(id);
    hosts = hosts.filter((host) => host.id !== id);
    if (editingHostId === id) editingHostId = undefined;
  }

  export function openAdding() {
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
      subtitle="Amber connects to enrolled hosts automatically."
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
            {@const catalog = catalogs?.find((item) => item.host.id === host.id)}
            <li class={hostRowClass}>
              <HostAppIcon
                icon={hostSettings(host).icon}
                color={hostSettings(host).color}
                size={32}
              />
              <span class="flex min-w-0 flex-1 flex-col">
                <span class="flex min-w-0 items-center gap-1.5">
                  <span class="text-psx-foreground-primary truncate text-[13px]/[18px] font-medium">
                    {host.name}
                  </span>
                  {#if catalogs}
                    {@const status = hostStatusLabel(catalog)}
                    <span
                      role="img"
                      aria-label={status}
                      title={status}
                      class={[
                        "size-2 shrink-0 rounded-full",
                        status === "Online"
                          ? "bg-psx-diff-insert-foreground"
                          : status === "Offline"
                            ? "bg-psx-error-foreground"
                            : "bg-psx-foreground-tertiary",
                      ]}
                    ></span>
                  {/if}
                </span>
                <span
                  class="text-psx-foreground-secondary mt-0.5 truncate font-mono text-[12px]/[16px]"
                >
                  {hostConnectionLabel(host)}
                </span>
                {#if catalog?.error}
                  <span class="text-psx-foreground-secondary mt-0.5 break-words text-xs"
                    >{catalog.error}</span
                  >
                {/if}
              </span>
              {#if (catalog?.status === "accessFailed" || pendingReconnects?.has(host.id)) && onRetryConnection}
                <button
                  type="button"
                  class={secondaryPillButtonClass}
                  onclick={() => onRetryConnection?.(host.id)}
                >
                  Retry connection
                </button>
              {/if}
              <button
                type="button"
                class={secondaryPillButtonClass}
                aria-label="Edit host… {host.name}"
                aria-haspopup="dialog"
                onclick={() => (editingHostId = host.id)}
              >
                Edit host…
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
  <HostDialog
    title={host.name}
    onClose={() => {
      if (!finishing) editingHostId = undefined;
    }}
  >
    <HostSettingsForm
      {host}
      {finishing}
      error={saveErrors[host.id]}
      onFinish={(settings, folder) => finishEditing(host, settings, folder)}
      onEdit={(settings, { debounce }) => editHost(host.id, settings, { debounce })}
      onDelete={() => deleteHost(host.id)}
    />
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
