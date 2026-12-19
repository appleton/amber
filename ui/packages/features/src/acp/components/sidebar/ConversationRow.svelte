<script lang="ts">
  import Icon from "@camber/components/icon";
  import Kbd from "@camber/components/kbd";
  import { formatRelativeTimeWithoutAgo } from "../../shared/time";
  import type { ACPConversationSummary } from "../../navTypes";
  import type { WorkspaceHost } from "../hosts/federatedProjects";
  import HostAppIcon from "../hosts/HostAppIcon.svelte";
  import RegistryAgentIcon from "../RegistryAgentIcon.svelte";
  import StreamingSequenceLoader from "../ui/StreamingSequenceLoader.svelte";
  import RenamableLabel from "./RenamableLabel.svelte";
  import { getAcpSidebarController } from "./SidebarController.svelte";

  interface Props {
    session: ACPConversationSummary;
    agentName: string;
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
    onOpen: () => void | Promise<void>;
    onArchive?: (event: MouseEvent) => void | Promise<void>;
    onArchiveNow?: (event: MouseEvent) => void | Promise<void>;
    onContextMenu?: (event: MouseEvent) => void;
  }

  let {
    session,
    agentName,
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

  const sidebar = getAcpSidebarController();
  const renaming = $derived(sidebar.isRenamingConversation(session.id, host?.id));
  const title = $derived(session.title || "Untitled Conversation");
  // A draft (not-yet-started) conversation has no session id yet.
  const isDraft = $derived(session.sessionId === null);
  const showDraftIcon = $derived(session.draftPromptPresent === true);
  const updatedAtLabel = $derived(
    session.updatedAt ? formatRelativeTimeWithoutAgo(session.updatedAt) : null,
  );

  // Waiting for user input (elicitation / permission prompt) shows an amber dot
  // rather than the working spinner: the agent is blocked on the user, not busy.
  const showTimeColumnIndicator = $derived(working && !waitingForUser);
  const hasStatus = $derived(
    shortcutHint || waitingForUser || working || unread || (!desktop && updatedAtLabel),
  );
  const actionButtonClass =
    "text-psx-foreground-secondary hover:text-psx-foreground-primary outline-hidden focus-visible:outline-psx-focus flex size-6 shrink-0 items-center justify-center rounded-[5px] focus-visible:outline-2 transition-colors duration-200 ease-out";

  let viewport = $state<DOMRectReadOnly>();
  let text = $state<DOMRectReadOnly>();
  const overflow = $derived(text && viewport ? Math.max(0, text.width - viewport.width) : 0);
</script>

<div
  class={[
    "conversation-row relative flex min-w-0 flex-1 select-none items-center rounded-[6px]",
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
    <span class="mr-1.5 inline-flex shrink-0" title={host.name}>
      <HostAppIcon icon={host?.icon} color={host?.color} size={13} />
    </span>
  {/if}
  {#if renaming}
    <!-- py compensates for the input's border box so the row keeps its height. -->
    <div class="flex min-w-0 flex-1 items-center gap-2 py-[5px] text-left">
      {#if !desktop}
        {@render agentIconSlot()}
      {/if}
      <RenamableLabel
        value={title}
        ariaLabel={`Rename ${title}`}
        class={desktop ? "text-[13px]/[16px]" : "text-sm"}
        onSubmit={(name) => sidebar.commitRename(name)}
        onCancel={() => sidebar.cancelRename()}
      />
    </div>
  {:else}
    <button
      type="button"
      data-testid="acp-conversation-row"
      class={[
        "outline-hidden focus-visible:outline-psx-focus flex min-w-0 flex-1 select-none items-center gap-2 rounded-[6px] text-left after:absolute after:inset-0 after:content-[''] focus-visible:outline-2",
        compact ? "h-5 cursor-default" : "py-1.5",
      ]}
      aria-label={host
        ? showHostIcon
          ? `${title} on ${host.name}`
          : title
        : `${title} - ${agentName}`}
      {disabled}
      onclick={() => onOpen()}
      onauxclick={(event) => {
        if (event.button === 1) onArchiveNow?.(event);
      }}
      oncontextmenu={(event) => onContextMenu?.(event)}
    >
      {#if !desktop}
        {@render agentIconSlot()}
      {/if}
      <span
        class={[
          "flex min-w-0 flex-1 items-center gap-1",
          compact ? "text-[12px]/[16px]" : desktop ? "text-[13px]/[16px]" : "text-sm",
          working && !waitingForUser && !desktop && !titleClass && "font-semibold",
          isDraft && "text-psx-foreground-secondary",
          titleClass,
        ]}
      >
        {#if showDraftIcon}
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
    </button>

    <!-- The archive button replaces any status in the same space. Idle titles use the full row. -->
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
      {:else if waitingForUser}
        <span
          class="flex w-4 items-center justify-center group-focus-within:invisible group-hover:invisible"
          role="img"
          aria-label="Waiting for your input"
        >
          <span class="bg-psx-warning-foreground block size-[7px] rounded-full"></span>
        </span>
      {:else if showTimeColumnIndicator}
        <span
          class="text-psx-info-foreground flex size-4 items-center justify-center group-focus-within:invisible group-hover:invisible"
        >
          <StreamingSequenceLoader size={16} ariaLabel="Conversation responding" />
        </span>
      {:else if unread}
        <span
          class="flex w-4 items-center justify-center group-focus-within:invisible group-hover:invisible"
          role="img"
          aria-label="Unread conversation"
        >
          <span class="block size-[7px] rounded-full" style="background: #3794ff;"></span>
        </span>
      {:else if updatedAtLabel && !desktop}
        <span
          class="text-psx-foreground-secondary block text-[13px]/[16px] group-focus-within:invisible group-hover:invisible"
        >
          {updatedAtLabel}
        </span>
      {/if}
      {#if onArchive}
        <div
          class="pointer-events-none absolute inset-y-0 -right-1 flex items-center justify-end gap-0.5 opacity-0 group-focus-within:pointer-events-auto group-focus-within:opacity-100 group-hover:pointer-events-auto group-hover:opacity-100"
        >
          <button
            type="button"
            class={actionButtonClass}
            aria-label={`Archive ${title}`}
            title="Archive Conversation"
            onclick={(event: MouseEvent) => onArchive?.(event)}
          >
            <Icon name="archive" size={14} />
          </button>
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
