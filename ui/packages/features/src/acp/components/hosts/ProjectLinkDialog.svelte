<script lang="ts">
  import { extractErrorMessage } from "../../errors";
  import { primaryPillButtonClass, secondaryPillButtonClass } from "../settings/pillButtonStyles";
  import { untrack } from "svelte";
  import type { FederatedWorkspaces } from "./FederatedWorkspaces.svelte";
  import HostDialog from "./HostDialog.svelte";
  import type { FederatedProject } from "./federatedProjects";
  import {
    canLinkClones,
    cloneLabel,
    cloneSelectionKey,
    projectLinkOptions,
    type ProjectLink,
  } from "./projectLinks";

  interface Props {
    group: FederatedProject;
    model: FederatedWorkspaces;
    onClose: () => void;
  }

  let { group, model, onClose }: Props = $props();
  const links = $derived(model.projectLinks);
  const { clones, groupLinks, eligibleSources } = $derived(
    projectLinkOptions(group, model.projects, links),
  );
  let sourceKey = $state(
    untrack(() => (eligibleSources[0] ? cloneSelectionKey(eligibleSources[0]) : "")),
  );
  let targetKey = $state("");
  let error = $state("");
  const source = $derived(eligibleSources.find((clone) => cloneSelectionKey(clone) === sourceKey));
  const targets = $derived.by(() => {
    const from = source;
    return from ? clones.filter((to) => canLinkClones(from, to, links)) : [];
  });

  function label(id: string) {
    const clone = clones.find(({ project }) => project.projectId === id);
    return clone ? cloneLabel(clone) : id;
  }

  function link(event: SubmitEvent) {
    event.preventDefault();
    const target = targets.find((clone) => cloneSelectionKey(clone) === targetKey);
    if (!source || !target) return;
    try {
      model.linkProjects(source, target);
      onClose();
    } catch (cause) {
      error = extractErrorMessage(cause, "Could not save the project link.");
    }
  }

  function unlink(pair: ProjectLink) {
    try {
      model.unlinkProjects(pair);
      onClose();
    } catch (cause) {
      error = extractErrorMessage(cause, "Could not remove the project link.");
    }
  }
</script>

<HostDialog title="Project clone links" {onClose}>
  <div class="flex min-w-0 flex-col gap-4 overflow-y-auto p-4 text-sm">
    {#each groupLinks as pair (JSON.stringify(pair))}
      <div class="flex min-w-0 items-center gap-2">
        <div class="min-w-0 flex-1 break-words">
          <div>{label(pair[0])}</div>
          <div>{label(pair[1])}</div>
        </div>
        <button
          type="button"
          class={secondaryPillButtonClass}
          aria-label={`Unlink ${label(pair[0])} and ${label(pair[1])}`}
          onclick={() => unlink(pair)}>Unlink</button
        >
      </div>
    {/each}
    {#if eligibleSources.length}
      <form class="flex min-w-0 flex-col gap-3" onsubmit={link}>
        {#if eligibleSources.length > 1}
          <label class="flex min-w-0 flex-col gap-1">
            Project
            <select
              class="border-psx-border bg-psx-panel min-w-0 cursor-default rounded-md border p-2"
              value={sourceKey}
              onchange={(event) => {
                sourceKey = event.currentTarget.value;
                targetKey = "";
              }}
            >
              {#each eligibleSources as clone (clone.key)}
                <option value={cloneSelectionKey(clone)}>{cloneLabel(clone)}</option>
              {/each}
            </select>
          </label>
        {:else if source}
          <p class="break-words">{cloneLabel(source)}</p>
        {/if}
        <label class="flex min-w-0 flex-col gap-1">
          Clone on another host
          <select
            class="border-psx-border bg-psx-panel min-w-0 cursor-default rounded-md border p-2"
            bind:value={targetKey}
            data-initial-focus={eligibleSources.length === 1 ? "" : undefined}
          >
            <option value="" disabled>Select a clone</option>
            {#each targets as clone (clone.key)}
              <option value={cloneSelectionKey(clone)}>{cloneLabel(clone)}</option>
            {/each}
          </select>
        </label>
        <div class="flex justify-end">
          <button
            type="submit"
            class={primaryPillButtonClass}
            disabled={!targets.some((clone) => cloneSelectionKey(clone) === targetKey)}
            >Link Projects</button
          >
        </div>
      </form>
    {/if}
    {#if error}
      <p role="alert" class="text-psx-error-foreground text-xs">{error}</p>
    {/if}
  </div>
</HostDialog>
