<script lang="ts">
  import Icon from "@camber/components/icon";
  import { reorderable } from "@camber/dnd";
  import type { SidebarWorkspace } from "./workspaceOrder";
  import { getAcpSidebarController } from "./SidebarController.svelte";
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
  const sidebar = getAcpSidebarController();
  const worktreeReorderMotion = new ReorderMotion(
    () => workspaces,
    (row) => row.key,
    28,
  );
</script>

<div class="pb-1 pl-1 pt-0.5">
  <div
    class="ml-[11.5px] pl-[14px]"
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
    {#each workspaces as row, index (row.key)}
      <div
        data-reorderable-item
        class={[
          "desktop-conversation-connector before:border-psx-border relative before:pointer-events-none before:absolute before:-left-[14px] before:top-0 before:content-['']",
          index === workspaces.length - 1
            ? "before:h-[14px] before:w-[10px] before:rounded-bl-[5px] before:border-b before:border-l"
            : "before:bottom-0 before:border-l",
        ]}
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
    {@const host = preview.item.remote?.host}
    <ReorderDragPreview style={worktreeReorderMotion.previewStyle()}>
      <Icon name="git-branch" size={13} class="text-psx-foreground-secondary shrink-0" />
      <span class="min-w-0 truncate"
        >{preview.item.project.isWorktree
          ? preview.item.project.nickname || preview.item.project.name
          : sidebar.checkoutName(preview.item.project.path, host?.id)}</span
      >
    </ReorderDragPreview>
  {/if}
</div>
