<script module lang="ts">
  import { defineMeta } from "@storybook/addon-svelte-csf";
  import DesktopAppIconSelect from "./DesktopAppIconSelect.svelte";

  const { Story } = defineMeta({
    component: DesktopAppIconSelect,
    args: { value: "default" },
  });
</script>

<Story name="Default" />
<Story name="Alternate" args={{ value: "plain" }} />
<Story name="Disabled" args={{ disabled: true }} />
