<script lang="ts">
  import Icon from "@camber/components/icon";
  import { terminalLines, type WorkspaceTransferProgress } from "./workspaceProgress";

  let { progress, failed = false }: { progress: WorkspaceTransferProgress; failed?: boolean } =
    $props();
  const transferLabels = {
    push: "Pushing project",
    pull: "Pulling project",
    betweenHosts: "Transferring project",
  };
  const steps = $derived([
    { id: "check", label: "Preparing" },
    ...(progress.direction ? [{ id: "transfer", label: transferLabels[progress.direction] }] : []),
    { id: "create", label: "Creating workspace" },
    ...(progress.hasSetup ? [{ id: "setup", label: "Running setup script" }] : []),
  ]);
  const current = $derived(
    progress.stage === "open"
      ? steps.length - 1
      : steps.findIndex(({ id }) => id === progress.stage),
  );
  const output = $derived(terminalLines(progress.output ?? ""));
  function followOutput(node: HTMLPreElement) {
    let follow = true;
    function onScroll() {
      follow = node.scrollHeight - node.scrollTop - node.clientHeight < 4;
    }
    node.addEventListener("scroll", onScroll);
    $effect(() => {
      output;
      if (follow) node.scrollTop = node.scrollHeight;
    });
    return { destroy: () => node.removeEventListener("scroll", onScroll) };
  }
</script>

<div class="mx-auto w-full text-xs" class:max-w-lg={!progress.pushPath}>
  <span class="sr-only" role="status" aria-live="polite" aria-atomic="true">
    {#if progress.stage === "open" && !failed}
      Workspace ready.
    {:else}
      Step {current + 1} of {steps.length}. {steps[current].label}.
    {/if}
  </span>
  <ol class="flex flex-col">
    {#each steps as step, i (step.id)}
      <li aria-current={i === current && progress.stage !== "open" ? "step" : undefined}>
        <div
          class={[
            "flex h-7 items-center",
            progress.pushPath ? "gap-3" : "gap-2",
            i === current ? "text-psx-foreground font-medium" : "text-psx-foreground-secondary",
          ]}
        >
          <span class={["flex shrink-0 justify-center", progress.pushPath ? "w-10" : "w-3"]}>
            {#if failed && i === current}
              <Icon name="error" size={12} class="text-psx-error-foreground" />
            {:else if i < current || progress.stage === "open"}
              <Icon name="checkmark" size={12} />
            {:else if i === current}
              <span
                class="size-3 rounded-full border-[1.5px] border-current border-r-transparent motion-safe:animate-spin"
              ></span>
            {:else}
              <span class="size-3 rounded-full border border-current opacity-40"></span>
            {/if}
          </span>
          {step.label}
        </div>
        {#if i === current}
          <div
            class={[
              "bg-psx-editor-background border-psx-border my-1 rounded-lg border px-3 py-2",
              progress.pushPath ? "ml-[52px]" : "ml-5",
            ]}
          >
            <pre
              use:followOutput
              role="region"
              aria-label={step.label + " output"}
              class="text-psx-foreground-secondary h-[5lh] overflow-y-auto overscroll-contain whitespace-pre-wrap break-all font-mono text-xs leading-4">{output}</pre>
          </div>
        {/if}
      </li>
    {/each}
  </ol>
</div>
