<script lang="ts">
  import Icon from "@camber/components/icon";
  import { Spinner } from "@camber/components/spinner";
  import { onDestroy, onMount, tick } from "svelte";
  import { extractErrorMessage } from "../../errors";
  import { primaryPillButtonClass, secondaryPillButtonClass } from "../settings/pillButtonStyles";
  import HostAppIcon from "./HostAppIcon.svelte";
  import HostColorPicker from "./HostColorPicker.svelte";
  import HostIconPicker from "./HostIconPicker.svelte";
  import HostSetupCommand from "./HostSetupCommand.svelte";
  import SshHostInput from "./SshHostInput.svelte";
  import { startHostSetup, type HostSetupAttempt } from "./hostSetup";
  import {
    HOST_DEFAULT_COLOR,
    HOST_DEFAULT_ICON,
    hostConnectionLabel,
    type HostIconId,
    type RemoteHost,
    type RemoteHostSettings,
    type RemoteHostSetupApi,
    type RemoteHostSetupEvent,
    type RemoteHostSetupStepId,
    type RemoteHostSetupStepStatus,
    type RemoteHostTransport,
    sshHostAddress,
    type SshHostSuggestion,
  } from "./remoteHosts";

  interface Props {
    setup: RemoteHostSetupApi;
    onClose: () => void;
    onReady: () => void;
    /** Saves the chosen icon and colour once setup has created the host. */
    onCustomise: (id: string, settings: RemoteHostSettings) => Promise<RemoteHost>;
    /** Bindable so the dialog header can preview the icon. */
    icon?: HostIconId;
    color?: string;
  }

  let {
    setup,
    onClose,
    onReady,
    onCustomise,
    icon = $bindable(HOST_DEFAULT_ICON),
    color = $bindable(HOST_DEFAULT_COLOR),
  }: Props = $props();
  // Whether an attempt has started; the form gives way to the step list.
  let progress = $state(false);
  const steps = [
    ["connect", "Connect over SSH"],
    ["inspect", "Check the system"],
    ["prerequisites", "Check requirements"],
    ["install", "Install Amber"],
    ["profile", "Initialise Amber"],
    ["agents", "Find coding agents"],
    ["service", "Start the Amber service"],
    ["health", "Check the connection"],
    ["pair", "Pair this Mac"],
  ] as const satisfies readonly (readonly [RemoteHostSetupStepId, string])[];

  const statusLabels = {
    pending: "Pending",
    running: "Running",
    done: "Done",
    skipped: "Skipped",
    failed: "Failed",
    blocked: "Blocked",
  };
  const statusIcons = {
    pending: "todo-pending",
    done: "checkmark",
    skipped: "minus",
    failed: "cross",
    blocked: "alert",
  } as const;
  const statusColors: Partial<Record<RemoteHostSetupStepStatus, string>> = {
    running: "text-psx-foreground-primary",
    done: "text-psx-foreground-primary",
    failed: "text-psx-error-foreground",
    blocked: "text-psx-warning-foreground",
  };

  const fieldId = $props.id();
  const connections = [
    {
      value: "tailscale",
      icon: "globe",
      label: "Tailscale (recommended)",
      description: "Reach it from anywhere on your tailnet, including your phone.",
    },
    {
      value: "ssh",
      icon: "terminal",
      label: "SSH tunnel",
      description: "No extra network setup. Connects from this Mac over SSH.",
    },
  ] as const;
  const labelClass = "text-psx-foreground-primary text-[13px]/[18px] font-medium";
  const inputClass =
    "border-psx-border bg-psx-input-background text-psx-foreground-primary outline-hidden placeholder:text-psx-foreground-tertiary focus:border-psx-focus w-full rounded-[6px] border px-3 py-2 text-[13px]/[19px]";

  type StepEvent = Extract<RemoteHostSetupEvent, { kind: "step" }>;
  let suggestions = $state<SshHostSuggestion[]>([]);
  let target = $state("");
  let name = $state("");
  let transport = $state<RemoteHostTransport>("tailscale");
  let heading = $state<HTMLElement>();
  let phase = $state<"running" | "fix" | "error" | "finished">("running");
  let updates = $state<Partial<Record<RemoteHostSetupStepId, StepEvent>>>({});
  let announcement = $state("");
  let error = $state("");
  let host = $state<RemoteHost>();
  let runningStep = $state<RemoteHostSetupStepId>();
  let rechecking = $state<RemoteHostSetupStepId>();
  let attempt: HostSetupAttempt | undefined;
  // The config alias the field names, to confirm what it resolves to.
  const resolved = $derived(suggestions.find((host) => host.alias === target.trim()));
  let closed = false;

  onMount(() => {
    // The field stays usable with a manually entered target if suggestions fail.
    void setup.listSshHosts().then(
      (hosts) => (suggestions = hosts),
      () => {},
    );
  });

  function receive(event: RemoteHostSetupEvent) {
    switch (event.kind) {
      case "step": {
        // A fresh SSH attempt repeats earlier checks. Keep the spinner on
        // the step we just fixed unless an earlier check fails.
        const checkingFix = event.step === rechecking;
        if (rechecking && !checkingFix && event.status === "running") return;
        const stopped = event.status === "failed" || event.status === "blocked";
        if (stopped) phase = "fix";
        if (stopped || (checkingFix && event.status !== "running")) rechecking = undefined;
        const update: StepEvent =
          stopped && checkingFix
            ? {
                ...event,
                status: "failed",
                message: event.message || "The command finished, but this check still failed.",
              }
            : event;
        updates[event.step] = update;
        const label = steps.find(([id]) => id === event.step)?.[1];
        announcement = [label, statusLabels[update.status], update.message]
          .filter(Boolean)
          .join(". ");
        break;
      }
      case "finished":
        void finish(event.host);
        break;
      case "error":
        error = event.message;
        phase = "error";
        break;
      case "cancelled":
        phase = "error";
        error = "Setup was cancelled.";
        break;
    }
  }

  function begin(recheck?: RemoteHostSetupStepId) {
    if (closed || runningStep || !target.trim() || (progress && phase === "running")) return;
    progress = true;
    phase = "running";
    rechecking = recheck;
    if (recheck) delete updates[recheck];
    else updates = {};
    error = "";
    announcement = recheck ? "Checking again" : "Starting setup";
    attempt = startHostSetup(
      setup,
      target.trim(),
      name.trim() || undefined,
      transport,
      receive,
      (cause) => {
        error = extractErrorMessage(cause, "Could not start setup.");
        phase = "error";
      },
    );
    void tick().then(() => heading?.focus());
  }

  function commandSucceeded(update: StepEvent) {
    // SSH authentication opens an interactive Terminal window. Its launch
    // doesn't tell us when the user finishes. Ready hosts also have optional commands.
    if (update.step === "connect" || (update.status !== "blocked" && update.status !== "failed"))
      return;
    begin(update.step);
  }

  // Setup creates the host with the default look; apply the chosen icon and
  // colour before showing it as ready.
  async function finish(created: RemoteHost) {
    let ready = created;
    if (icon !== HOST_DEFAULT_ICON || color !== HOST_DEFAULT_COLOR) {
      try {
        ready = await onCustomise(created.id, { name: created.name, icon, color });
      } catch (cause) {
        error = extractErrorMessage(cause, "Could not save the host's icon.");
      }
    }
    if (closed) return;
    phase = "finished";
    host = ready;
    announcement = `${ready.name} is ready`;
    onReady();
    void tick().then(() => heading?.focus());
  }

  /** The SSH target while a setup attempt is running, so closing can confirm first. */
  export function runningTarget(): string | undefined {
    return progress && (phase === "running" || runningStep) ? target.trim() : undefined;
  }

  export function stop() {
    closed = true;
    void attempt?.cancel().catch((cause) => {
      console.debug("Could not cancel remote host setup", cause);
    });
  }

  onDestroy(stop);

  function fixLink(value?: string) {
    if (!value) return;
    try {
      const parsed = new URL(value);
      if (parsed.protocol === "https:" || parsed.protocol === "http:") return parsed.href;
    } catch {
      // Ignore malformed links.
    }
  }
</script>

{#snippet fixPanel(update: StepEvent | undefined)}
  {#if update?.fix}
    {@const { title, text, url } = update.fix}
    {@const command = update.fix.command ?? update.fix.copyCommand}
    {@const href = fixLink(url)}
    <div
      class="border-psx-border bg-psx-panel mt-2 flex flex-col gap-2 rounded-lg border p-2.5 text-[12px]/[16px]"
    >
      <p class="text-psx-foreground-primary break-words font-medium">{title}</p>
      <p class="text-psx-foreground-secondary whitespace-pre-wrap break-words">{text}</p>
      {#if command}
        {#key update.setupId}
          <HostSetupCommand
            runFix={update.fix.command ? setup.runFix : undefined}
            setupId={update.setupId}
            step={update.step}
            {command}
            disabled={phase === "running"}
            bind:runningStep
            onSuccess={() => commandSucceeded(update)}
          />
        {/key}
      {/if}
      {#if href}
        <a
          {href}
          target="_blank"
          rel="noreferrer"
          class="text-psx-link inline-flex items-center gap-1 self-start underline underline-offset-2"
        >
          Open link <Icon name="arrow-up-right" size={12} aria-hidden="true" />
        </a>
      {/if}
    </div>
  {/if}
{/snippet}

<p class="sr-only" aria-live="polite" aria-atomic="true">{announcement}</p>

{#if !progress}
  <form
    class="flex min-w-0 flex-col gap-4 px-3 py-3"
    aria-label="Set up over SSH"
    onsubmit={(event) => {
      event.preventDefault();
      begin();
    }}
  >
    <div class="flex flex-col gap-1.5">
      <label for="{fieldId}-target" class={labelClass}>SSH host</label>
      <SshHostInput
        id="{fieldId}-target"
        bind:value={target}
        {suggestions}
        {inputClass}
        describedBy="{fieldId}-hint"
      />
      <p id="{fieldId}-hint" class="text-psx-foreground-secondary text-[12px]/[16px]">
        {#if resolved}
          Connects as <span class="font-mono">{sshHostAddress(resolved)}</span> with
          {#if resolved.identityFiles.length}
            <span class="font-mono">{resolved.identityFiles[0]}</span>.
          {:else}
            your SSH agent's keys.
          {/if}
        {:else}
          Uses your SSH keys and ~/.ssh/config.
        {/if}
      </p>
    </div>
    <div class="flex flex-col gap-1.5">
      <label for="{fieldId}-name" class={labelClass}>Name</label>
      <input
        id="{fieldId}-name"
        bind:value={name}
        placeholder="Defaults to the host name"
        maxlength="128"
        class={inputClass}
      />
    </div>
    <div class="flex flex-col gap-1.5">
      <span class={labelClass}>Icon</span>
      <div class="flex flex-wrap items-center gap-x-4 gap-y-3">
        <HostIconPicker bind:value={icon} {color} />
        <HostColorPicker bind:value={color} />
      </div>
    </div>
    <fieldset class="min-w-0">
      <legend class={[labelClass, "mb-1.5"]}>Connection</legend>
      <div class="grid grid-cols-2 gap-2">
        {#each connections as { value, icon, label, description } (value)}
          <label
            class={[
              "focus-within:outline-psx-focus flex min-w-0 cursor-default items-start gap-2 rounded-lg border px-2.5 py-2.5 text-left focus-within:outline-2",
              transport === value
                ? "border-psx-focus bg-psx-chrome-hover"
                : "border-psx-border bg-psx-panel hover:bg-psx-chrome-hover",
            ]}
          >
            <input
              type="radio"
              class="sr-only"
              name="{fieldId}-connection"
              {value}
              bind:group={transport}
              aria-labelledby="{fieldId}-{value}-label"
              aria-describedby="{fieldId}-{value}-description"
            />
            <Icon name={icon} size={16} class="text-psx-icon self-start" aria-hidden="true" />
            <span class="flex min-w-0 flex-col gap-0.5">
              <span id="{fieldId}-{value}-label" class={labelClass}>{label}</span>
              <span
                id="{fieldId}-{value}-description"
                class="text-psx-foreground-secondary text-[12px]/[16px]">{description}</span
              >
            </span>
          </label>
        {/each}
      </div>
    </fieldset>
    <div class="flex justify-end gap-2">
      <button type="button" class={[secondaryPillButtonClass, "cursor-default"]} onclick={onClose}>
        Cancel
      </button>
      <button
        type="submit"
        class={[primaryPillButtonClass, "cursor-default"]}
        disabled={!target.trim()}
      >
        Set Up
      </button>
    </div>
  </form>
{:else if host}
  <div class="flex flex-col gap-4 p-3">
    <div
      class="border-psx-border bg-psx-panel flex min-w-0 items-center gap-3 rounded-lg border p-3"
    >
      <HostAppIcon icon={host.icon} color={host.color} size={32} />
      <div class="min-w-0">
        <h3 bind:this={heading} tabindex="-1" class={[labelClass, "break-words"]}>
          {host.name} is ready
        </h3>
        <p class="text-psx-foreground-secondary mt-0.5 break-all font-mono text-[12px]/[16px]">
          {hostConnectionLabel(host)}
        </p>
      </div>
    </div>
    {#if error}
      <p class="text-psx-error-foreground break-words text-[12px]/[16px]" role="alert">{error}</p>
    {/if}
    {#each steps as [step] (step)}
      {@render fixPanel(updates[step])}
    {/each}
    <div class="flex justify-end">
      <button type="button" class={[primaryPillButtonClass, "cursor-default"]} onclick={onClose}>
        Done
      </button>
    </div>
  </div>
{:else}
  <div class="flex min-w-0 flex-col gap-3 p-3">
    <h3 bind:this={heading} tabindex="-1" class={[labelClass, "break-all"]}>
      Set up <span class="font-mono">{target.trim()}</span>
    </h3>
    <ol
      aria-label="Setup steps"
      class="border-psx-border divide-psx-border divide-y rounded-lg border"
    >
      {#each steps as [step, label] (step)}
        {@const update = updates[step]}
        {@const status =
          update?.status ?? (phase === "running" && rechecking === step ? "running" : "pending")}
        {@const color = status === "pending" ? undefined : statusColors[status]}
        <li class="flex min-w-0 items-start gap-2 px-3 py-2">
          <span
            class={["text-psx-foreground-secondary mt-px flex size-4 shrink-0 items-center", color]}
            aria-hidden="true"
          >
            {#if status === "running"}
              <Spinner size={14} />
            {:else}
              <Icon name={statusIcons[status]} size={14} />
            {/if}
          </span>
          <div class="min-w-0 flex-1 text-[12px]/[16px]">
            <div class="flex flex-wrap items-baseline justify-between gap-x-2">
              <span class="text-psx-foreground-primary font-medium">{label}</span>
              <span class={["text-psx-foreground-secondary", color]}>{statusLabels[status]}</span>
            </div>
            {#if update?.message}
              <p
                class={[
                  "mt-0.5 break-words",
                  status === "failed"
                    ? "text-psx-error-foreground"
                    : "text-psx-foreground-secondary",
                ]}
                role={status === "failed" ? "alert" : undefined}
              >
                {update.message}
              </p>
            {/if}
            {#if update?.detail}
              <details class="text-psx-foreground-secondary mt-1">
                <summary class="cursor-default">Details</summary>
                <pre
                  class="border-psx-border bg-psx-input-background mt-1 max-h-32 overflow-auto rounded-md border p-2 font-mono">{update.detail}</pre>
              </details>
            {/if}
            {@render fixPanel(update)}
          </div>
        </li>
      {/each}
    </ol>
    {#if error}
      <p class="text-psx-error-foreground break-words text-[12px]/[16px]" role="alert">{error}</p>
    {/if}
    <div class="flex flex-wrap justify-end gap-2">
      <button type="button" class={[secondaryPillButtonClass, "cursor-default"]} onclick={onClose}>
        Cancel
      </button>
      {#if phase === "fix" || phase === "error"}
        <button
          type="button"
          class={[primaryPillButtonClass, "cursor-default"]}
          disabled={!!runningStep}
          onclick={() => begin()}
        >
          {phase === "fix" ? "Check Again" : "Try Again"}
        </button>
      {/if}
    </div>
  </div>
{/if}
