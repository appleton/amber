<script lang="ts" module>
  import type { GitHubColorMode, GitHubPRStatus } from "../../github/githubStatus";
  import type { ACPConversationSummary } from "../../navTypes";
  import type { AcpSidebarController } from "../sidebar/SidebarController.svelte";
  import type { WorkspaceHost } from "../hosts/federatedProjects";

  export interface BranchRename {
    selectionStart?: number;
    branch: string;
    submit: (newBranch: string) => Promise<void>;
  }

  export interface WorkspaceActions {
    sidebar: AcpSidebarController;
    host?: WorkspaceHost;
    branch?: string;
    branchContextMenu?: (event: MouseEvent, rename: (edit: BranchRename) => void) => void;
    githubStatus?: GitHubPRStatus;
    githubColorMode: GitHubColorMode;
    conversationExit: (id: string) => "pending-archive" | "archiving" | "deleting" | undefined;
    cancelPendingArchive?: (id: string) => void;
    archive: (row: ACPConversationSummary, event: Event, immediate?: boolean) => void;
    contextMenu: (row: ACPConversationSummary, event: MouseEvent) => void;
  }
</script>

<script lang="ts">
  import Icon from "@camber/components/icon";
  import type { GitStatusOutput } from "@camber/helperapi";
  import { tick } from "svelte";
  import { SvelteSet } from "svelte/reactivity";
  import { getUnknownErrorMessage } from "@camber/lib/errors";
  import { InfoMessageType } from "@camber/rpc";
  import { getACPContext } from "../../features/SessionRepository.svelte";
  import { mergeConfigSelections } from "../../features/session/configOptions";
  import { dedupeConversationSummaries } from "../../navTypes";
  import { getHostScope } from "../../hostScope";
  import { shortenHomeDirectoryInText } from "../../shared/paths";
  import HostAppIcon from "../hosts/HostAppIcon.svelte";
  import HostStatusDot from "../hosts/HostStatusDot.svelte";
  import { localHost } from "../hosts/federatedProjects";
  import { conversationTree, type ConversationNode } from "../../conversationDescendants";
  import {
    collectSubagentReferences,
    subagentStatusIsRunning,
    type SubagentSummary,
  } from "../../subagents";
  import ConversationRow from "../sidebar/ConversationRow.svelte";
  import ConversationTime from "../sidebar/ConversationTime.svelte";
  import { rowExit } from "../sidebar/rowExitAnimation.svelte";
  import RegistryAgentIcon from "../RegistryAgentIcon.svelte";
  import { workspacePreviews } from "./workspacePreviews.svelte";
  import WorkspaceToolPreview from "./WorkspaceToolPreview.svelte";
  import WorkspaceGitSummary from "./WorkspaceGitSummary.svelte";
  import {
    effortDisplayName,
    effortValueName,
    fastToggleState,
    promptConfigKind,
    selectedValueName,
  } from "./menus/config/configOptions";
  import type { LabelIconStyle } from "../ui/TwoLineLabel.svelte";
  import RenamableLabel from "../sidebar/RenamableLabel.svelte";
  import { remoteRowState } from "../sidebar/remoteConversations";
  import type { DesktopFilesTreeActionRPC } from "./desktopFilesTreeActions";
  import {
    showDesktopSystemContextMenu,
    type DesktopSystemContextMenuItem,
  } from "./desktopSystemContextMenu";

  let {
    name,
    path,
    shortcutsActive = true,
    iconStyle,
    openFiles,
    openTerminal,
    actions,
    sessions,
    collapsedSubagents = new SvelteSet<string>(),
    archive: archived,
    restore,
    git,
    reviewDiff,
    open,
    openSubagent,
    create,
  }: {
    name: string;
    path: string;
    shortcutsActive?: boolean;
    iconStyle?: LabelIconStyle;
    openFiles: () => void;
    openTerminal: () => void;
    actions?: WorkspaceActions;
    sessions: ACPConversationSummary[];
    collapsedSubagents?: SvelteSet<string>;
    archive: ACPConversationSummary[];
    restore: (session: ACPConversationSummary) => Promise<ACPConversationSummary | undefined>;
    git?: GitStatusOutput;
    reviewDiff: () => void;
    open: (id: string, background: boolean) => void;
    openSubagent: (id: string, agent: SubagentSummary, background: boolean) => void;
    create: () => void;
  } = $props();
  const { appState, rpc } = getHostScope();
  const acp = getACPContext();
  const host = $derived(actions?.host ?? localHost);
  let editing = $state<BranchRename>();
  const restoring = new SvelteSet<string>();
  const subagentIconSize = 12;
  let archiveExpanded = $state(false);
  let page: HTMLDivElement;
  // A stationary pointer can still match :hover when returning to Home.
  let pointerMoved = $state(false);

  function conversationButtons() {
    // Svelte keeps outgoing threads in the DOM but marks them inert.
    return Array.from(
      page.querySelectorAll<HTMLButtonElement>(
        "button[data-home-conversation]:enabled:not([inert] *)",
      ),
    );
  }

  async function navigateConversations(event: KeyboardEvent) {
    if (
      !shortcutsActive ||
      event.defaultPrevented ||
      event.isComposing ||
      event.metaKey ||
      event.ctrlKey ||
      event.altKey ||
      event.shiftKey
    )
      return;
    const down = event.key === "ArrowDown" || event.key === "j";
    const up = event.key === "ArrowUp" || event.key === "k";
    const expand = event.key === "ArrowRight" || event.key === "l";
    const collapse = event.key === "ArrowLeft" || event.key === "h";
    if (!down && !up && !expand && !collapse && event.key !== "Enter" && event.key !== "e") return;

    // Tab selection can leave focus on the content wrapper or the document.
    // Leave other panes, editors, menus and dialogs in charge of their keys.
    const target = event.target instanceof Element ? event.target : document.activeElement;
    if (
      !target ||
      page.closest('[inert], [aria-hidden="true"]') ||
      target.closest(
        'input, textarea, select, [contenteditable], [role="textbox"], [role="menu"], [role="dialog"]',
      )
    )
      return;
    if (
      target !== document.body &&
      target !== page.parentElement &&
      !page.contains(target) &&
      !target.matches('[role="tab"][aria-selected="true"]')
    )
      return;

    // Use the rendered order so expanded children and live reordering follow
    // the same keyboard path as their parent conversations.
    const buttons = conversationButtons();
    if (!buttons.length) return;
    const current = buttons.findIndex((button) => button === target);
    if (event.key === "e") {
      // Native subagents are navigable but have no conversation of their own.
      const id = buttons[current]?.dataset.homeConversation;
      if (!id || event.repeat || !actions || !host.online) return;
      const session = sessions.find((row) => row.id === id);
      if (!session) return;
      pointerMoved = false;
      actions.archive(session, event);
      // The archive may remove an entire thread. Stay at the same list position.
      await tick();
      const remaining = conversationButtons();
      focusConversation(remaining[current] ?? remaining.at(-1));
      return;
    }
    if (expand || collapse) {
      if (current < 0) return;
      const thread = target.closest(".home-thread");
      const disclosure = thread?.querySelector<HTMLButtonElement>("button[aria-expanded]");
      if (!disclosure) return;
      event.preventDefault();
      pointerMoved = false;
      // Move focus before collapsing removes the focused child from the DOM.
      if (collapse && target.closest(".subagents")) {
        thread?.querySelector<HTMLButtonElement>("button[data-home-conversation]")?.focus();
      }
      if (disclosure.getAttribute("aria-expanded") !== String(expand)) disclosure.click();
      return;
    }
    if (event.key === "Enter") {
      if (current < 0) return;
      event.preventDefault();
      pointerMoved = false;
      if (!event.repeat) buttons[current]?.click();
      return;
    }

    event.preventDefault();
    pointerMoved = false;
    const next = down
      ? Math.min(current + 1, buttons.length - 1)
      : current < 0
        ? buttons.length - 1
        : Math.max(current - 1, 0);
    focusConversation(buttons[next]);
  }

  function focusConversation(button: HTMLButtonElement | undefined) {
    if (!button) return;
    button.focus({ preventScroll: true });
    button.closest(".home-conversation")?.scrollIntoView?.({ block: "nearest" });
  }

  // Pending rows still belong to the live snapshot until the helper commits.
  const archive = $derived.by(() => {
    const pending = sessions.filter((session) => {
      const exit = actions?.conversationExit(session.id);
      return exit === "pending-archive" || exit === "archiving";
    });
    return pending.length ? dedupeConversationSummaries([...archived, ...pending]) : archived;
  });

  const rows = $derived.by(() => {
    const workspace = actions;
    if (!workspace) return [];
    return sessions
      .filter((session) => !workspace.conversationExit(session.id))
      .map((session) => {
        const row = workspace.host ? remoteRowState(session) : workspace.sidebar.rowState(session);
        const active = row.working || row.waitingForUser;
        const timestamp = active
          ? session.updatedAt
          : (session.lastTurnEndedAt ?? session.updatedAt);
        const { id, parentId, rootId } = session;
        return {
          id,
          parentId,
          rootId,
          session,
          native: nativeAgents(session, row.working),
          row,
          active,
          time: Date.parse(timestamp ?? "") || 0,
        };
      })
      .sort((a, b) => Number(b.active) - Number(a.active) || b.time - a.time);
  });

  const roots = $derived(conversationTree(rows));
  const previews = workspacePreviews(() =>
    roots.flatMap(({ item: { session, active, time } }) =>
      session.sessionId || active ? [{ id: session.id, active, updated: active ? 0 : time }] : [],
    ),
  );

  // Saved summaries also cover unopened conversations and older history pages.
  // Overlay loaded events by provider key so live updates never add a second row.
  function nativeAgents(session: ACPConversationSummary, working: boolean) {
    const agents = new Map(session.metadata?.subagents?.map((agent) => [agent.key, agent]));
    const live = acp.getSessionByConversationId(session.id);
    if (live?.events?.length) {
      const references = collectSubagentReferences(live.events, live.turns, {
        codexTurnActive:
          working || live.isPrompting || live.isSending || live.isRemoteWorking === true,
      });
      for (const agent of references.values()) {
        if (agent.provider === "pool") continue;
        const saved = agents.get(agent.key);
        agents.set(agent.key, {
          key: agent.key,
          parentKey: agent.parentKey ?? saved?.parentKey,
          title: agent.title === "Subagent" ? (saved?.title ?? agent.title) : agent.title,
          status: agent.status ?? saved?.status,
        });
      }
    }
    if (session.sessionId) agents.delete("codex:" + session.sessionId);
    return conversationTree(
      [...agents.values()].map((agent) => ({
        ...agent,
        id: agent.key,
        parentId: agent.parentKey,
      })),
    );
  }

  function countNative(nodes: ConversationNode<SubagentSummary>[]): number {
    return nodes.reduce((sum, node) => sum + 1 + countNative(node.children), 0);
  }

  function subagentCount(node: ConversationNode<(typeof rows)[number]>): number {
    return node.children.reduce(
      (sum, child) => sum + 1 + subagentCount(child),
      countNative(node.item.native),
    );
  }

  function conversationModel(session: ACPConversationSummary) {
    const live = acp.getSessionByConversationId(session.id)?.configOptions;
    const saved = session.metadata?.sessionConfig?.selections ?? {};
    // Use cached labels and effort ranges only for this conversation's saved values.
    const options = live?.length
      ? live
      : mergeConfigSelections(
          acp.agents.cachedConfigFor(session.agentServer)?.configOptions ?? [],
          new Map(Object.entries(saved)),
        ).filter((option) => saved[option.id] === option.currentValue);
    const model = options.find((option) => promptConfigKind(option) === "model");
    const effort = options.find((option) => promptConfigKind(option) === "effort");
    const fast = options.find((option) => promptConfigKind(option) === "fast");
    const level = saved.effort ?? saved.reasoning_effort;
    const speed = saved.fast ?? saved["fast-mode"];
    return {
      name: model ? selectedValueName(model) : typeof saved.model === "string" ? saved.model : "",
      effort: effort
        ? effortValueName(effort)
        : typeof level === "string"
          ? effortDisplayName(level)
          : "",
      fast: fast ? fastToggleState(fast).isOn : speed === true || speed === "on",
    };
  }

  async function restoreSession(session: ACPConversationSummary) {
    const exit = actions?.conversationExit(session.id);
    if (exit) {
      if (exit === "pending-archive") actions?.cancelPendingArchive?.(session.id);
      return;
    }
    if (restoring.has(session.id)) return;
    restoring.add(session.id);
    try {
      await restore(session);
    } catch (error) {
      rpc.showInfoMessage(
        `Unable to restore conversation: ${getUnknownErrorMessage(error)}`,
        InfoMessageType.error,
      );
    } finally {
      restoring.delete(session.id);
    }
  }
  const displayPath = $derived(shortenHomeDirectoryInText(path, $appState.homeDirectory));
  const canOpenFinder = $derived(
    !$appState.environment.isRemote && $appState.environment.operatingSystem === "darwin",
  );

  async function openFinder() {
    if (!canOpenFinder) return;
    try {
      const desktop = rpc as typeof rpc & Pick<DesktopFilesTreeActionRPC, "openPathWithOpener">;
      await desktop.openPathWithOpener(path, "default");
    } catch (error) {
      rpc.showInfoMessage(
        `Unable to open in Finder: ${getUnknownErrorMessage(error)}`,
        InfoMessageType.error,
      );
    }
  }

  async function directoryMenu(event: MouseEvent) {
    event.preventDefault();
    event.stopPropagation();
    const directory = path;
    const items: DesktopSystemContextMenuItem[] = [
      { kind: "action", id: "files", label: "Open in Sidebar" },
    ];
    if (canOpenFinder) {
      items.push({ kind: "action", id: "finder", label: "Open in Finder" });
    }
    items.push(
      { kind: "action", id: "terminal", label: "Open in Terminal" },
      { kind: "separator" },
      { kind: "action", id: "copy", label: "Copy Path" },
    );
    const action = await showDesktopSystemContextMenu(items, {
      x: event.clientX,
      y: event.clientY,
    });
    if (directory !== path) return;
    switch (action) {
      case "files":
        return openFiles();
      case "finder":
        return openFinder();
      case "terminal":
        return openTerminal();
      case "copy":
        return rpc.writeToClipboard(directory);
    }
  }
</script>

<svelte:window onkeydown={navigateConversations} />

<div
  bind:this={page}
  class:pointer-moved={pointerMoved}
  onpointermove={() => (pointerMoved = true)}
  class="workspace-home **:cursor-default h-full w-full cursor-default overflow-y-auto"
>
  <section
    class="text-psx-foreground-primary mx-auto flex max-w-[700px] flex-col px-6 py-10"
    aria-label="Workspace home"
  >
    <header class="flex items-center gap-3">
      <div class="relative flex shrink-0">
        <HostAppIcon icon={host.icon ?? "laptop"} color={host.color} size={44} />
        {#if host.id !== localHost.id}
          <HostStatusDot
            {host}
            class="ring-psx-panel absolute -bottom-px -right-px size-[11px] ring-2"
          />
        {/if}
      </div>
      <div class="min-w-0">
        {#if editing}
          <div class="flex text-xl/6 font-semibold">
            <RenamableLabel
              value={editing.branch}
              selectionStart={editing.selectionStart}
              ariaLabel="Rename branch"
              class="h-[1lh]!"
              onSubmit={(next) => {
                const edit = editing;
                editing = undefined;
                return edit?.submit(next);
              }}
              onCancel={() => (editing = undefined)}
            />
          </div>
        {:else}
          <h1
            class="w-fit max-w-full truncate text-xl/6 font-semibold"
            title={name}
            oncontextmenu={(event) =>
              actions?.branchContextMenu?.(event, (edit) => (editing = edit))}
          >
            {name}
          </h1>
        {/if}
        <div
          class="text-psx-foreground-secondary mt-0.5 flex items-center gap-1.5 text-[13px]/[18px]"
        >
          <span class={["shrink-0 truncate", path ? "max-w-[50%]" : "max-w-full"]}>{host.name}</span
          >
          {#if path}
            <span aria-hidden="true">·</span>
            <button
              type="button"
              class="hover:text-psx-foreground-primary truncate text-left font-mono text-[12px] underline-offset-2 [direction:rtl] hover:underline"
              aria-label={`Open ${path} in sidebar`}
              title={canOpenFinder
                ? `${path}\nClick to open in sidebar · Option-click to open in Finder`
                : path}
              onclick={(event) => (event.altKey && canOpenFinder ? openFinder() : openFiles())}
              oncontextmenu={directoryMenu}
            >
              {`\u200e${displayPath}\u200e`}
            </button>
          {/if}
        </div>
      </div>
    </header>
    <WorkspaceGitSummary {path} {git} pr={actions?.githubStatus} {reviewDiff} {iconStyle} />
    <div class="border-psx-border mt-7 flex items-center justify-between gap-2 border-b pb-2">
      <h2 class="text-[15px] font-medium">Conversations</h2>
      <button
        type="button"
        class="hover:bg-psx-menu-hover-background text-psx-foreground-secondary flex items-center gap-1.5 rounded-md px-2 py-1 text-[14px]"
        onclick={create}
      >
        <Icon name="new" size={14} /> New conversation
      </button>
    </div>
    {#if actions}
      {@const workspace = actions}
      {#snippet nativeRow(session: ACPConversationSummary, node: ConversationNode<SubagentSummary>)}
        {@const agent = node.item}
        <li>
          <div class="home-conversation -mx-2 rounded-md py-1 pr-2">
            <ConversationRow
              controller={workspace.sidebar}
              {session}
              subagent={agent}
              agentName={workspace.sidebar.getAgentName(session.agentServer)}
              titleClass="font-normal"
              compact
              iconSize={subagentIconSize}
              iconUrl={workspace.sidebar.getAgentIconUrl(session.agentServer)}
              working={subagentStatusIsRunning(agent.status)}
              onOpen={(event) => openSubagent(session.id, agent, event.metaKey)}
            />
          </div>
          {#if node.children.length}
            <ul class="subagents">
              {#each node.children as child (child.item.key)}
                {@render nativeRow(session, child)}
              {/each}
            </ul>
          {/if}
        </li>
      {/snippet}
      {#snippet conversation(node: ConversationNode<(typeof rows)[number]>, nested: boolean)}
        {@const { session, row, native } = node.item}
        {@const count = nested ? 0 : subagentCount(node)}
        {@const expanded = nested || !collapsedSubagents.has(session.id)}
        {@const agentName = workspace.sidebar.getAgentName(session.agentServer)}
        {#snippet subtitle()}
          {@const model = conversationModel(session)}
          {@const preview = previews.get(session.id)}
          {#if node.item.active && preview?.tools?.length}
            <WorkspaceToolPreview
              tools={preview.tools}
              {path}
              {name}
              homeDirectory={$appState.homeDirectory}
            />
          {:else if node.item.active}
            <span
              class="text-psx-foreground-secondary my-px flex h-8 flex-col justify-end overflow-hidden"
            >
              <span class="min-h-8 shrink-0 [overflow-wrap:anywhere]">{preview?.text ?? ""}</span>
            </span>
          {:else if session.sessionId}
            <span class="text-psx-foreground-secondary line-clamp-2 h-8 [overflow-wrap:anywhere]"
              >{preview?.text ?? ""}</span
            >
          {/if}
          <span class="flex min-w-0 items-center gap-1 overflow-hidden">
            <RegistryAgentIcon
              iconUrl={workspace.sidebar.getAgentIconUrl(session.agentServer)}
              size={10}
            />
            <span class="truncate">{model.name || agentName}</span>
            {#if model.fast}
              <Icon name="bolt" size={11} class="shrink-0" role="img" aria-label="Fast mode" />
            {/if}
            {#if model.effort}
              <span class="shrink-0 truncate">{model.effort}</span>
            {/if}
            {#if count}
              <span class="mx-0.5 shrink-0" aria-hidden="true">•</span>
              <button
                type="button"
                class="hover:text-psx-foreground-primary focus-visible:outline-psx-focus relative z-10 inline-flex shrink-0 cursor-default items-center gap-1 rounded focus-visible:-outline-offset-1"
                aria-label={`${count} ${count === 1 ? "subagent" : "subagents"} for ${session.title || "Untitled Conversation"}`}
                aria-expanded={expanded}
                onclick={() => {
                  if (expanded) collapsedSubagents.add(session.id);
                  else collapsedSubagents.delete(session.id);
                }}
              >
                {count}
                {count === 1 ? "subagent" : "subagents"}
                <Icon
                  name="chevron"
                  size={12}
                  class={expanded ? "" : "-rotate-90"}
                  aria-hidden="true"
                />
              </button>
            {/if}
          </span>
        {/snippet}
        <div class={["home-conversation group rounded-md", nested ? "-mx-2 py-1 pr-2" : "-mx-7"]}>
          <ConversationRow
            controller={workspace.sidebar}
            {session}
            host={workspace.host}
            {agentName}
            titleClass={nested ? "font-normal" : "font-semibold"}
            home
            subtitle={nested ? undefined : subtitle}
            interactiveSubtitle={count > 0}
            compact={nested}
            iconSize={nested ? subagentIconSize : 14}
            iconUrl={workspace.sidebar.getAgentIconUrl(session.agentServer)}
            working={row.working}
            waitingForUser={row.waitingForUser}
            unread={row.unread}
            onOpen={(event) => open(session.id, event.metaKey)}
            onArchiveNow={(event) => workspace.archive(session, event, true)}
            onContextMenu={(event) => workspace.contextMenu(session, event)}
          />
        </div>
        {#if expanded && (node.children.length || native.length)}
          <ul class="subagents">
            {#each node.children as child (child.item.id)}
              <!-- The last child takes its list with it. Animate the subtree only once. -->
              <li
                out:rowExit|global={!!workspace.conversationExit(child.item.id) &&
                  !workspace.conversationExit(session.id)}
              >
                {@render conversation(child, true)}
              </li>
            {/each}
            {#each native as child (child.item.key)}
              {@render nativeRow(session, child)}
            {/each}
          </ul>
        {/if}
      {/snippet}
      {#each roots as root (root.item.id)}
        <div
          class="home-thread mx-5 py-[3px]"
          out:rowExit={!!workspace.conversationExit(root.item.id)}
        >
          {@render conversation(root, false)}
        </div>
      {:else}
        <p class="home-empty text-psx-foreground-secondary py-3 text-[14px]">
          No conversations yet
        </p>
      {/each}
    {/if}
    {#if archive.length}
      <div class="text-psx-foreground-secondary pt-3 text-[14px]">
        <button
          type="button"
          aria-expanded={archiveExpanded}
          onclick={() => (archiveExpanded = !archiveExpanded)}
          class="hover:text-psx-foreground-primary flex cursor-default items-center gap-1.5 py-1"
        >
          <Icon
            name="chevron"
            size={12}
            class={archiveExpanded ? "" : "-rotate-90"}
            aria-hidden="true"
          />
          {archive.length} archived {archive.length === 1 ? "conversation" : "conversations"}
        </button>
        {#each archiveExpanded ? archive : [] as session (session.id)}
          {@const title = session.title || "Untitled Conversation"}
          <div class="flex items-center gap-2 py-1.5">
            <RegistryAgentIcon
              iconUrl={actions?.sidebar.getAgentIconUrl(session.agentServer)}
              size={16}
            />
            <span class="min-w-0 flex-1 truncate text-[15px]" {title}>{title}</span>
            {#if session.updatedAt}
              <ConversationTime timestamp={session.updatedAt} class="tabular-nums" />
            {/if}
            <button
              type="button"
              class="hover:bg-psx-menu-hover-background text-psx-foreground-primary cursor-default rounded-md px-2 py-1 disabled:opacity-50"
              aria-label={`Restore ${title}`}
              disabled={restoring.has(session.id) ||
                actions?.conversationExit(session.id) === "archiving"}
              onclick={() => restoreSession(session)}>Restore</button
            >
          </div>
        {/each}
      </div>
    {/if}
  </section>
</div>

<style>
  .pointer-moved .home-conversation:hover,
  .home-conversation:has(:global([data-home-conversation]:focus)) {
    --psx-foreground-secondary: var(--home-highlight-secondary);
    background-color: var(--psx-highlight-background);
    box-shadow: inset 0 0 0 1px var(--psx-highlight-border);
  }
  .home-conversation :global([data-home-conversation]:focus) {
    outline: none;
  }
  .home-thread {
    color: var(--psx-foreground-primary);
    border-bottom: 1px solid var(--psx-border);
  }
  /* Keep the empty state hidden until the last slide finishes. */
  section:has(.home-thread) .home-empty {
    display: none;
  }
  :global(.vscode-light) .home-thread {
    --psx-foreground-primary: #262626;
    --psx-foreground-secondary: #808080;
    --home-highlight-secondary: #465769;
    border-color: #e4e4e4;
  }
  :global(.vscode-dark) .home-thread {
    --psx-foreground-primary: #f2f2f2;
    --psx-foreground-secondary: #a6a6a6;
    --home-highlight-secondary: var(--psx-foreground-primary);
  }
  .subagents .subagents {
    margin-left: 6px;
  }
  .subagents > li {
    position: relative;
    padding-left: 20px;
  }
  .subagents > li::before {
    content: "";
    pointer-events: none;
    position: absolute;
    inset: 0 auto 0 -0.5px;
    width: 10px;
    border-left: 1px solid var(--psx-border);
  }
  /* End at the last row's icon, even when it has children of its own. */
  .subagents > li:last-child::before {
    bottom: auto;
    height: 14px;
    border-bottom: 1px solid var(--psx-border);
    border-bottom-left-radius: 5px;
  }

  /* Keep the small metadata labels readable over the translucent desktop panel. */
  :global(.vscode-light) .workspace-home {
    --psx-foreground-primary: #171a1d;
    --psx-foreground-secondary: #363c43;
  }
  :global(.vscode-dark) .workspace-home {
    --psx-foreground-primary: #edf0f3;
    --psx-foreground-secondary: #c6cdd5;
  }
</style>
