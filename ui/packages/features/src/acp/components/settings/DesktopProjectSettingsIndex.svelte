<script lang="ts">
  import Icon from "@camber/components/icon";
  import { untrack } from "svelte";
  import { slide } from "svelte/transition";
  import { compareWorktreesByDisplayOrder } from "../../navTypes";
  import { getACPProjectRepo } from "../../features/ProjectRepository.svelte";
  import { appState } from "../../hostAdapter";
  import { shortenHomeDirectoryInText } from "../../shared/paths";
  import HostAppIcon from "../hosts/HostAppIcon.svelte";
  import {
    LOCAL_WORKSPACE_HOST,
    type FederatedProject,
    type HostedWorkspace,
  } from "../hosts/federatedProjects";
  import ProjectSettingsView from "../ProjectSettingsView.svelte";
  import ProjectIcon from "../ui/ProjectIcon.svelte";
  import DesktopSettingsPanelFrame from "./DesktopSettingsPanelFrame.svelte";
  import SettingsSection from "./SettingsSection.svelte";
  import { SETTINGS_NAV_ITEMS } from "./settingsSections";

  interface Props {
    expandedProjectPath?: string | null;
    embedded?: boolean;
    federatedProjects?: readonly FederatedProject[];
  }

  let { expandedProjectPath = null, embedded = false, federatedProjects = [] }: Props = $props();

  const projects = getACPProjectRepo();
  const projectSettingsNavItem = SETTINGS_NAV_ITEMS["project-settings"];

  let rootProjects = $derived(
    projects.projects.filter((project) => !project.isWorktree).sort(compareWorktreesByDisplayOrder),
  );
  const remoteRootsByPath = $derived.by(() => {
    const byPath = new Map<string, HostedWorkspace[]>();
    for (const group of federatedProjects) {
      const roots = group.workspaces.filter(({ project }) => !project.isWorktree);
      const remote = roots.filter(({ host }) => host.id !== LOCAL_WORKSPACE_HOST);
      for (const { host, project } of roots) {
        if (host.id === LOCAL_WORKSPACE_HOST) byPath.set(project.path, remote);
      }
    }
    return byPath;
  });
  let expandedProjectPaths = $state<string[]>([]);

  // Auto-expand only when the requested project changes, so the section stays
  // collapsible afterwards; tracking expandedProjectPaths here would re-expand
  // it on every collapse.
  $effect(() => {
    const path = expandedProjectPath;
    if (!path) return;
    untrack(() => {
      if (!expandedProjectPaths.includes(path)) {
        expandedProjectPaths = [...expandedProjectPaths, path];
      }
    });
  });

  function toggleProject(path: string) {
    expandedProjectPaths = expandedProjectPaths.includes(path)
      ? expandedProjectPaths.filter((expandedPath) => expandedPath !== path)
      : [...expandedProjectPaths, path];
  }

  function isProjectExpanded(path: string) {
    return expandedProjectPaths.includes(path);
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
      {#each rootProjects as project (project.path)}
        {#snippet projectTitleIcon()}
          <ProjectIcon dataUrl={project.icon?.dataUrl} />
        {/snippet}
        {#snippet projectPaths()}
          <span class="flex flex-wrap items-center gap-x-2 gap-y-1">
            <span class="wrap-anywhere font-mono" title={project.path}>
              {shortenHomeDirectoryInText(project.path, $appState.homeDirectory)}
            </span>
            {#each remoteRootsByPath.get(project.path) ?? [] as { host, project: checkout, key } (key)}
              <span class="inline-flex min-w-0 max-w-full items-center gap-1.5">
                <span class="text-psx-foreground-tertiary mr-0.5" aria-hidden="true">•</span>
                <HostAppIcon icon={host.icon} color={host.color} size={14} />
                <span class="wrap-anywhere font-medium">{host.name}</span>
                <span class="wrap-anywhere font-mono" title={checkout.path}>
                  {shortenHomeDirectoryInText(checkout.path, host.homeDirectory)}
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
            aria-label="{isProjectExpanded(project.path)
              ? 'Hide'
              : 'Show'} settings for {project.name}"
            aria-expanded={isProjectExpanded(project.path)}
            onclick={() => toggleProject(project.path)}
          >
            <Icon
              name="chevron"
              size={16}
              class={[
                "text-psx-foreground-tertiary shrink-0 transition-transform",
                isProjectExpanded(project.path) ? "" : "rotate-[-90deg]",
              ]}
            />
            <span class="min-w-0 text-[12px]/[18px]">
              {isProjectExpanded(project.path) ? "Hide settings" : "Show settings"}
            </span>
          </button>

          {#if isProjectExpanded(project.path)}
            <div class="outline-psx-border outline" transition:slide={{ duration: 160 }}>
              <ProjectSettingsView
                projectPath={project.path}
                projectName={project.name}
                embeddedDesktopContent
              />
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
