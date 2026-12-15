<script lang="ts">
  import type { FederatedProject } from "../hosts/federatedProjects";
  import DesktopProjectSettingsIndex from "./DesktopProjectSettingsIndex.svelte";
  import DesktopSettingsPanelFrame from "./DesktopSettingsPanelFrame.svelte";
  import { SETTINGS_NAV_ITEMS } from "./settingsSections";

  interface Props {
    projectPath?: string | null;
    projectHostId?: string;
    federatedProjects?: readonly FederatedProject[];
  }

  let { projectPath = null, projectHostId, federatedProjects }: Props = $props();

  const projectSettingsNavItem = SETTINGS_NAV_ITEMS["project-settings"];
</script>

<DesktopSettingsPanelFrame
  title={projectSettingsNavItem.label}
  breadcrumbs={[{ label: projectSettingsNavItem.label, icon: projectSettingsNavItem.icon }]}
>
  <DesktopProjectSettingsIndex
    expandedProjectPath={projectPath}
    expandedProjectHostId={projectHostId}
    {federatedProjects}
    embedded
  />
</DesktopSettingsPanelFrame>
