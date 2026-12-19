<script lang="ts">
  import { tick } from "svelte";
  import { extractErrorMessage } from "../../errors";
  import { primaryPillButtonClass, secondaryPillButtonClass } from "../settings/pillButtonStyles";
  import type { RemoteHostSetupApi, RemoteHostSetupStepId } from "./remoteHosts";

  interface Props {
    runFix: RemoteHostSetupApi["runFix"];
    setupId: string;
    step: RemoteHostSetupStepId;
    command: string;
    disabled: boolean;
    runningStep: RemoteHostSetupStepId | undefined;
    onSuccess: () => void;
  }

  let {
    runFix,
    setupId,
    step,
    command,
    disabled,
    runningStep = $bindable(),
    onSuccess,
  }: Props = $props();
  let log = $state<HTMLElement>();
  let output = $state("");
  let feedback = $state("");
  let error = $state("");
  let completed = $state(false);
  let generation = 0;
  const running = $derived(runningStep === step);

  // Only turn Tailscale's HTTPS sign-in URLs into links. Treat all other
  // output as literal text, including markup printed by the server.
  const chunks = $derived(output.split(/(https:\/\/login\.tailscale\.com\/[^\s<>"']+)/g));

  async function append(chunk: string) {
    const follow = !log || log.scrollHeight - log.scrollTop - log.clientHeight < 4;
    // Keep a bounded tail even for a verbose installer.
    output = (output + chunk).slice(-65536);
    await tick();
    if (follow && log) log.scrollTop = log.scrollHeight;
  }

  async function run() {
    if (!runFix || disabled || runningStep) return;
    const current = ++generation;
    runningStep = step;
    output = "";
    error = "";
    feedback = "";
    completed = false;
    try {
      await runFix(setupId, step, (chunk) => {
        if (current === generation) void append(chunk);
      });
      completed = true;
    } catch (cause) {
      error = /sudo:.*(password|terminal)/i.test(output)
        ? "This host needs an interactive sudo prompt. Copy the command and run it in an SSH terminal."
        : extractErrorMessage(cause, "Could not run the command.");
      return;
    } finally {
      runningStep = undefined;
    }
    onSuccess();
  }

  async function copy() {
    try {
      await navigator.clipboard.writeText(command);
      feedback = "Copied";
    } catch {
      feedback = "Could not copy to the clipboard.";
    }
  }
</script>

<div class="border-psx-border bg-psx-input-background min-w-0 rounded-md border px-2 py-1.5">
  <!-- svelte-ignore a11y_no_noninteractive_tabindex (Allow keyboard scrolling in the output.) -->
  <div
    bind:this={log}
    role="log"
    aria-label="Setup command and output"
    tabindex="0"
    class="text-psx-foreground-primary h-[6lh] select-text overflow-y-auto overscroll-contain break-all font-mono text-[12px]/[16px]"
  >
    <code class="block whitespace-pre-wrap">{command}</code>
    {#if output}
      <div class="whitespace-pre-wrap">
        {#each chunks as chunk, i (i)}
          {#if i % 2 === 1}
            <a
              href={chunk}
              target="_blank"
              rel="noreferrer"
              class="text-psx-link underline underline-offset-2">{chunk}</a
            >
          {:else}
            {chunk}
          {/if}
        {/each}
      </div>
    {/if}
  </div>
</div>
<div class="flex flex-wrap items-center gap-2">
  {#if runFix}
    <button
      type="button"
      class={[primaryPillButtonClass, "cursor-default"]}
      disabled={disabled || !!runningStep}
      onclick={run}>{running ? "Running…" : "Run"}</button
    >
  {/if}
  <button type="button" class={[secondaryPillButtonClass, "cursor-default"]} onclick={copy}
    >Copy</button
  >
  {#if feedback || completed}
    <span role="status" class="text-psx-foreground-secondary">{feedback || "Done"}</span>
  {/if}
</div>
{#if error}
  <p role="alert" class="text-psx-error-foreground break-words">{error}</p>
{/if}
