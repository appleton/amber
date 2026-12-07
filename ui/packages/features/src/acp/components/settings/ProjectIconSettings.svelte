<script lang="ts">
  import Icon from "@camber/components/icon";
  import type { ACPNavProjectIcon } from "@camber/helperapi/schemas";
  import { onMount, tick } from "svelte";
  import { extractErrorMessage, isMethodNotFoundError } from "../../errors";
  import { getACPProjectRepo } from "../../features/ProjectRepository.svelte";
  import { rpc } from "../../hostRpc";
  import ProjectIcon from "../ui/ProjectIcon.svelte";
  import { dangerPillButtonClass, primaryPillButtonClass } from "./pillButtonStyles";

  let { projectPath }: { projectPath: string } = $props();
  const projects = getACPProjectRepo();
  const actionClass =
    "text-psx-foreground-primary border-psx-border hover:bg-psx-menu-hover-background focus-visible:outline-psx-focus inline-flex min-h-7 items-center gap-1.5 rounded-[6px] border px-2 text-[12px]/[16px] focus-visible:outline-2 disabled:opacity-50";
  const rowClass =
    "hover:bg-psx-menu-hover-background focus-visible:outline-psx-focus flex min-h-8 w-full min-w-0 items-center gap-2 rounded-[5px] px-2 text-left text-[12px]/[16px] focus-visible:outline-2 disabled:opacity-50";

  let selected = $derived(projects.projects.find((project) => project.path === projectPath)?.icon);
  let suggestions = $state<ACPNavProjectIcon[]>([]);
  let scanning = $state(true);
  let searchError = $state("");
  let unsupported = $state(false);
  let saving = $state(false);
  let error = $state("");
  let browseButton = $state<HTMLButtonElement>();
  let showAll = $state(false);

  onMount(() => {
    void loadSuggestions();
  });

  async function loadSuggestions() {
    try {
      const result = await projects.listProjectIcons(projectPath);
      suggestions = result.icons ?? [];
    } catch (cause) {
      searchError = iconErrorMessage(cause, "Could not find suggested icons.");
    } finally {
      scanning = false;
    }
  }

  async function changeIcon(path?: string) {
    if (saving || unsupported) return;
    error = "";
    saving = true;
    try {
      const file =
        path === undefined
          ? await rpc.selectProjectIconFile(projectPath)
          : { name: path, data: undefined };
      if (file) await projects.setProjectIcon(projectPath, file.name, file.data);
    } catch (cause) {
      error = iconErrorMessage(cause, "Could not change the project icon.");
      return;
    } finally {
      saving = false;
    }
    if (path === "") {
      await tick();
      browseButton?.focus();
    }
  }

  function iconErrorMessage(cause: unknown, fallback: string) {
    if (isMethodNotFoundError(cause)) {
      unsupported = true;
      return "Update camber-helper to a version that supports project icons.";
    }
    return extractErrorMessage(cause, fallback);
  }
</script>

<div class="max-w-xl space-y-3" aria-busy={saving}>
  <div class="flex flex-wrap items-center justify-between gap-2">
    <div class="flex min-w-0 items-center gap-2">
      <span
        class="border-psx-border text-psx-foreground-secondary flex size-8 shrink-0 items-center justify-center rounded-[6px] border"
        aria-hidden="true"
      >
        <ProjectIcon dataUrl={selected?.dataUrl} size={16} />
      </span>
      {#if selected}
        <span
          class="text-psx-foreground-primary min-w-0 truncate text-[12px]/[16px]"
          title={selected.path}
        >
          {selected.path}
        </span>
      {:else}
        <span class="text-psx-foreground-secondary text-[12px]/[16px]">Default folder icon</span>
      {/if}
    </div>
    <div class="flex shrink-0 items-center gap-2">
      <button
        type="button"
        class={dangerPillButtonClass}
        disabled={saving || unsupported || !selected}
        onclick={() => changeIcon("")}
      >
        Clear icon
      </button>
      <button
        type="button"
        class={primaryPillButtonClass}
        bind:this={browseButton}
        disabled={saving || unsupported}
        onclick={() => changeIcon()}
      >
        Change icon
      </button>
    </div>
  </div>

  {#if suggestions.length > 0}
    <div class="space-y-1">
      <div class="text-psx-foreground-secondary text-[12px]/[16px]">Suggested icons</div>
      <div
        class="border-psx-border max-h-64 overflow-y-auto rounded-[6px] border p-1"
        role="group"
        aria-label="Suggested icons"
      >
        {#each showAll ? suggestions : suggestions.slice(0, 4) as suggestion (suggestion.path)}
          {@const isSelected =
            selected?.path === suggestion.path && selected.dataUrl === suggestion.dataUrl}
          <button
            type="button"
            class={[rowClass, isSelected && "bg-psx-menu-hover-background"]}
            aria-pressed={isSelected}
            disabled={saving || unsupported}
            title={suggestion.path}
            onclick={() => changeIcon(suggestion.path)}
          >
            <span aria-hidden="true"><ProjectIcon dataUrl={suggestion.dataUrl} size={16} /></span>
            <span class="min-w-0 flex-1 truncate">{suggestion.path}</span>
            {#if isSelected}<Icon name="checkmark" size={13} />{/if}
          </button>
        {/each}
      </div>
      {#if suggestions.length > 4}
        <button
          type="button"
          class={actionClass}
          aria-expanded={showAll}
          onclick={() => (showAll = !showAll)}
        >
          {showAll ? "Show fewer" : `Show all ${suggestions.length}`}
        </button>
      {/if}
    </div>
  {:else if scanning || !searchError}
    <p class="text-psx-foreground-secondary text-[12px]/[16px]" role="status">
      {scanning ? "Looking for icons…" : "No suggested icons found."}
    </p>
  {/if}
  {#if error || searchError}
    <p class="text-psx-error-foreground wrap-anywhere text-[12px]/[16px]" role="alert">
      {error || searchError}
    </p>
  {/if}
</div>
