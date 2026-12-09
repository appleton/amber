<script lang="ts">
  import Icon from "@camber/components/icon";
  import { Spinner } from "@camber/components/spinner";
  import { onDestroy, onMount } from "svelte";
  import { extractErrorMessage } from "../../errors";
  import DesktopSettingsPanelFrame from "../settings/DesktopSettingsPanelFrame.svelte";
  import SettingsSection from "../settings/SettingsSection.svelte";
  import { catalogCardClass } from "../settings/catalogCardStyles";
  import { primaryPillButtonClass, secondaryPillButtonClass } from "../settings/pillButtonStyles";
  import ConfirmationDialog from "../ui/ConfirmationDialog.svelte";
  import HostAppIcon from "./HostAppIcon.svelte";
  import HostDialog from "./HostDialog.svelte";
  import HostSettingsForm from "./HostSettingsForm.svelte";
  import HostSetupWizard from "./HostSetupWizard.svelte";
  import {
    hostConnectionLabel,
    hostSettings,
    type RemoteHost,
    type RemoteHostSettings,
    type RemoteHostsApi,
  } from "./remoteHosts";

  // Hosts is a standalone desktop destination laid out like Connectors: one
  // full-height panel with a grid of host cards, each opening its settings in
  // a dialog, then a card for enrolling a new one. It mirrors the
  // "Open Remote Server" dialog (desktop-assistant's RemoteServers.svelte),
  // which stays for now as the app-menu entry point.
  interface Props {
    api: RemoteHostsApi;
    // Drives the panel frame's traffic-light spacer while the sidebar is collapsed.
    sidebarCollapsed?: boolean;
  }

  let { api, sidebarCollapsed = false }: Props = $props();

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
  let addMode = $state<"ssh" | "code">("code");
  let setupProgress = $state(false);
  let setupWizard = $state<HostSetupWizard>();
  // The SSH target whose running setup the user is being asked to stop.
  let confirmStopTarget = $state<string>();
  const modeId = $props.id();
  const addModes = [
    {
      mode: "ssh",
      icon: "terminal",
      label: "Set up over SSH",
      description: "Install and pair Amber on a machine you can SSH into",
    },
    {
      mode: "code",
      icon: "key",
      label: "Pair with a code",
      description: "The host already runs Amber",
    },
  ] as const;
  let enrolling = $state(false);
  let enrolError = $state("");
  let name = $state("");
  let url = $state("");
  let code = $state("");
  let certificates = $state<FileList>();

  const inputClass =
    "border-psx-border bg-psx-input-background text-psx-foreground-primary outline-hidden placeholder:text-psx-foreground-tertiary focus:border-psx-focus w-full max-w-3xl rounded-[6px] border px-3 py-2 text-[13px]/[19px]";
  const sectionTitleClass = "text-psx-foreground-primary text-[13px]/[18px] font-medium";
  // Grid cards share the Connectors catalog's blue hover.
  const cardClass = `${catalogCardClass} outline-hidden focus-visible:outline-psx-focus flex min-h-[58px] w-full min-w-0 items-center gap-3 rounded-xl px-3 py-2.5 text-left focus-visible:outline-2`;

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
    hosts = hosts.filter((host) => host.id !== id);
    if (editingHostId === id) editingHostId = undefined;
    baselines.delete(id);
  }

  function openAdding() {
    addMode = api.setup ? "ssh" : "code";
    setupProgress = false;
    enrolError = "";
    adding = true;
  }

  // Closing the add dialog mid-setup cancels the run on the server, so ask first.
  function requestCloseAdding() {
    const running = setupWizard?.runningTarget();
    if (running) confirmStopTarget = running;
    else resetEnrolment();
  }

  function resetEnrolment() {
    confirmStopTarget = undefined;
    setupWizard?.stop();
    adding = false;
    name = "";
    url = "";
    code = "";
    certificates = undefined;
    enrolError = "";
  }

  async function enroll() {
    if (enrolling) return;
    enrolling = true;
    enrolError = "";
    try {
      const caPem = await certificates?.item(0)?.text();
      const host = await api.enroll({ name, url, code, caPem });
      resetEnrolment();
      await reload();
      await api.open(host.id);
    } catch (cause) {
      enrolError = extractErrorMessage(cause, "Could not add the host.");
    } finally {
      enrolling = false;
    }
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

        <ul class="hosts-grid" aria-label="Remote hosts">
          {#each hosts as host (host.id)}
            <li class="flex min-w-0">
              <button
                type="button"
                class={cardClass}
                aria-label="Edit {host.name}"
                aria-haspopup="dialog"
                onclick={() => (editingHostId = host.id)}
              >
                <HostAppIcon
                  icon={hostSettings(host).icon}
                  color={hostSettings(host).color}
                  size={32}
                />
                <span class="flex min-w-0 flex-1 flex-col">
                  <span class="text-psx-foreground-primary truncate text-[13px]/[18px] font-medium">
                    {host.name}
                  </span>
                  <span
                    class="text-psx-foreground-secondary mt-0.5 truncate font-mono text-[12px]/[16px]"
                  >
                    {hostConnectionLabel(host)}
                  </span>
                </span>
              </button>
            </li>
          {/each}
          <li class="flex min-w-0">
            <button type="button" class={cardClass} aria-haspopup="dialog" onclick={openAdding}>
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
    {#if api.setup && !setupProgress}
      <fieldset aria-label="Setup method" class="grid grid-cols-2 gap-2 px-3 pt-3">
        {#each addModes as { mode, icon, label, description } (mode)}
          <label
            class={[
              "focus-within:outline-psx-focus flex min-w-0 cursor-default items-start gap-2 rounded-lg border px-2.5 py-2.5 text-left focus-within:outline-2",
              addMode === mode
                ? "border-psx-focus bg-psx-chrome-hover"
                : "border-psx-border bg-psx-panel hover:bg-psx-chrome-hover",
            ]}
          >
            <input
              type="radio"
              class="sr-only"
              name={modeId}
              value={mode}
              bind:group={addMode}
              aria-labelledby="{modeId}-{mode}-label"
              aria-describedby="{modeId}-{mode}-description"
              disabled={enrolling}
            />
            <Icon name={icon} size={16} class="text-psx-icon self-start" aria-hidden="true" />
            <span class="flex min-w-0 flex-col gap-0.5">
              <span id="{modeId}-{mode}-label" class={sectionTitleClass}>{label}</span>
              <span
                id="{modeId}-{mode}-description"
                class="text-psx-foreground-secondary text-[12px]/[16px]">{description}</span
              >
            </span>
          </label>
        {/each}
      </fieldset>
    {/if}
    {#if api.setup && addMode === "ssh"}
      <HostSetupWizard
        bind:this={setupWizard}
        setup={api.setup}
        bind:progress={setupProgress}
        onClose={requestCloseAdding}
        onReady={reload}
        onOpen={(host) => api.open(host.id)}
      />
    {:else}
      {@render pairForm()}
    {/if}
  </HostDialog>
  {#if confirmStopTarget}
    <ConfirmationDialog
      destructive
      title="Stop setting up this host?"
      description="Setup is still running. Steps already finished on the server are kept, so you can set it up again later."
      detail={confirmStopTarget}
      confirmLabel="Stop Setup"
      onCancel={() => (confirmStopTarget = undefined)}
      onConfirm={resetEnrolment}
    />
  {/if}
  {#snippet pairForm()}
    <form
      class="flex min-w-0 flex-col gap-4 px-3 py-3"
      aria-label="Add remote host"
      onsubmit={(event) => {
        event.preventDefault();
        void enroll();
      }}
    >
      <div class="flex flex-col gap-1.5">
        <label for="remote-host-url" class={sectionTitleClass}> Server URL </label>
        <input
          id="remote-host-url"
          data-initial-focus
          bind:value={url}
          type="url"
          required
          placeholder="https://machine.tailnet.ts.net:8737"
          spellcheck="false"
          autocapitalize="off"
          disabled={enrolling}
          class={[inputClass, "font-mono"]}
        />
      </div>
      <div class="flex flex-col gap-1.5">
        <label for="remote-host-name" class={sectionTitleClass}> Server name </label>
        <input
          id="remote-host-name"
          bind:value={name}
          required
          maxlength="128"
          disabled={enrolling}
          class={inputClass}
        />
      </div>
      <div class="flex flex-col gap-1.5">
        <label for="remote-host-code" class={sectionTitleClass}> One-time code </label>
        <input
          id="remote-host-code"
          bind:value={code}
          type="password"
          required
          autocomplete="one-time-code"
          disabled={enrolling}
          class={[inputClass, "font-mono"]}
        />
      </div>
      <div class="flex flex-col gap-1.5">
        <details class="text-[13px]/[18px]">
          <summary class="text-psx-foreground-secondary"> Private certificate authority </summary>
          <label for="remote-host-ca" class={["mb-1 mt-2 block", sectionTitleClass]}>
            Trusted CA certificate (PEM)
          </label>
          <input
            id="remote-host-ca"
            type="file"
            accept=".crt,.pem"
            bind:files={certificates}
            disabled={enrolling}
            class="text-psx-foreground-secondary text-[13px]/[18px]"
          />
        </details>
      </div>
      <div class="flex flex-col gap-1.5">
        <div class="flex flex-wrap items-center justify-end gap-2">
          {#if enrolError}
            <p class="text-psx-error-foreground mr-auto text-[12px]/[16px]" role="alert">
              {enrolError}
            </p>
          {/if}
          <button
            type="button"
            class={secondaryPillButtonClass}
            disabled={enrolling}
            onclick={resetEnrolment}
          >
            Cancel
          </button>
          <button type="submit" class={primaryPillButtonClass} disabled={enrolling}>
            Connect
          </button>
        </div>
      </div>
    </form>
  {/snippet}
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

  /* Two columns of cards, like the Connectors catalog, down to one when the
     panel is too narrow for two readable URLs. */
  .hosts-grid {
    display: grid;
    grid-template-columns: repeat(2, minmax(0, 1fr));
    gap: 8px;
  }

  @container (max-width: 36rem) {
    .hosts-grid {
      grid-template-columns: minmax(0, 1fr);
    }
  }

  .hosts-panel-scroller {
    container-type: inline-size;
    box-sizing: border-box;
    height: 100%;
    min-height: 0;
    overflow-y: auto;
    overscroll-behavior: contain;
  }
</style>
