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
  import { getUnknownErrorMessage } from "@camber/lib/errors";
  import { InfoMessageType } from "@camber/rpc";
  import { getHostScope } from "../../hostScope";
  import { shortenHomeDirectoryInText } from "../../shared/paths";
  import HostAppIcon from "../hosts/HostAppIcon.svelte";
  import HostStatusDot from "../hosts/HostStatusDot.svelte";
  import { localHost } from "../hosts/federatedProjects";
  import ConversationRow from "../sidebar/ConversationRow.svelte";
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
    openFiles,
    openTerminal,
    actions,
    sessions,
    open,
    create,
  }: {
    name: string;
    path: string;
    openFiles: () => void;
    openTerminal: () => void;
    actions?: WorkspaceActions;
    sessions: ACPConversationSummary[];
    open: (id: string) => void;
    create: () => void;
  } = $props();
  const { appState, rpc } = getHostScope();
  const host = $derived(actions?.host ?? localHost);
  let editing = $state<BranchRename>();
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

<div class="**:cursor-default h-full w-full cursor-default overflow-y-auto">
  <section
    class="text-psx-foreground-primary mx-auto flex max-w-[680px] flex-col px-6 py-10"
    aria-label="Workspace home"
  >
    <header class="flex items-center gap-3">
      <div class="relative flex shrink-0">
        <HostAppIcon icon={host.icon ?? "laptop"} color={host.color} size={44} />
        <HostStatusDot
          {host}
          class="ring-psx-panel absolute -bottom-px -right-px size-[11px] ring-2"
        />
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
          class="text-psx-foreground-secondary mt-0.5 flex items-baseline gap-1.5 text-[13px]/[18px]"
        >
          <span class="max-w-[50%] shrink-0 truncate">{host.name}</span>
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
      {#each sessions as session (session.id)}
        {@const row = actions.host ? remoteRowState(session) : actions.sidebar.rowState(session)}
        <div class="hover:bg-psx-menu-hover-background group -mx-2 rounded-md py-1">
          <ConversationRow
            controller={actions.sidebar}
            {session}
            host={actions.host}
            agentName={actions.sidebar.getAgentName(session.agentServer)}
            iconUrl={actions.sidebar.getAgentIconUrl(session.agentServer)}
            working={row.working}
            waitingForUser={row.waitingForUser}
            unread={row.unread}
            onOpen={() => open(session.id)}
            onArchive={(event) => actions?.archive(session, event)}
            onArchiveNow={(event) => actions?.archive(session, event, true)}
            onContextMenu={(event) => actions?.contextMenu(session, event)}
          />
        </div>
      {:else}
        <p class="text-psx-foreground-secondary py-3 text-[13px]">No conversations yet</p>
      {/each}
    {/if}
  </section>
</div>
