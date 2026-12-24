<script lang="ts">
  import type { WorkspaceHost } from "../hosts/federatedProjects";
  import { remoteConversationKey } from "./remoteConversations";
  import { onDestroy } from "svelte";
  import { cubicIn } from "svelte/easing";
  import { fly } from "svelte/transition";
  import type { ACPConversationSummary } from "../../navTypes";
  import ConversationRow from "./ConversationRow.svelte";
  import {
    getAcpSidebarController,
    type SidebarConversationPreviewTarget,
  } from "./SidebarController.svelte";
  import { rowExitAnimation } from "./rowExitAnimation.svelte";
  import { rowExitDurationMs } from "./rowExitTransition";

  interface Props {
    compact?: boolean;
    session: ACPConversationSummary;
    agentName: string;
    iconUrl?: string;
    selected?: boolean;
    iconClass?: string;
    titleClass?: string;
    iconSize?: number;
    iconSlotSize?: number;
    leadingPaddingClass?: string;
    working?: boolean;
    waitingForUser?: boolean;
    unread?: boolean;
    shortcutHint?: string;
    desktop?: boolean;
    host?: WorkspaceHost;
    showHostIcon?: boolean;
    disabled?: boolean;
    // Read when the row leaves the list, so the exit animation is reserved for
    // rows the user archived rather than rows a search or collapse filtered out.
    isExiting?: () => boolean;
    onOpen: () => void | Promise<void>;
    onArchive?: (event: MouseEvent) => void | Promise<void>;
    onArchiveNow?: (event: MouseEvent) => void | Promise<void>;
    onContextMenu?: (event: MouseEvent) => void;
  }

  let {
    compact = false,
    session,
    agentName,
    iconUrl,
    selected = false,
    iconClass = "text-psx-foreground-secondary",
    titleClass = "",
    iconSize = 14,
    iconSlotSize = iconSize,
    leadingPaddingClass = "pl-2",
    working = false,
    waitingForUser = false,
    unread = false,
    shortcutHint,
    desktop = false,
    host,
    showHostIcon = false,
    disabled = false,
    isExiting,
    onOpen,
    onArchive,
    onArchiveNow,
    onContextMenu,
  }: Props = $props();

  const sidebar = getAcpSidebarController();
  const reviewKey = $derived(
    host ? remoteConversationKey(host.id, session.id) : sidebar.reviewSessionKey(session),
  );
  let rowElement = $state<HTMLDivElement | null>(null);

  // Svelte evaluates transition params when the outro starts, so this reads
  // the caller's exiting state at the moment the row is actually removed. That
  // gate is also what makes the outro safe to mark |global: emptying a group
  // tears down the wrapper around the row list, which would skip a local
  // transition, while collapsing or unmounting the sidebar still resolves to a
  // zero duration and no animation.
  function exitDuration(): number {
    return rowExitDurationMs(isExiting?.() === true);
  }

  // Reports real exit outros to the shared animation state so empty-state
  // copy waits for outroend. The exiting flag is captured at outrostart:
  // delete clears it in a finally that can run before the outro finishes.
  // Svelte can start the same element's outro twice in one removal (observed
  // in the desktop webview), and only the surviving animation dispatches
  // outroend — so each exit is counted at most once.
  let exitOutroCounted = false;

  function handleOutroStart() {
    if (exitOutroCounted || isExiting?.() !== true) return;
    exitOutroCounted = true;
    rowExitAnimation.outroStarted();
  }

  function handleOutroEnd() {
    if (!exitOutroCounted) return;
    exitOutroCounted = false;
    rowExitAnimation.outroEnded();
  }

  function previewTarget(): SidebarConversationPreviewTarget | null {
    if (!rowElement || !reviewKey) return null;
    return {
      kind: "conversation",
      key: reviewKey,
      anchor: rowElement,
      host,
      session,
      agentName,
      iconUrl,
      iconClass,
      iconSize,
      desktop,
    };
  }

  function handlePointerEnter(event: PointerEvent) {
    const target = previewTarget();
    if (target) sidebar.openConversationPreview(target, event);
  }

  function handleContextMenu(event: MouseEvent) {
    sidebar.closeConversationPreview();
    event.stopPropagation();
    onContextMenu?.(event);
  }

  $effect(() => {
    const target = previewTarget();
    if (target) sidebar.refreshConversationPreview(target);
  });

  onDestroy(() => {
    if (rowElement && reviewKey) sidebar.unmountConversationPreviewRow(reviewKey, rowElement);
  });
</script>

<div
  bind:this={rowElement}
  role="presentation"
  out:fly|global={{ x: -32, opacity: 0, duration: exitDuration(), easing: cubicIn }}
  onoutrostart={handleOutroStart}
  onoutroend={handleOutroEnd}
  onpointerenter={handlePointerEnter}
  onpointerleave={() => reviewKey && sidebar.leaveConversationPreview(reviewKey)}
  onpointerdown={() => reviewKey && sidebar.cancelConversationPreviewOpen(reviewKey)}
  class={[
    "outline-hidden group relative flex min-w-0 items-center rounded-[6px]",
    desktop && compact ? "-mx-1 -my-0.5 px-1 py-0.5" : "w-full",
    desktop
      ? "hover:bg-psx-foreground-primary/10"
      : !compact && "hover:bg-psx-menu-hover-background",
    showHostIcon && disabled && "opacity-50",
    selected && desktop && !compact ? "desktop-sidebar-row-selected" : "",
    "text-psx-foreground-primary",
  ]}
>
  <ConversationRow
    {compact}
    current={desktop && selected}
    {session}
    {agentName}
    {host}
    {showHostIcon}
    {disabled}
    {iconUrl}
    {iconClass}
    {titleClass}
    {iconSize}
    {iconSlotSize}
    {leadingPaddingClass}
    {working}
    {waitingForUser}
    {unread}
    {shortcutHint}
    {desktop}
    {onOpen}
    {onArchive}
    {onArchiveNow}
    onContextMenu={handleContextMenu}
  />
</div>
