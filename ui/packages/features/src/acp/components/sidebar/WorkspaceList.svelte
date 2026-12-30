<script lang="ts">
  import { reorderable } from "@camber/dnd";
  import type { SidebarWorkspace } from "./workspaceOrder";
  import ReorderDragPreview from "./ReorderDragPreview.svelte";
  import { ReorderMotion } from "./ReorderMotion.svelte";
  import ReorderMotionItem from "./ReorderMotionItem.svelte";
  import { fly } from "svelte/transition";
  import type { Snippet } from "svelte";
  import {
    handleWorktreeOutroEnd,
    handleWorktreeOutroStart,
    worktreeExit,
  } from "./rowExitAnimation.svelte";

  interface Props {
    workspaces: SidebarWorkspace[];
    isExiting?: (row: SidebarWorkspace) => boolean;
    children: Snippet<[SidebarWorkspace]>;
    onReorderWorktrees: (
      rows: SidebarWorkspace[],
      from: number,
      to: number,
    ) => void | Promise<void>;
    onWorktreeDragActiveChange: (active: boolean) => void;
  }
  let {
    workspaces,
    children,
    isExiting = () => true,
    onReorderWorktrees,
    onWorktreeDragActiveChange,
  }: Props = $props();
  const worktreeReorderMotion = new ReorderMotion(
    () => workspaces,
    (row) => row.key,
  );
</script>

<div class="pb-1 pt-0.5">
  <div
    use:reorderable={{
      handleSelector: "[data-reorderable-handle]",
      onReorder: (from, to) => onReorderWorktrees(workspaces, from, to),
      onDragStart: (index) => {
        worktreeReorderMotion.handleDragStart(index);
        onWorktreeDragActiveChange(true);
      },
      onDragMove: (detail) => worktreeReorderMotion.handleDragMove(detail),
      onDragEnd: () => {
        worktreeReorderMotion.handleDragEnd();
        onWorktreeDragActiveChange(false);
      },
      onTargetChange: (target) => worktreeReorderMotion.handleTargetChange(target),
    }}
  >
    {#each workspaces as row (row.key)}
      <div
        data-reorderable-item
        class="relative flow-root"
        out:fly|global={worktreeExit(isExiting(row))}
        onoutrostart={(event) => isExiting(row) && handleWorktreeOutroStart(event)}
        onoutroend={handleWorktreeOutroEnd}
      >
        <ReorderMotionItem
          active={worktreeReorderMotion.active}
          source={worktreeReorderMotion.isSource(row)}
          style={worktreeReorderMotion.contentStyle(row)}
        >
          {@render children(row)}
        </ReorderMotionItem>
      </div>
    {/each}
  </div>

  {#if worktreeReorderMotion.preview}
    {@const preview = worktreeReorderMotion.preview}
    <ReorderDragPreview fullRow style={worktreeReorderMotion.previewStyle()}>
      {@render children(preview.item)}
    </ReorderDragPreview>
  {/if}
</div>
