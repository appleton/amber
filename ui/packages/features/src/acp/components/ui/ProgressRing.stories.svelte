<script module lang="ts">
  import { defineMeta } from "@storybook/addon-svelte-csf";
  import ProgressRing from "./ProgressRing.svelte";

  const { Story } = defineMeta({
    component: ProgressRing,
    args: { label: "Conversation responding" },
  });
</script>

<Story name="Sidebar row">
  {#snippet template(args)}
    <div class="bg-psx-chrome text-psx-foreground-secondary w-[280px] p-3">
      <div class="flex items-center gap-2 rounded-[6px] px-2 py-1.5">
        <span>✦</span>
        <span class="text-psx-foreground-primary flex-1 truncate text-[13px]/[16px] font-medium">
          My conversation title…
        </span>
        <span class="flex size-4 items-center justify-center">
          <ProgressRing {...args} />
        </span>
      </div>
      <div class="flex items-center gap-2 rounded-[6px] px-2 py-1.5">
        <span>✦</span>
        <span class="flex-1 truncate text-[13px]/[16px]">Refactor the auth guard</span>
        <span class="min-w-[44px] text-right text-[12px]">3m</span>
      </div>
    </div>
  {/snippet}
</Story>

<Story name="Pending GitHub check" args={{ color: "#d99a00", label: "Check running" }} />
