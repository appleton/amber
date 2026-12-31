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
    isArchiving: (id: string) => boolean;
    archive: (row: ACPConversationSummary, event: MouseEvent, immediate?: boolean) => void;
    contextMenu: (row: ACPConversationSummary, event: MouseEvent) => void;
  }
</script>

<script lang="ts">
  import Icon from "@camber/components/icon";
  import type { GitStatusOutput } from "@camber/helperapi";
  import { SvelteSet } from "svelte/reactivity";
  import { getUnknownErrorMessage } from "@camber/lib/errors";
  import { InfoMessageType } from "@camber/rpc";
  import { getACPContext } from "../../features/SessionRepository.svelte";
  import { mergeConfigSelections } from "../../features/session/configOptions";
  import { getHostScope } from "../../hostScope";
  import { shortenHomeDirectoryInText } from "../../shared/paths";
  import HostAppIcon from "../hosts/HostAppIcon.svelte";
  import HostStatusDot from "../hosts/HostStatusDot.svelte";
  import { localHost } from "../hosts/federatedProjects";
  import ConversationRow from "../sidebar/ConversationRow.svelte";
  import ConversationTime from "../sidebar/ConversationTime.svelte";
  import RegistryAgentIcon from "../RegistryAgentIcon.svelte";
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
    iconStyle,
    openFiles,
    openTerminal,
    actions,
    sessions,
    archive,
    restore,
    git,
    reviewDiff,
    open,
    create,
  }: {
    name: string;
    path: string;
    iconStyle?: LabelIconStyle;
    openFiles: () => void;
    openTerminal: () => void;
    actions?: WorkspaceActions;
    sessions: ACPConversationSummary[];
    archive: ACPConversationSummary[];
    restore: (session: ACPConversationSummary) => Promise<ACPConversationSummary | undefined>;
    git?: GitStatusOutput;
    reviewDiff: () => void;
    open: (id: string, background: boolean) => void;
    create: () => void;
  } = $props();
  const { appState, rpc } = getHostScope();
  const acp = getACPContext();
  const host = $derived(actions?.host ?? localHost);
  let editing = $state<BranchRename>();
  const restoring = new SvelteSet<string>();
  let archiveExpanded = $state(false);

  const rows = $derived.by(() => {
    const workspace = actions;
    if (!workspace) return [];
    return sessions
      .map((session) => {
        const row = workspace.host ? remoteRowState(session) : workspace.sidebar.rowState(session);
        const active = row.working || row.waitingForUser;
        const timestamp = active
          ? session.updatedAt
          : (session.lastTurnEndedAt ?? session.updatedAt);
        return { session, row, active, time: Date.parse(timestamp ?? "") || 0 };
      })
      .sort((a, b) => Number(b.active) - Number(a.active) || b.time - a.time);
  });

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

<div class="workspace-home **:cursor-default h-full w-full cursor-default overflow-y-auto">
  <section
    class="text-psx-foreground-primary mx-auto flex max-w-[760px] flex-col px-6 py-10"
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
    <div class="border-psx-border mb-2 mt-7 flex items-center justify-between gap-2 border-b pb-2">
      <h2 class="text-[14px] font-medium">Conversations</h2>
      <button
        type="button"
        class="hover:bg-psx-menu-hover-background text-psx-foreground-secondary flex items-center gap-1.5 rounded-md px-2 py-1 text-[13px]"
        onclick={create}
      >
        <Icon name="new" size={14} /> New conversation
      </button>
    </div>
    {#if actions}
      {#each rows as { session, row } (session.id)}
        {@const agentName = actions.sidebar.getAgentName(session.agentServer)}
        {@const model = conversationModel(session)}
        <div
          class="home-conversation hover:bg-psx-highlight-background hover:inset-ring-psx-highlight-border hover:inset-ring -mx-2 rounded-md py-0.5"
        >
          <ConversationRow
            controller={actions.sidebar}
            {session}
            host={actions.host}
            {agentName}
            titleClass="font-normal"
            {iconStyle}
            iconUrl={actions.sidebar.getAgentIconUrl(session.agentServer)}
            working={row.working}
            waitingForUser={row.waitingForUser}
            unread={row.unread}
            onOpen={(event) => open(session.id, event.metaKey)}
            onArchive={(event) => actions?.archive(session, event)}
            onArchiveNow={(event) => actions?.archive(session, event, true)}
            onContextMenu={(event) => actions?.contextMenu(session, event)}
          >
            {#snippet subtitle()}
              <span class="truncate">{agentName}{model.name ? ` · ${model.name}` : ""}</span>
              {#if model.fast}
                <Icon
                  name="bolt"
                  size={12}
                  class="shrink-0 self-center"
                  role="img"
                  aria-label="Fast mode"
                />
              {/if}
              {#if model.effort}
                <span class="shrink-0 truncate">{model.effort}</span>
              {/if}
            {/snippet}
          </ConversationRow>
        </div>
      {:else}
        <p class="text-psx-foreground-secondary py-3 text-[13px]">No conversations yet</p>
      {/each}
    {/if}
    {#if archive.length}
      <div class="text-psx-foreground-secondary border-psx-border mt-5 border-t pt-3 text-[13px]">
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
            <span class="min-w-0 flex-1 truncate" {title}>{title}</span>
            {#if session.updatedAt}
              <ConversationTime timestamp={session.updatedAt} />
            {/if}
            <button
              type="button"
              class="hover:bg-psx-menu-hover-background text-psx-foreground-primary cursor-default rounded-md px-2 py-1 disabled:opacity-50"
              aria-label={`Restore ${title}`}
              disabled={restoring.has(session.id)}
              onclick={() => restoreSession(session)}>Restore</button
            >
          </div>
        {/each}
      </div>
    {/if}
  </section>
</div>

<style>
  /* Keep the small metadata labels readable over the translucent desktop panel. */
  :global(.vscode-light) .workspace-home {
    --psx-foreground-primary: #171a1d;
    --psx-foreground-secondary: #363c43;
  }
  :global(.vscode-dark) .workspace-home {
    --psx-foreground-primary: #edf0f3;
    --psx-foreground-secondary: #c6cdd5;
  }
  :global(.vscode-dark) .home-conversation:hover {
    --psx-foreground-secondary: var(--psx-foreground-primary);
  }
</style>
