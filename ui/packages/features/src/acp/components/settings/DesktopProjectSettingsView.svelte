<script lang="ts">
  import type { FederatedProject } from "../hosts/federatedProjects";
  import DesktopProjectSettingsIndex from "./DesktopProjectSettingsIndex.svelte";
  import DesktopSettingsPanelFrame from "./DesktopSettingsPanelFrame.svelte";
  import { SETTINGS_NAV_ITEMS } from "./settingsSections";

  interface Props {
    projectPath?: string | null;
    federatedProjects?: readonly FederatedProject[];
  }

  let { projectPath = null, federatedProjects }: Props = $props();

  const projectSettingsNavItem = SETTINGS_NAV_ITEMS["project-settings"];
</script>

<DesktopSettingsPanelFrame
  title={projectSettingsNavItem.label}
  breadcrumbs={[{ label: projectSettingsNavItem.label, icon: projectSettingsNavItem.icon }]}
>
  <DesktopProjectSettingsIndex expandedProjectPath={projectPath} {federatedProjects} embedded />
</DesktopSettingsPanelFrame>
