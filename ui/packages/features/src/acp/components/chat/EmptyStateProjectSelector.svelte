<script module lang="ts">
  export interface ProjectPickerOption {
    id: string;
    label: string;
    depth: number;
    isWorktree: boolean;
    /** Only paths on the viewing Mac can supply a Finder icon. */
    fileIconPath?: string;
  }

  interface ProjectPicker {
    options: ProjectPickerOption[];
    selected?: ProjectPickerOption;
    isChat: boolean;
    onSelectProject: (id: string) => void;
    onSelectChat?: () => void;
  }
</script>

<script lang="ts">
  import { untrack } from "svelte";
  import { createDropdownMenu, melt } from "@melt-ui/svelte";
  import Icon from "@camber/components/icon";
  import { Badge } from "@camber/components/badge";
  import { getACPProjectRepo } from "../../features/ProjectRepository.svelte";
  import { getACPChatSessionScope } from "../../features/ChatSessionScope.svelte";
  import { flattenProjectsWithWorktrees, type ACPNavProject } from "../../navTypes";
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
  const CHAT = "__chat__";
  const ADD_PROJECT = "__add_project__";

  const isDesktop = $derived($appState.environment.assistantHost === "desktop");
  // On the phone the same picker opens as a bottom sheet, and "Add Project…"
  // is not offered: there is no folder picker to open a new project with.
  const isMobile = $derived($appState.environment.assistantHost === "mobile");
  const allProjects = $derived(draft?.projects.projects ?? []);

  function localOption(project: ACPNavProject, depth: number): ProjectPickerOption {
    return {
      id: project.path,
      label: project.nickname ?? project.name,
      depth,
      isWorktree: project.isWorktree,
      fileIconPath: project.isWorktree || $appState.environment.isRemote ? undefined : project.path,
    };
  }

  const options = $derived(
    picker?.options ??
      flattenProjectsWithWorktrees(allProjects).map(({ project, depth }) =>
        localOption(project, depth),
      ),
  );

  const localProject = $derived(
    allProjects.find((project) => project.path === draft?.chat.pendingSessionCwd),
  );
  const currentProject = $derived(
    picker ? picker.selected : localProject && localOption(localProject, 0),
  );
  const isChat = $derived(picker?.isChat ?? draft?.chat.isChat ?? false);
  const showChat = $derived(!picker || picker.onSelectChat !== undefined);
  const currentLabel = $derived(isChat ? "Chat" : (currentProject?.label ?? "Select project"));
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

  async function handleMenuSelect(id: string): Promise<void> {
    if (disabled) return;
    if (id === ADD_PROJECT) {
      $open = false;
      onAddProject?.();
      return;
    } else if (id === CHAT) {
      if (picker) picker.onSelectChat?.();
      else await draft?.chat.selectPendingChat();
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
  // Native menu path, built from the same rows/affordances the DOM dropdown
  // below renders: the "Chat" row, one row per project/worktree, and (when
  // offered) the "Add Project…" affordance after a separator.
  const nativeMenus = $derived(supportsNativeMenus($appState.environment));
  const projectMenuItems = $derived<MenuSpecItem[]>([
    ...(showChat
      ? ([
          { kind: "action", id: CHAT, label: "Chat", icon: "chats", checked: isChat },
        ] satisfies MenuSpecItem[])
      : []),
    { kind: "separator", label: "Projects", ...(!showChat && { line: false }) },
    // Each root project followed by its worktrees (`options` is already
    // flattened that way): the root shows the OS's own icon for the folder at
    // its path when local, and worktrees show the git-branch glyph.
    ...options.map(
      ({ id, label, isWorktree, fileIconPath, depth }): MenuSpecItem => ({
        kind: "action",
        id,
        label,
        icon: isWorktree ? "git-branch" : fileIconPath ? { file: fileIconPath } : { folder: true },
        indent: depth > 0 ? depth : undefined,
        checked: !isChat && id === currentProject?.id,
      }),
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

  // Native host only: the closed trigger swaps its folder glyph for the real
  // macOS folder icon of the selected project, delivered as PNG bytes because
  // the trigger is webview DOM (the native menu's NSWorkspace icons cannot
  // render here). Worktrees keep the git-branch glyph and Chat the chats
  // glyph; the glyph also stays while the icon loads or when the host yields
  // nothing.
  const triggerIconPath = $derived(
    nativeMenus && !isChat && currentProject && !currentProject.isWorktree
      ? (currentProject.fileIconPath ?? null)
      : undefined,
  );
  let triggerIconDataUri = $state<string | undefined>();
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
    const rect = triggerButtonEl.getBoundingClientRect();
    nativeMenuOpen = true;
    try {
      const id = await presentNativeMenu(
        projectMenuItems,
        { x: rect.left, y: rect.bottom + 4 },
        { highlightStyle: "themed" },
      );
      if (id !== undefined) void handleMenuSelect(id);
    } finally {
      nativeMenuOpen = false;
    }
  }
</script>

{#snippet triggerContent()}
  {#if triggerIconDataUri !== undefined}
    <img src={triggerIconDataUri} alt="" class="size-4 shrink-0" aria-hidden="true" />
  {:else}
    <Icon
      name={isChat ? "chats" : currentProject?.isWorktree ? "git-branch" : "folder"}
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
    {currentLabel}
  </span>
  <Icon name="chevron" size={12} class="shrink-0 opacity-60" aria-hidden="true" />
{/snippet}

{#if shouldRender}
  <div class={["min-w-0 max-w-[260px]", emptyStateDesktop && "desktop-empty-state-control-wrap"]}>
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
            <div role="separator" class="menu-separator"></div>
          {/if}
          <div class="text-psx-foreground-tertiary px-2 pb-1 pt-0.5 text-xs font-medium">
            Projects
          </div>

          {#each options as { id, label, depth, isWorktree } (id)}
            <!-- svelte-ignore a11y_click_events_have_key_events -->
            <div
              use:melt={$item}
              class="text-psx-foreground-primary outline-hidden hover:bg-psx-menu-hover-background data-[highlighted]:bg-psx-menu-hover-background group flex w-full items-center gap-2 rounded-md py-1.5 pr-2 text-left"
              style:padding-left={depth > 0 ? "1.75rem" : "0.5rem"}
              onclick={() => void handleMenuSelect(id)}
            >
              <Icon
                name={isWorktree ? "git-branch" : "folder"}
                size={16}
                class="shrink-0"
                aria-hidden="true"
              />
              <span class="min-w-0 truncate">{label}</span>
              {#if !isChat && id === currentProject?.id}
                <Badge size="xs" class="ml-auto uppercase">Selected</Badge>
              {/if}
            </div>
          {/each}

          {#if onAddProject}
            <div class="menu-separator"></div>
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
