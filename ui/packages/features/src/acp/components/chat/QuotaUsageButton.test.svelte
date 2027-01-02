<script lang="ts">
  import PaneProvider from "./PaneProvider.svelte";
  import QuotaUsageButton from "./QuotaUsageButton.svelte";

  let { visible = true, agentServer = "codex-acp" } = $props<{
    visible?: boolean;
    agentServer?: string;
  }>();
</script>

<PaneProvider isActiveConversation={true} isSelected={visible} isFocused={true} isSurfaceVisible>
  <QuotaUsageButton {agentServer} hasSession={false} turnActive={false} />
</PaneProvider>
