<script module lang="ts">
  import type { ACPNavProject } from "../../navTypes";

  export interface ProjectPickerOption {
    id: string;
    project: ACPNavProject;
    hostId?: string;
    unavailable?: boolean;
    canCreate?: boolean;
    depth: number;
    /** Only paths on the viewing Mac can supply a Finder icon. */
    fileIconPath?: string;
  }

  interface ProjectPicker {
    options: ProjectPickerOption[];
    selected?: ProjectPickerOption;
    draftId?: string;
    hostId: string;
    isChat: boolean;
    onSelectProject: (id: string) => void;
    onSelectChat?: () => void;
  }
</script>

<script lang="ts">
  import { tick, untrack } from "svelte";
  import { createDropdownMenu, melt } from "@melt-ui/svelte";
  import Icon from "@camber/components/icon";
  import { Badge } from "@camber/components/badge";
  import { getACPProjectRepo } from "../../features/ProjectRepository.svelte";
  import { getACPChatSessionScope } from "../../features/ChatSessionScope.svelte";
  import { flattenProjectsWithWorktrees } from "../../navTypes";
  import { getWorkspaceActions } from "../hosts/workspaceActions.svelte";
  import ProjectIcon from "../ui/ProjectIcon.svelte";
  import { workspaceBlocked, workspaceTitle } from "../sidebar/workspaceOrder";
  import MobileSelectSheet, { type MobileSelectOption } from "../ui/MobileSelectSheet.svelte";
  import { presentNativeMenu, type MenuSpecItem } from "../ui/menuSpec";
  import { supportsNativeMenus } from "./desktopContextMenu";
  import { fileIconDataUri } from "./fileIconDataUri";
  import "./desktopEmptyStateControl.css";
  import { getHostScope } from "../../hostScope";

  const { appState } = getHostScope();

  interface Props {
    onAddProject?: () => void;
    underlineLabel?: boolean;
    /** Larger label sizing for the desktop centered new-conversation empty state. */
    emptyStateDesktop?: boolean;
    disabled?: boolean;
    /** A federated draft owns its selection and supplies the rows for its destination. */
    picker?: ProjectPicker;
  }

  let {
    onAddProject,
    underlineLabel = false,
    emptyStateDesktop = false,
    disabled = false,
    picker,
  }: Props = $props();

  const draft = untrack(() =>
    picker ? undefined : { projects: getACPProjectRepo(), chat: getACPChatSessionScope() },
  );
  const actions = getWorkspaceActions();
  const NEW_WORKSPACE = "__new_workspace__:";
  const CHAT = "__chat__";
  const ADD_PROJECT = "__add_project__";
  const MENU_REFRESH_TIMEOUT_MS = 400;

  const isDesktop = $derived($appState.environment.assistantHost === "desktop");
  // On the phone the same picker opens as a bottom sheet, and "Add Project…"
  // is not offered: there is no folder picker to open a new project with.
  const isMobile = $derived($appState.environment.assistantHost === "mobile");
  const allProjects = $derived(draft?.projects.projects ?? []);

  function localOption(project: ACPNavProject, depth: number): ProjectPickerOption {
    return {
      id: project.path,
      project,
      depth,
      fileIconPath: project.isWorktree || $appState.environment.isRemote ? undefined : project.path,
    };
  }

  function describe(option: ProjectPickerOption) {
    const { project, hostId, unavailable } = option;
    const status = actions?.statusFor(project.path, hostId);
    const change = actions?.branchChange(project.path, hostId);
    const branch = change?.name ?? status?.branch ?? project.branch;
    const name = project.nickname || project.name;
    const suffix = unavailable ? " (unavailable)" : "";
    const title = isDesktop ? (change?.name ?? workspaceTitle(project, status)) : name;
    return {
      ...option,
      branch,
      isRepo: status?.isRepo,
      isWorktree: project.isWorktree,
      label: title + suffix,
      selectedLabel: (isDesktop && (branch || project.isWorktree) ? title : name) + suffix,
    };
  }

  const rawOptions = $derived(
    picker?.options ??
      flattenProjectsWithWorktrees(allProjects).map(({ project, depth }) =>
        localOption(project, depth),
      ),
  );

  const options = $derived(rawOptions.map(describe));
  const isChat = $derived(picker?.isChat ?? draft?.chat.isChat ?? false);
  const showChat = $derived(!picker || picker.onSelectChat !== undefined);
  const currentProject = $derived.by(() => {
    if (picker) return picker.selected && describe(picker.selected);
    const project = allProjects.find((item) => item.path === draft?.chat.pendingSessionCwd);
    return project && describe(localOption(project, 0));
  });
  const root = $derived.by(() => {
    if (!isDesktop || isChat || !currentProject) return;
    const { project, hostId } = currentProject;
    if (!project.isWorktree) return currentProject;
    return options.find((row) => row.hostId === hostId && row.project.path === project.parentPath);
  });
  const showBranch = $derived(
    !isChat && (currentProject?.isWorktree || (isDesktop && !!currentProject?.branch)),
  );
  const projectPrefix = $derived(
    root && showBranch ? root.project.nickname || root.project.name : undefined,
  );
  const workspaceLabel = $derived(
    isChat ? "Chat" : (currentProject?.selectedLabel ?? "Select project"),
  );
  const currentLabel = $derived(
    projectPrefix ? `${projectPrefix} ${workspaceLabel}` : workspaceLabel,
  );
  const draftId = $derived(picker?.draftId ?? draft?.chat.pendingConversationId);

  // Both menus use the same group boundaries. Keep each creation action tied
  // to its root even if the current draft belongs to a different project.
  const menuRows = $derived.by(() => {
    const rows: {
      id: string;
      label: string;
      option: (typeof options)[number];
      header?: string;
      create?: boolean;
      disabled?: boolean;
    }[] = [];
    let group: (typeof options)[number] | undefined;
    for (const [index, option] of options.entries()) {
      if (option.depth === 0) group = option;
      rows.push({
        id: option.id,
        label: option.label,
        option,
        disabled: isDesktop && workspaceBlocked(option.project),
        header:
          option.depth === 0 && !option.isWorktree
            ? option.project.nickname || option.project.name
            : undefined,
      });
      if (
        options[index + 1]?.depth ||
        !group ||
        group.isWorktree ||
        !draftId ||
        !actions?.createWorkspace ||
        !isDesktop
      )
        continue;
      const { project } = group;
      rows.push({
        id: NEW_WORKSPACE + group.id,
        label: "New Workspace…",
        option: group,
        create: true,
        disabled:
          group.canCreate === false ||
          group.isRepo === false ||
          !!project.busy ||
          !!project.deleteRequested,
      });
    }
    return rows;
  });
  const buttonLabel = $derived(`Change chat, project, or workspace — current: ${currentLabel}`);

  const shouldRender = $derived(
    (isDesktop || isMobile) &&
      (picker !== undefined ||
        (allProjects.length > 0 &&
          draft?.chat.canChangeAgent &&
          draft.chat.pendingConversationId !== null)),
  );

  let sheetOpen = $state(false);
  const chatOption: MobileSelectOption = $derived({
    id: CHAT,
    label: "Chat",
    icon: "chats",
    selected: isChat,
  });
  const sheetOptions = $derived<MobileSelectOption[]>([
    ...(showChat ? [chatOption] : []),
    ...options.map(({ id, label, isWorktree, depth }) => ({
      id,
      label,
      icon: isWorktree ? ("git-branch" as const) : ("folder" as const),
      indent: depth > 0,
      selected: !isChat && id === currentProject?.id,
    })),
  ]);

  const {
    elements: { trigger, menu, item },
    states: { open },
  } = createDropdownMenu({
    positioning: { placement: "bottom-start" },
    forceVisible: true,
  });

  // Native menus take a snapshot when presented. The DOM menu can update in place.
  $effect(() => {
    if ($open) untrack(() => void actions?.refreshProjects(picker?.hostId));
  });

  async function handleMenuSelect(id: string): Promise<void> {
    if (disabled) return;
    const row = menuRows.find((row) => row.id === id);
    if (row?.disabled) return;
    if (row?.create) {
      $open = false;
      const conversationId = draftId;
      if (!conversationId) return;
      await actions?.createWorkspace?.(
        conversationId,
        row.option.project,
        row.option.hostId,
        draft &&
          ((path) => {
            if (draft.chat.pendingConversationId === conversationId)
              draft.chat.selectPendingProject(path);
          }),
      );
      return;
    }
    if (id === ADD_PROJECT) {
      $open = false;
      onAddProject?.();
      return;
    } else if (id === CHAT) {
      if (picker) picker.onSelectChat?.();
      else await draft?.chat.selectPendingChat();
    } else if (!row) {
      return;
    } else if (picker) {
      picker.onSelectProject(id);
    } else {
      draft?.chat.selectPendingProject(id);
    }
    $open = false;
  }

  const triggerButtonClass = $derived(
    emptyStateDesktop
      ? "desktop-empty-state-control focus:outline-psx-focus cursor-default focus-visible:outline-2 active:outline-0"
      : "text-psx-foreground-primary hover:bg-psx-chrome-hover focus:outline-psx-focus flex h-7 min-w-0 max-w-full cursor-default items-center gap-1 rounded-md px-1.5 text-sm transition-colors focus-visible:outline-2 active:outline-0",
  );

  // The viewing desktop presents both the menu and its trigger icon, even
  // when the draft session belongs to a remote helper.
  const nativeMenus = $derived(supportsNativeMenus($appState.environment));
  const projectMenuItems = $derived<MenuSpecItem[]>([
    ...(showChat
      ? ([
          { kind: "action", id: CHAT, label: "Chat", icon: "chats", checked: isChat },
        ] satisfies MenuSpecItem[])
      : []),
    ...menuRows.flatMap(
      ({ id, label, option, header, create, disabled }, index): MenuSpecItem[] => {
        const items: MenuSpecItem[] = [];
        if (header) {
          items.push({
            kind: "separator",
            label: header,
            ...(!index && !showChat && { line: false }),
            icon: option.project.icon?.dataUrl
              ? { image: option.project.icon.dataUrl }
              : option.fileIconPath
                ? { file: option.fileIconPath }
                : { folder: true },
          });
        }
        items.push({
          kind: "action",
          id,
          label,
          icon: create ? "plus" : option.isRepo === false ? "folder" : "git-branch",
          ...(create || disabled ? { enabled: !disabled } : {}),
          ...(!create && { checked: !isChat && id === currentProject?.id }),
        });
        return items;
      },
    ),
    ...(onAddProject
      ? ([
          { kind: "separator" },
          {
            kind: "action",
            id: ADD_PROJECT,
            label: "Add Project…",
            icon: "folder-plus",
          },
        ] satisfies MenuSpecItem[])
      : []),
  ]);

  let triggerButtonEl: HTMLButtonElement | undefined = $state();
  let nativeMenuOpen = $state(false);

  // Only plain project selections need a Finder icon.
  const triggerIconPath = $derived(
    nativeMenus && root && !showBranch && !root.project.icon?.dataUrl
      ? (root.fileIconPath ?? null)
      : undefined,
  );
  let triggerIconDataUri = $state<string | undefined>();
  const projectIcon = $derived(root?.project.icon?.dataUrl || triggerIconDataUri);
  $effect(() => {
    const path = triggerIconPath;
    triggerIconDataUri = undefined;
    if (path === undefined) return;
    let stale = false;
    void fileIconDataUri(path).then((uri) => {
      if (!stale) triggerIconDataUri = uri;
    });
    return () => {
      stale = true;
    };
  });

  async function openNativeProjectMenu(): Promise<void> {
    if (!triggerButtonEl || nativeMenuOpen) return;
    const hostId = picker?.hostId;
    const conversationId = draftId;
    const stillCurrent = () =>
      triggerButtonEl?.isConnected &&
      !disabled &&
      hostId === picker?.hostId &&
      conversationId === draftId;
    nativeMenuOpen = true;
    try {
      // A slow host must not prevent the picker opening. Its late result
      // still refreshes the catalog for the next time the menu opens.
      let timeout: ReturnType<typeof setTimeout> | undefined;
      await Promise.race([
        actions?.refreshProjects(hostId),
        new Promise<void>((resolve) => {
          timeout = setTimeout(resolve, MENU_REFRESH_TIMEOUT_MS);
        }),
      ]).finally(() => clearTimeout(timeout));
      await tick();
      if (!stillCurrent()) return;
      const rect = triggerButtonEl.getBoundingClientRect();
      const id = await presentNativeMenu(
        projectMenuItems,
        { x: rect.left, y: rect.bottom + 4 },
        { highlightStyle: "themed" },
      );
      if (id !== undefined && stillCurrent()) void handleMenuSelect(id);
    } finally {
      nativeMenuOpen = false;
    }
  }
</script>

{#snippet triggerContent()}
  {#if !showBranch && projectIcon}
    <ProjectIcon dataUrl={projectIcon} size={16} />
  {:else}
    <Icon
      name={isChat ? "chats" : showBranch ? "git-branch" : "folder"}
      size={15}
      class="shrink-0 translate-y-px"
      aria-hidden="true"
    />
  {/if}
  <span
    class={[
      "min-w-0 truncate text-left",
      emptyStateDesktop && "self-baseline",
      underlineLabel && !emptyStateDesktop && "underline decoration-dotted underline-offset-2",
    ]}
  >
    {workspaceLabel}
  </span>
  <Icon name="chevron" size={12} class="shrink-0 opacity-60" aria-hidden="true" />
{/snippet}

{#if shouldRender}
  <div
    class={[
      "min-w-0",
      projectPrefix ? "max-w-[min(22rem,100%)]" : "max-w-[260px]",
      emptyStateDesktop && "desktop-empty-state-control-wrap",
    ]}
  >
    {#if isMobile}
      <button
        type="button"
        {disabled}
        aria-label={buttonLabel}
        class={triggerButtonClass}
        onpointerdown={(event) => event.preventDefault()}
        onclick={() => (sheetOpen = true)}
      >
        {@render triggerContent()}
      </button>
      {#if sheetOpen}
        <MobileSelectSheet
          title="Chat, project, or workspace"
          options={sheetOptions}
          onSelect={handleMenuSelect}
          onClose={() => (sheetOpen = false)}
        />
      {/if}
    {:else if nativeMenus}
      <button
        type="button"
        bind:this={triggerButtonEl}
        {disabled}
        title={currentLabel}
        aria-label={buttonLabel}
        aria-haspopup="menu"
        aria-expanded={nativeMenuOpen}
        class={[
          triggerButtonClass,
          nativeMenuOpen && !emptyStateDesktop
            ? "bg-psx-chrome-hover text-psx-foreground-primary"
            : "",
        ]}
        onclick={openNativeProjectMenu}
      >
        {@render triggerContent()}
      </button>
    {:else}
      <button
        type="button"
        use:melt={$trigger}
        {disabled}
        title={currentLabel}
        aria-label={buttonLabel}
        class={[
          triggerButtonClass,
          $open && !emptyStateDesktop ? "bg-psx-chrome-hover text-psx-foreground-primary" : "",
        ]}
      >
        {@render triggerContent()}
      </button>

      {#if $open}
        <div
          use:melt={$menu}
          class="menu-surface z-50 max-h-[300px] w-[300px] max-w-[calc(100vw-2rem)] overflow-y-auto p-1"
        >
          {#if showChat}
            <!-- svelte-ignore a11y_click_events_have_key_events -->
            <div
              use:melt={$item}
              class="text-psx-foreground-primary outline-hidden hover:bg-psx-menu-hover-background data-[highlighted]:bg-psx-menu-hover-background group flex w-full items-center gap-2 rounded-md px-2 py-1.5 text-left"
              onclick={() => void handleMenuSelect(CHAT)}
            >
              <Icon name="chats" size={16} class="shrink-0" aria-hidden="true" />
              <span class="min-w-0 truncate">Chat</span>
              {#if isChat}
                <Badge size="xs" class="ml-auto uppercase">Selected</Badge>
              {/if}
            </div>
          {/if}

          {#each menuRows as { id, label, option, header, create, disabled: rowDisabled }, index (id)}
            {#if header}
              {#if index > 0 || showChat}
                <div role="separator" class="menu-separator"></div>
              {/if}
              <div
                role="heading"
                aria-level="2"
                class="text-psx-foreground-tertiary flex items-center gap-2 px-2 pb-1 pt-0.5 text-xs font-medium"
              >
                <span class="flex w-4 shrink-0 justify-center">
                  <ProjectIcon dataUrl={option.project.icon?.dataUrl} size={11} />
                </span>
                <span class="min-w-0 truncate">{header}</span>
              </div>
            {/if}
            <button
              type="button"
              use:melt={$item}
              disabled={rowDisabled}
              data-disabled={rowDisabled ? "" : undefined}
              class="text-psx-foreground-primary outline-hidden hover:bg-psx-menu-hover-background data-[highlighted]:bg-psx-menu-hover-background group flex w-full cursor-default items-center gap-2 rounded-md px-2 py-1.5 text-left disabled:opacity-50"
              onclick={() => void handleMenuSelect(id)}
            >
              <Icon
                name={create ? "plus" : option.isRepo === false ? "folder" : "git-branch"}
                size={16}
                class="shrink-0"
                aria-hidden="true"
              />
              <span class="min-w-0 truncate">{label}</span>
              {#if !create && !isChat && id === currentProject?.id}
                <Badge size="xs" class="ml-auto uppercase">Selected</Badge>
              {/if}
            </button>
          {/each}

          {#if onAddProject}
            <div role="separator" class="menu-separator"></div>
            <!-- svelte-ignore a11y_click_events_have_key_events -->
            <div
              use:melt={$item}
              class="text-psx-foreground-primary outline-hidden hover:bg-psx-menu-hover-background data-[highlighted]:bg-psx-menu-hover-background flex w-full items-center gap-2 rounded-md px-2 py-1.5 text-left"
              onclick={() => void handleMenuSelect(ADD_PROJECT)}
            >
              <Icon name="folder-plus" size={16} class="shrink-0" aria-hidden="true" />
              <span class="min-w-0 truncate">Add Project…</span>
            </div>
          {/if}
        </div>
      {/if}
    {/if}
  </div>
{/if}
