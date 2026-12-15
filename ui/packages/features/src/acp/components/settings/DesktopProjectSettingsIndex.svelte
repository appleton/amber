<script lang="ts">
  import Icon from "@camber/components/icon";
  import { untrack } from "svelte";
  import { SvelteMap, SvelteSet } from "svelte/reactivity";
  import { slide } from "svelte/transition";
  import { compareWorktreesByDisplayOrder } from "../../navTypes";
  import { getACPProjectRepo } from "../../features/ProjectRepository.svelte";
  import { appState } from "../../hostAdapter";
  import { shortenHomeDirectoryInText } from "../../shared/paths";
  import HostAppIcon from "../hosts/HostAppIcon.svelte";
  import {
    groupFederatedProjects,
    LOCAL_WORKSPACE_HOST,
    type FederatedProject,
    type HostedWorkspace,
  } from "../hosts/federatedProjects";
  import ProjectIcon from "../ui/ProjectIcon.svelte";
  import DesktopProjectSettingsCheckout from "./DesktopProjectSettingsCheckout.svelte";
  import DesktopSettingsPanelFrame from "./DesktopSettingsPanelFrame.svelte";
  import SettingsSection from "./SettingsSection.svelte";
  import { SETTINGS_NAV_ITEMS } from "./settingsSections";

  interface Props {
    expandedProjectPath?: string | null;
    expandedProjectHostId?: string;
    embedded?: boolean;
    federatedProjects?: readonly FederatedProject[];
  }

  let {
    expandedProjectPath = null,
    expandedProjectHostId = LOCAL_WORKSPACE_HOST,
    embedded = false,
    federatedProjects = [],
  }: Props = $props();

  const projects = getACPProjectRepo();
  const projectSettingsNavItem = SETTINGS_NAV_ITEMS["project-settings"];
  const expanded = new SvelteSet<string>();
  const selectedCheckouts = new SvelteMap<string, string>();
  const removedCheckouts = new SvelteSet<string>();
  const saving = new SvelteSet<string>();
  const checkoutViews = new Map<string, ReturnType<typeof DesktopProjectSettingsCheckout>>();

  type ProjectGroup = { key: string; roots: [HostedWorkspace, ...HostedWorkspace[]] };

  const rootProjects = $derived.by(() => {
    const localGroups = groupFederatedProjects(projects.projects, []);
    const localRoots = new Map(
      localGroups.flatMap(({ workspaces }) =>
        workspaces.filter(({ project }) => !project.isWorktree).map((root) => [root.key, root]),
      ),
    );
    const groups: ProjectGroup[] = [];
    for (const group of federatedProjects) {
      const roots = group.workspaces.flatMap((root): HostedWorkspace[] => {
        if (root.project.isWorktree || removedCheckouts.has(checkoutIdentity(root))) return [];
        if (root.host.id !== LOCAL_WORKSPACE_HOST) return [root];
        const local = localRoots.get(root.key);
        localRoots.delete(root.key);
        return local ? [local] : [];
      });
      const [first, ...rest] = roots;
      if (first) groups.push({ key: group.key, roots: [first, ...rest] });
    }
    for (const root of localRoots.values()) {
      groups.push({ key: root.key, roots: [root] });
    }
    return groups.sort((a, b) =>
      compareWorktreesByDisplayOrder(a.roots[0].project, b.roots[0].project),
    );
  });

  const requestedCheckout = $derived(
    rootProjects
      .flatMap(({ roots }) => roots)
      .find(
        ({ host, project }) =>
          host.id === expandedProjectHostId && project.path === expandedProjectPath,
      )?.key,
  );

  // Run when the requested checkout or its group first becomes available.
  const requestedGroup = $derived(
    rootProjects.find(({ roots }) => roots.some(({ key }) => key === requestedCheckout))?.key,
  );
  $effect(() => {
    const group = requestedGroup;
    const checkout = requestedCheckout;
    if (group && checkout) {
      untrack(() => {
        selectedCheckouts.set(group, checkout);
        expanded.add(group);
      });
    }
  });

  function checkoutIdentity({ key, project }: HostedWorkspace) {
    return JSON.stringify([key, project.workspaceId ?? project.createdAt]);
  }

  async function afterSaving(key: string, action: () => void) {
    if (saving.has(key)) return;
    const view = checkoutViews.get(key);
    if (!view) {
      action();
      return;
    }
    saving.add(key);
    try {
      if ((await view.savePendingChanges()) && checkoutViews.get(key) === view) action();
    } finally {
      saving.delete(key);
    }
  }

  function displayPath({ host, project }: HostedWorkspace) {
    const home = host.id === LOCAL_WORKSPACE_HOST ? $appState.homeDirectory : host.homeDirectory;
    return shortenHomeDirectoryInText(project.path, home);
  }
</script>

{#snippet projectSettingsIndexContent()}
  <div class="settings-section-stack">
    {#if rootProjects.length === 0}
      <SettingsSection title="Projects" subtitle="No projects are configured.">
        <p class="text-psx-foreground-secondary px-3 pb-3 pt-3 text-[13px]/[18px]">
          No projects yet.
        </p>
      </SettingsSection>
    {:else}
      {#each rootProjects as { key, roots } (key)}
        {@const project = roots[0].project}
        {@const selected =
          roots.find((checkout) => checkout.key === selectedCheckouts.get(key)) ?? roots[0]}
        {#snippet projectTitleIcon()}
          <ProjectIcon dataUrl={project.icon?.dataUrl} />
        {/snippet}
        {#snippet projectPaths()}
          <span class="flex flex-wrap items-center gap-x-2 gap-y-1">
            {#each roots as checkout, index (checkout.key)}
              {@const { host, project: root } = checkout}
              <span class="inline-flex min-w-0 max-w-full items-center gap-1.5">
                {#if index > 0}
                  <span class="text-psx-foreground-tertiary mr-0.5" aria-hidden="true">•</span>
                {/if}
                {#if host.id !== LOCAL_WORKSPACE_HOST}
                  <HostAppIcon icon={host.icon} color={host.color} size={14} />
                  <span class="wrap-anywhere font-medium">{host.name}</span>
                {/if}
                <span class="wrap-anywhere font-mono" title={root.path}>
                  {displayPath(checkout)}
                </span>
              </span>
            {/each}
          </span>
        {/snippet}
        <SettingsSection
          title={project.name}
          titleIcon={project.icon ? projectTitleIcon : undefined}
          subtitle={projectPaths}
        >
          <button
            type="button"
            class="text-psx-foreground-primary outline-hidden hover:bg-psx-menu-hover-background/50 focus-visible:outline-psx-focus flex min-h-10 w-full items-center gap-2 px-3 py-2 text-left transition duration-200 focus-visible:outline-2"
            aria-label="{expanded.has(key) ? 'Hide' : 'Show'} settings for {project.name}"
            aria-expanded={expanded.has(key)}
            disabled={saving.has(key)}
            onclick={() =>
              afterSaving(key, () => {
                if (expanded.has(key)) expanded.delete(key);
                else expanded.add(key);
              })}
          >
            <Icon
              name="chevron"
              size={16}
              class={[
                "text-psx-foreground-tertiary shrink-0 transition-transform",
                expanded.has(key) ? "" : "rotate-[-90deg]",
              ]}
            />
            <span class="min-w-0 text-[12px]/[18px]">
              {expanded.has(key) ? "Hide settings" : "Show settings"}
            </span>
          </button>

          {#if expanded.has(key)}
            <div class="outline-psx-border outline" transition:slide={{ duration: 160 }}>
              {#if roots.length > 1}
                <label
                  class="border-psx-border flex flex-wrap items-center gap-2 border-b px-3 py-3 text-[13px]"
                >
                  <span>Checkout</span>
                  <select
                    class="border-psx-border bg-psx-input-background text-psx-foreground-primary focus-visible:outline-psx-focus min-w-0 max-w-full cursor-default rounded-[6px] border px-2 py-1 text-[12px]"
                    value={selected.key}
                    disabled={saving.has(key)}
                    onchange={async (event) => {
                      const picker = event.currentTarget;
                      const next = picker.value;
                      await afterSaving(key, () => selectedCheckouts.set(key, next));
                      if (picker.isConnected) picker.value = selected.key;
                    }}
                  >
                    {#each roots as checkout (checkout.key)}
                      <option value={checkout.key}
                        >{checkout.host.name} · {displayPath(checkout)}{checkout.host.online
                          ? ""
                          : " (offline)"}</option
                      >
                    {/each}
                  </select>
                </label>
              {/if}
              {#key checkoutIdentity(selected)}
                <DesktopProjectSettingsCheckout
                  bind:this={
                    () => checkoutViews.get(key),
                    (view) => {
                      if (view) checkoutViews.set(key, view);
                      else checkoutViews.delete(key);
                    }
                  }
                  checkout={selected}
                  onRemoved={() => {
                    if (selected.host.id !== LOCAL_WORKSPACE_HOST) {
                      removedCheckouts.add(checkoutIdentity(selected));
                    }
                  }}
                />
              {/key}
            </div>
          {/if}
        </SettingsSection>
      {/each}
    {/if}
  </div>
{/snippet}

{#if embedded}
  {@render projectSettingsIndexContent()}
{:else}
  <DesktopSettingsPanelFrame
    title={projectSettingsNavItem.label}
    breadcrumbs={[{ label: projectSettingsNavItem.label, icon: projectSettingsNavItem.icon }]}
  >
    {@render projectSettingsIndexContent()}
  </DesktopSettingsPanelFrame>
{/if}
