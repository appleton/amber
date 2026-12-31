<script lang="ts">
  import Icon from "@camber/components/icon";
  import Kbd from "@camber/components/kbd";
  import type { Snippet } from "svelte";
  import { formatRelativeTimeWithoutAgo } from "../../shared/time";
  import type { ACPConversationSummary } from "../../navTypes";
  import type { WorkspaceHost } from "../hosts/federatedProjects";
  import { HOST_DEFAULT_ICON, hostIconSymbol } from "../hosts/remoteHosts";
  import SystemSymbol from "../ui/SystemSymbol.svelte";
  import RegistryAgentIcon from "../RegistryAgentIcon.svelte";
  import ConversationStatus from "./ConversationStatus.svelte";
  import ConversationTime from "./ConversationTime.svelte";
  import TwoLineLabel, { type LabelIconStyle } from "../ui/TwoLineLabel.svelte";
  import RenamableLabel from "./RenamableLabel.svelte";
  import { getAcpSidebarController } from "./SidebarController.svelte";

  interface Props {
    controller?: ReturnType<typeof getAcpSidebarController>;
    session: ACPConversationSummary;
    agentName: string;
    subtitle?: Snippet;
    iconStyle?: LabelIconStyle;
    iconUrl?: string;
    iconClass?: string;
    titleClass?: string;
    iconSize?: number;
    iconSlotSize?: number;
    leadingPaddingClass?: string;
    compact?: boolean;
    desktop?: boolean;
    host?: WorkspaceHost;
    showHostIcon?: boolean;
    disabled?: boolean;
    working?: boolean;
    waitingForUser?: boolean;
    unread?: boolean;
    // ⌘1–9 hint shown in place of the time column while ⌘ is held.
    shortcutHint?: string;
    onOpen: (event: MouseEvent) => void | Promise<void>;
    onArchive?: (event: MouseEvent) => void | Promise<void>;
    onArchiveNow?: (event: MouseEvent) => void | Promise<void>;
    onContextMenu?: (event: MouseEvent) => void;
  }

  let {
    controller = getAcpSidebarController(),
    session,
    agentName,
    subtitle,
    iconStyle,
    iconUrl,
    iconClass = "text-psx-foreground-secondary",
    titleClass = "",
    iconSize = 14,
    iconSlotSize = iconSize,
    leadingPaddingClass = "pl-2",
    compact = false,
    desktop = false,
    host,
    showHostIcon = false,
    disabled = false,
    working = false,
    waitingForUser = false,
    unread = false,
    shortcutHint,
    onOpen,
    onArchive,
    onArchiveNow,
    onContextMenu,
  }: Props = $props();

  const sidebar = $derived(controller);
  const renaming = $derived(sidebar.isRenamingConversation(session.id, host?.id));
  const title = $derived(session.title || "Untitled Conversation");
  // A draft (not-yet-started) conversation has no session id yet.
  const isDraft = $derived(session.sessionId === null);
  const showDraftIcon = $derived(session.draftPromptPresent === true);
  const timestamp = $derived.by(() => {
    if (desktop || (subtitle && showDraftIcon)) return;
    return subtitle ? (session.lastTurnEndedAt ?? session.updatedAt) : session.updatedAt;
  });

  const hasStatus = $derived(shortcutHint || waitingForUser || working || unread || timestamp);
  const actionButtonClass =
    "text-psx-foreground-secondary hover:text-psx-foreground-primary outline-hidden focus-visible:outline-psx-focus flex size-6 cursor-default shrink-0 items-center justify-center rounded-[5px] focus-visible:outline-2 transition-colors duration-200 ease-out";

  let viewport = $state<DOMRectReadOnly>();
  let text = $state<DOMRectReadOnly>();
  const overflow = $derived(text && viewport ? Math.max(0, text.width - viewport.width) : 0);
</script>

<div
  class={[
    "conversation-row relative flex min-w-0 flex-1 cursor-default select-none items-center rounded-[6px]",
    !compact && "pr-2",
    leadingPaddingClass,
  ]}
>
  {#snippet agentIconSlot()}
    <span
      class="sidebar-agent-icon-slot"
      style={`--sidebar-agent-icon-size: ${iconSize}px; --sidebar-agent-icon-slot-size: ${iconSlotSize}px;`}
      aria-hidden="true"
    >
      <RegistryAgentIcon {iconUrl} size={iconSize} class={iconClass} />
    </span>
  {/snippet}
  {#if showHostIcon && host}
    {@const icon = host.icon ?? HOST_DEFAULT_ICON}
    <span class="text-psx-foreground-secondary mr-1.5 inline-flex shrink-0" title={host.name}>
      <SystemSymbol name={hostIconSymbol(icon)} fallback={icon} size={13} />
    </span>
  {/if}
  {#snippet conversationTitle()}
    <span
      class={[
        "flex min-w-0 items-center gap-1",
        desktop ? "text-[13px]/[16px]" : subtitle ? "text-sm/[18px]" : "text-sm",
        working && !waitingForUser && !desktop && !titleClass && "font-semibold",
        isDraft && "text-psx-foreground-secondary",
        titleClass,
      ]}
    >
      {#if showDraftIcon && !desktop && !subtitle}
        <Icon name="pencil" size={12} class="shrink-0" role="img" aria-label="Unsent draft" />
      {/if}
      <span
        class="min-w-0 overflow-hidden whitespace-nowrap"
        bind:contentRect={viewport}
        class:truncated={overflow > 0}
        style:--overflow-px={overflow || undefined}
      >
        <span class="block w-max" bind:contentRect={text}>{title}</span>
      </span>
    </span>
  {/snippet}
  {#snippet renameInput()}
    <RenamableLabel
      value={title}
      ariaLabel={`Rename ${title}`}
      class={desktop ? "text-[13px]/[16px]" : "text-sm"}
      onSubmit={(name) => sidebar.commitRename(name)}
      onCancel={() => sidebar.cancelRename()}
    />
  {/snippet}
  {#snippet detailedLabel(detail: Snippet)}
    <TwoLineLabel {iconStyle}>
      {#snippet icon(size)}
        <RegistryAgentIcon {iconUrl} {size} class={iconClass} />
      {/snippet}
      {#snippet primary()}
        {#if renaming}
          <span class="flex min-w-0">{@render renameInput()}</span>
        {:else}
          {@render conversationTitle()}
        {/if}
      {/snippet}
      {#snippet secondary()}
        <span
          class="text-psx-foreground-secondary flex min-w-0 items-baseline gap-1 overflow-hidden"
        >
          {@render detail()}
        </span>
      {/snippet}
    </TwoLineLabel>
  {/snippet}
  {#if renaming}
    {#if subtitle}
      <div class="flex min-w-0 flex-1 py-1.5">{@render detailedLabel(subtitle)}</div>
    {:else}
      <!-- py compensates for the input's border box so the row keeps its height. -->
      <div class="flex min-w-0 flex-1 items-center gap-2 py-[5px] text-left">
        {#if !desktop}
          {@render agentIconSlot()}
        {/if}
        {@render renameInput()}
      </div>
    {/if}
  {:else}
    <button
      type="button"
      data-testid="acp-conversation-row"
      class={[
        "outline-hidden focus-visible:outline-psx-focus flex min-w-0 flex-1 cursor-default select-none items-center gap-2 rounded-[6px] text-left after:absolute after:inset-0 after:content-[''] focus-visible:outline-2",
        compact ? "h-5 cursor-default" : "py-1.5",
      ]}
      aria-label={host
        ? showHostIcon
          ? `${title} on ${host.name}`
          : title
        : `${title} - ${agentName}`}
      {disabled}
      onclick={onOpen}
      onauxclick={(event) => {
        if (event.button === 1) onArchiveNow?.(event);
      }}
      oncontextmenu={(event) => onContextMenu?.(event)}
    >
      {#if subtitle}
        {@render detailedLabel(subtitle)}
      {:else}
        {#if !desktop}
          {@render agentIconSlot()}
        {/if}
        <span class="min-w-0 flex-1">{@render conversationTitle()}</span>
      {/if}
      {#if desktop && showDraftIcon}
        <!-- The pencil and button gap take the same space as the working indicator. -->
        <span
          class={[
            "text-psx-foreground-secondary flex w-4 shrink-0 justify-center",
            !hasStatus && "group-focus-within:hidden group-hover:hidden",
          ]}
        >
          <Icon name="pencil" size={12} role="img" aria-label="Unsent draft" />
        </span>
      {/if}
    </button>
  {/if}

  {#snippet archiveButton()}
    <button
      type="button"
      class={[
        actionButtonClass,
        subtitle && "hover:bg-psx-highlight-border/15 pointer-events-auto -mr-1",
      ]}
      aria-label={`Archive ${title}`}
      title="Archive Conversation"
      onclick={(event: MouseEvent) => onArchive?.(event)}
    >
      <Icon name="archive" size={14} />
    </button>
  {/snippet}

  {#if subtitle}
    <div
      class="pointer-events-none relative z-10 ml-2 grid min-w-4 shrink-0 grid-rows-[18px_16px] items-center justify-items-end"
    >
      <span class="text-psx-foreground-secondary flex items-center gap-1">
        {#if showDraftIcon}
          <Icon name="pencil" size={12} role="img" aria-label="Unsent draft" />
        {/if}
        {#if waitingForUser || working || unread}
          <ConversationStatus {waitingForUser} {working} {unread} />
        {:else if timestamp}
          <ConversationTime {timestamp} />
        {/if}
      </span>
      {#if onArchive}
        {@render archiveButton()}
      {/if}
    </div>
  {:else if !renaming}
    <!-- In the sidebar, Archive replaces the status on hover. -->
    <div
      class={[
        "pointer-events-none relative z-10 flex shrink-0 items-center justify-end group-focus-within:min-w-6 group-hover:min-w-6",
        hasStatus && "min-w-6 pl-1",
      ]}
    >
      {#if shortcutHint}
        <Kbd
          label={shortcutHint}
          class="text-psx-foreground-secondary text-[11px]/[16px] group-focus-within:invisible group-hover:invisible"
          aria-hidden="true"
        />
      {:else if waitingForUser || working || unread}
        <span class="group-focus-within:invisible group-hover:invisible">
          <ConversationStatus {waitingForUser} {working} {unread} />
        </span>
      {:else if timestamp}
        <span
          class="text-psx-foreground-secondary block text-[13px]/[16px] group-focus-within:invisible group-hover:invisible"
        >
          {formatRelativeTimeWithoutAgo(timestamp)}
        </span>
      {/if}
      {#if onArchive}
        <div
          class="pointer-events-none absolute inset-y-0 -right-1 flex items-center justify-end gap-0.5 opacity-0 group-focus-within:pointer-events-auto group-focus-within:opacity-100 group-hover:pointer-events-auto group-hover:opacity-100"
        >
          {@render archiveButton()}
        </div>
      {/if}
    </div>
  {/if}
</div>

<style lang="postcss">
  .truncated {
    --title-fade: 12px;
    mask-image: linear-gradient(to left, transparent, black var(--title-fade));
  }

  @media (hover: hover) and (prefers-reduced-motion: no-preference) {
    .conversation-row:hover .truncated {
      /* Keep the reading speed at 32px/s, regardless of the hidden length. */
      --title-timing: calc(var(--overflow-px) * 1s / 32) 500ms forwards;
      animation: title-edges step-end var(--title-timing);
    }

    .conversation-row:hover .truncated > span {
      animation: slide-title linear var(--title-timing);
    }
  }

  @keyframes slide-title {
    to {
      transform: translateX(calc(-1px * var(--overflow-px)));
    }
  }

  @keyframes title-edges {
    from {
      mask-image: linear-gradient(
        to right,
        transparent,
        black var(--title-fade),
        black calc(100% - var(--title-fade)),
        transparent
      );
    }
    to {
      mask-image: linear-gradient(to right, transparent, black var(--title-fade));
    }
  }

  .sidebar-agent-icon-slot {
    display: inline-flex;
    width: var(--sidebar-agent-icon-slot-size, var(--sidebar-agent-icon-size));
    height: var(--sidebar-agent-icon-slot-size, var(--sidebar-agent-icon-size));
    flex: 0 0 auto;
    align-items: center;
    justify-content: center;
    line-height: 0;
  }
</style>
