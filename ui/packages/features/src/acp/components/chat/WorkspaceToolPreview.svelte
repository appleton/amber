<script lang="ts">
  import Icon from "@camber/components/icon";
  import { Spinner } from "@camber/components/spinner";
  import type { ConversationPreviewTool } from "@camber/helperapi/schemas";
  import { flip } from "svelte/animate";
  import { fly } from "svelte/transition";
  import { shortenDirectoryPathsInText } from "../../shared/paths";
  import { previewShellTool } from "../../shellToolOverride";
  import { getToolKindIcon } from "../shared/toolIcon";

  let {
    tools,
    path,
    name,
    homeDirectory,
  }: {
    tools: ConversationPreviewTool[];
    path: string;
    name: string;
    homeDirectory?: string;
  } = $props();

  const folders = $derived([{ path, name, index: 0 }]);
  const reducedMotion = globalThis.matchMedia?.("(prefers-reduced-motion: reduce)").matches;
  const duration = reducedMotion ? 0 : 180;
</script>

<span
  role="list"
  aria-label="Recent tool calls"
  class="text-psx-foreground-secondary flex h-[34px] min-w-0 flex-col-reverse items-start gap-0.5 overflow-hidden"
>
  <!-- Keep one extra chip above the clip so the outgoing call slides out. -->
  {#each tools.slice(0, 3) as tool, i (tool.toolCallId)}
    {@const display = previewShellTool(tool.title) ?? tool}
    {@const running = tool.status === "pending" || tool.status === "in_progress"}
    {@const failed = tool.status === "failed"}
    {@const label = shortenDirectoryPathsInText(
      display.title || display.kind || "Tool",
      folders,
      homeDirectory,
    )}
    <span
      role="listitem"
      aria-hidden={i > 1}
      animate:flip={{ duration }}
      in:fly={{ y: 18, duration }}
      class={[
        "max-w-1/3 flex h-4 shrink-0 items-center gap-1 rounded-full",
        tools.length === 1 && "my-auto",
        running && "text-psx-foreground-primary",
        failed && "text-psx-error-foreground",
      ]}
    >
      {#if running && !reducedMotion}
        <Spinner aria-hidden size={11} class="shrink-0" />
      {:else}
        <Icon name={failed ? "alert" : getToolKindIcon(display.kind)} size={12} class="shrink-0" />
      {/if}
      <span class="truncate">{label}</span>
      {#if tool.status}
        <span class="sr-only">{tool.status.replaceAll("_", " ")}</span>
      {/if}
    </span>
  {/each}
</span>
