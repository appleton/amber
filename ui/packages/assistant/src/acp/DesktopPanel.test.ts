import { setThemeContext } from "@camber/components/providers";
import {
  appState as acpAppState,
  ACPConversationRepositoryWriter,
  ACPLocalHistoryRepositoryWriter,
  ACPProjectRepositoryWriter,
  DESKTOP_CONFIRM_WINDOW_CLOSE_EVENT,
  desktopWorkspaceLayoutKey,
  initializeACPHostRpc,
  setACPAgentRegistryContext,
  setACPConnectionPoolContext,
  setACPConversationStatusContext,
  setACPGithubContext,
  setACPHostActions,
  setACPHostStateStore,
  setACPMCPSettingsContext,
  setACPSetupScriptOutputContext,
  setAssistantTerminalContext,
  setNotificationContext,
  type ACPConversationSummary,
  type ACPNavProject,
  type DesktopConfirmWindowCloseDetail,
  type DesktopFileViewerPanelProps,
  type RemoteHostsApi,
} from "@camber/features/acp";
import { setContextRepoContext } from "@camber/features/context";
import { setElicitationContext } from "@camber/features/elicitation";
import { initializeStatefulModule as initializeHelperApi } from "@camber/helperapi";
import { success } from "@camber/lib/async-state";
import { fireEvent, render, screen, waitFor, within } from "@testing-library/svelte";
import { tick, type Component } from "svelte";
import { SvelteMap } from "svelte/reactivity";
import { get } from "svelte/store";
import { beforeAll, beforeEach, describe, expect, it, vi } from "vitest";
import {
  readStoredDesktopLayout,
  writeStoredDefaultDesktopLayout,
  type PersistedDesktopLayout,
} from "../../../features/src/acp/components/chat/desktopLayoutPersistence";
import FileEditorMock from "../../../features/src/acp/components/chat/DesktopSplitsPane.file.mock.svelte";
import { PROJECT_LINKS_KEY } from "../../../features/src/acp/components/hosts/projectLinks";
import { _setACPAgentServersContextForTests } from "../../../features/src/acp/features/AgentServersRepository.svelte";
import { _setACPAgentUpdateContextForTests } from "../../../features/src/acp/features/AgentUpdateRepository.svelte";
import { _setACPConversationContextForTests } from "../../../features/src/acp/features/ConversationRepository.svelte";
import { _setACPLocalHistoryContextForTests } from "../../../features/src/acp/features/LocalHistoryRepository.svelte";
import { _setACPProjectContextForTests } from "../../../features/src/acp/features/ProjectRepository.svelte";
import { _setACPContextForTests } from "../../../features/src/acp/features/SessionRepository.svelte";
import { _setACPWorktreeContextForTests } from "../../../features/src/acp/features/WorktreeRepository";
import { appState, type DesktopInstanceInfo } from "../lib/store";
import type { DesktopWorkspaceTarget } from "./runtime/DesktopRuntime.svelte";
import type { Repositories } from "./runtime/shared/Repositories.svelte";

vi.mock("./AgentUpdateBanner.svelte", async () => ({
  default: (await import("./test/Empty.svelte")).default,
}));

vi.mock("../../../features/src/acp/components/chat/Prompt.svelte", async () => ({
  default: (await import("../../../features/src/acp/components/chat/Prompt.mock.svelte")).default,
}));

vi.mock("@camber/components/interactive-logo", async () => ({
  default: (await import("./test/Empty.svelte")).default,
  InteractiveLogo: (await import("./test/Empty.svelte")).default,
}));

let hostMessageSender: ReturnType<typeof vi.fn>;

describe("DesktopPanel integration", () => {
  beforeAll(() => {
    // Finish each animation on the next tick so Svelte outros (such as the
    // modal fade) complete and remove their nodes, as they would in a browser.
    Element.prototype.getAnimations = vi.fn().mockReturnValue([]);
    Element.prototype.animate = vi.fn().mockImplementation(() => {
      const animation = {
        onfinish: null as (() => void) | null,
        cancel: vi.fn(),
        finish: vi.fn(),
        pause: vi.fn(),
        play: vi.fn(),
        reverse: vi.fn(),
      };
      window.setTimeout(() => animation.onfinish?.(), 0);
      return animation;
    });
    HTMLElement.prototype.scrollTo = vi.fn();
    vi.stubGlobal("requestAnimationFrame", (callback: FrameRequestCallback) => {
      window.setTimeout(() => callback(performance.now()), 0);
      return 0;
    });
    vi.stubGlobal(
      "matchMedia",
      (query: string): MediaQueryList => ({
        matches: false,
        media: query,
        onchange: null,
        addListener: vi.fn(),
        removeListener: vi.fn(),
        addEventListener: vi.fn(),
        removeEventListener: vi.fn(),
        dispatchEvent: vi.fn(),
      }),
    );
    vi.stubGlobal(
      "ResizeObserver",
      vi.fn().mockImplementation(() => ({
        observe: vi.fn(),
        unobserve: vi.fn(),
        disconnect: vi.fn(),
      })),
    );
  });

  beforeEach(() => {
    hostMessageSender = vi.fn().mockResolvedValue(undefined);
    initializeACPHostRpc(hostMessageSender);
    initializeHelperApi({
      jsonrpcCall: vi
        .fn()
        .mockImplementation(async (method: string) =>
          method === "camber/acpNav/createChat"
            ? { path: "/state/camber/chat" }
            : method === "camber/acpNav/getWorktreeBranchPrefix"
              ? { prefix: "desktop/" }
              : {},
        ),
      jsonrpcNotify: vi.fn().mockResolvedValue(undefined),
    });
    window.localStorage.clear();
  });

  async function renderLinkedProjects({ isEditorFocused = true } = {}) {
    const localPath = "/tmp/main/repo";
    const remotePath = localPath;
    const repositories = new TestRepositories({
      projects: [project(localPath, { projectId: "shared-project" })],
    });
    const remoteHosts = {
      list: vi.fn(async () => [
        { id: "build", name: "Build Mac", transport: "ssh" as const, url: "https://build.test" },
        { id: "other", name: "Other Mac", transport: "ssh" as const, url: "https://other.test" },
      ]),
      forget: vi.fn(),
      update: vi.fn(),
      setup: { listSshHosts: vi.fn(), start: vi.fn(), cancel: vi.fn(), subscribe: vi.fn() },
      workspaces: {
        list: vi.fn(async (hostId: string) => ({
          homeDirectory: hostId === "build" ? "/tmp/main" : "/other",
          projects: [
            project(remotePath, {
              collapsed:
                hostId === "build" && remote.acpProjectRepo.projects[0]?.collapsed === true,
              projectId: hostId === "build" ? "shared-project" : "separate-clone",
              workspaceId: hostId + "-workspace",
            }),
          ],
          conversations: [
            {
              id: "same-chat-id",
              workspacePath: remotePath,
              cwd: remotePath + "/src",
              agentServer: "poolside",
              title: hostId === "build" ? "Build discussion" : "Other discussion",
              active: true,
              archived: false,
              workingDirectories: [remotePath],
            },
          ],
        })),
        worktreeStatuses: vi.fn().mockImplementation(async (hostId: string) => ({
          statuses: [
            {
              path: remotePath,
              supported: true,
              branch: `${hostId}/branch`,
              status: {
                state: "open",
                number: 42,
                title: "Build the project",
                commentCount: 0,
                checks: { status: "success", total: 0 },
              },
            },
          ],
        })),
        prDetail: vi.fn(),
        verifyAgent: vi.fn().mockResolvedValue(undefined),
        listAgents: vi.fn(async () => ({ agents: [{ id: "codex", name: "Codex" }] })),
        transfer: vi.fn(),
      },
    } satisfies RemoteHostsApi;

    const remote = new TestRepositories({
      projects: [project(remotePath)],
      conversations: [
        conversationSummary("same-chat-id", remotePath, "Build discussion", {
          workspacePath: remotePath,
        }),
      ],
    });
    const dispose = vi.fn();
    const other = new TestRepositories({ projects: [project(remotePath)] });
    other.acpRepo.agents.agentServerNames = [];
    const storeChanged = new AbortController();
    let initial = true;
    const connectHost = vi.fn(async (id: string) => {
      const connection = testConnection(id === "build" ? remote : other, dispose);
      if (id !== "build" || !initial) return connection;
      initial = false;
      return { ...connection, storeChanged: storeChanged.signal };
    });
    await renderDesktopPanel({
      connectHost,
      repositories,
      remoteHosts,
      initialState: state({ assistantHost: "desktop", defaultCwd: localPath, isEditorFocused }),
    });

    const linkedProject = within(await screen.findByRole("group", { name: "repo" }));
    await linkedProject.findByRole("button", { name: "build/branch on Build Mac" });
    const remoteGroup = within(
      await linkedProject.findByRole("group", { name: `Build Mac · ${remotePath}` }),
    );
    return {
      localPath,
      remotePath,
      repositories,
      remoteHosts,
      remote,
      dispose,
      storeChanged,
      connectHost,
      linkedProject,
      remoteGroup,
    };
  }

  it("shows remote PR status and routes branch actions to the selected workspace", async () => {
    const { remotePath, remoteHosts, linkedProject, remoteGroup } = await renderLinkedProjects();
    const workspaceTitle = await remoteGroup.findByText("build/branch");
    const prDot = await remoteGroup.findByLabelText(/PR #42 open/);
    const header = workspaceTitle.closest('[role="presentation"]')!;
    await fireEvent.pointerEnter(header, { pointerType: "mouse", buttons: 0 });
    await fireEvent.pointerEnter(prDot.parentElement!, { pointerType: "mouse", buttons: 0 });
    expect(screen.queryByRole("dialog", { name: "Workspace details" })).toBeNull();
    expect(screen.queryByRole("tooltip")).toBeNull();
    expect(remoteHosts.workspaces.prDetail).not.toHaveBeenCalled();
    await selectFromNativeContextMenu(workspaceTitle, "Copy Workspace Path", (items) =>
      expectNativeMenuSection(items, ["Copy Workspace Path", "Copy Branch Name"]),
    );
    expect(hostMessageSender).toHaveBeenCalledWith("writeToClipboard", [remotePath]);
    await selectFromNativeContextMenu(workspaceTitle, "Copy Branch Name");
    expect(hostMessageSender).toHaveBeenCalledWith("writeToClipboard", ["build/branch"]);
    await selectFromNativeContextMenu(workspaceTitle, "Rename Branch");
    const input = await remoteGroup.findByRole("textbox", { name: "Rename branch" });
    expect(input).toHaveValue("build/branch");
    expect(input).toMatchObject({ selectionStart: 0, selectionEnd: "build/branch".length });
    await fireEvent.input(input, { target: { value: "build/renamed" } });
    await fireEvent.keyDown(input, { key: "Enter" });
    await waitFor(() =>
      expect(hostMessageSender).toHaveBeenCalledWith("jsonrpc", [
        "camber/git/renameBranch",
        { path: remotePath, branch: "build/branch", newBranch: "build/renamed" },
      ]),
    );
    await selectFromNativeContextMenu(await remoteGroup.findByText("build/branch"), "New Branch…");
    expect(hostMessageSender).toHaveBeenCalledWith("jsonrpc", [
      "camber/git/branches",
      { path: remotePath, createPrefix: "desktop/" },
    ]);
    await waitFor(() =>
      expect(hostMessageSender).toHaveBeenCalledWith("jsonrpc", [
        "camber/git/switchBranch",
        { path: remotePath, createPrefix: "desktop/" },
      ]),
    );
    expect(linkedProject.getByRole("button", { name: "build/branch on Build Mac" })).toBeVisible();
  });

  it("opens local chat and project drafts without a transfer or dialog", async () => {
    const { localPath, repositories, remoteHosts, connectHost, linkedProject } =
      await renderLinkedProjects();
    await fireEvent.click(screen.getByRole("button", { name: "New chat" }));
    await fireEvent.click(await screen.findByRole("menuitem", { name: "This Mac" }));
    await waitFor(() =>
      expect(repositories.acpRepo.createSession).toHaveBeenCalledWith(
        "/state/camber/chat",
        "poolside",
        expect.stringMatching(/^conversation:/),
        { isChat: true },
      ),
    );
    expect(screen.queryByRole("dialog", { name: "New conversation" })).toBeNull();

    await selectFromNativeContextMenu(
      linkedProject.getByRole("button", { name: "Collapse repo" }),
      "New Conversation",
    );
    expect(screen.queryByRole("dialog", { name: "New conversation" })).toBeNull();
    await waitFor(() =>
      expect(repositories.acpRepo.createSession).toHaveBeenCalledWith(localPath, "poolside", null),
    );
    expect(remoteHosts.workspaces.transfer).not.toHaveBeenCalled();
    expect(connectHost).toHaveBeenCalledWith("other");
    await waitFor(() =>
      expect(screen.queryByRole("dialog", { name: "New conversation" })).toBeNull(),
    );
  });

  it("refreshes workspace choices and creates a sibling without replacing the draft", async () => {
    const { localPath, repositories } = await renderLinkedProjects();
    const draft = JSON.stringify(["local", "conversation-local"]);
    expect(activePromptKey()?.textContent).toBe(draft);
    const picker = () => screen.getByRole("button", { name: /^Change chat, project/ });
    const added = project("/tmp/added", {
      isWorktree: true,
      parentPath: localPath,
      branch: "team/added",
      projectId: "shared-project",
    });
    repositories.acpProjectRepo.refresh.mockImplementationOnce(async () => {
      await repositories.acpProjectRepo.upsertProject(added);
    });
    await fireEvent.click(picker());
    await fireEvent.click(await screen.findByRole("menuitem", { name: "team/added" }));
    await waitFor(() => expect(picker()).toHaveTextContent(/^team\/added$/));
    expect(activePromptKey()?.textContent).toBe(draft);

    const created = { ...added, path: "/tmp/created", name: "created", branch: "team/new" };
    repositories.acpWorktreeRepo.prepareWorktree.mockResolvedValue(created);
    repositories.acpWorktreeRepo.createWorktree.mockImplementation(async () => {
      await repositories.acpProjectRepo.upsertProject(created);
      return created;
    });
    await fireEvent.click(picker());
    const create = screen.getAllByRole("menuitem", { name: "New Workspace…" });
    expect(create).toHaveLength(2);
    expect(create[1]).toBeDisabled(); // The other project only exists on another host.
    await fireEvent.click(create[0]);
    await waitFor(() => expect(picker()).toHaveTextContent(/^team\/new$/));
    expect(repositories.acpWorktreeRepo.prepareWorktree).toHaveBeenCalledExactlyOnceWith(localPath);
    expect(repositories.acpRepo.createSession).toHaveBeenCalledWith(
      created.path,
      "poolside",
      "conversation-local",
      { isChat: false, moveDraft: true },
    );
    expect(activePromptKey()?.textContent).toBe(draft);
    expect(screen.getByRole("button", { name: "Submit" })).toBeEnabled();
  });

  it("replaces only the expired host runtime when its store changes", async () => {
    const { connectHost, dispose, storeChanged, linkedProject } = await renderLinkedProjects();
    await waitFor(() => expect(connectHost).toHaveBeenCalledTimes(2));
    storeChanged.abort();
    await waitFor(() => expect(connectHost).toHaveBeenCalledTimes(3));
    expect(connectHost).toHaveBeenLastCalledWith("build");
    expect(dispose).toHaveBeenCalledOnce();
    await fireEvent.click(
      await linkedProject.findByRole("button", { name: "build/branch on Build Mac" }),
    );
    await waitFor(() => expect(activePromptKey()).toHaveTextContent("same-chat-id"));
  });

  it("keeps the remote workspace when immediately archiving its last open chat", async () => {
    const { remotePath, remote, repositories, linkedProject } = await renderLinkedProjects();
    await fireEvent.click(linkedProject.getByRole("button", { name: "build/branch on Build Mac" }));
    await waitFor(() => expect(activePromptKey()).toHaveTextContent("same-chat-id"));
    await openHome();
    const chat = within(screen.getByRole("region", { name: "Workspace home" })).getByText(
      "Build discussion",
    );
    remote.acpRepo.createSession.mockClear();
    remote.acpConversationRepo.archiveSession.mockResolvedValueOnce(["same-chat-id"]);
    await fireEvent(
      chat,
      new MouseEvent("auxclick", { button: 1, bubbles: true, cancelable: true }),
    );

    await waitFor(() => expect(remote.acpConversationRepo.archiveSession).toHaveBeenCalledOnce());
    expect(repositories.acpConversationRepo.archiveSession).not.toHaveBeenCalled();
    expect(remote.acpConversationRepo.archiveSession).toHaveBeenCalledWith(
      remotePath,
      expect.any(String),
      "poolside",
      "same-chat-id",
    );
    expect(remote.acpRepo.createSession).toHaveBeenCalledWith(
      remotePath,
      "poolside",
      expect.any(String),
    );
    expect(screen.getByRole("tab", { name: "New conversation" })).toHaveAttribute(
      "aria-selected",
      "true",
    );
  });

  it("marks a visible remote conversation read when the window regains focus", async () => {
    const { linkedProject, remote, repositories } = await renderLinkedProjects({
      isEditorFocused: false,
    });
    remote.acpRepo.getConversationStatus.mockReturnValue({
      working: false,
      waitingForUser: false,
      unread: true,
    });
    await fireEvent.click(linkedProject.getByRole("button", { name: "build/branch on Build Mac" }));
    await waitFor(() => expect(activePromptKey()).toHaveTextContent("same-chat-id"));
    expect(remote.acpRepo.clearUnread).not.toHaveBeenCalled();

    appState.update((current) => ({ ...current, isEditorFocused: true }));
    await waitFor(() =>
      expect(remote.acpRepo.clearUnread).toHaveBeenCalledWith("same-chat-id", "poolside"),
    );
    expect(repositories.acpRepo.clearUnread).not.toHaveBeenCalled();
  });

  it("opens the linked host's conversation and reuses its existing workspace draft", async () => {
    const { remotePath, repositories, remote, dispose, connectHost, linkedProject, remoteGroup } =
      await renderLinkedProjects();
    const remoteChat = await linkedProject.findByRole("button", {
      name: "build/branch on Build Mac",
    });
    expect(
      await screen.findByRole("button", { name: "other/branch on Other Mac" }),
    ).toBeInTheDocument();
    expect(linkedProject.queryByRole("button", { name: "other/branch on Other Mac" })).toBeNull();
    await fireEvent.click(remoteChat);
    expect(connectHost).toHaveBeenCalledWith("build");
    await waitFor(() => expect(activePromptKey()).toHaveTextContent("same-chat-id"));
    expect(activePromptKey()?.textContent).toBe(JSON.stringify(["build", "same-chat-id"]));
    expect(remote.acpRepo.loadSessionRecord).toHaveBeenCalledOnce();
    expect(repositories.acpRepo.loadSessionRecord).not.toHaveBeenCalled();
    expect(get(acpAppState).environment.isRemote).toBeFalsy();
    expect(remoteChat).toBeVisible();
    await fireEvent.click(screen.getByRole("button", { name: "New conversation" }));
    await waitFor(() =>
      expect(screen.getByRole("button", { name: /^Host: / })).toHaveTextContent("Build Mac"),
    );
    expect(dispose).not.toHaveBeenCalled();
    await waitFor(() =>
      expect(remote.acpRepo.createSession).toHaveBeenCalledWith(
        remotePath,
        "poolside",
        expect.stringMatching(/^conversation:/),
        { isChat: false },
      ),
    );

    const remoteDraft = activePromptKey()!.textContent!;
    const newConversation = screen.getByRole("button", { name: "New conversation" });
    expect(newConversation).not.toHaveAttribute("aria-current");
    expect(remoteGroup.getByRole("button", { name: "build/branch on Build Mac" })).toHaveAttribute(
      "aria-current",
      "true",
    );
    await selectHomeConversation("Build discussion");
    await waitFor(() => expect(activePromptKey()).toHaveTextContent("same-chat-id"));
    expect(newConversation).not.toHaveAttribute("aria-current");
    await fireEvent.click(await screen.findByRole("tab", { name: "New conversation" }));
    await waitFor(() => expect(activePromptKey()?.textContent).toBe(remoteDraft));
    await selectHomeConversation("Build discussion");
    await waitFor(() => expect(activePromptKey()).toHaveTextContent("same-chat-id"));
    remote.acpRepo.createSession.mockClear();
    await fireEvent.click(screen.getByRole("button", { name: "New conversation" }));
    await waitFor(() => expect(activePromptKey()).toHaveTextContent(remoteDraft));
    expect(remote.acpRepo.createSession).not.toHaveBeenCalled();
  });

  it("links another clone, sets up its agent and restores the project after unlinking", async () => {
    const { localPath, remotePath, remoteHosts, connectHost, linkedProject } =
      await renderLinkedProjects();
    expect(screen.queryByRole("button", { name: /Manage clone links for/ })).toBeNull();
    await selectFromNativeClickMenu(
      linkedProject.getByRole("button", { name: "More actions for repo" }),
      "Manage Clone Links...",
    );
    const linkDialog = within(await screen.findByRole("dialog", { name: "Project clone links" }));
    const clonePicker = linkDialog.getByRole("combobox", { name: "Clone on another host" });
    const cloneOption = within(clonePicker).getByRole("option", {
      name: `repo · Other Mac · ${remotePath}`,
    });
    expect(within(clonePicker).getAllByRole("option")).toHaveLength(2);
    expect(linkDialog.getByRole("button", { name: "Link Projects" })).toBeDisabled();
    await fireEvent.change(clonePicker, {
      target: { value: (cloneOption as HTMLOptionElement).value },
    });
    await fireEvent.click(linkDialog.getByRole("button", { name: "Link Projects" }));
    expect(
      await linkedProject.findByRole("button", { name: "other/branch on Other Mac" }),
    ).toBeInTheDocument();

    remoteHosts.workspaces.listAgents.mockResolvedValue({ agents: [] });
    await selectFromNativeContextMenu(
      linkedProject.getByRole("button", { name: "other/branch on Other Mac" }),
      "New Conversation",
    );
    expect(screen.queryByRole("dialog", { name: "New conversation" })).toBeNull();
    const hostPicker = () => screen.getByRole("button", { name: /^Host: / });
    await waitFor(() => expect(hostPicker()).toHaveTextContent("Other Mac"));
    await fireEvent.click(await screen.findByRole("button", { name: "Set up an agent" }));
    expect(await screen.findByRole("button", { name: /^Agent settings host: / })).toHaveTextContent(
      "Other Mac",
    );
    expect(connectHost).toHaveBeenCalledWith("other");
    remoteHosts.workspaces.listAgents.mockResolvedValue({
      agents: [{ id: "codex", name: "Codex" }],
    });
    await fireEvent.click(screen.getByRole("button", { name: "Back to draft" }));
    await waitFor(() => expect(hostPicker()).toHaveTextContent("Other Mac"));
    expect(await screen.findByRole("button", { name: "Agent" })).toHaveTextContent("Codex");
    await fireEvent.click(hostPicker());
    await fireEvent.click(screen.getByRole("menuitem", { name: "This Mac" }));
    expect(hostPicker()).toHaveTextContent("This Mac");
    expect(remoteHosts.workspaces.transfer).not.toHaveBeenCalled();
    await selectFromNativeClickMenu(
      linkedProject.getByRole("button", { name: "More actions for repo" }),
      "Manage Clone Links...",
    );
    const unlinkDialog = within(await screen.findByRole("dialog", { name: "Project clone links" }));
    await fireEvent.click(unlinkDialog.getByRole("button", { name: /^Unlink / }));
    await waitFor(() =>
      expect(linkedProject.queryByRole("button", { name: "other/branch on Other Mac" })).toBeNull(),
    );
    await selectFromNativeClickMenu(
      linkedProject.getByRole("button", { name: "More actions for repo" }),
      "Project Settings...",
    );
    const settingsHeader = within((await screen.findByText("~/repo")).closest("header")!);
    expect(settingsHeader.getByText(localPath)).toBeVisible();
    expect(settingsHeader.getByText("Build Mac")).toBeVisible();
    expect(settingsHeader.queryByText("Other Mac")).toBeNull();
  });

  it("uses the selected host for the archived chat list and read-only preview", async () => {
    const repositories = new TestRepositories({ projects: [project("/local")] });
    const remote = new TestRepositories({
      projects: [project("/remote/tools")],
      localHistory: [conversationSummary("remote-history", "/remote/tools", "Archived on Build")],
    });
    const remoteHosts: RemoteHostsApi = {
      list: vi.fn(async () => [
        { id: "build", name: "Build Mac", transport: "ssh" as const, url: "https://build.test" },
      ]),
      forget: vi.fn(),
      update: vi.fn(),
      setup: { listSshHosts: vi.fn(), start: vi.fn(), cancel: vi.fn(), subscribe: vi.fn() },
      workspaces: {
        list: vi.fn(async () => ({
          projects: [project("/remote/tools", { projectId: "tools", workspaceId: "main" })],
          conversations: [],
        })),
        listAgents: vi.fn(async () => ({ agents: [{ id: "remote-only", name: "Remote only" }] })),
        verifyAgent: vi.fn(),
        transfer: vi.fn(),
      },
    };
    await renderDesktopPanel({
      repositories,
      remoteHosts,
      connectHost: async () => testConnection(remote),
      initialState: state({ assistantHost: "desktop", defaultCwd: "/local" }),
    });
    await openArchivedChats();
    const picker = await screen.findByRole("button", { name: /^Archived chats host:/ });
    await fireEvent.click(picker);
    await fireEvent.click(await screen.findByRole("menuitem", { name: "Build Mac" }));
    const archived = await screen.findByText("Archived on Build");
    await fireEvent.click(archived);
    expect(await screen.findByRole("dialog")).toBeVisible();
    expect(repositories.acpRepo.loadSessionRecord).not.toHaveBeenCalled();
    expect(remote.acpConversationRepo.restoreConversation).not.toHaveBeenCalled();
  });

  it("starts a sidebar draft on its host when this Mac has no agents", async () => {
    const repositories = new TestRepositories();
    repositories.acpRepo.agents.agentServerNames = [];
    const remoteHosts: RemoteHostsApi = {
      list: vi.fn(async () => [
        { id: "build", name: "Build Mac", transport: "ssh" as const, url: "https://build.test" },
      ]),
      forget: vi.fn(),
      update: vi.fn(),
      setup: { listSshHosts: vi.fn(), start: vi.fn(), cancel: vi.fn(), subscribe: vi.fn() },
      workspaces: {
        list: vi.fn(async () => ({
          projects: [project("/remote/tools", { projectId: "tools", workspaceId: "main" })],
          conversations: [],
        })),
        listAgents: vi.fn(async () => ({ agents: [{ id: "remote-only", name: "Remote only" }] })),
        verifyAgent: vi.fn(),
        transfer: vi.fn(),
      },
    };
    await renderDesktopPanel({
      repositories,
      remoteHosts,
      initialState: state({ assistantHost: "desktop", defaultCwd: "" }),
    });
    await selectFromNativeContextMenu(
      await screen.findByRole("button", { name: "Main checkout on Build Mac" }),
      "New Conversation",
    );
    await waitFor(() =>
      expect(screen.getByRole("button", { name: /^Host: / })).toHaveTextContent("Build Mac"),
    );
    expect(await screen.findByRole("button", { name: "Agent" })).toHaveTextContent("Remote only");
    expect(repositories.acpRepo.createSession).not.toHaveBeenCalled();
  });

  it("opens the remote launch conversation once both navigation repositories hydrate", async () => {
    const workspacePath = "/remote/worktrees/feature";
    const selected = conversationSummary("remote-launch", workspacePath, "Remote launch", {
      workspacePath,
    });
    const projects = [project(workspacePath)];
    const repositories = new TestRepositories({ projects, conversations: [selected] });
    repositories.acpProjectRepo.refreshState = { status: "loading" };
    repositories.acpConversationRepo.refreshState = { status: "loading" };
    const onInitialScreenSettled = vi.fn();
    const takeInitialWorkspaceTarget = vi.fn().mockResolvedValue({
      workspacePath,
      conversationId: selected.id,
    });
    await renderDesktopPanel({
      repositories,
      initialState: state({ assistantHost: "desktop", defaultCwd: "/remote", isRemote: true }),
      takeInitialWorkspaceTarget,
      onInitialScreenSettled,
    });
    expect(activePromptKey()?.textContent).not.toBe(selected.id);

    repositories.acpProjectRepo.refreshState = success(projects);
    await tick();
    expect(activePromptKey()?.textContent).not.toBe(selected.id);

    repositories.acpConversationRepo.refreshState = success([selected]);
    await waitFor(() => expect(activePromptKey()).toHaveTextContent(selected.id));
    expect(takeInitialWorkspaceTarget).toHaveBeenCalledExactlyOnceWith();
    expect(repositories.acpRepo.loadSessionRecord).toHaveBeenCalledExactlyOnceWith(
      selected.sessionId,
      workspacePath,
      expect.objectContaining({ conversationId: selected.id }),
      selected.agentServer,
      {},
    );
    await waitFor(() => expect(onInitialScreenSettled).toHaveBeenCalledOnce());
    expect(repositories.acpRepo.createSession).not.toHaveBeenCalled();
  });

  it("restores a remote draft with its existing conversation ID and agent", async () => {
    const workspacePath = "/remote/repo";
    const draft = conversationSummary("existing-draft", workspacePath, "Draft", {
      workspacePath,
      sessionId: null,
    });
    const repositories = new TestRepositories({
      projects: [project(workspacePath)],
      conversations: [draft],
    });
    const acknowledge = vi.fn();
    await renderDesktopPanel({
      repositories,
      initialState: state({ assistantHost: "desktop", defaultCwd: "/remote", isRemote: true }),
      takeInitialWorkspaceTarget: async () => ({
        workspacePath,
        conversationId: draft.id,
        acknowledge,
      }),
    });
    await waitFor(() => expect(acknowledge).toHaveBeenCalledExactlyOnceWith());
    expect(repositories.acpRepo.createSession).toHaveBeenCalledExactlyOnceWith(
      workspacePath,
      draft.agentServer,
      draft.id,
      { isPendingConversationPersisted: true },
    );
    expect(repositories.acpRepo.loadSessionRecord).not.toHaveBeenCalled();
  });

  it("clears the remote npx warning while agent settings stays open after installation", async () => {
    const registry = vi.spyOn(globalThis, "fetch").mockResolvedValue(
      Response.json({
        agents: [
          {
            id: "claude-acp",
            name: "Claude",
            version: "1",
            description: "Claude",
            distribution: { npx: { package: "claude-acp" } },
          },
        ],
      }),
    );
    const check = vi
      .fn()
      .mockResolvedValueOnce({ npx: { available: false } })
      .mockResolvedValue({ npx: { available: true } });
    initializeHelperApi({
      jsonrpcCall: vi.fn(async (method: string) =>
        method === "camber/acpNav/checkAgentRuntimes" ? check() : {},
      ),
      jsonrpcNotify: vi.fn(),
    });
    vi.useFakeTimers({ toFake: ["setInterval", "clearInterval"] });
    try {
      const { default: Settings } = await import("./test/AgentSettings.svelte");
      const repos = new TestRepositories();
      render(Settings, { provide: () => repos.provide() });
      expect(await screen.findByText(/npx was not found/)).toBeVisible();
      await vi.advanceTimersByTimeAsync(5000);
      await waitFor(() => expect(screen.queryByText(/npx was not found/)).toBeNull());
      await vi.advanceTimersByTimeAsync(5000);
      expect(check).toHaveBeenCalledTimes(2);
    } finally {
      vi.useRealTimers();
      registry.mockRestore();
    }
  });

  it("creates a remote launch draft in the exact worktree and reveals it", async () => {
    const parentPath = "/remote/project";
    const workspacePath = "/remote/worktrees/feature";
    const repositories = new TestRepositories({
      projects: [
        project(parentPath, { collapsed: true }),
        project(workspacePath, { isWorktree: true, parentPath, collapsed: true }),
      ],
    });
    const takeInitialWorkspaceTarget = vi.fn().mockResolvedValue({ workspacePath, newChat: true });
    await renderDesktopPanel({
      repositories,
      initialState: state({ assistantHost: "desktop", defaultCwd: "/remote", isRemote: true }),
      takeInitialWorkspaceTarget,
    });
    await waitFor(() => {
      expect(repositories.acpRepo.createSession).toHaveBeenCalledExactlyOnceWith(
        workspacePath,
        "poolside",
        null,
      );
      expect(repositories.acpProjectRepo.setProjectCollapsed.mock.calls).toEqual([
        [parentPath, false],
        [workspacePath, false],
      ]);
    });
    expect(takeInitialWorkspaceTarget).toHaveBeenCalledOnce();
  });

  it.each([
    ["workspace removed", false, "/remote/target", "workspace is no longer registered"],
    ["conversation rehomed", true, "/remote/other", "conversation is no longer in this workspace"],
  ])(
    "shows a remote launch error when the %s",
    async (_, workspaceExists, currentPath, message) => {
      const workspacePath = "/remote/target";
      const conversationId = "stale-remote-chat";
      const repositories = new TestRepositories({
        projects: [project("/remote/other"), ...(workspaceExists ? [project(workspacePath)] : [])],
        conversations: [
          conversationSummary(conversationId, workspacePath, "Stale conversation", {
            workspacePath: currentPath,
          }),
        ],
      });
      await renderDesktopPanel({
        repositories,
        initialState: state({ assistantHost: "desktop", defaultCwd: "/remote", isRemote: true }),
        takeInitialWorkspaceTarget: vi.fn().mockResolvedValue({ workspacePath, conversationId }),
      });
      expect(await screen.findByRole("alert")).toHaveTextContent(message);
      expect(activePromptKey()).not.toHaveTextContent(conversationId);
      await fireEvent.click(screen.getByRole("button", { name: "Dismiss" }));
      expect(screen.queryByRole("alert")).not.toBeInTheDocument();
    },
  );

  it("lands a workspace-only remote launch in that workspace without persisting a draft", async () => {
    const workspacePath = "/remote/target-project";
    const repositories = new TestRepositories({
      projects: [project("/remote/first-project"), project(workspacePath)],
    });
    await renderDesktopPanel({
      repositories,
      initialState: state({ assistantHost: "desktop", defaultCwd: "/remote", isRemote: true }),
      takeInitialWorkspaceTarget: vi.fn().mockResolvedValue({ workspacePath }),
    });
    await waitFor(() =>
      expect(repositories.acpRepo.createSession).toHaveBeenCalledExactlyOnceWith(
        workspacePath,
        "poolside",
        null,
      ),
    );
    const session = repositories.acpRepo.createSession.mock.results[0].value;
    expect(session.persistPendingConversation).not.toHaveBeenCalled();
  });

  it.each([false, true])("keeps ordinary launch behavior (remote=%s)", async (isRemote) => {
    const workspacePath = "/default-project";
    const repositories = new TestRepositories({ projects: [project(workspacePath)] });
    const takeInitialWorkspaceTarget = vi.fn().mockResolvedValue(null);
    await renderDesktopPanel({
      repositories,
      initialState: state({ assistantHost: "desktop", defaultCwd: "/home", isRemote }),
      takeInitialWorkspaceTarget,
    });
    await waitFor(() => expect(repositories.acpRepo.createSession).toHaveBeenCalled());
    expect(takeInitialWorkspaceTarget).toHaveBeenCalledTimes(isRemote ? 1 : 0);
    expect(repositories.acpProjectRepo.setProjectCollapsed).not.toHaveBeenCalled();
  });

  it("keeps the workspace selected before and after a draft appears in its conversation list", async () => {
    const path = "/tmp/repo";
    const repositories = new TestRepositories({ projects: [project(path)] });
    await renderDesktopPanel({
      repositories,
      initialState: state({ assistantHost: "desktop", defaultCwd: path }),
    });
    const newConversation = screen.getByRole("button", { name: "New conversation" });
    const workspace = await screen.findByRole("button", { name: "Main checkout" });
    await fireEvent.click(newConversation);
    await waitFor(() => expect(workspace).toHaveAttribute("aria-current", "true"));
    expect(newConversation).not.toHaveAttribute("aria-current");
    expect(workspace.closest(".desktop-sidebar-workspace")).toHaveTextContent("0 conversations");
    const id = activePromptKey()!.textContent!;
    const repo = repositories.acpConversationRepo;
    repo.applyNavState({
      conversations: [
        { id, cwd: path, workspacePath: path, agentServer: "poolside", active: true },
      ],
    });
    await openHome();
    expect(screen.queryByTestId("acp-conversation-row")).toBeNull();
    expect(workspace.closest(".desktop-sidebar-workspace")).toHaveTextContent("0 conversations");
    repo.setDraftTitle(id, "Hello there");
    expect(await screen.findByTestId("acp-conversation-row")).toHaveTextContent("Hello there");
    expect(workspace.closest(".desktop-sidebar-workspace")).toHaveTextContent("1 conversation");
    expect(newConversation).not.toHaveAttribute("aria-current");
    expect(workspace).toHaveAttribute("aria-current", "true");
    repo.setDraftTitle(id, "");
    await tick();
    expect(screen.queryByTestId("acp-conversation-row")).toBeNull();
    expect(workspace.closest(".desktop-sidebar-workspace")).toHaveTextContent("0 conversations");
    expect(screen.getByRole("tab", { name: "New conversation" })).toBeInTheDocument();
    expect(workspace).toHaveAttribute("aria-current", "true");
  });

  async function previewSidebarPush() {
    const path = "/tmp/repo";
    const repositories = new TestRepositories({
      projects: [project(path, { projectId: "local", workspaceId: "main" })],
      conversations: [conversationSummary("old", path, "Existing conversation")],
    });
    let checked!: () => void;
    let fail!: (error: Error) => void;
    let finish!: () => void;
    const transfer = vi.fn(
      (
        _input: { requestId: string },
        report?: (event: { stage: "transfer"; output: string }) => void,
        signal?: AbortSignal,
      ) =>
        new Promise<{ workspacePath: string; workspaceId: string; verify: () => Promise<boolean> }>(
          (resolve, reject) => {
            signal?.addEventListener("abort", () => reject(signal.reason), { once: true });
            checked = () => report?.({ stage: "transfer", output: "Counting objects: 123" });
            fail = reject;
            finish = () =>
              resolve({
                workspacePath: "/remote/topic",
                workspaceId: "topic",
                verify: async () => true,
              });
          },
        ),
    );
    const remoteHosts: RemoteHostsApi = {
      list: vi.fn(async () => [
        { id: "remote", name: "Build Mac", transport: "ssh" as const, url: "https://build.test" },
      ]),
      forget: vi.fn(),
      update: vi.fn(),
      setup: { listSshHosts: vi.fn(), start: vi.fn(), cancel: vi.fn(), subscribe: vi.fn() },
      workspaces: {
        list: vi.fn(async () => ({ projects: [], conversations: [] })),
        verifyAgent: vi.fn(),
        listAgents: vi.fn(async () => ({ agents: [{ id: "codex", name: "Codex" }] })),
        transfer,
      },
    };
    await renderDesktopPanel({
      repositories,
      remoteHosts,
      initialState: state({ assistantHost: "desktop", defaultCwd: path }),
    });
    await waitFor(() => expect(remoteHosts.workspaces!.list).toHaveBeenCalled());
    await fireEvent.click(screen.getByRole("button", { name: "Add workspace for repo" }));
    await fireEvent.click(await screen.findByRole("menuitem", { name: "Build Mac" }));
    expect(await screen.findByRole("button", { name: "~/projects/repo" })).toBeVisible();
    expect(screen.getByRole("heading", { name: "Push workspace to host" })).toBeVisible();
    expect(screen.getByRole("group", { name: "Push workspace to Build Mac" })).toHaveTextContent(
      "Create ~/projects/repo and push the latest commit from your local repo.",
    );
    expect(screen.queryByText("Pushing project")).toBeNull();
    expect(transfer).not.toHaveBeenCalled();
    return {
      checked: () => checked(),
      fail: (error: Error) => fail(error),
      finish: () => finish(),
      list: remoteHosts.workspaces!.list,
      transfer,
    };
  }

  it("opens the regular host and project pickers above setup without a cancel action", async () => {
    const { transfer } = await previewSidebarPush();
    expect(screen.getByRole("button", { name: /^Host: / })).toHaveTextContent("Build Mac");
    expect(screen.getByTestId("empty-state-container")).toHaveTextContent(
      "Start a new conversation",
    );
    expect(screen.queryByRole("button", { name: "Cancel" })).toBeNull();
    expect(transfer).not.toHaveBeenCalled();
  });

  it("leaves an unconfirmed push behind when navigating to a conversation", async () => {
    const { transfer } = await previewSidebarPush();
    await fireEvent.click(await screen.findByRole("button", { name: "Main checkout" }));
    await selectHomeConversation("Existing conversation");
    await waitFor(() => expect(activePromptKey()).toHaveTextContent("old"));
    expect(screen.queryByRole("button", { name: "Push" })).toBeNull();
    expect(transfer).not.toHaveBeenCalled();
  });

  async function startSidebarPush() {
    const preview = await previewSidebarPush();
    const card = screen.getByRole("group", { name: "Push workspace to Build Mac" });
    await fireEvent.click(screen.getByRole("button", { name: "Push" }));
    await waitFor(() => expect(preview.transfer).toHaveBeenCalledOnce());
    expect(preview.transfer.mock.calls[0]![0]).toMatchObject({ checkoutPath: "~/projects/repo" });
    return { ...preview, card, requestId: preview.transfer.mock.calls[0]![0].requestId };
  }

  it("keeps the steps and cancel action inside the original push card", async () => {
    const { card, checked, transfer } = await startSidebarPush();
    expect(within(card).getByRole("heading", { name: "Pushing…" })).toBeVisible();
    expect(within(card).getByText("~/projects/repo").parentElement).toHaveTextContent(
      /^~\/projects\/repo$/,
    );
    const host = () => screen.getByRole("button", { name: /^Host: / });
    const project = () =>
      screen.getByRole("button", { name: /^Change chat, project, or workspace/ });
    expect(host()).toBeDisabled();
    expect(project()).toBeDisabled();
    await fireEvent.pointerEnter(host().closest("[data-melt-tooltip-trigger]")!);
    expect(await screen.findByText("Cancel the push to change the host or project.")).toBeVisible();
    expect(within(card).getByText("Preparing")).toBeVisible();
    expect(screen.queryByRole("button", { name: "~/projects/repo" })).toBeNull();
    checked();
    expect(await within(card).findByText("Counting objects: 123")).toBeVisible();
    expect(screen.getAllByText("Pushing project")).toHaveLength(1);
    await fireEvent.click(within(card).getByRole("button", { name: "Cancel" }));
    expect(transfer.mock.calls[0]![2]?.aborted).toBe(true);
    expect(await within(card).findByRole("button", { name: "Push" })).toBeEnabled();
    expect(host()).toBeEnabled();
    expect(project()).toBeEnabled();
    expect(within(card).getByRole("button", { name: "~/projects/repo" })).toBeEnabled();
    checked();
    await tick();
    expect(screen.queryByText("Pushing project")).toBeNull();
    expect(screen.queryByRole("alert")).toBeNull();
    expect(screen.getByTestId("prompt-interaction-container")).toHaveProperty("inert", true);
  });

  it("opens the new conversation page during a sidebar push and reports failures inline", async () => {
    const { checked, fail, requestId, card } = await startSidebarPush();
    const tab = await screen.findByRole("tab", { name: "New conversation" });
    expect(tab).toHaveAttribute("aria-selected", "true");
    expect(screen.getByRole("button", { name: /^Host: / })).toHaveTextContent("Build Mac");
    expect(screen.getByText("Step 1 of 3. Preparing.")).toBeVisible();
    expect(screen.getByTestId("prompt-interaction-container")).toHaveProperty("inert", true);
    expect(screen.getByRole("button", { name: "Submit" })).toBeDisabled();
    checked();
    expect(await screen.findByText("Step 2 of 3. Pushing project.")).toBeVisible();
    expect(screen.getByText("Counting objects: 123")).toBeVisible();
    expect(screen.queryByText("Transferring project…")).toBeNull();
    fail(new Error("Disk full"));
    const error = await screen.findByRole("alert");
    expect(error).toHaveTextContent("Disk full");
    expect(card).toContainElement(error);
    expect(error.closest("[data-acp-composer]")).not.toBeNull();
    expect(error.closest('[data-desktop-tab-content-surface="main"]')).not.toBeNull();
    expect(tab).toHaveAttribute("aria-selected", "true");
    expect(screen.getByText("Counting objects: 123")).toBeVisible();
    expect(screen.getByRole("button", { name: "Submit" })).toBeDisabled();
    await fireEvent.click(screen.getByRole("button", { name: "Dismiss" }));
    expect(screen.queryByText(/Disk full/)).toBeNull();
    expect(screen.getByTestId("prompt-interaction-container")).toHaveProperty("inert", true);
    expect(screen.getByRole("button", { name: "Push" })).toBeEnabled();
    expect(readStoredDesktopLayout(requestId)).toBeUndefined();
  });

  it("keeps the only workspace creation tab open on a native close command", async () => {
    const { checked, fail } = await startSidebarPush();
    checked();
    await screen.findByText("Step 2 of 3. Pushing project.");
    expect(screen.queryByRole("button", { name: "Close New conversation" })).toBeNull();
    const close = new CustomEvent("camber:desktop-close-tab", { cancelable: true });
    window.dispatchEvent(close);
    expect(close.defaultPrevented).toBe(true);
    fail(new Error("Upload failed"));
    await screen.findByText(/Upload failed/);
    await fireEvent.click(screen.getByRole("button", { name: "Dismiss" }));
    expect(screen.getAllByRole("tab", { name: "New conversation" })).toHaveLength(1);
  });

  it("keeps completed setup output in the local draft until its first prompt", async () => {
    const path = "/tmp/repo";
    const workspace = project("/tmp/topic", { isWorktree: true, parentPath: path });
    const repositories = new TestRepositories({
      projects: [project(path, { setupScript: "echo ready" })],
    });
    repositories.acpWorktreeRepo.prepareWorktree.mockResolvedValue(workspace);
    repositories.acpWorktreeRepo.createWorktree.mockImplementation(
      async (
        _path: string,
        _prepared: ACPNavProject,
        _status: unknown,
        _signal: unknown,
        options: { onProgress: (event: { stage: "setup"; output: string }) => void },
      ) => {
        options.onProgress({ stage: "setup", output: "Setup succeeded\n" });
        await repositories.acpProjectRepo.upsertProject(workspace);
        return workspace;
      },
    );
    await renderDesktopPanel({
      repositories,
      initialState: state({ assistantHost: "desktop", defaultCwd: path }),
    });
    await fireEvent.click(await screen.findByRole("button", { name: "Add workspace for repo" }));
    await screen.findByText("Workspace ready.");
    expect(screen.getByRole("region", { name: "Running setup script output" })).toHaveTextContent(
      "Setup succeeded",
    );
    expect(screen.queryByText("Pushing project")).toBeNull();
    const submit = screen.getByRole("button", { name: "Submit" });
    expect(submit).toBeEnabled();
    await fireEvent.click(submit);
    expect(screen.queryByText("Running setup script")).toBeNull();
  });

  it("keeps completed push output in a single draft on the destination host", async () => {
    const { checked, finish, list, requestId, card } = await startSidebarPush();
    checked();
    await screen.findByText("Step 2 of 3. Pushing project.");
    vi.mocked(list).mockResolvedValue({
      projects: [
        project("/remote/repo", { projectId: "local", workspaceId: "remote-main" }),
        project("/remote/topic", {
          projectId: "local",
          workspaceId: "topic",
          isWorktree: true,
          parentPath: "/remote/repo",
        }),
      ],
      conversations: [],
    });
    finish();
    await waitFor(() =>
      expect(screen.getByRole("button", { name: /^Host: / })).toHaveTextContent("Build Mac"),
    );
    expect(screen.getAllByRole("tab", { name: "New conversation" })).toHaveLength(1);
    expect(screen.getByText("Pushing project")).toBeVisible();
    expect(await within(card).findByText("Workspace ready.")).toBeInTheDocument();
    expect(card).toHaveTextContent("Pushed to ~/projects/repo");
    expect(within(card).queryByRole("button", { name: "Cancel" })).toBeNull();
    expect(screen.getByRole("region", { name: "Creating workspace output" })).toHaveTextContent(
      "Workspace ready at /remote/topic",
    );
    expect(readStoredDesktopLayout(requestId)).toBeUndefined();
  });

  it("keeps a conversation selected when a sidebar push finishes in the background", async () => {
    const { checked, finish, list } = await startSidebarPush();
    checked();
    await fireEvent.click(await screen.findByRole("button", { name: "Main checkout" }));
    await selectHomeConversation("Existing conversation");
    await waitFor(() => expect(activePromptKey()).toHaveTextContent("old"));
    vi.mocked(list).mockClear();
    finish();
    await waitFor(() => expect(list).toHaveBeenCalled());
    expect(activePromptKey()).toHaveTextContent("old");
    expect(screen.queryByRole("alert")).toBeNull();
  });

  it("keeps transitively linked local checkouts and their actions in one sidebar group", async () => {
    const firstPath = "/tmp/first/repo";
    const secondPath = "/tmp/second/repo";
    const worktreePath = "/tmp/second/topic";
    const repositories = new TestRepositories({
      projects: [
        project(firstPath, { projectId: "first" }),
        project("/tmp/unlinked"),
        project(secondPath, { projectId: "second" }),
        project(worktreePath, {
          projectId: "second",
          isWorktree: true,
          parentPath: secondPath,
        }),
      ],
      conversations: [
        conversationSummary("first-chat", firstPath, "First checkout chat"),
        conversationSummary("second-chat", secondPath, "Second checkout chat"),
        conversationSummary("topic-chat", worktreePath, "Topic worktree chat"),
      ],
    });
    localStorage.setItem(
      PROJECT_LINKS_KEY,
      JSON.stringify([
        ["first", "bridge"],
        ["bridge", "second"],
      ]),
    );
    const reorderProjects = vi.fn().mockResolvedValue(undefined);
    repositories.acpProjectRepo.reorderProjects = reorderProjects;
    const remoteHosts = {
      list: vi.fn(async () => [
        { id: "remote", name: "Build Mac", transport: "ssh" as const, url: "https://build.test" },
      ]),
      forget: vi.fn(),
      update: vi.fn(),
      setup: { listSshHosts: vi.fn(), start: vi.fn(), cancel: vi.fn(), subscribe: vi.fn() },
      workspaces: {
        list: vi.fn(async () => ({
          projects: [project("/srv/repo", { projectId: "bridge" })],
          conversations: [],
        })),
        verifyAgent: vi.fn().mockResolvedValue(undefined),
        listAgents: vi.fn(async () => ({ agents: [{ id: "codex", name: "Codex" }] })),
        transfer: vi.fn(),
      },
    } satisfies RemoteHostsApi;

    await renderDesktopPanel({
      repositories,
      remoteHosts,
      initialState: state({ assistantHost: "desktop", defaultCwd: firstPath }),
    });

    const group = within(await screen.findByRole("group", { name: "Linked project repo" }));
    const first = within(group.getByRole("group", { name: `repo · ${firstPath}` }));
    const second = within(group.getByRole("group", { name: `repo · ${secondPath}` }));
    expect(screen.getAllByRole("group", { name: /^Linked project/ })).toHaveLength(1);
    expect(screen.getByRole("group", { name: "unlinked" })).toBeInTheDocument();
    expect(first.getByText("1 conversation")).toBeInTheDocument();
    expect(second.getAllByText("1 conversation")).toHaveLength(2);
    expect(second.getByRole("button", { name: "topic" })).toBeInTheDocument();
    expect(group.queryByRole("group", { name: "unlinked" })).toBeNull();
    expect(await group.findAllByRole("group", { name: "Build Mac · /srv/repo" })).toHaveLength(1);

    await fireEvent.click(second.getByRole("button", { name: "Add workspace for repo" }));
    await fireEvent.click(await screen.findByRole("menuitem", { name: "This Mac" }));
    await waitFor(() =>
      expect(repositories.acpWorktreeRepo.prepareWorktree).toHaveBeenCalledWith(secondPath),
    );

    await selectFromNativeContextMenu(
      second.getByRole("button", { name: "topic" }),
      "New Conversation",
    );
    expect(screen.queryByRole("dialog", { name: "New conversation" })).toBeNull();
    await waitFor(() =>
      expect(repositories.acpRepo.createSession).toHaveBeenCalledWith(
        worktreePath,
        "poolside",
        null,
      ),
    );

    const groupElement = screen.getByRole("group", { name: "Linked project repo" });
    const groupHandle = groupElement.querySelector<HTMLElement>("[data-reorderable-handle]")!;
    const unlinked = screen.getByRole("group", { name: "unlinked" });
    mockVerticalRects([
      groupElement.closest<HTMLElement>("[data-reorderable-item]")!,
      unlinked.closest<HTMLElement>("[data-reorderable-item]")!,
    ]);
    dispatchPointer(groupHandle, "pointerdown", { clientX: 10, clientY: 10 });
    dispatchPointer(window, "pointermove", { clientX: 10, clientY: 50 });
    dispatchPointer(window, "pointerup", { clientX: 10, clientY: 50 });
    await waitFor(() =>
      expect(reorderProjects).toHaveBeenCalledExactlyOnceWith([
        "/tmp/unlinked",
        firstPath,
        secondPath,
      ]),
    );
  });

  it("signals an interactive shell while agent configuration is still pending", async () => {
    const repositories = new TestRepositories({ projects: [project("/tmp/project-a")] });
    repositories.acpAgentServers.state = { status: "loading" };
    const onShellInteractive = vi.fn();
    const onInitialScreenSettled = vi.fn();
    await renderDesktopPanel({
      repositories,
      initialState: state({ assistantHost: "desktop", defaultCwd: "/tmp/project-a" }),
      onShellInteractive,
      onInitialScreenSettled,
    });
    await waitFor(() => expect(onShellInteractive).toHaveBeenCalledTimes(1));
    expect(onInitialScreenSettled).not.toHaveBeenCalled();
    await fireEvent.click(screen.getByRole("button", { name: "Search" }));
    expect(await screen.findByRole("dialog", { name: "Search conversations" })).toBeInTheDocument();
  });

  it("does not leave Settings when a delayed automatic chat directory arrives", async () => {
    let finish!: (value: { path: string }) => void;
    const directory = new Promise<{ path: string }>((resolve) => {
      finish = resolve;
    });
    initializeHelperApi({
      jsonrpcCall: vi
        .fn()
        .mockImplementation((method: string) =>
          method === "camber/acpNav/createChat" ? directory : Promise.resolve({}),
        ),
      jsonrpcNotify: vi.fn().mockResolvedValue(undefined),
    });
    const repositories = new TestRepositories();
    await renderDesktopPanel({
      repositories,
      initialState: state({ assistantHost: "desktop", defaultCwd: "/tmp" }),
    });
    await fireEvent.click(screen.getByRole("button", { name: "Settings" }));
    finish({ path: "/tmp/delayed-chat" });
    await tick();
    await tick();
    expect(repositories.acpRepo.createSession).not.toHaveBeenCalled();
    expect(screen.getByRole("button", { name: "Back" })).toBeInTheDocument();
  });

  it("checks the draft of an inactive file when the window is closed from Settings", async () => {
    await renderDesktopPanel({
      repositories: new TestRepositories({
        projects: [project("/tmp/project-a")],
        conversations: [conversationSummary("review", "/tmp/project-a", "Review")],
      }),
      initialState: state({ assistantHost: "desktop", defaultCwd: "/tmp/project-a" }),
      desktopFileViewerPanel: FileEditorMock,
    });
    await selectHomeConversation("Review");
    await waitFor(() => expect(activePromptKey()).toHaveTextContent("review"));
    window.dispatchEvent(
      new CustomEvent("camber:desktop-open-file-tab", { detail: { path: "/tmp/draft.txt" } }),
    );
    await fireEvent.click(await screen.findByRole("button", { name: "Start Neovim" }));
    await fireEvent.click(await screen.findByRole("button", { name: "Modify file" }));
    await fireEvent.click(screen.getByRole("button", { name: "Settings" }));
    expect(screen.queryByRole("button", { name: "Modify file" })).toBeNull();

    const prompt = vi.spyOn(window, "confirm").mockReturnValueOnce(false).mockReturnValueOnce(true);
    const editorClosed = vi.fn();
    window.addEventListener("mock-editor-closed", editorClosed);
    try {
      for (const choice of [false, true]) {
        const confirm = vi.fn();
        window.dispatchEvent(
          new CustomEvent<DesktopConfirmWindowCloseDetail>(DESKTOP_CONFIRM_WINDOW_CLOSE_EVENT, {
            detail: { confirm },
          }),
        );
        const [[decision, releaseEditors]] = confirm.mock.calls;
        await expect(decision).resolves.toBe(choice);
        expect(editorClosed).not.toHaveBeenCalled();
        if (choice) await releaseEditors();
      }
      expect(prompt).toHaveBeenCalledTimes(2);
      expect(editorClosed).toHaveBeenCalledOnce();
    } finally {
      prompt.mockRestore();
      window.removeEventListener("mock-editor-closed", editorClosed);
    }
  });

  it("returns to the same unsent draft from the tab bar and Cmd+N", async () => {
    const cwd = "/tmp/project-a";
    const repositories = new TestRepositories({
      projects: [project(cwd)],
      conversations: [conversationSummary("old-session", cwd, "Old conversation")],
    });
    await renderDesktopPanel({
      repositories,
      initialState: state({ assistantHost: "desktop", defaultCwd: cwd }),
    });
    await waitFor(() => expect(activePromptKey()).toHaveTextContent("conversation-local"));
    const editor = screen.getByRole("textbox", { name: "Prompt" });
    editor.textContent = "Unsent text";
    repositories.acpRepo.createSession.mockClear();
    for (const event of [
      new CustomEvent("camber:desktop-new-tab", { detail: { kind: "chat" } }),
      new CustomEvent("camber:desktop-new-conversation"),
    ]) {
      await selectHomeConversation("Old conversation");
      await waitFor(() => expect(activePromptKey()).toHaveTextContent("old-session"));
      window.dispatchEvent(event);
      await waitFor(() => expect(activePromptKey()).toHaveTextContent("conversation-local"));
      expect(screen.getByRole("textbox", { name: "Prompt" })).toBe(editor);
      expect(editor).toHaveTextContent("Unsent text");
      expect(repositories.acpRepo.createSession).not.toHaveBeenCalled();
    }
  });

  it("keeps the new draft selected when an older sidebar history load completes", async () => {
    const repositories = new TestRepositories({
      projects: [project("/tmp/project-a")],
      conversations: [conversationSummary("old-session", "/tmp/project-a", "Old conversation")],
    });
    const loadSessionRecord = repositories.acpRepo.loadSessionRecord.getMockImplementation();
    let finishRestore!: () => void;
    repositories.acpRepo.loadSessionRecord.mockImplementationOnce(async (...args: unknown[]) => {
      const session = await loadSessionRecord(...args);
      session.loadState = { status: "loading" };
      return new Promise((resolve) => {
        finishRestore = () => {
          session.loadState = { status: "idle" };
          resolve(session);
        };
      });
    });
    await renderDesktopPanel({
      repositories,
      initialState: state({ assistantHost: "desktop", defaultCwd: "/tmp/project-a" }),
    });
    await selectHomeConversation("Old conversation");
    await waitFor(() => expect(repositories.acpRepo.loadSessionRecord).toHaveBeenCalledTimes(1));

    // Native New Conversation / Cmd+N bypasses the sidebar's createSession path.
    window.dispatchEvent(new CustomEvent("camber:desktop-new-conversation"));
    await waitFor(() => expect(activePromptKey()).toHaveTextContent("conversation-local"));
    const editor = screen.getByRole("textbox", { name: "Prompt" });
    editor.textContent = "Keep this new draft";
    editor.focus();

    finishRestore();
    await tick();
    await tick();

    expect(activePromptKey()).toHaveTextContent("conversation-local");
    expect(screen.getByRole("textbox", { name: "Prompt" })).toBe(editor);
    expect(editor).toHaveTextContent("Keep this new draft");
    expect(editor).toHaveFocus();
  });

  it.each(["chat directory", "agent discovery"] as const)(
    "preserves the selected conversation and editor when a delayed new conversation's %s finishes",
    async (prerequisite) => {
      let finish!: () => void;
      const repositories = new TestRepositories({
        projects: [project("/tmp/project-a")],
        conversations: [conversationSummary("selected-later", "/tmp/project-a", "Selected later")],
      });
      if (prerequisite === "chat directory") {
        const directory = new Promise<{ path: string }>((resolve) => {
          finish = () => resolve({ path: "/tmp/delayed-chat" });
        });
        initializeHelperApi({
          jsonrpcCall: vi
            .fn()
            .mockImplementation((method: string) =>
              method === "camber/acpNav/createChat" ? directory : Promise.resolve({}),
            ),
          jsonrpcNotify: vi.fn().mockResolvedValue(undefined),
        });
      } else {
        repositories.acpAgentServers.state = { status: "loading" };
        const discovery = new Promise<void>((resolve) => {
          finish = () => {
            repositories.acpAgentServers.state = { status: "success", value: {} };
            resolve();
          };
        });
        repositories.acpAgentServers.refresh.mockReturnValue(discovery);
      }
      await renderDesktopPanel({
        repositories,
        initialState: state({ assistantHost: "desktop", defaultCwd: "/tmp/project-a" }),
      });
      if (prerequisite === "chat directory") {
        await fireEvent.click(screen.getByRole("button", { name: "New chat" }));
      } else {
        window.dispatchEvent(new CustomEvent("camber:desktop-new-conversation"));
        await waitFor(() => expect(repositories.acpAgentServers.refresh).toHaveBeenCalled());
      }
      await selectHomeConversation("Selected later");
      await waitFor(() => expect(activePromptKey()).toHaveTextContent("selected-later"));
      const editor = screen.getByRole("textbox", { name: "Prompt" });
      editor.textContent = "Keep typing in this conversation";
      editor.focus();
      const createdBeforeCompletion = repositories.acpRepo.createSession.mock.calls.length;

      finish();
      await tick();
      await tick();

      expect(repositories.acpRepo.createSession).toHaveBeenCalledTimes(createdBeforeCompletion);
      expect(activePromptKey()).toHaveTextContent("selected-later");
      expect(screen.getByRole("textbox", { name: "Prompt" })).toBe(editor);
      expect(editor).toHaveTextContent("Keep typing in this conversation");
      expect(editor).toHaveFocus();
    },
  );

  it("uses the IDE sidebar outside desktop and filters conversations by workspace folders", async () => {
    const repositories = new TestRepositories({
      projects: [project("/tmp/project-a")],
      conversations: [
        conversationSummary("s-visible", "/tmp/project-a", "Visible conversation", {
          workingDirectories: ["/tmp/project-a"],
        }),
        conversationSummary("s-hidden", "/tmp/project-b", "Hidden conversation", {
          workingDirectories: ["/tmp/project-b"],
        }),
      ],
    });

    await renderDesktopPanel({
      repositories,
      initialState: state({
        assistantHost: "vscode",
        workspaces: [{ path: "/tmp/project-a", name: "project-a", index: 0 }],
        defaultCwd: "/tmp/project-a",
      }),
    });

    expect(await screen.findByText("Visible conversation")).toBeInTheDocument();
    expect(screen.queryByText("Hidden conversation")).toBeNull();
    expect(screen.queryByRole("button", { name: "Add project" })).toBeNull();
    expect(screen.queryByRole("button", { name: "New chat" })).toBeNull();
  });

  it("copies session IDs from IDE sidebar conversation menus", async () => {
    const repositories = new TestRepositories({
      projects: [project("/tmp/project-a")],
      conversations: [
        conversationSummary("session-to-copy", "/tmp/project-a", "Copyable conversation"),
      ],
    });

    await renderDesktopPanel({
      repositories,
      initialState: state({
        assistantHost: "vscode",
        workspaces: [{ path: "/tmp/project-a", name: "project-a", index: 0 }],
        defaultCwd: "/tmp/project-a",
      }),
    });

    const conversation = await screen.findByRole("button", {
      name: /^Copyable conversation - /,
    });
    await fireEvent.contextMenu(conversation);
    const copySessionId = screen.getByRole("menuitem", { name: "Copy Session ID" });
    expect(copySessionId.previousElementSibling).toHaveAttribute("role", "separator");
    expect(copySessionId.nextElementSibling).toHaveAttribute("role", "separator");
    await fireEvent.click(copySessionId);

    expect(hostMessageSender).toHaveBeenCalledWith("writeToClipboard", ["session-to-copy"]);
  });

  it.each([false, true])(
    "seeds a managed launch chat without projects (remote=%s)",
    async (isRemote) => {
      const repositories = new TestRepositories();

      await renderDesktopPanel({
        repositories,
        initialState: state({ assistantHost: "desktop", defaultCwd: "/tmp", isRemote }),
      });

      // No projects: instead of a "get started" page, the user lands in a ready-to-type chat
      // seeded in an isolated chat working directory.
      await waitFor(() =>
        expect(repositories.acpRepo.createSession).toHaveBeenCalledWith(
          "/state/camber/chat",
          "poolside",
          expect.stringMatching(/^conversation:/),
          { isChat: true },
        ),
      );
      expect(await screen.findByRole("button", { name: "Submit" })).toBeInTheDocument();
      expect(screen.queryByText("Get Started")).toBeNull();
      // With one configured agent, the set-up-agent action is still available.
      expect(screen.getByRole("button", { name: /set up another agent/i })).toBeInTheDocument();
      // Draft chat is not persisted to the sidebar until the first message is sent.
      expect(repositories.acpConversationRepo.createPendingConversation).not.toHaveBeenCalled();
    },
  );

  it("keeps New conversation in Chats when the desktop has no projects", async () => {
    let count = 0;
    initializeHelperApi({
      jsonrpcCall: vi
        .fn()
        .mockImplementation(async (method: string) =>
          method === "camber/acpNav/createChat" ? { path: `/state/camber/chat-${++count}` } : {},
        ),
      jsonrpcNotify: vi.fn(),
    });
    const repositories = new TestRepositories();
    await renderDesktopPanel({
      repositories,
      initialState: state({ assistantHost: "desktop", defaultCwd: "/" }),
    });
    await waitFor(() => expect(repositories.acpRepo.createSession).toHaveBeenCalledOnce());
    // The desktop reuses an open empty draft. Simulate the first chat binding
    // so this click exercises the new directory path as well.
    repositories.acpRepo.createSession.mock.results[0].value.pendingConversationId = null;
    await fireEvent.click(screen.getByRole("button", { name: "New conversation" }));
    await waitFor(() =>
      expect(repositories.acpRepo.createSession).toHaveBeenLastCalledWith(
        "/state/camber/chat-2",
        "poolside",
        expect.stringMatching(/^conversation:/),
        { isChat: true },
      ),
    );
  });

  it("offers agent setup without opening a draft when no agents are configured", async () => {
    const repositories = new TestRepositories();
    repositories.acpRepo.agents.agentServerNames = [];

    await renderDesktopPanel({
      repositories,
      initialState: state({ assistantHost: "desktop", defaultCwd: "/tmp" }),
    });

    expect(await screen.findByRole("button", { name: "Set up an agent" })).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Submit" })).toBeNull();
    expect(repositories.acpRepo.createSession).not.toHaveBeenCalled();
  });

  it("hides the set-up-agent action once more than one extra agent is configured", async () => {
    const repositories = new TestRepositories();
    // Several agents are already configured.
    repositories.acpRepo.agents.agentServerNames = ["poolside", "claude-acp", "codex-acp"];

    await renderDesktopPanel({
      repositories,
      initialState: state({ assistantHost: "desktop", defaultCwd: "/tmp" }),
    });

    // The launch chat still offers opening a project, but no longer nudges to set up an agent.
    expect(await screen.findByText("add a new project to work with files")).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: /set up another agent/i })).toBeNull();
  });

  it("adds a project from the sidebar when there are none", async () => {
    hostMessageSender.mockImplementation((method: string) => {
      if (method === "selectProjectFolder") {
        return Promise.resolve({ path: "/tmp/first-project", name: "first-project" });
      }
      return Promise.resolve(undefined);
    });
    const repositories = new TestRepositories();

    await renderDesktopPanel({
      repositories,
      initialState: state({ assistantHost: "desktop", defaultCwd: "/tmp" }),
    });

    // The sidebar "Add a Project" affordance remains even though the full-page prompt is gone.
    await fireEvent.click(await screen.findByText("Add a Project"));

    expect(repositories.acpProjectRepo.upsertProject).toHaveBeenCalledWith({
      path: "/tmp/first-project",
      name: "first-project",
    });
    await waitFor(() =>
      expect(repositories.acpRepo.createSession).toHaveBeenCalledWith(
        "/tmp/first-project",
        "poolside",
        null,
      ),
    );
  });

  it("uses title-free delete copy and warns about temporary files only for chats", async () => {
    const repositories = new TestRepositories({
      projects: [project("/tmp/project-a")],
      conversations: [
        conversationSummary("chat-session", "/state/camber/chat-session", "Standalone chat", {
          workspacePath: "CHAT",
        }),
        conversationSummary("project-session", "/tmp/project-a", "Project conversation", {
          workspacePath: "/tmp/project-a",
        }),
      ],
    });

    await renderDesktopPanel({
      repositories,
      initialState: state({ assistantHost: "desktop", defaultCwd: "/tmp/project-a" }),
    });

    await selectFromNativeContextMenu(
      await screen.findByRole("button", { name: /^Standalone chat - / }),
      "Delete Conversation...",
    );
    let dialog = await screen.findByRole("dialog", { name: "Delete Conversation?" });
    expect(dialog).toHaveTextContent(
      "This removes the conversation and any associated files and cannot be undone.",
    );
    expect(dialog).not.toHaveTextContent("Standalone chat");
    await fireEvent.click(within(dialog).getByRole("button", { name: "Cancel" }));

    await openHome("Main checkout");
    await selectFromNativeContextMenu(
      screen.getByRole("button", { name: /^Project conversation - / }),
      "Delete Conversation...",
    );
    dialog = await screen.findByRole("dialog", { name: "Delete Conversation?" });
    expect(dialog).toHaveTextContent("This removes the conversation and cannot be undone.");
    expect(dialog).not.toHaveTextContent("Project conversation");
    expect(dialog).not.toHaveTextContent("temporary working directory");
  });

  it("suppresses right-click menus on desktop sidebar controls", async () => {
    const repositories = new TestRepositories({
      projects: [project("/tmp/project-a")],
    });

    await renderDesktopPanel({
      repositories,
      initialState: state({ assistantHost: "desktop", defaultCwd: "/tmp/project-a" }),
    });

    const controls = [
      await screen.findByRole("button", { name: "New conversation" }),
      await screen.findByRole("button", { name: "Connectors" }),
      await screen.findByRole("button", { name: "Search" }),
      await screen.findByRole("button", { name: "Settings" }),
    ];

    hostMessageSender.mockClear();
    for (const control of controls) {
      const event = new MouseEvent("contextmenu", { bubbles: true, cancelable: true });
      expect(control.dispatchEvent(event)).toBe(false);
      expect(event.defaultPrevented).toBe(true);
    }

    expect(
      hostMessageSender.mock.calls.some(
        ([method]) =>
          method === "showDesktopContextMenu" || method === "showDesktopSystemContextMenu",
      ),
    ).toBe(false);
  });

  it("shows zero conversations for expanded empty desktop projects", async () => {
    const repositories = new TestRepositories({
      projects: [project("/tmp/project-a"), project("/tmp/project-b", { collapsed: true })],
      conversations: [],
    });

    await renderDesktopPanel({
      repositories,
      initialState: state({ assistantHost: "desktop", defaultCwd: "/tmp/project-a" }),
    });

    const expandedProject = within(await screen.findByRole("group", { name: "project-a" }));
    expect(expandedProject.getByRole("button", { name: "Collapse project-a" })).toHaveAttribute(
      "aria-expanded",
      "true",
    );
    expect(expandedProject.getByText("0 conversations")).toBeInTheDocument();

    const collapsedProject = within(screen.getByRole("group", { name: "project-b" }));
    expect(collapsedProject.getByRole("button", { name: "Expand project-b" })).toHaveAttribute(
      "aria-expanded",
      "false",
    );
    expect(collapsedProject.queryByRole("button", { name: "Main checkout" })).toBeNull();
    expect(screen.getAllByRole("button", { name: "Main checkout" })).toHaveLength(1);
  });

  it("lists standalone chats separately from project workspaces", async () => {
    const repositories = new TestRepositories({
      projects: [project("/tmp/project-a")],
      conversations: [
        conversationSummary("chat-session", "/state/camber/chat-session", "Standalone chat", {
          workspacePath: "CHAT",
        }),
        conversationSummary("project-session", "/tmp/project-a", "Project conversation", {
          workspacePath: "/tmp/project-a",
        }),
      ],
    });

    await renderDesktopPanel({
      repositories,
      initialState: state({ assistantHost: "desktop", defaultCwd: "/tmp/project-a" }),
    });

    const chats = within(await screen.findByLabelText("Chats"));
    expect(chats.getByText("Standalone chat")).toBeInTheDocument();
    expect(chats.queryByText("Project conversation")).toBeNull();

    const projects = within(screen.getByLabelText("Projects"));
    expect(projects.getByText("1 conversation")).toBeInTheDocument();
    expect(projects.queryByText("Project conversation")).toBeNull();
    expect(projects.queryByText("Standalone chat")).toBeNull();
    expect(screen.getByRole("button", { name: "New chat" })).toBeInTheDocument();
  });

  it("collapses the top-level Chats and Projects sections independently", async () => {
    const repositories = new TestRepositories({
      projects: [project("/tmp/project-a")],
      conversations: [
        conversationSummary("chat-session", "/state/camber/chat-session", "Standalone chat", {
          workspacePath: "CHAT",
        }),
        conversationSummary("project-session", "/tmp/project-a", "Project conversation"),
      ],
    });

    await renderDesktopPanel({
      repositories,
      initialState: state({ assistantHost: "desktop", defaultCwd: "/tmp/project-a" }),
    });

    const chats = await screen.findByRole("group", { name: "Chats" });
    const projects = screen.getByRole("group", { name: "Projects" });
    const collapseChats = screen.getByRole("button", { name: "Collapse Chats" });
    const collapseProjects = screen.getByRole("button", { name: "Collapse Projects" });
    expect(collapseChats).toHaveAttribute("aria-expanded", "true");
    expect(collapseProjects).toHaveAttribute("aria-expanded", "true");

    await fireEvent.click(collapseChats);

    expect(screen.getByRole("button", { name: "Expand Chats" })).toHaveAttribute(
      "aria-expanded",
      "false",
    );
    expect(chats).toHaveAttribute("aria-hidden", "true");
    expect(projects).not.toHaveAttribute("aria-hidden", "true");
    expect(screen.getByRole("button", { name: "New chat" })).toBeInTheDocument();

    await fireEvent.click(collapseProjects);

    expect(screen.getByRole("button", { name: "Expand Projects" })).toHaveAttribute(
      "aria-expanded",
      "false",
    );
    expect(projects).toHaveAttribute("aria-hidden", "true");
    expect(screen.getByRole("button", { name: "Add project" })).toBeInTheDocument();

    await fireEvent.click(screen.getByRole("button", { name: "Expand Chats" }));
    expect(screen.getByRole("button", { name: "Collapse Chats" })).toHaveAttribute(
      "aria-expanded",
      "true",
    );
    expect(chats).not.toHaveAttribute("aria-hidden", "true");
  });

  it("reorders the top-level Chats and Projects sections by dragging their headings", async () => {
    const repositories = new TestRepositories({
      projects: [project("/tmp/project-a")],
      conversations: [
        conversationSummary("chat-session", "/state/camber/chat-session", "Standalone chat", {
          workspacePath: "CHAT",
        }),
      ],
    });

    await renderDesktopPanel({
      repositories,
      initialState: state({ assistantHost: "desktop", defaultCwd: "/tmp/project-a" }),
    });

    const sectionHeadings = Array.from(
      document.querySelectorAll<HTMLElement>("[data-sidebar-section-reorder-item]"),
    );
    expect(sectionHeadings.map((heading) => heading.textContent)).toEqual([
      expect.stringContaining("Chats"),
      expect.stringContaining("Projects"),
    ]);
    mockVerticalRects(sectionHeadings);

    dispatchPointer(screen.getByRole("button", { name: "Collapse Chats" }), "pointerdown", {
      clientX: 10,
      clientY: 10,
    });
    dispatchPointer(window, "pointermove", { clientX: 10, clientY: 50 });

    await waitFor(() => {
      expect(reorderMotionContent(sectionHeadings[0])).toHaveClass("opacity-0");
      expect(document.querySelector(".reorder-drag-preview")).toHaveTextContent("Chats");
    });

    dispatchPointer(window, "pointerup", { clientX: 10, clientY: 50 });

    await waitFor(() => {
      const reordered = Array.from(
        document.querySelectorAll<HTMLElement>("[data-sidebar-section-reorder-item]"),
      );
      expect(reordered.map((heading) => heading.textContent)).toEqual([
        expect.stringContaining("Projects"),
        expect.stringContaining("Chats"),
      ]);
    });
    expect(window.localStorage.getItem("camber.desktop.sidebarSectionOrder.v1")).toBe(
      JSON.stringify(["projects", "chats"]),
    );
  });

  it("shows a project drag preview without committing a cancelled drag", async () => {
    const repositories = new TestRepositories({
      projects: [
        project("/tmp/project-a", { collapsed: true }),
        project("/tmp/project-b", { collapsed: true }),
      ],
    });

    await renderDesktopPanel({
      repositories,
      initialState: state({ assistantHost: "desktop", defaultCwd: "/tmp/project-a" }),
    });

    const projectA = await screen.findByRole("button", { name: "Expand project-a" });
    const projectB = screen.getByRole("button", { name: "Expand project-b" });
    const projectItems = [
      projectA.closest<HTMLElement>("[data-reorderable-item]"),
      projectB.closest<HTMLElement>("[data-reorderable-item]"),
    ];
    expect(projectItems.every(Boolean)).toBe(true);
    mockVerticalRects(projectItems as HTMLElement[]);

    dispatchPointer(projectA, "pointerdown", { clientX: 10, clientY: 10 });
    dispatchPointer(window, "pointermove", { clientX: 10, clientY: 50 });

    await waitFor(() => {
      expect(reorderMotionContent(projectItems[0] as HTMLElement)).toHaveClass("opacity-0");
      expect(document.querySelector(".reorder-drag-preview")).toHaveTextContent("project-a");
    });

    dispatchPointer(window, "pointercancel", { clientX: 10, clientY: 50 });
    expect(repositories.acpProjectRepo.projects.map((entry: ACPNavProject) => entry.path)).toEqual([
      "/tmp/project-a",
      "/tmp/project-b",
    ]);
  });

  it("finishes the Chats gap animation before committing a quick drop", async () => {
    const repositories = new TestRepositories({
      projects: [project("/tmp/project-a")],
      conversations: [
        conversationSummary("chat-session", "/state/camber/chat-session", "Standalone chat", {
          workspacePath: "CHAT",
        }),
      ],
    });

    await renderDesktopPanel({
      repositories,
      initialState: state({ assistantHost: "desktop", defaultCwd: "/tmp/project-a" }),
    });

    const sectionItems = Array.from(
      document.querySelectorAll<HTMLElement>("[data-sidebar-section-reorder-item]"),
    );
    mockVerticalRects(sectionItems);

    dispatchPointer(screen.getByRole("button", { name: "Collapse Chats" }), "pointerdown", {
      clientX: 10,
      clientY: 10,
    });
    dispatchPointer(window, "pointermove", { clientX: 10, clientY: 50 });
    dispatchPointer(window, "pointerup", { clientX: 10, clientY: 50 });
    await tick();

    await waitFor(() => {
      expect(sectionItems.map((item) => item.textContent)).toEqual([
        expect.stringContaining("Chats"),
        expect.stringContaining("Projects"),
      ]);
      expect(reorderMotionContent(sectionItems[0])).toHaveClass("opacity-0");
    });

    await waitFor(() => {
      const reordered = Array.from(
        document.querySelectorAll<HTMLElement>("[data-sidebar-section-reorder-item]"),
      );
      expect(reordered.map((item) => item.textContent)).toEqual([
        expect.stringContaining("Projects"),
        expect.stringContaining("Chats"),
      ]);
    });
  });

  it("restores the saved top-level sidebar section order", async () => {
    window.localStorage.setItem(
      "camber.desktop.sidebarSectionOrder.v1",
      JSON.stringify(["projects", "chats"]),
    );
    const repositories = new TestRepositories({
      projects: [project("/tmp/project-a")],
    });

    await renderDesktopPanel({
      repositories,
      initialState: state({ assistantHost: "desktop", defaultCwd: "/tmp/project-a" }),
    });

    const sectionHeadings = Array.from(
      document.querySelectorAll<HTMLElement>("[data-sidebar-section-reorder-item]"),
    );
    expect(sectionHeadings.map((heading) => heading.textContent)).toEqual([
      expect.stringContaining("Projects"),
      expect.stringContaining("Chats"),
    ]);
  });

  it("creates from the chosen project group even when the draft is in another project", async () => {
    const repositories = new TestRepositories({
      projects: [
        project("/tmp/project-a"),
        project("/tmp/a-wt", { isWorktree: true, parentPath: "/tmp/project-a", branch: "a/topic" }),
        project("/tmp/project-b"),
      ],
    });
    await renderDesktopPanel({
      repositories,
      initialState: state({ assistantHost: "desktop", defaultCwd: "/tmp/project-a" }),
    });

    await fireEvent.click(
      await screen.findByRole("button", {
        name: "Change chat, project, or workspace — current: project-a",
      }),
    );

    const menu = within(await screen.findByRole("menu"));
    const items = menu.getAllByRole("menuitem");
    expect(items[0]).toHaveTextContent("Chat");
    expect(menu.getByRole("heading", { name: "project-a" })).toBeVisible();
    expect(menu.getByRole("heading", { name: "project-b" })).toBeVisible();
    expect(items[1]).toHaveTextContent("Main checkout");
    expect(items[2]).toHaveTextContent("a/topic");
    expect(items[3]).toHaveTextContent("New Workspace…");
    expect(items[4]).toHaveTextContent("Main checkout");
    expect(items[5]).toHaveTextContent("New Workspace…");
    expect(menu.queryByText(/Rename Branch/)).toBeNull();
    await fireEvent.click(items[5]);
    await waitFor(() =>
      expect(repositories.acpWorktreeRepo.prepareWorktree).toHaveBeenCalledExactlyOnceWith(
        "/tmp/project-b",
      ),
    );
  });

  it("highlights the workspace when opening a conversation from Home", async () => {
    const repositories = new TestRepositories({
      projects: [
        project("/tmp/project-a"),
        project("/tmp/project-a/worktree", {
          isWorktree: true,
          parentPath: "/tmp/project-a",
        }),
      ],
      conversations: [
        conversationSummary("s-wt", "/tmp/project-a/worktree", "Worktree chat", {
          workingDirectories: ["/tmp/project-a/worktree"],
        }),
      ],
    });

    await renderDesktopPanel({
      repositories,
      initialState: state({ assistantHost: "desktop", defaultCwd: "/tmp/project-a" }),
    });

    expect(screen.queryByText("Worktree chat")).toBeNull();

    await openHome("worktree");
    await selectHomeConversation("Worktree chat");
    await waitFor(() =>
      expect(screen.getByRole("button", { name: "worktree" })).toHaveAttribute(
        "aria-current",
        "true",
      ),
    );
    expect(screen.getByRole("button", { name: "Main checkout" })).not.toHaveAttribute(
      "aria-current",
    );
  });

  it("keeps tabs and panel visibility separate for each standalone chat", async () => {
    const repositories = new TestRepositories({
      projects: [project("/tmp/project-a")],
      conversations: [
        conversationSummary("one", "/state/chats/one", "First chat", { workspacePath: "CHAT" }),
        conversationSummary("two", "/state/chats/two", "Second chat", { workspacePath: "CHAT" }),
      ],
    });
    await renderDesktopPanel({
      repositories,
      initialState: state({ assistantHost: "desktop", defaultCwd: "/tmp/project-a" }),
      desktopFileViewerPanel: FileEditorMock,
    });
    const chats = within(await screen.findByLabelText("Chats"));
    const selectChat = async (name: string) => {
      await fireEvent.click(chats.getByText(name));
      await waitFor(() =>
        expect(screen.getByRole("tab", { name })).toHaveAttribute("aria-selected", "true"),
      );
    };
    const openFile = async (name: string) => {
      const path = "/tmp/" + name;
      window.dispatchEvent(new CustomEvent("camber:desktop-open-file-tab", { detail: { path } }));
      await screen.findByRole("tab", { name });
    };

    await selectChat("First chat");
    expect(screen.queryByRole("tab", { name: "Workspace home" })).toBeNull();
    await openFile("first.ts");
    await fireEvent.click(screen.getByRole("button", { name: "Show secondary sidebar" }));
    await selectChat("Second chat");
    expect(screen.getByRole("button", { name: "Show secondary sidebar" })).toBeInTheDocument();
    expect(
      readStoredDesktopLayout(desktopWorkspaceLayoutKey("local", "CHAT", "one"))
        ?.rightSidebarVisible,
    ).toBe(true);
    expect(screen.queryByRole("tab", { name: "First chat" })).toBeNull();
    expect(screen.queryByRole("tab", { name: "first.ts" })).toBeNull();
    await openFile("second.ts");
    await selectChat("First chat");
    expect(screen.getByRole("button", { name: "Hide secondary sidebar" })).toBeInTheDocument();
    expect(screen.getByRole("tab", { name: "first.ts" })).toBeInTheDocument();
    expect(screen.queryByRole("tab", { name: "Second chat" })).toBeNull();
    expect(screen.queryByRole("tab", { name: "second.ts" })).toBeNull();
  });

  it("restores the last panel from the workspace heading and focuses a clicked chat", async () => {
    const root = "/tmp/project-a";
    const path = root + "/feature";
    const repositories = new TestRepositories({
      projects: [project(root), project(path, { isWorktree: true, parentPath: root })],
      conversations: [
        conversationSummary("main", root, "Main chat"),
        conversationSummary("one", path, "First chat"),
        conversationSummary("two", path, "Second chat"),
      ],
    });
    await renderDesktopPanel({
      repositories,
      initialState: state({ assistantHost: "desktop", defaultCwd: root }),
      desktopFileViewerPanel: FileEditorMock,
    });
    const clickRow = async (name: RegExp) => {
      await fireEvent.click(await screen.findByRole("button", { name }));
    };
    const selected = (name: string) =>
      waitFor(() => {
        expect(screen.getByRole("tab", { name })).toHaveAttribute("aria-selected", "true");
        expect(screen.getByRole("button", { current: true })).toHaveAccessibleName(
          name === "Main chat" ? "Main checkout" : "feature",
        );
      });

    await clickRow(/^feature$/);
    await selectHomeConversation("First chat");
    await selected("First chat");
    window.dispatchEvent(
      new CustomEvent("camber:desktop-open-file-tab", { detail: { path: path + "/example.ts" } }),
    );
    await selected("example.ts");
    await clickRow(/^Main checkout$/);
    await selectHomeConversation("Main chat");
    await selected("Main chat");
    await clickRow(/^feature$/);
    await selected("example.ts");
    await selectHomeConversation("First chat");
    await selected("First chat");
    await clickRow(/^Main checkout$/);
    await selectHomeConversation("Main chat");
    await selected("Main chat");
    await clickRow(/^feature$/);
    await selectHomeConversation("Second chat");
    await selected("Second chat");
    expect(screen.getAllByRole("tab", { name: "First chat" })).toHaveLength(1);
    expect(screen.getByRole("tab", { name: "example.ts" })).toBeInTheDocument();
  });

  it("opens the most recent chat by clicking the workspace row on desktop", async () => {
    const repositories = new TestRepositories({
      projects: [
        project("/tmp/project-a"),
        project("/tmp/project-a/worktree", {
          isWorktree: true,
          parentPath: "/tmp/project-a",
        }),
      ],
      conversations: [
        conversationSummary("s-wt", "/tmp/project-a/worktree", "Worktree chat", {
          workingDirectories: ["/tmp/project-a/worktree"],
        }),
      ],
    });

    const desktopState = state({ assistantHost: "desktop", defaultCwd: "/tmp/project-a" });
    await renderDesktopPanel({
      repositories,
      initialState: {
        ...desktopState,
        environment: {
          ...desktopState.environment,
          capabilities: { ...desktopState.environment.capabilities, openWorkspace: false },
        },
      },
    });

    expect(screen.queryByText("Worktree chat")).toBeNull();

    await fireEvent.click(await screen.findByRole("button", { name: "worktree" }));
    expect(await screen.findByRole("tab", { name: "Worktree chat" })).toHaveAttribute(
      "aria-selected",
      "true",
    );
    expect(repositories.acpProjectRepo.setProjectCollapsed).not.toHaveBeenCalledWith(
      "/tmp/project-a/worktree",
      true,
    );
  });

  it("reorders worktrees by dragging their rows", async () => {
    const repositories = new TestRepositories({
      projects: [
        project("/tmp/project-a"),
        project("/tmp/project-a/worktree-a", {
          isWorktree: true,
          parentPath: "/tmp/project-a",
          displayOrder: 0,
        }),
        project("/tmp/project-a/worktree-b", {
          isWorktree: true,
          parentPath: "/tmp/project-a",
          displayOrder: 1,
        }),
      ],
    });

    await renderDesktopPanel({
      repositories,
      initialState: state({ assistantHost: "desktop", defaultCwd: "/tmp/project-a" }),
    });

    const worktreeA = await screen.findByRole("button", { name: "worktree-a" });
    const worktreeB = screen.getByRole("button", { name: "worktree-b" });
    const worktreeItems = [
      worktreeA.closest<HTMLElement>("[data-reorderable-item]"),
      worktreeB.closest<HTMLElement>("[data-reorderable-item]"),
    ];
    expect(worktreeItems.every(Boolean)).toBe(true);
    mockVerticalRects(worktreeItems as HTMLElement[]);

    dispatchPointer(worktreeA, "pointerdown", { clientX: 10, clientY: 10 });
    dispatchPointer(window, "pointermove", { clientX: 10, clientY: 50 });

    await waitFor(() => {
      expect(reorderMotionContent(worktreeItems[0] as HTMLElement)).toHaveClass("opacity-0");
      expect(document.querySelector(".reorder-drag-preview")).toHaveTextContent("worktree-a");
    });

    dispatchPointer(window, "pointerup", { clientX: 10, clientY: 50 });

    await waitFor(() =>
      expect(repositories.acpProjectRepo.reorderWorktrees).toHaveBeenCalledWith("/tmp/project-a", [
        "/tmp/project-a/worktree-b",
        "/tmp/project-a/worktree-a",
      ]),
    );
  });

  it("copies session and worktree details from desktop sidebar menus", async () => {
    const worktreePath = "/tmp/project-a/worktree";
    const repositories = new TestRepositories({
      projects: [
        project("/tmp/project-a", { nickname: "Project Alpha" }),
        project(worktreePath, {
          isWorktree: true,
          parentPath: "/tmp/project-a",
        }),
      ],
      conversations: [conversationSummary("desktop-session", worktreePath, "Desktop conversation")],
      githubBranches: { [worktreePath]: "camber/worktree" },
    });

    await renderDesktopPanel({
      repositories,
      initialState: state({ assistantHost: "desktop", defaultCwd: worktreePath }),
    });

    await openHome("worktree");
    const conversation = await screen.findByRole("button", {
      name: /^Desktop conversation - /,
    });
    await selectFromNativeContextMenu(conversation, "Copy Session ID", (items) =>
      expectNativeMenuSection(items, ["Copy Session ID"]),
    );
    expect(hostMessageSender).toHaveBeenCalledWith("writeToClipboard", ["desktop-session"]);

    const worktree = screen.getByRole("button", { name: "worktree" });
    await selectFromNativeContextMenu(worktree, "Copy Workspace Path", (items) =>
      expectNativeMenuSection(items, ["Copy Workspace Path", "Copy Branch Name"]),
    );
    expect(hostMessageSender).toHaveBeenCalledWith("writeToClipboard", [worktreePath]);

    await selectFromNativeContextMenu(worktree, "Copy Branch Name");
    expect(hostMessageSender).toHaveBeenCalledWith("writeToClipboard", ["camber/worktree"]);

    const projectGroup = screen.getByRole("group", { name: "Project Alpha" });
    const projectToggle = within(projectGroup).getByRole("button", {
      name: "Collapse Project Alpha",
    });
    await selectFromNativeContextMenu(projectToggle, "Copy Project Path", (items) =>
      expectNativeMenuSection(items, ["Copy Project Path", "Copy Project Name"]),
    );
    expect(hostMessageSender).toHaveBeenCalledWith("writeToClipboard", ["/tmp/project-a"]);

    await selectFromNativeContextMenu(projectToggle, "Copy Project Name");
    expect(hostMessageSender).toHaveBeenCalledWith("writeToClipboard", ["Project Alpha"]);
  });

  it("creates a worktree on the visible conversation's project with the keyboard shortcut", async () => {
    const worktreePath = "/tmp/project-a/worktree";
    const repositories = new TestRepositories({
      projects: [
        // Listed first: the shortcut must ignore it in favor of the project
        // owning the visible conversation.
        project("/tmp/project-b"),
        project("/tmp/project-a"),
        project(worktreePath, { isWorktree: true, parentPath: "/tmp/project-a" }),
      ],
      conversations: [conversationSummary("s-wt", worktreePath, "Worktree chat")],
    });

    await renderDesktopPanel({
      repositories,
      initialState: state({ assistantHost: "desktop", defaultCwd: worktreePath }),
    });

    await fireEvent.click(await screen.findByRole("button", { name: "worktree" }));
    await waitFor(() => expect(repositories.acpRepo.loadSessionRecord).toHaveBeenCalled());

    // jsdom reports a non-mac platform, so the chord's `mod` resolves to Ctrl.
    await fireEvent.keyDown(window, { key: "W", code: "KeyW", ctrlKey: true, shiftKey: true });

    // The conversation lives in a worktree; the shortcut targets its parent project.
    await waitFor(() =>
      expect(repositories.acpWorktreeRepo.prepareWorktree).toHaveBeenCalledWith("/tmp/project-a"),
    );
    expect(repositories.acpWorktreeRepo.prepareWorktree).toHaveBeenCalledTimes(1);
  });

  it("no-ops the new-worktree shortcut when the visible conversation's project is not a git repo", async () => {
    const repositories = new TestRepositories({
      projects: [project("/tmp/project-a"), project("/tmp/project-b")],
      conversations: [conversationSummary("s-plain", "/tmp/project-b", "Non-repo chat")],
      githubNonRepos: ["/tmp/project-b"],
    });

    await renderDesktopPanel({
      repositories,
      initialState: state({ assistantHost: "desktop", defaultCwd: "/tmp/project-b" }),
    });

    await fireEvent.click(
      within(await screen.findByRole("group", { name: "project-b" })).getByRole("button", {
        name: "Main checkout",
      }),
    );
    await waitFor(() => expect(repositories.acpRepo.loadSessionRecord).toHaveBeenCalled());

    await fireEvent.keyDown(window, { key: "W", code: "KeyW", ctrlKey: true, shiftKey: true });
    await tick();

    expect(repositories.acpWorktreeRepo.prepareWorktree).not.toHaveBeenCalled();
  });

  it("expands a collapsed project when creating a conversation in it", async () => {
    const repositories = new TestRepositories({
      projects: [project("/tmp/project-a"), project("/tmp/project-b", { collapsed: true })],
      conversations: [],
    });

    await renderDesktopPanel({
      repositories,
      initialState: state({ assistantHost: "desktop", defaultCwd: "/tmp/project-a" }),
    });

    await selectFromNativeContextMenu(
      await screen.findByRole("button", { name: "Expand project-b" }),
      "New Conversation",
    );

    await waitFor(() =>
      expect(repositories.acpProjectRepo.setProjectCollapsed).toHaveBeenCalledWith(
        "/tmp/project-b",
        false,
      ),
    );
    await waitFor(() =>
      expect(repositories.acpRepo.createSession).toHaveBeenCalledWith(
        "/tmp/project-b",
        "poolside",
        null,
      ),
    );
  });

  it("expands a collapsed worktree when creating a conversation in it", async () => {
    const repositories = new TestRepositories({
      projects: [
        project("/tmp/project-a"),
        project("/tmp/project-a/worktree", {
          isWorktree: true,
          parentPath: "/tmp/project-a",
          collapsed: true,
        }),
      ],
      conversations: [
        conversationSummary("s-wt", "/tmp/project-a/worktree", "Worktree chat", {
          workingDirectories: ["/tmp/project-a/worktree"],
        }),
      ],
    });

    await renderDesktopPanel({
      repositories,
      initialState: state({ assistantHost: "desktop", defaultCwd: "/tmp/project-a" }),
    });

    await selectFromNativeContextMenu(
      await screen.findByRole("button", { name: "worktree" }),
      "New Conversation",
    );

    await waitFor(() =>
      expect(repositories.acpProjectRepo.setProjectCollapsed).toHaveBeenCalledWith(
        "/tmp/project-a/worktree",
        false,
      ),
    );
    await waitFor(() =>
      expect(repositories.acpRepo.createSession).toHaveBeenCalledWith(
        "/tmp/project-a/worktree",
        "poolside",
        null,
      ),
    );
  });

  it("expands a collapsed project when adding a worktree to it", async () => {
    const repositories = new TestRepositories({
      projects: [project("/tmp/project-a"), project("/tmp/project-b", { collapsed: true })],
      conversations: [],
    });

    await renderDesktopPanel({
      repositories,
      initialState: state({ assistantHost: "desktop", defaultCwd: "/tmp/project-a" }),
    });

    await fireEvent.click(
      await screen.findByRole("button", { name: "Add workspace for project-b" }),
    );

    await waitFor(() =>
      expect(repositories.acpProjectRepo.setProjectCollapsed).toHaveBeenCalledWith(
        "/tmp/project-b",
        false,
      ),
    );
    await waitFor(() =>
      expect(repositories.acpWorktreeRepo.prepareWorktree).toHaveBeenCalledWith("/tmp/project-b"),
    );
  });

  it("shows the active worktree nickname in the desktop sidebar header", async () => {
    const repositories = new TestRepositories({
      projects: [
        project("/tmp/project-a"),
        project("/tmp/project-a/worktree", {
          isWorktree: true,
          parentPath: "/tmp/project-a",
          nickname: "Initial nickname",
        }),
      ],
    });

    await renderDesktopPanel({
      repositories,
      initialState: state({
        assistantHost: "desktop",
        workspaces: [{ path: "/tmp/project-a/worktree", name: "worktree", index: 0 }],
        defaultCwd: "/tmp/project-a/worktree",
        desktopInstance: { worktreeName: "worktree", color: "#1f6feb" },
      }),
    });

    const initialLabel = await screen.findByTitle("Initial nickname");
    expect(initialLabel).toBeInTheDocument();

    await repositories.acpProjectRepo.renameProject("/tmp/project-a/worktree", "Renamed worktree");

    const renamedLabel = await screen.findByTitle("Renamed worktree");
    expect(renamedLabel).toBeInTheDocument();
    expect(screen.queryByTitle("Initial nickname")).toBeNull();
  });

  it("does not show a desktop sidebar header label outside camberqa", async () => {
    const repositories = new TestRepositories({
      projects: [
        project("/tmp/project-a"),
        project("/tmp/project-a/worktree", {
          isWorktree: true,
          parentPath: "/tmp/project-a",
          nickname: "Worktree nickname",
        }),
      ],
    });

    await renderDesktopPanel({
      repositories,
      initialState: state({
        assistantHost: "desktop",
        workspaces: [{ path: "/tmp/project-a/worktree", name: "worktree", index: 0 }],
        defaultCwd: "/tmp/project-a/worktree",
      }),
    });

    expect(screen.queryByTitle("Worktree nickname")).toBeNull();
  });

  it("renders project details in shared conversation search rows", async () => {
    const repositories = new TestRepositories({
      projects: [project("/tmp/project-a", { nickname: "Project Alpha" })],
      conversations: [
        conversationSummary("search-result", "/tmp/project-a", "Conversation result", {
          workspacePath: "/tmp/project-a",
        }),
      ],
    });

    await renderDesktopPanel({
      repositories,
      initialState: state({ assistantHost: "desktop", defaultCwd: "/tmp/project-a" }),
    });

    await fireEvent.click(await screen.findByRole("button", { name: "Search" }));

    const dialog = await screen.findByRole("dialog", { name: "Search conversations" });
    const option = within(dialog).getByRole("option", { name: /^Conversation result/ });
    expect(within(option).getByText("Conversation result")).toBeInTheDocument();
    expect(within(option).getByText("Project Alpha")).toBeInTheDocument();
    expect(option.querySelector(".desktop-conversation-row-agent-icon")).toBeInTheDocument();
  });

  it("orders the blank command search by last changed", async () => {
    window.localStorage.setItem(
      "camber.desktop.recentlyViewedConversations.v1",
      JSON.stringify(["camber:older-conversation"]),
    );
    const repositories = new TestRepositories({
      projects: [project("/tmp/project-a")],
      conversations: [
        conversationSummary("older-conversation", "/tmp/project-a", "Older conversation", {
          updatedAt: "2026-05-14T00:00:00Z",
        }),
        conversationSummary("newer-conversation", "/tmp/project-a", "Newer conversation", {
          updatedAt: "2026-05-16T00:00:00Z",
        }),
      ],
    });

    await renderDesktopPanel({
      repositories,
      initialState: state({ assistantHost: "desktop", defaultCwd: "/tmp/project-a" }),
    });

    await fireEvent.click(await screen.findByRole("button", { name: "Search" }));

    const dialog = await screen.findByRole("dialog", { name: "Search conversations" });
    const options = within(dialog).getAllByRole("option");
    expect(options).toHaveLength(2);
    expect(options[0]).toHaveTextContent("Newer conversation");
    expect(options[1]).toHaveTextContent("Older conversation");
  });

  it("floats conversations needing attention to the top of the blank command search", async () => {
    const repositories = new TestRepositories({
      projects: [project("/tmp/project-a")],
      conversations: [
        conversationSummary("waiting-conversation", "/tmp/project-a", "Waiting conversation", {
          updatedAt: "2026-05-14T00:00:00Z",
          liveStatus: { working: false, waitingForUser: true, unread: false },
        }),
        conversationSummary("unread-conversation", "/tmp/project-a", "Unread conversation", {
          updatedAt: "2026-05-15T00:00:00Z",
          liveStatus: { working: false, waitingForUser: false, unread: true },
        }),
        conversationSummary("newest-conversation", "/tmp/project-a", "Newest conversation", {
          updatedAt: "2026-05-16T00:00:00Z",
        }),
      ],
    });

    await renderDesktopPanel({
      repositories,
      initialState: state({ assistantHost: "desktop", defaultCwd: "/tmp/project-a" }),
    });

    await fireEvent.click(await screen.findByRole("button", { name: "Search" }));

    const dialog = await screen.findByRole("dialog", { name: "Search conversations" });
    const options = within(dialog).getAllByRole("option");
    expect(options).toHaveLength(3);
    expect(options[0]).toHaveTextContent("Waiting conversation");
    expect(options[1]).toHaveTextContent("Unread conversation");
    expect(options[2]).toHaveTextContent("Newest conversation");
  });

  it("indexes and renders the embedded conversation title instead of handoff context", async () => {
    const handoffTitle = `continuecamber://handoff/source-session.md
<context ref="camber://handoff/source-session.md">
<camber-handoff>
# Amber ACP Session Handoff

This is a semantic handoff between agents.

## Conversation
Title: Fix ACP event capture end-to-end streaming
Workspace: \`/tmp/project-a\`
</camber-handoff>
</context>`;
    const repositories = new TestRepositories({
      projects: [project("/tmp/project-a")],
      conversations: [conversationSummary("handoff-conversation", "/tmp/project-a", handoffTitle)],
    });

    await renderDesktopPanel({
      repositories,
      initialState: state({ assistantHost: "desktop", defaultCwd: "/tmp/project-a" }),
    });

    await fireEvent.click(await screen.findByRole("button", { name: "Search" }));

    const dialog = await screen.findByRole("dialog", { name: "Search conversations" });
    const input = within(dialog).getByRole("combobox", { name: "Search conversations" });
    const option = within(dialog).getByRole("option", {
      name: /^Fix ACP event capture end-to-end streaming/,
    });
    expect(option).not.toHaveTextContent("camber://handoff");
    expect(option).not.toHaveTextContent("Amber ACP Session Handoff");

    await fireEvent.input(input, { target: { value: "semantic handoff" } });
    expect(within(dialog).queryByRole("option")).toBeNull();

    await fireEvent.input(input, { target: { value: "event capture" } });
    const matchingOption = within(dialog).getByRole("option", {
      name: /^Fix ACP event capture end-to-end streaming/,
    });
    expect(matchingOption).toBeInTheDocument();
    expect(
      Array.from(matchingOption.querySelectorAll('[data-state="matched"]')).map(
        (element) => element.textContent,
      ),
    ).toEqual(["event capture"]);
  });

  it("limits rendered conversations while searching the full conversation index", async () => {
    const conversations = Array.from({ length: 50 }, (_, index) =>
      conversationSummary(
        `recent-conversation-${index}`,
        "/tmp/project-a",
        `Recent conversation ${index}`,
        {
          updatedAt: new Date(Date.UTC(2026, 4, 16, 0, index)).toISOString(),
        },
      ),
    );
    conversations.push(
      conversationSummary(
        "older-indexed-conversation",
        "/tmp/project-a",
        "Needle outside the first page",
        {
          updatedAt: "2026-05-14T00:00:00Z",
        },
      ),
    );
    const repositories = new TestRepositories({
      projects: [project("/tmp/project-a")],
      conversations,
    });

    await renderDesktopPanel({
      repositories,
      initialState: state({ assistantHost: "desktop", defaultCwd: "/tmp/project-a" }),
    });

    await fireEvent.click(await screen.findByRole("button", { name: "Search" }));

    const dialog = await screen.findByRole("dialog", { name: "Search conversations" });
    expect(within(dialog).getAllByRole("option")).toHaveLength(50);
    expect(
      within(dialog).queryByRole("option", { name: /^Needle outside the first page/ }),
    ).toBeNull();

    const input = within(dialog).getByRole("combobox", { name: "Search conversations" });
    await fireEvent.input(input, { target: { value: "needle" } });

    expect(
      within(dialog).getByRole("option", { name: /^Needle outside the first page/ }),
    ).toBeInTheDocument();
  });

  it("orders conversation searches by match quality", async () => {
    window.localStorage.setItem(
      "camber.desktop.recentlyViewedConversations.v1",
      JSON.stringify(["camber:loose-match"]),
    );
    const repositories = new TestRepositories({
      projects: [project("/tmp/project-a")],
      conversations: [
        conversationSummary("exact-match", "/tmp/project-a", "Match", {
          updatedAt: "2026-05-14T00:00:00Z",
        }),
        conversationSummary("loose-match", "/tmp/project-a", "A much looser matching result", {
          updatedAt: "2026-05-16T00:00:00Z",
        }),
      ],
    });

    await renderDesktopPanel({
      repositories,
      initialState: state({ assistantHost: "desktop", defaultCwd: "/tmp/project-a" }),
    });

    await fireEvent.click(await screen.findByRole("button", { name: "Search" }));

    const dialog = await screen.findByRole("dialog", { name: "Search conversations" });
    const input = within(dialog).getByRole("combobox", { name: "Search conversations" });
    await fireEvent.input(input, { target: { value: "match" } });

    const options = within(dialog).getAllByRole("option");
    expect(options).toHaveLength(2);
    expect(options[0]).toHaveTextContent(/^Match/);
    expect(options[1]).toHaveTextContent(/^A much looser matching result/);
    expect(
      Array.from(options[0].querySelectorAll('[data-state="matched"]')).map(
        (element) => element.textContent,
      ),
    ).toEqual(["Match"]);
  });

  it("hides conversations owned by projects that are not in the sidebar", async () => {
    const repositories = new TestRepositories({
      projects: [project("/tmp/project-a")],
      conversations: [
        conversationSummary("visible-conversation", "/tmp/project-a", "Visible conversation", {
          workspacePath: "/tmp/project-a",
        }),
        conversationSummary("orphaned-conversation", "/tmp/project-a", "Orphaned conversation", {
          workspacePath: "/tmp/removed-project",
        }),
      ],
    });

    await renderDesktopPanel({
      repositories,
      initialState: state({ assistantHost: "desktop", defaultCwd: "/tmp/project-a" }),
    });

    await fireEvent.click(await screen.findByRole("button", { name: "Search" }));

    const dialog = await screen.findByRole("dialog", { name: "Search conversations" });
    expect(
      within(dialog).getByRole("option", { name: /^Visible conversation/ }),
    ).toBeInTheDocument();
    expect(within(dialog).queryByRole("option", { name: /^Orphaned conversation/ })).toBeNull();
  });

  it("never loads or shows archived conversations in command search", async () => {
    const repositories = new TestRepositories({
      projects: [project("/tmp/project-a")],
      conversations: [
        conversationSummary("current-match", "/tmp/project-a", "Matching current conversation"),
        conversationSummary("current-other", "/tmp/project-a", "Another current conversation"),
      ],
      localHistory: [
        conversationSummary("archived-match", "/tmp/project-a", "Matching archived conversation"),
        conversationSummary("archived-other", "/tmp/project-a", "Another archived conversation"),
      ],
    });

    await renderDesktopPanel({
      repositories,
      initialState: state({ assistantHost: "desktop", defaultCwd: "/tmp/project-a" }),
    });

    await fireEvent.click(await screen.findByRole("button", { name: "Search" }));

    const dialog = await screen.findByRole("dialog", { name: "Search conversations" });
    const input = within(dialog).getByRole("combobox", { name: "Search conversations" });
    expect(
      within(dialog).getByRole("option", { name: /^Matching current conversation/ }),
    ).toBeInTheDocument();
    expect(
      within(dialog).getByRole("option", { name: /^Another current conversation/ }),
    ).toBeInTheDocument();
    expect(
      within(dialog).queryByRole("option", { name: /^Matching archived conversation/ }),
    ).toBeNull();

    await fireEvent.input(input, { target: { value: "Matching" } });

    const matchingOptions = within(dialog).getAllByRole("option");
    expect(matchingOptions).toHaveLength(1);
    expect(matchingOptions[0]).toHaveTextContent("Matching current conversation");
    expect(
      within(dialog).queryByRole("option", { name: /^Matching archived conversation/ }),
    ).toBeNull();
  });

  it("shows desktop new-tab actions in the command search", async () => {
    const repositories = new TestRepositories({
      projects: [project("/tmp/project-a")],
    });

    await renderDesktopPanel({
      repositories,
      initialState: state({ assistantHost: "desktop", defaultCwd: "/tmp/project-a" }),
    });

    await fireEvent.click(await screen.findByRole("button", { name: "New tab" }));

    const dialog = await screen.findByRole("dialog", { name: "Search conversations" });
    const input = within(dialog).getByRole("combobox", { name: "Search conversations" });
    await waitFor(() => expect(input).toHaveFocus());
    expect(within(dialog).getByRole("option", { name: /^Terminal/ })).toBeInTheDocument();
    expect(within(dialog).getByRole("option", { name: /^Files/ })).toBeInTheDocument();
    expect(within(dialog).queryByRole("option", { name: /^Open file/i })).toBeNull();
  });

  it("opens conversation search when the terminal has focus and the app shortcut fires", async () => {
    const repositories = new TestRepositories({
      projects: [project("/tmp/project-a")],
    });

    await renderDesktopPanel({
      repositories,
      initialState: state({ assistantHost: "desktop", defaultCwd: "/tmp/project-a" }),
    });
    await screen.findByRole("button", { name: "New tab" });

    const terminalInput = document.createElement("textarea");
    terminalInput.className = "xterm-helper-textarea";
    document.body.append(terminalInput);
    terminalInput.focus();

    try {
      const primaryModifier = /^Mac/i.test(navigator.platform)
        ? { metaKey: true }
        : { ctrlKey: true };
      await fireEvent.keyDown(terminalInput, {
        key: "k",
        code: "KeyK",
        ...primaryModifier,
      });

      const dialog = await screen.findByRole("dialog", { name: "Search conversations" });
      expect(within(dialog).getByRole("combobox", { name: "Search conversations" })).toHaveFocus();
    } finally {
      terminalInput.remove();
    }
  });

  it("keeps Command-P app-owned while preserving Ctrl-P for the terminal", async () => {
    const repositories = new TestRepositories({
      projects: [project("/tmp/project-a")],
    });

    await renderDesktopPanel({
      repositories,
      initialState: state({ assistantHost: "desktop", defaultCwd: "/tmp/project-a" }),
    });
    await screen.findByRole("button", { name: "New tab" });

    const terminalInput = document.createElement("textarea");
    terminalInput.className = "xterm-helper-textarea";
    document.body.append(terminalInput);
    terminalInput.focus();

    try {
      await fireEvent.keyDown(terminalInput, { key: "p", code: "KeyP", ctrlKey: true });
      await waitFor(() =>
        expect(screen.queryByRole("dialog", { name: "Search conversations" })).toBeNull(),
      );

      await fireEvent.keyDown(terminalInput, { key: "p", code: "KeyP", metaKey: true });
      const dialog = await screen.findByRole("dialog", { name: "Search conversations" });
      const input = within(dialog).getByRole("combobox", { name: "Search conversations" });
      await waitFor(() => expect(input).toHaveFocus());
      expect(within(dialog).getByRole("option", { name: /^Terminal/ })).toBeInTheDocument();
    } finally {
      terminalInput.remove();
    }
  });

  it("focuses a visible bottom-panel terminal with one next-tab command from chat", async () => {
    hostMessageSender.mockImplementation((method: string) => {
      if (method === "createAssistantTerminal") {
        return Promise.resolve({
          id: "bottom-terminal",
          title: "zsh",
          cwd: "/tmp/project-a",
          worktreePath: "/tmp/project-a",
          createdAt: new Date().toISOString(),
        });
      }
      return Promise.resolve(undefined);
    });
    const repositories = new TestRepositories({
      projects: [project("/tmp/project-a")],
    });

    await renderDesktopPanel({
      repositories,
      initialState: state({ assistantHost: "desktop", defaultCwd: "/tmp/project-a" }),
    });

    await fireEvent.click(await screen.findByRole("button", { name: "Show panel" }));
    const terminalInput = await waitFor(() => {
      const input = document.querySelector<HTMLTextAreaElement>(".xterm-helper-textarea");
      expect(input).not.toBeNull();
      return input!;
    });
    await waitFor(() => expect(terminalInput).toHaveFocus());

    // Simulate focusPrompt(): it focuses chat programmatically, so no pane
    // pointer event updates the split controller's logical active surface.
    const chatControl = screen.getByRole("button", { name: "Submit" });
    chatControl.focus();
    expect(chatControl).toHaveFocus();

    window.dispatchEvent(new CustomEvent("camber:desktop-select-next-tab"));

    await waitFor(() => expect(terminalInput).toHaveFocus());
  });

  it.each(["composer", "terminal"] as const)(
    "keeps the shared terminal when opening a second chat from the %s",
    async (target) => {
      hostMessageSender.mockImplementation(async (method: string) => {
        if (method === "createAssistantTerminal") {
          return {
            id: "return-terminal",
            title: "zsh",
            cwd: "/tmp/project-a",
            worktreePath: "/tmp/project-a",
            createdAt: new Date().toISOString(),
          };
        }
      });
      const repositories = new TestRepositories({
        projects: [project("/tmp/project-a")],
        conversations: [
          conversationSummary("first", "/tmp/project-a", "First conversation"),
          conversationSummary("second", "/tmp/project-a", "Second conversation"),
        ],
      });
      await renderDesktopPanel({
        repositories,
        initialState: state({ assistantHost: "desktop", defaultCwd: "/tmp/project-a" }),
      });
      const composer = () => screen.getByRole("textbox", { name: "Prompt" });
      const terminal = () => document.querySelector<HTMLTextAreaElement>(".xterm-helper-textarea");
      const input = () => (target === "composer" ? composer() : terminal());

      await selectHomeConversation("First conversation");
      await waitFor(() => expect(activePromptKey()).toHaveTextContent("first"));
      await fireEvent.click(screen.getByRole("button", { name: "Show panel" }));
      await waitFor(() => expect(terminal()).toHaveFocus());

      const originalInput = input()!;
      originalInput.focus();
      await fireEvent.input(originalInput, { data: "a", inputType: "insertText" });
      await selectHomeConversation("Second conversation");
      await waitFor(() => expect(activePromptKey()).toHaveTextContent("second"));
      expect(terminal()).toBeInTheDocument();

      await fireEvent.click(screen.getByRole("tab", { name: "First conversation" }));
      await waitFor(() => {
        expect(terminal()).toBeInTheDocument();
        expect(composer()).toHaveFocus();
      });

      input()!.focus();
      appState.update((current) => ({ ...current, isEditorFocused: false }));
      input()!.blur();
      await tick();
      expect(document.body).toHaveFocus();
      appState.update((current) => ({ ...current, isEditorFocused: true }));

      await waitFor(() => expect(input()).toHaveFocus());
    },
  );

  it("keeps the composer focused when a terminal finishes opening after the user switches back", async () => {
    let finish!: (terminal: object) => void;
    const terminalReady = new Promise((resolve) => (finish = resolve));
    hostMessageSender.mockImplementation(async (method: string) => {
      if (method === "createAssistantTerminal") return await terminalReady;
    });
    const repositories = new TestRepositories({ projects: [project("/tmp/project-a")] });
    await renderDesktopPanel({
      repositories,
      initialState: state({ assistantHost: "desktop", defaultCwd: "/tmp/project-a" }),
    });

    await screen.findByRole("textbox", { name: "Prompt" });
    window.dispatchEvent(
      new CustomEvent("camber:desktop-new-tab", { detail: { kind: "terminal" } }),
    );
    await screen.findByRole("tab", { name: "Terminal" });
    expect(screen.getByRole("button", { name: "Main checkout" })).toHaveAttribute(
      "aria-current",
      "true",
    );
    const newConversation = screen.getByRole("button", { name: "New conversation" });
    await waitFor(() => expect(newConversation).not.toHaveAttribute("aria-current"));
    await fireEvent.click(screen.getByRole("tab", { name: "New conversation" }));
    expect(newConversation).not.toHaveAttribute("aria-current");
    expect(screen.getByRole("button", { name: "Main checkout" })).toHaveAttribute(
      "aria-current",
      "true",
    );
    const composer = screen.getByRole("textbox", { name: "Prompt" });
    await waitFor(() => expect(composer).toHaveFocus());

    finish({
      id: "late-terminal",
      title: "zsh",
      cwd: "/tmp/project-a",
      worktreePath: "/tmp/project-a",
      createdAt: new Date().toISOString(),
    });
    await screen.findByRole("tab", { name: "/tmp/project-a" });
    expect(composer).toHaveFocus();

    await fireEvent.click(screen.getByRole("tab", { name: "/tmp/project-a" }));
    const terminal = () => document.querySelector(".xterm-helper-textarea");
    await waitFor(() => expect(terminal()).toHaveFocus());
    await fireEvent.click(screen.getByRole("tab", { name: "New conversation" }));
    await waitFor(() => expect(composer).toHaveFocus());
    await fireEvent.click(screen.getByRole("tab", { name: "/tmp/project-a" }));
    await waitFor(() => expect(terminal()).toHaveFocus());
  });

  it("shows a worktree setup terminal without taking focus from the prompt", async () => {
    hostMessageSender.mockImplementation((method: string) => {
      if (method === "createAssistantTerminal") {
        return Promise.resolve({
          id: "setup-terminal",
          title: "zsh",
          cwd: "/tmp/project-a",
          worktreePath: "/tmp/project-a",
          createdAt: new Date().toISOString(),
        });
      }
      return Promise.resolve(undefined);
    });
    const repositories = new TestRepositories({
      projects: [project("/tmp/project-a")],
    });

    await renderDesktopPanel({
      repositories,
      initialState: state({ assistantHost: "desktop", defaultCwd: "/tmp/project-a" }),
    });

    const chatControl = await screen.findByRole("button", { name: "Submit" });
    chatControl.focus();
    expect(chatControl).toHaveFocus();

    // How a worktree's setup script opens its terminal: visible, so the user
    // can watch it, but never at the cost of the keyboard.
    void repositories.assistantTerminals.runCommandAndWait(
      "/tmp/project-a",
      "sleep 30",
      undefined,
      {
        visible: true,
        placement: "splitRight",
        reuseExisting: true,
        keepAliveAfterCommand: true,
        focus: false,
      },
    );

    const terminalInput = await waitFor(() => {
      const input = document.querySelector<HTMLTextAreaElement>(".xterm-helper-textarea");
      expect(input).not.toBeNull();
      return input!;
    });
    expect(terminalInput).not.toHaveFocus();
    expect(chatControl).toHaveFocus();
  });

  it("keeps the prompt focused when the setup terminal hydrates a saved default layout", async () => {
    // The saved layout opens the right sidebar during hydration — before the
    // reveal even runs — so the visibility change must be recognised as
    // background work wherever in the open it happens, or the sidebar takes
    // focus as it appears.
    writeStoredDefaultDesktopLayout(defaultLayoutWithSidebarTerminal());
    let terminalCount = 0;
    hostMessageSender.mockImplementation((method: string) => {
      if (method === "createAssistantTerminal") {
        terminalCount += 1;
        return Promise.resolve({
          id: `terminal-${terminalCount}`,
          title: "zsh",
          cwd: "/tmp/project-a",
          worktreePath: "/tmp/project-a",
          createdAt: new Date().toISOString(),
        });
      }
      return Promise.resolve(undefined);
    });
    const repositories = new TestRepositories({
      projects: [project("/tmp/project-a")],
    });

    await renderDesktopPanel({
      repositories,
      initialState: state({ assistantHost: "desktop", defaultCwd: "/tmp/project-a" }),
    });

    const chatControl = await screen.findByRole("button", { name: "Submit" });
    chatControl.focus();
    expect(chatControl).toHaveFocus();

    void repositories.assistantTerminals.runCommandAndWait(
      "/tmp/project-a",
      "sleep 30",
      undefined,
      {
        visible: true,
        placement: "splitRight",
        reuseExisting: true,
        keepAliveAfterCommand: true,
        focus: false,
      },
    );

    // The setup command reuses the layout's sidebar terminal tab, swapping its
    // restored shell for the command's — the rendered xterm is replaced, and
    // the replacement must not take focus with it.
    const terminalInput = await waitFor(() => {
      const input = document.querySelector<HTMLTextAreaElement>(".xterm-helper-textarea");
      expect(input).not.toBeNull();
      return input!;
    });
    expect(terminalInput).not.toHaveFocus();
    // A layout already hydrated on workspace entry retains its focused control.
    expect(
      chatControl.isConnected
        ? chatControl
        : document.querySelector('[data-testid="prompt-input"]'),
    ).toHaveFocus();
  });

  it("opens the next new tab where the user was, not where the setup terminal went", async () => {
    let terminalCount = 0;
    hostMessageSender.mockImplementation((method: string) => {
      if (method === "createAssistantTerminal") {
        terminalCount += 1;
        return Promise.resolve({
          id: `terminal-${terminalCount}`,
          title: "zsh",
          cwd: "/tmp/project-a",
          worktreePath: "/tmp/project-a",
          createdAt: new Date().toISOString(),
        });
      }
      return Promise.resolve(undefined);
    });
    const repositories = new TestRepositories({
      projects: [project("/tmp/project-a")],
    });

    await renderDesktopPanel({
      repositories,
      initialState: state({ assistantHost: "desktop", defaultCwd: "/tmp/project-a" }),
    });
    await screen.findByRole("button", { name: "Submit" });

    void repositories.assistantTerminals.runCommandAndWait(
      "/tmp/project-a",
      "sleep 30",
      undefined,
      {
        visible: true,
        placement: "splitRight",
        reuseExisting: true,
        keepAliveAfterCommand: true,
        focus: false,
      },
    );
    await waitFor(() => {
      expect(document.querySelector(".xterm-helper-textarea")).not.toBeNull();
    });

    // ⌘T routes here. A background open must not have moved the active
    // surface: the user's next tab belongs where they were working (main),
    // not in the sidebar the setup terminal claimed.
    window.dispatchEvent(
      new CustomEvent("camber:desktop-new-tab", { detail: { kind: "terminal" } }),
    );

    await waitFor(() => {
      expect(
        document.querySelector(
          '[data-desktop-tab-content-surface="main"] .desktop-terminal-split-content',
        ),
      ).not.toBeNull();
    });
  });

  it("pre-selects the terminal action so Enter opens it immediately (⌘T)", async () => {
    const repositories = new TestRepositories({
      projects: [project("/tmp/project-a")],
    });

    await renderDesktopPanel({
      repositories,
      initialState: state({ assistantHost: "desktop", defaultCwd: "/tmp/project-a" }),
    });

    // ⌘T routes through the same picker as the "New tab" button.
    await fireEvent.click(await screen.findByRole("button", { name: "New tab" }));

    const dialog = await screen.findByRole("dialog", { name: "Search conversations" });
    const input = within(dialog).getByRole("combobox", { name: "Search conversations" });
    await waitFor(() => expect(input).toHaveFocus());

    const terminalOption = within(dialog).getByRole("option", { name: /^Terminal/ });
    await waitFor(() => expect(terminalOption).toHaveAttribute("aria-selected", "true"));

    const newTabEvents: string[] = [];
    const onNewTab = (event: Event) => {
      newTabEvents.push((event as CustomEvent<{ kind?: string }>).detail?.kind ?? "");
      event.preventDefault();
    };
    window.addEventListener("camber:desktop-new-tab", onNewTab);
    try {
      await fireEvent.keyDown(input, { key: "Enter" });
      await waitFor(() => expect(newTabEvents).toEqual(["terminal"]));
    } finally {
      window.removeEventListener("camber:desktop-new-tab", onNewTab);
    }
    await waitFor(() =>
      expect(screen.queryByRole("dialog", { name: "Search conversations" })).toBeNull(),
    );
  });

  it("restores archived history through the history repository", async () => {
    const archivedSession = conversationSummary(
      "s-archived",
      "/tmp/restored-project",
      "Archived conversation",
    );
    const repositories = new TestRepositories({
      projects: [project("/tmp/zulu"), project("/tmp/restored-project"), project("/tmp/Alpha")],
      conversations: [],
      localHistory: [archivedSession],
    });

    await renderDesktopPanel({
      repositories,
      initialState: state({
        assistantHost: "desktop",
        defaultCwd: "/tmp/restored-project",
        homeDirectory: "/tmp",
      }),
    });

    await openArchivedChats();
    expectSettingsHeader("Archived Chats");
    const archiveSearch = screen.getByPlaceholderText("Search archived chats");
    expect(archiveSearch).toBeInTheDocument();
    expect(archiveSearch.closest(".archive-catalog")).toBeInTheDocument();
    const projectFilter = screen.getByRole("combobox", { name: "Filter archive by project" });
    expect(archiveSearch.closest("label")?.nextElementSibling).toBe(projectFilter.parentElement);
    expect(archiveSearch.parentElement?.querySelector('[data-type="product"]')).toHaveAttribute(
      "aria-hidden",
      "true",
    );
    expect(archiveSearch).toHaveClass(
      "border-psx-input-border",
      "bg-psx-input-background",
      "h-8",
      "px-2.5",
      "pl-8",
      "text-sm",
    );
    expect(archiveSearch.parentElement?.querySelector('[data-type="product"]')).toHaveClass(
      "text-psx-input-placeholder-foreground",
      "left-2.5",
    );
    const projectFilterOptions = Array.from((projectFilter as HTMLSelectElement).options);
    expect(projectFilterOptions.map((option) => option.textContent)).toEqual([
      "All projects",
      "Chats",
      "Alpha",
      "restored-project",
      "zulu",
    ]);
    expect(projectFilterOptions[1]).toBeDisabled();
    expect(projectFilter.querySelector("hr")).toBeInTheDocument();
    expect(Array.from(projectFilter.children).map((child) => child.tagName)).toEqual([
      "OPTION",
      "HR",
      "OPTION",
      "OPTION",
      "OPTION",
      "OPTION",
    ]);
    expect(screen.queryByRole("button", { name: "Collapse projects sidebar" })).toBeNull();
    expect(
      within(historyConversationButton("Archived conversation")).queryByText("restored-project"),
    ).toBeNull();
    expect(
      historyConversationButton("Archived conversation").querySelector(
        ".desktop-conversation-row-agent-icon",
      ),
    ).toBeInTheDocument();
    expect(
      historyConversationButton("Archived conversation").closest(".desktop-conversation-connector"),
    ).toHaveClass("before:left-[9px]");
    expect(
      historyConversationButton("Archived conversation").closest(".desktop-conversation-row"),
    ).not.toHaveClass("hover:bg-psx-menu-hover-background");
    expect(screen.getByRole("heading", { name: "restored-project" })).toHaveClass(
      "bg-psx-editor-background",
      "sticky",
      "top-0",
    );
    expect(
      screen.getByRole("heading", { name: "restored-project" }).closest(".history-bucket"),
    ).toContainElement(historyConversationButton("Archived conversation"));
    const collapseProject = screen.getByRole("button", { name: "Collapse restored-project" });
    expect(collapseProject.closest(".archived-chats-settings-section")).toHaveClass(
      "[&_button]:cursor-default",
    );
    await fireEvent.pointerEnter(
      within(collapseProject).getByText("restored-project").parentElement!,
    );
    expect(await screen.findByText("~/restored-project")).toBeInTheDocument();
    const projectConversations = screen.getByRole("group", {
      name: "restored-project conversations",
    });
    expect(projectConversations.closest(".archive-catalog")).toBeInTheDocument();
    expect(projectConversations.closest(".archive-history-list")).not.toHaveClass(
      "min-h-0",
      "flex-1",
      "overflow-y-auto",
    );
    expect(
      projectConversations
        .closest(".archived-chats-settings-section")
        ?.querySelector(".settings-section-content > div"),
    ).not.toHaveClass("h-full", "min-h-0");
    expect(collapseProject).toHaveClass("text-[13px]/[16px]");
    expect(
      within(historyConversationButton("Archived conversation")).getByText("Archived conversation"),
    ).toHaveClass("desktop-conversation-row-title-compact");
    expect(
      historyConversationButton("Archived conversation").closest(".desktop-conversation-row"),
    ).toHaveClass("desktop-conversation-row-compact");
    expect(collapseProject).not.toHaveClass("hover:bg-psx-menu-hover-background");
    expect(collapseProject.querySelector(".transition-transform")).not.toHaveClass("-rotate-90");
    expect(projectConversations).toHaveClass(
      "grid",
      "grid-rows-[1fr]",
      "transition-[grid-template-rows]",
      "duration-200",
      "ease-out",
    );
    await fireEvent.click(collapseProject);
    expect(projectConversations).toHaveClass("grid-rows-[0fr]");
    expect(projectConversations).toHaveAttribute("aria-hidden", "true");
    expect(projectConversations.inert).toBe(true);
    expect(
      screen
        .getByRole("button", { name: "Expand restored-project" })
        .querySelector(".transition-transform"),
    ).toHaveClass("-rotate-90");
    expect(screen.queryByRole("button", { name: "Restore Archived conversation" })).toBeNull();
    await fireEvent.click(screen.getByRole("button", { name: "Expand restored-project" }));
    expect(projectConversations).toHaveClass("grid-rows-[1fr]");
    expect(projectConversations).toHaveAttribute("aria-hidden", "false");
    expect(projectConversations.inert).toBe(false);
    expect(
      screen.getByRole("button", { name: "Restore Archived conversation" }),
    ).toBeInTheDocument();
    const restoreButton = screen.getByRole("button", {
      name: "Restore Archived conversation",
    });
    expect(restoreButton).toHaveAttribute("data-prominence", "standard");
    expect(restoreButton).toHaveClass(
      "ui-standard:bg-psx-button-secondary-background",
      "ui-standard:text-psx-button-secondary-foreground",
      "rounded-full",
      "w-16",
      "text-[11px]/[14px]",
      "archive-restore-button",
    );
    expect(restoreButton.parentElement).not.toHaveClass("opacity-0");
    expect(
      screen.getByRole("button", { name: "Delete Archived conversation" }).parentElement,
    ).not.toHaveClass("opacity-0");
    // Unknown agent capabilities assume delete support, so no history action
    // (including Delete) should render disabled.
    expect(
      screen
        .getAllByRole("button", { name: /Archived conversation/ })
        .find((button) => button.hasAttribute("disabled")),
    ).toBeUndefined();

    await fireEvent.click(screen.getByRole("button", { name: "Restore Archived conversation" }));

    expect(repositories.acpConversationRepo.restoreConversation).toHaveBeenCalledWith(
      "/tmp/restored-project",
      expect.objectContaining({ sessionId: "s-archived" }),
    );
    const undoRestore = await screen.findByRole("button", {
      name: "Undo restore Archived conversation",
    });
    expect(screen.queryByText("Restored")).toBeNull();
    expect(within(undoRestore).getByText("Undo")).toBeInTheDocument();
    expect(within(undoRestore).getByText("5")).toBeInTheDocument();
    expect(undoRestore).toHaveClass(
      "bg-psx-panel",
      "ring-1",
      "ring-psx-border",
      "rounded-full",
      "w-16",
      "text-[11px]/[14px]",
      "archive-restore-button",
    );
    expect(undoRestore).not.toHaveClass("underline");
    expect(undoRestore.querySelector('[data-type="product"]')).toBeNull();
    expect(screen.queryByRole("button", { name: "Archive Archived conversation" })).toBeNull();
    expect(screen.queryByRole("button", { name: "Restore Archived conversation" })).toBeNull();

    await fireEvent.click(screen.getByRole("button", { name: /^Archived conversation/ }));
    expect(repositories.acpRepo.loadSessionRecord).toHaveBeenCalledWith(
      "s-archived",
      "/tmp/restored-project",
      expect.objectContaining({ id: "s-archived" }),
      "poolside",
      { readOnlyInspection: true },
    );
  });

  it("undoes a restored archived conversation during the countdown", async () => {
    const archivedSession = conversationSummary(
      "s-undo-restore",
      "/tmp/restored-project",
      "Undo restoration",
    );
    let resolveRestore!: (session: ACPConversationSummary) => void;
    const restoreConversation = vi.fn(
      () =>
        new Promise<ACPConversationSummary>((resolve) => {
          resolveRestore = resolve;
        }),
    );
    const repositories = new TestRepositories({
      projects: [project("/tmp/restored-project")],
      conversations: [],
      localHistory: [archivedSession],
      restoreConversation,
    });

    await renderDesktopPanel({
      repositories,
      initialState: state({ assistantHost: "desktop", defaultCwd: "/tmp/restored-project" }),
    });

    await openArchivedChats();
    vi.useFakeTimers();
    try {
      await fireEvent.click(screen.getByRole("button", { name: "Restore Undo restoration" }));
      let undoButton = screen.getByRole("button", { name: "Undo restore Undo restoration" });
      expect(within(undoButton).getByText("5")).toBeInTheDocument();
      expect(screen.queryByText("Restoring…")).toBeNull();

      resolveRestore(archivedSession);
      await Promise.resolve();
      await tick();

      await vi.advanceTimersByTimeAsync(1000);
      await tick();
      undoButton = screen.getByRole("button", { name: "Undo restore Undo restoration" });
      expect(within(undoButton).getByText("4")).toBeInTheDocument();

      await fireEvent.click(undoButton);
      expect(repositories.acpConversationRepo.archiveSession).toHaveBeenCalledWith(
        "/tmp/restored-project",
        "s-undo-restore",
        "poolside",
        "s-undo-restore",
      );
      expect(screen.queryByText("Restored")).toBeNull();
      expect(screen.queryByRole("button", { name: "Undo restore Undo restoration" })).toBeNull();

      await vi.advanceTimersByTimeAsync(5000);
      await tick();
      expect(historyConversationButton("Undo restoration")).toBeInTheDocument();
    } finally {
      vi.useRealTimers();
    }
  });

  it("fades a restored archived conversation after the undo countdown", async () => {
    const repositories = new TestRepositories({
      projects: [project("/tmp/restored-project")],
      conversations: [],
      localHistory: [
        conversationSummary("s-fade-restore", "/tmp/restored-project", "Fade restoration"),
      ],
    });

    await renderDesktopPanel({
      repositories,
      initialState: state({ assistantHost: "desktop", defaultCwd: "/tmp/restored-project" }),
    });

    await openArchivedChats();
    const archiveSection = document.querySelector<HTMLElement>(".archived-chats-settings-section");
    expect(archiveSection).not.toBeNull();
    vi.useFakeTimers();
    try {
      await fireEvent.click(screen.getByRole("button", { name: "Restore Fade restoration" }));

      await vi.advanceTimersByTimeAsync(4000);
      await tick();
      expect(
        within(screen.getByRole("button", { name: "Undo restore Fade restoration" })).getByText(
          "1",
        ),
      ).toBeInTheDocument();
      expect(
        historyConversationButton("Fade restoration").closest(".desktop-conversation-row"),
      ).not.toHaveClass("opacity-0");

      await vi.advanceTimersByTimeAsync(1000);
      await tick();
      expect(
        historyConversationButton("Fade restoration").closest(".desktop-conversation-row"),
      ).toHaveClass("opacity-0", "transition-opacity", "duration-200");

      await vi.advanceTimersByTimeAsync(200);
      await tick();
      expect(
        within(archiveSection!).queryByRole("button", { name: /^Fade restoration/ }),
      ).toBeNull();
      expect(within(archiveSection!).getByText("No archived chats")).toBeInTheDocument();
    } finally {
      vi.useRealTimers();
    }
  });

  it("keeps search-expanded archived projects open only after interaction", async () => {
    const repositories = new TestRepositories({
      projects: [project("/tmp/search-project")],
      conversations: [],
      localHistory: [
        conversationSummary(
          "s-search-result",
          "/tmp/search-project",
          "Matching archived conversation",
        ),
      ],
    });

    await renderDesktopPanel({
      repositories,
      initialState: state({ assistantHost: "desktop", defaultCwd: "/tmp/search-project" }),
    });

    await openArchivedChats();
    const archiveSearch = screen.getByPlaceholderText("Search archived chats");
    await fireEvent.click(screen.getByRole("button", { name: "Collapse search-project" }));
    expect(
      screen.queryByRole("button", { name: "Restore Matching archived conversation" }),
    ).toBeNull();

    await fireEvent.input(archiveSearch, { target: { value: "Matching archived" } });
    expect(historyConversationButton("Matching archived conversation")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Collapse search-project" })).toHaveAttribute(
      "aria-expanded",
      "true",
    );

    await fireEvent.input(archiveSearch, { target: { value: "" } });
    expect(
      screen.queryByRole("button", { name: "Restore Matching archived conversation" }),
    ).toBeNull();
    expect(screen.getByRole("button", { name: "Expand search-project" })).toHaveAttribute(
      "aria-expanded",
      "false",
    );

    await fireEvent.input(archiveSearch, { target: { value: "Matching archived" } });
    await fireEvent.click(historyConversationButton("Matching archived conversation"));
    const previewDialog = await screen.findByRole("dialog", {
      name: "Matching archived conversation",
    });
    await fireEvent.click(
      within(previewDialog).getByRole("button", { name: "Close archived conversation" }),
    );
    await fireEvent.input(archiveSearch, { target: { value: "" } });

    expect(historyConversationButton("Matching archived conversation")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Collapse search-project" })).toHaveAttribute(
      "aria-expanded",
      "true",
    );
  });

  it("shows the eight most recent archived chats per project with show-more controls", async () => {
    const archivedSessions = [
      ...Array.from({ length: 12 }, (_, index) =>
        conversationSummary(
          `project-a-${index + 1}`,
          "/tmp/project-a",
          `Project A archive ${index + 1}`,
          { updatedAt: `2026-05-${String(index + 1).padStart(2, "0")}T00:00:00Z` },
        ),
      ),
      ...Array.from({ length: 11 }, (_, index) =>
        conversationSummary(
          `project-b-${index + 1}`,
          "/tmp/project-b",
          `Project B archive ${index + 1}`,
          { updatedAt: `2026-05-${String(index + 1).padStart(2, "0")}T00:00:00Z` },
        ),
      ),
    ];
    const repositories = new TestRepositories({
      projects: [project("/tmp/project-a"), project("/tmp/project-b")],
      conversations: [],
      localHistory: archivedSessions,
    });

    await renderDesktopPanel({
      repositories,
      initialState: state({ assistantHost: "desktop", defaultCwd: "/tmp/project-a" }),
    });

    await openArchivedChats();
    const projectA = within(screen.getByRole("group", { name: "project-a conversations" }));
    const projectB = within(screen.getByRole("group", { name: "project-b conversations" }));

    expect(projectA.getByText("Project A archive 12")).toBeInTheDocument();
    expect(projectA.queryByText("Project A archive 2")).toBeNull();
    expect(projectA.getByRole("button", { name: "Show 4 more" })).toHaveClass(
      "text-psx-foreground-tertiary",
      "hover:bg-psx-menu-hover-background",
      "rounded-[6px]",
      "px-2",
      "py-1.5",
    );
    expect(projectB.queryByText("Project B archive 1")).toBeNull();
    expect(projectB.getByRole("button", { name: "Show 3 more" })).toBeInTheDocument();

    await fireEvent.click(projectA.getByRole("button", { name: "Show 4 more" }));
    expect(projectA.getByText("Project A archive 1")).toBeInTheDocument();
    expect(projectA.getByRole("button", { name: "Show less" })).toBeInTheDocument();
    expect(projectB.queryByText("Project B archive 1")).toBeNull();

    await fireEvent.click(projectA.getByRole("button", { name: "Show less" }));
    expect(projectA.queryByText("Project A archive 1")).toBeNull();

    const archiveSearch = screen.getByPlaceholderText("Search archived chats");
    await fireEvent.input(archiveSearch, { target: { value: "Project A archive 1" } });
    expect(projectA.getByText("Project A archive 1")).toBeInTheDocument();
    expect(projectA.queryByRole("button", { name: /Show/ })).toBeNull();
  });

  it("enables the archived Chats filter when chat history exists", async () => {
    const repositories = new TestRepositories({
      projects: [project("/tmp/project")],
      conversations: [],
      localHistory: [
        conversationSummary("s-chat", "/tmp/chat", "Archived chat", {
          workspacePath: "CHAT",
        }),
      ],
    });

    await renderDesktopPanel({
      repositories,
      initialState: state({ assistantHost: "desktop", defaultCwd: "/tmp/project" }),
    });

    await openArchivedChats();
    const projectFilter = screen.getByRole("combobox", { name: "Filter archive by project" });
    const chatsOption = within(projectFilter).getByRole("option", { name: "Chats" });
    await waitFor(() => expect(chatsOption).not.toBeDisabled());

    await fireEvent.change(projectFilter, { target: { value: "CHAT" } });

    expect(projectFilter).toHaveValue("CHAT");
    expect(repositories.acpLocalHistoryRepo.refresh).toHaveBeenLastCalledWith("CHAT");
  });

  it("replaces archived group folder icons with spinners while refreshing", async () => {
    const repositories = new TestRepositories({
      projects: [project("/tmp/project")],
      conversations: [],
      localHistory: [conversationSummary("s-archived", "/tmp/project", "Archived conversation")],
    });
    repositories.acpLocalHistoryRepo.reconciling = true;

    await renderDesktopPanel({
      repositories,
      initialState: state({ assistantHost: "desktop", defaultCwd: "/tmp/project" }),
    });

    await openArchivedChats();

    expect(screen.queryByText("Refreshing…")).toBeNull();
    expect(screen.getByText("Refreshing archived conversations")).toHaveClass("sr-only");
    const header = screen.getByRole("button", { name: "Collapse project" });
    expect(header.firstElementChild).toHaveAttribute("role", "status");
    expect(header.firstElementChild).toHaveAttribute("aria-hidden", "true");
  });

  it("hides archived conversations from projects that are no longer configured", async () => {
    const repositories = new TestRepositories({
      projects: [project("/tmp/current-project")],
      conversations: [],
      localHistory: [
        conversationSummary("s-removed", "/tmp/removed-project", "Removed conversation"),
      ],
    });

    await renderDesktopPanel({
      repositories,
      initialState: state({ assistantHost: "desktop", defaultCwd: "/tmp/current-project" }),
    });

    await openArchivedChats();

    expect(screen.queryByRole("heading", { name: "removed-project" })).toBeNull();
    expect(screen.queryByText("Removed conversation")).toBeNull();
    expect(screen.getByText("No archived chats")).toBeInTheDocument();
  });

  it("opens archived conversations read-only without restoring", async () => {
    const archivedSession = conversationSummary(
      "s-archived",
      "/tmp/restored-project",
      "Archived conversation",
    );
    const repositories = new TestRepositories({
      projects: [project("/tmp/restored-project")],
      conversations: [],
      localHistory: [archivedSession],
    });

    await renderDesktopPanel({
      repositories,
      initialState: state({ assistantHost: "desktop", defaultCwd: "/tmp/restored-project" }),
    });

    await openArchivedChats();
    await fireEvent.click(historyConversationButton("Archived conversation"));

    expect(repositories.acpConversationRepo.restoreConversation).not.toHaveBeenCalled();
    expect(repositories.acpRepo.loadSessionRecord).toHaveBeenCalledWith(
      "s-archived",
      "/tmp/restored-project",
      expect.objectContaining({ id: "s-archived", readOnly: true }),
      "poolside",
      {
        readOnlyInspection: true,
      },
    );
    const previewDialog = await screen.findByRole("dialog", { name: "Archived conversation" });
    // An app-level modal: portaled to <body> with a fixed overlay, not
    // anchored inside the settings panel that opened it.
    expect(previewDialog.closest(".archived-chats-settings-section")).toBeNull();
    expect(previewDialog.closest(".archive-preview-dialog-portal")?.parentElement).toBe(
      document.body,
    );
    expect(previewDialog.parentElement).toHaveClass("fixed", "inset-0");
    expect(previewDialog).toHaveClass("w-[75%]", "h-[80%]");
    expect(within(previewDialog).getByText("Read-only conversation")).toBeVisible();
    expect(
      within(previewDialog).queryByRole("button", { name: "Dismiss read-only notice" }),
    ).toBeNull();
    expect(within(previewDialog).queryByTestId("prompt-interaction-container")).toBeNull();
    const previewRestore = within(previewDialog).getByRole("button", { name: "Restore" });
    expect(previewRestore).toHaveAttribute("data-prominence", "standard");
    expect(previewRestore).toHaveClass(
      "ui-standard:bg-psx-button-secondary-background",
      "ui-standard:text-psx-button-secondary-foreground",
    );
    const previewDelete = within(previewDialog).getByRole("button", {
      name: "Delete Archived conversation",
    });
    expect(previewDelete).toHaveClass("size-6");
    expect(within(previewDelete).queryByText("Delete")).toBeNull();
    expect(previewRestore.nextElementSibling).toBe(previewDelete);
    expect(screen.getByPlaceholderText("Search archived chats")).toBeInTheDocument();

    await fireEvent.click(
      within(previewDialog).getByRole("button", { name: "Close archived conversation" }),
    );
    await waitFor(() =>
      expect(screen.queryByRole("dialog", { name: "Archived conversation" })).toBeNull(),
    );
    expect(screen.getByPlaceholderText("Search archived chats")).toBeInTheDocument();
  });

  it("restores an archived conversation from the preview header", async () => {
    const archivedSession = conversationSummary(
      "s-preview-restore",
      "/tmp/restored-project",
      "Preview restore conversation",
    );
    const repositories = new TestRepositories({
      projects: [project("/tmp/restored-project")],
      conversations: [],
      localHistory: [archivedSession],
    });

    await renderDesktopPanel({
      repositories,
      initialState: state({ assistantHost: "desktop", defaultCwd: "/tmp/restored-project" }),
    });

    await openArchivedChats();
    await fireEvent.click(historyConversationButton("Preview restore conversation"));

    const previewDialog = await screen.findByRole("dialog", {
      name: "Preview restore conversation",
    });
    await fireEvent.click(within(previewDialog).getByRole("button", { name: "Restore" }));

    await waitFor(() =>
      expect(repositories.acpConversationRepo.restoreConversation).toHaveBeenCalledWith(
        "/tmp/restored-project",
        expect.objectContaining({ sessionId: "s-preview-restore" }),
      ),
    );
    await waitFor(() =>
      expect(screen.queryByRole("dialog", { name: "Preview restore conversation" })).toBeNull(),
    );
    expect(screen.getByPlaceholderText("Search archived chats")).toBeInTheDocument();
  });

  it("confirms deletion from archived conversation rows in an app-global dialog", async () => {
    const archivedSession = conversationSummary(
      "s-delete-row",
      "/tmp/restored-project",
      "Delete from row",
    );
    const repositories = new TestRepositories({
      projects: [project("/tmp/restored-project")],
      conversations: [],
      localHistory: [archivedSession],
    });

    await renderDesktopPanel({
      repositories,
      initialState: state({ assistantHost: "desktop", defaultCwd: "/tmp/restored-project" }),
    });

    await openArchivedChats();
    await fireEvent.click(screen.getByRole("button", { name: "Delete Delete from row" }));

    let dialog = screen.getByRole("dialog", { name: "Delete Conversation?" });
    // ConfirmationDialog portals its own overlay to <body> so it is app-global.
    expect(dialog.parentElement?.parentElement).toBe(document.body);
    await fireEvent.click(within(dialog).getByRole("button", { name: "Cancel" }));
    expect(repositories.acpConversationRepo.deleteSession).not.toHaveBeenCalled();
    expect(historyConversationButton("Delete from row")).toBeInTheDocument();

    await fireEvent.click(screen.getByRole("button", { name: "Delete Delete from row" }));
    dialog = screen.getByRole("dialog", { name: "Delete Conversation?" });
    await fireEvent.click(within(dialog).getByRole("button", { name: "Delete Conversation" }));

    await waitFor(() =>
      expect(repositories.acpConversationRepo.deleteSession).toHaveBeenCalledWith(
        "s-delete-row",
        "poolside",
      ),
    );
    expect(screen.queryByText("Delete from row")).toBeNull();
  });

  it("confirms deletion from the archived conversation preview header", async () => {
    const archivedSession = conversationSummary(
      "s-delete-preview",
      "/tmp/restored-project",
      "Delete from preview",
    );
    const repositories = new TestRepositories({
      projects: [project("/tmp/restored-project")],
      conversations: [],
      localHistory: [archivedSession],
    });

    await renderDesktopPanel({
      repositories,
      initialState: state({ assistantHost: "desktop", defaultCwd: "/tmp/restored-project" }),
    });

    await openArchivedChats();
    await fireEvent.click(historyConversationButton("Delete from preview"));
    const previewDialog = await screen.findByRole("dialog", { name: "Delete from preview" });
    await fireEvent.click(
      within(previewDialog).getByRole("button", { name: "Delete Delete from preview" }),
    );

    let confirmation = screen.getByRole("dialog", { name: "Delete Conversation?" });
    // ConfirmationDialog portals its own overlay to <body> so it is app-global.
    expect(confirmation.parentElement?.parentElement).toBe(document.body);
    await fireEvent.keyDown(window, { key: "Escape" });
    await waitFor(() =>
      expect(screen.queryByRole("dialog", { name: "Delete Conversation?" })).toBeNull(),
    );
    expect(screen.getByRole("dialog", { name: "Delete from preview" })).toBeInTheDocument();

    await fireEvent.click(
      within(previewDialog).getByRole("button", { name: "Delete Delete from preview" }),
    );
    confirmation = screen.getByRole("dialog", { name: "Delete Conversation?" });
    await fireEvent.click(
      within(confirmation).getByRole("button", { name: "Delete Conversation" }),
    );

    await waitFor(() =>
      expect(repositories.acpConversationRepo.deleteSession).toHaveBeenCalledWith(
        "s-delete-preview",
        "poolside",
      ),
    );
    await waitFor(() =>
      expect(screen.queryByRole("dialog", { name: "Delete from preview" })).toBeNull(),
    );
  });

  it("opens history conversations that are already in the sidebar without restoring", async () => {
    const activeSession = conversationSummary("s-active", "/tmp/project-a", "Active conversation");
    const repositories = new TestRepositories({
      projects: [project("/tmp/project-a")],
      conversations: [activeSession],
      localHistory: [activeSession],
    });

    await renderDesktopPanel({
      repositories,
      initialState: state({ assistantHost: "desktop", defaultCwd: "/tmp/project-a" }),
    });

    await openArchivedChats();
    expect(historyArchiveButton("Active conversation")).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Restore Active conversation" })).toBeNull();

    await fireEvent.click(historyConversationButton("Active conversation"));

    expect(repositories.acpConversationRepo.restoreConversation).not.toHaveBeenCalled();
    expect(repositories.acpRepo.loadSessionRecord).toHaveBeenCalledWith(
      "s-active",
      "/tmp/project-a",
      expect.objectContaining({ id: "s-active" }),
      "poolside",
      { readOnlyInspection: true },
    );
    const previewDialog = await screen.findByRole("dialog", { name: "Active conversation" });
    expect(within(previewDialog).queryByRole("button", { name: "Restore" })).toBeNull();
  });

  it("archives history conversations that are already in the sidebar", async () => {
    const activeSession = conversationSummary("s-active", "/tmp/project-a", "Active conversation");
    const repositories = new TestRepositories({
      projects: [project("/tmp/project-a")],
      conversations: [activeSession],
      localHistory: [activeSession],
    });

    await renderDesktopPanel({
      repositories,
      initialState: state({ assistantHost: "desktop", defaultCwd: "/tmp/project-a" }),
    });

    await openArchivedChats();
    await fireEvent.click(historyArchiveButton("Active conversation"));

    expect(repositories.acpConversationRepo.archiveSession).toHaveBeenCalledWith(
      "/tmp/project-a",
      "s-active",
      "poolside",
      "s-active",
    );
  });

  it("shows an error when archived history cannot be restored", async () => {
    const missingSession = conversationSummary(
      "s-missing",
      "/tmp/missing-project",
      "Missing workspace",
    );
    const repositories = new TestRepositories({
      projects: [project("/tmp/missing-project")],
      localHistory: [missingSession],
      restoreConversation: vi.fn().mockRejectedValue(new Error("workspace path does not exist")),
    });

    await renderDesktopPanel({
      repositories,
      initialState: state({ assistantHost: "desktop", defaultCwd: "/tmp/missing-project" }),
    });

    await openArchivedChats();
    await fireEvent.click(screen.getByRole("button", { name: "Restore Missing workspace" }));

    expect(hostMessageSender).toHaveBeenCalledWith("showInfoMessage", [
      "Failed to restore conversation: workspace path does not exist",
      "error",
    ]);
  });

  it("moves from archived chats to general settings when settings opens from the host event", async () => {
    const archivedSession = conversationSummary(
      "s-archived",
      "/tmp/project-a",
      "Archived conversation",
    );
    const repositories = new TestRepositories({
      projects: [project("/tmp/project-a")],
      conversations: [conversationSummary("s-current", "/tmp/project-a", "Current conversation")],
      localHistory: [archivedSession],
    });

    await renderDesktopPanel({
      repositories,
      initialState: state({ assistantHost: "desktop", defaultCwd: "/tmp/project-a" }),
    });

    await openArchivedChats();
    expectSettingsHeader("Archived Chats");

    window.dispatchEvent(new CustomEvent("camber:desktop-open-settings-panel"));

    expect(await screen.findByRole("heading", { name: "Settings" })).toBeInTheDocument();
    expectSettingsHeader("General");
    expect(screen.queryByPlaceholderText("Search archived chats")).toBeNull();

    await fireEvent.click(screen.getByRole("button", { name: "Back" }));

    // Back returns to the workspace sidebar.
    expect(await screen.findByText("1 conversation")).toBeInTheDocument();
    expect(screen.queryByPlaceholderText("Search archived chats")).toBeNull();
  });

  it("opens Home conversations in the background on Cmd-click and selects on a plain click", async () => {
    const cwd = "/tmp/project-a";
    const repositories = new TestRepositories({
      projects: [project(cwd)],
      conversations: [
        conversationSummary("first", cwd, "Background chat"),
        conversationSummary("second", cwd, "Another chat"),
      ],
    });
    await renderDesktopPanel({
      repositories,
      initialState: state({ assistantHost: "desktop", defaultCwd: cwd, isEditorFocused: true }),
    });
    await openHome();
    const home = within(screen.getByRole("region", { name: "Workspace home" }));
    const row = await home.findByText("Background chat");
    const tab = () => screen.getByRole("tab", { name: "Background chat" });
    expect(screen.queryByRole("tab", { name: "Background chat" })).toBeNull();
    await fireEvent.click(row, { metaKey: true });
    expect(tab()).toHaveAttribute("aria-selected", "false");
    await fireEvent.click(row, { metaKey: true });
    await fireEvent.click(home.getByText("Another chat"), { metaKey: true });
    expect(tab()).toHaveAttribute("aria-selected", "false");
    expect(screen.getByRole("tab", { name: "Another chat" })).toHaveAttribute(
      "aria-selected",
      "false",
    );
    expect(screen.getByRole("tab", { name: "Workspace home" })).toHaveAttribute(
      "aria-selected",
      "true",
    );
    expect(repositories.acpRepo.clearUnread).not.toHaveBeenCalledWith("first", "poolside");
    expect(repositories.acpRepo.clearUnread).not.toHaveBeenCalledWith("second", "poolside");

    await fireEvent.click(row);
    await waitFor(() => expect(activePromptKey()).toHaveTextContent("first"));
    expect(tab()).toHaveAttribute("aria-selected", "true");
    expect(repositories.acpRepo.clearUnread).toHaveBeenCalledWith("first", "poolside");

    await fireEvent.click(screen.getByRole("tab", { name: "Another chat" }));
    await waitFor(() => expect(activePromptKey()).toHaveTextContent("second"));
  });

  it("keeps the current draft when Cmd-clicking a saved draft on Home", async () => {
    const cwd = "/tmp/project-a";
    const repositories = new TestRepositories({
      projects: [project(cwd)],
      conversations: [
        conversationSummary("saved", cwd, "Saved draft", {
          sessionId: null,
          draftPromptPresent: true,
        }),
      ],
    });
    await renderDesktopPanel({
      repositories,
      initialState: state({ assistantHost: "desktop", defaultCwd: cwd }),
    });
    await waitFor(() => expect(activePromptKey()).toHaveTextContent("conversation-local"));
    const draft = screen.getByRole("tab", { name: "New conversation" });
    await openHome();
    const home = within(screen.getByRole("region", { name: "Workspace home" }));
    await fireEvent.click(await home.findByText("Saved draft"), { metaKey: true });
    expect(screen.getByRole("tab", { name: "Saved draft" })).toHaveAttribute(
      "aria-selected",
      "false",
    );
    expect(draft).toBeInTheDocument();
    expect(screen.getByRole("tab", { name: "Workspace home" })).toHaveAttribute(
      "aria-selected",
      "true",
    );
    await fireEvent.click(draft);
    await waitFor(() => expect(activePromptKey()).toHaveTextContent("conversation-local"));
  });

  it("does not clear unread when selecting a conversation from Home while unfocused", async () => {
    const repositories = new TestRepositories({
      projects: [project("/tmp/project-a")],
      conversations: [conversationSummary("s-sidebar", "/tmp/project-a", "Sidebar unread")],
    });

    await renderDesktopPanel({
      repositories,
      initialState: state({
        assistantHost: "desktop",
        defaultCwd: "/tmp/project-a",
        isEditorFocused: false,
      }),
    });

    await selectHomeConversation("Sidebar unread");
    await waitFor(() => expect(repositories.acpRepo.loadSessionRecord).toHaveBeenCalled());

    expect(repositories.acpRepo.clearUnread).not.toHaveBeenCalledWith("s-sidebar", "poolside");
  });

  it("clears unread when selecting a conversation from Home while focused", async () => {
    const repositories = new TestRepositories({
      projects: [project("/tmp/project-a")],
      conversations: [conversationSummary("s-sidebar", "/tmp/project-a", "Sidebar unread")],
    });

    await renderDesktopPanel({
      repositories,
      initialState: state({
        assistantHost: "desktop",
        defaultCwd: "/tmp/project-a",
        isEditorFocused: true,
      }),
    });

    await selectHomeConversation("Sidebar unread");

    await waitFor(() =>
      expect(repositories.acpRepo.clearUnread).toHaveBeenCalledWith("s-sidebar", "poolside"),
    );
  });

  it.each(["archive", "delete"])(
    "keeps Home selected and the other chats open on %s",
    async (action) => {
      const path = "/tmp/project-b";
      const repositories = new TestRepositories({
        projects: [project("/tmp/project-a"), project(path, { branch: "demo-branch" })],
        conversations: [
          conversationSummary("first", path, "First chat"),
          conversationSummary("second", path, "Second chat"),
          conversationSummary("third", path, "Third chat"),
        ],
      });
      await renderDesktopPanel({
        repositories,
        initialState: state({ assistantHost: "desktop", defaultCwd: "/tmp/project-a" }),
      });
      await openHome("demo-branch");
      for (const title of ["First chat", "Second chat", "Third chat"]) {
        await selectHomeConversation(title);
      }
      repositories.acpRepo.createSession.mockClear();
      if (action === "archive") {
        await archiveConversationViaContextMenu("Third chat");
      } else {
        await deleteConversationViaContextMenu("Third chat");
        expect(repositories.acpConversationRepo.deleteConversation).toHaveBeenCalledWith(
          "third",
          "third",
          "poolside",
        );
      }

      expect(screen.queryByRole("tab", { name: "Third chat" })).toBeNull();
      expect(screen.getByRole("tab", { name: "First chat" })).toBeInTheDocument();
      expect(screen.getByRole("tab", { name: "Workspace home" })).toHaveAttribute(
        "aria-selected",
        "true",
      );
      expect(screen.getByRole("tab", { name: "Second chat" })).toBeInTheDocument();
      expect(repositories.acpRepo.createSession).not.toHaveBeenCalled();
      window.dispatchEvent(new CustomEvent("camber:desktop-reopen-closed-tab"));
      await tick();
      expect(screen.queryByRole("tab", { name: "Third chat" })).toBeNull();
    },
  );

  it.each(["delete", "close"])("stays in the same workspace on last-tab %s", async (action) => {
    const path = "/tmp/project-b";
    const repositories = new TestRepositories({
      projects: [project("/tmp/project-a"), project(path, { branch: "demo-branch" })],
      conversations: [
        conversationSummary("current", path, "Current chat"),
        conversationSummary("unopened", path, "Unopened chat"),
      ],
    });
    await renderDesktopPanel({
      repositories,
      initialState: state({ assistantHost: "desktop", defaultCwd: "/tmp/project-a" }),
    });
    await openHome("demo-branch");
    await selectHomeConversation("Current chat");
    repositories.acpRepo.createSession.mockClear();
    if (action === "delete") await deleteConversationViaContextMenu("Current chat");
    else await fireEvent.click(screen.getByRole("button", { name: "Close Current chat" }));

    await tick();
    if (action === "delete") {
      expect(repositories.acpRepo.createSession).toHaveBeenCalledWith(
        path,
        "poolside",
        expect.any(String),
      );
    } else {
      expect(repositories.acpRepo.createSession).not.toHaveBeenCalled();
    }
    expect(
      screen.getByRole("tab", {
        name: action === "delete" ? "New conversation" : "Workspace home",
      }),
    ).toHaveAttribute("aria-selected", "true");
    expect(screen.queryByRole("tab", { name: "Unopened chat" })).toBeNull();
    expect(repositories.acpConversationRepo.archiveSession).not.toHaveBeenCalled();
    if (action === "close") {
      expect(repositories.acpConversationRepo.deleteConversation).not.toHaveBeenCalled();
      window.dispatchEvent(new CustomEvent("camber:desktop-reopen-closed-tab"));
      await tick();
      expect(screen.getByRole("tab", { name: "Current chat" })).toHaveAttribute(
        "aria-selected",
        "true",
      );
    }
  });

  it("stays in the same worktree when archiving its last open chat", async () => {
    const currentSession = conversationSummary(
      "s-current",
      "/tmp/project-a/worktree",
      "Current conversation",
    );
    const nextSession = conversationSummary(
      "s-next",
      "/tmp/project-a/worktree",
      "Next conversation",
    );
    const rootSession = conversationSummary("s-root", "/tmp/project-a", "Root conversation");
    const repositories = new TestRepositories({
      projects: [
        project("/tmp/project-a"),
        project("/tmp/project-a/worktree", {
          isWorktree: true,
          parentPath: "/tmp/project-a",
        }),
      ],
      conversations: [currentSession, nextSession, rootSession],
    });

    await renderDesktopPanel({
      repositories,
      initialState: state({ assistantHost: "desktop", defaultCwd: "/tmp/project-a" }),
    });

    await openHome("worktree");
    await selectHomeConversation("Current conversation");
    repositories.acpRepo.loadSessionRecord.mockClear();
    repositories.acpRepo.createSession.mockClear();

    vi.useFakeTimers();
    try {
      await beginArchiveConversationViaContextMenu("Current conversation");

      expect(repositories.acpConversationRepo.archiveSession).not.toHaveBeenCalled();
      expect(repositories.acpRepo.createSession).toHaveBeenCalledWith(
        "/tmp/project-a/worktree",
        "poolside",
        expect.any(String),
      );
      expect(screen.getByRole("tab", { name: "New conversation" })).toHaveAttribute(
        "aria-selected",
        "true",
      );
      expect(repositories.acpRepo.loadSessionRecord).not.toHaveBeenCalled();

      await vi.advanceTimersByTimeAsync(3000);
    } finally {
      vi.useRealTimers();
    }

    expect(repositories.acpConversationRepo.archiveSession).toHaveBeenCalledWith(
      "/tmp/project-a/worktree",
      "s-current",
      "poolside",
      "s-current",
    );
  });

  it("opens a standalone draft when archiving the active standalone chat", async () => {
    const currentChat = conversationSummary(
      "chat-current",
      "/state/camber/chats/current",
      "Current chat",
      { workspacePath: "CHAT" },
    );
    const nextChat = conversationSummary("chat-next", "/state/camber/chats/next", "Next chat", {
      workspacePath: "CHAT",
    });
    const repositories = new TestRepositories({
      projects: [project("/tmp/project-a")],
      conversations: [currentChat, nextChat],
    });

    await renderDesktopPanel({
      repositories,
      initialState: state({ assistantHost: "desktop", defaultCwd: "/tmp/project-a" }),
    });

    await fireEvent.click(await screen.findByRole("button", { name: /^Current chat - / }));
    repositories.acpRepo.loadSessionRecord.mockClear();
    repositories.acpRepo.createSession.mockClear();

    vi.useFakeTimers();
    try {
      await beginArchiveConversationViaContextMenu("Current chat");

      expect(repositories.acpConversationRepo.archiveSession).not.toHaveBeenCalled();
      expect(repositories.acpRepo.createSession).toHaveBeenCalledWith(
        "/state/camber/chat",
        "poolside",
        expect.any(String),
        { isChat: true },
      );
      expect(repositories.acpRepo.loadSessionRecord).not.toHaveBeenCalled();

      await vi.advanceTimersByTimeAsync(3000);
    } finally {
      vi.useRealTimers();
    }

    expect(repositories.acpConversationRepo.archiveSession).toHaveBeenCalledWith(
      "/state/camber/chats/current",
      "chat-current",
      "poolside",
      "chat-current",
    );
  });

  it("returns to the archived conversation when its countdown is cancelled", async () => {
    const currentSession = conversationSummary(
      "s-current",
      "/tmp/project-a",
      "Conversation to restore",
    );
    const repositories = new TestRepositories({
      projects: [project("/tmp/project-a")],
      conversations: [currentSession],
    });

    await renderDesktopPanel({
      repositories,
      initialState: state({ assistantHost: "desktop", defaultCwd: "/tmp/project-a" }),
    });

    await selectHomeConversation("Conversation to restore");
    repositories.acpRepo.createSession.mockClear();

    vi.useFakeTimers();
    try {
      await beginArchiveConversationViaContextMenu("Conversation to restore");
      expect(screen.getByRole("tab", { name: "Workspace home" })).toHaveAttribute(
        "aria-selected",
        "true",
      );

      await fireEvent.click(
        screen.getByRole("button", { name: "Cancel archiving conversation..." }),
      );
      await tick();
      await vi.advanceTimersByTimeAsync(3000);
    } finally {
      vi.useRealTimers();
    }

    expect(screen.getByRole("tab", { name: "Conversation to restore" })).toHaveAttribute(
      "aria-selected",
      "true",
    );
    expect(repositories.acpConversationRepo.archiveSession).not.toHaveBeenCalled();
  });

  it("keeps a different tab selected when an archive is cancelled after navigating", async () => {
    const path = "/tmp/project-a";
    const repositories = new TestRepositories({
      projects: [project(path)],
      conversations: [
        conversationSummary("current", path, "Current chat"),
        conversationSummary("other", path, "Other chat"),
      ],
    });
    await renderDesktopPanel({
      repositories,
      initialState: state({ assistantHost: "desktop", defaultCwd: path }),
    });
    await selectHomeConversation("Current chat");
    await beginArchiveConversationViaContextMenu("Current chat");
    await selectHomeConversation("Other chat");
    await fireEvent.click(screen.getByRole("button", { name: "Cancel archiving conversation..." }));
    await tick();

    expect(screen.getByRole("tab", { name: "Other chat" })).toHaveAttribute(
      "aria-selected",
      "true",
    );
    expect(screen.queryByRole("tab", { name: "Current chat" })).toBeNull();
    expect(repositories.acpConversationRepo.archiveSession).not.toHaveBeenCalled();
  });

  it("returns to the conversation when archiving it fails", async () => {
    const currentSession = conversationSummary(
      "s-current",
      "/tmp/project-a",
      "Conversation with archive error",
    );
    const repositories = new TestRepositories({
      projects: [project("/tmp/project-a")],
      conversations: [currentSession],
    });
    repositories.acpConversationRepo.archiveSession.mockRejectedValueOnce(
      new Error("archive failed"),
    );

    await renderDesktopPanel({
      repositories,
      initialState: state({ assistantHost: "desktop", defaultCwd: "/tmp/project-a" }),
    });

    await selectHomeConversation("Conversation with archive error");

    await archiveConversationViaContextMenu("Conversation with archive error");

    await waitFor(() => {
      expect(screen.getByRole("tab", { name: "Conversation with archive error" })).toHaveAttribute(
        "aria-selected",
        "true",
      );
    });
  });

  it("leaves the draft available from Home when archiving the only saved conversation", async () => {
    const currentSession = conversationSummary(
      "s-current",
      "/tmp/project-a",
      "Current conversation",
    );
    const repositories = new TestRepositories({
      projects: [project("/tmp/project-a")],
      conversations: [currentSession],
    });

    await renderDesktopPanel({
      repositories,
      initialState: state({ assistantHost: "desktop", defaultCwd: "/tmp/project-a" }),
    });

    await selectHomeConversation("Current conversation");
    repositories.acpRepo.createSession.mockClear();

    await archiveConversationViaContextMenu("Current conversation");

    expect(repositories.acpConversationRepo.archiveSession).toHaveBeenCalledWith(
      "/tmp/project-a",
      "s-current",
      "poolside",
      "s-current",
    );
    expect(screen.getByRole("tab", { name: "Workspace home" })).toHaveAttribute(
      "aria-selected",
      "true",
    );
    expect(repositories.acpRepo.createSession).not.toHaveBeenCalled();
    expect(repositories.acpRepo.loadSessionRecord).toHaveBeenCalledTimes(1);
  });

  it("selects the main checkout above the active worktree during deletion", async () => {
    const currentSession = conversationSummary(
      "s-current",
      "/tmp/project-a/worktree",
      "Current conversation",
    );
    const repositories = new TestRepositories({
      projects: [
        project("/tmp/project-a"),
        project("/tmp/project-a/worktree", {
          isWorktree: true,
          parentPath: "/tmp/project-a",
        }),
      ],
      conversations: [currentSession],
    });

    await renderDesktopPanel({
      repositories,
      initialState: state({ assistantHost: "desktop", defaultCwd: "/tmp/project-a" }),
    });

    await openHome("worktree");
    await selectHomeConversation("Current conversation");
    repositories.setSessionPrompting("s-current", true);

    vi.useFakeTimers();
    try {
      await fireEvent.click(screen.getByRole("button", { name: "Delete workspace worktree" }));
      expect(screen.getByText("Deleting workspace...")).toBeInTheDocument();
      expect(
        screen.getByRole("button", { name: "Main checkout", current: true }),
      ).toBeInTheDocument();
      expect(repositories.acpRepo.cancel).not.toHaveBeenCalled();
      expect(repositories.acpWorktreeRepo.removeWorktree).not.toHaveBeenCalled();

      await vi.advanceTimersByTimeAsync(3000);
    } finally {
      vi.useRealTimers();
    }

    expect(repositories.acpRepo.cancel).toHaveBeenCalledTimes(1);
    expect(repositories.acpWorktreeRepo.removeWorktree).toHaveBeenCalledWith(
      "/tmp/project-a/worktree",
    );
    expect(vi.mocked(repositories.acpRepo.cancel).mock.invocationCallOrder[0]).toBeLessThan(
      vi.mocked(repositories.acpWorktreeRepo.removeWorktree).mock.invocationCallOrder[0],
    );
    expect(
      screen.getByRole("button", { name: "Main checkout", current: true }),
    ).toBeInTheDocument();
    expect(repositories.acpConversationRepo.createPendingConversation).not.toHaveBeenCalled();
    expect(repositories.acpRepo.loadSessionRecord).toHaveBeenCalledTimes(1);
  });

  it("returns to the worktree conversation when deletion is cancelled", async () => {
    const currentSession = conversationSummary(
      "s-current",
      "/tmp/project-a/worktree",
      "Worktree conversation to restore",
    );
    const repositories = new TestRepositories({
      projects: [
        project("/tmp/other"),
        project("/tmp/project-a"),
        project("/tmp/project-a/previous", {
          isWorktree: true,
          parentPath: "/tmp/project-a",
          displayOrder: 1,
        }),
        project("/tmp/project-a/worktree", {
          displayOrder: 2,
          isWorktree: true,
          parentPath: "/tmp/project-a",
        }),
      ],
      conversations: [
        currentSession,
        conversationSummary("s-previous", "/tmp/project-a/previous", "Previous conversation"),
      ],
    });

    await renderDesktopPanel({
      repositories,
      initialState: state({ assistantHost: "desktop", defaultCwd: "/tmp/other" }),
    });

    await openHome("worktree");
    await selectHomeConversation("Worktree conversation to restore");

    vi.useFakeTimers();
    try {
      await fireEvent.click(screen.getByRole("button", { name: "Delete workspace worktree" }));
      expect(screen.getByRole("button", { name: "previous", current: true })).toBeInTheDocument();
      await fireEvent.click(screen.getByRole("button", { name: "Cancel deleting workspace..." }));
      await tick();
      await vi.advanceTimersByTimeAsync(3000);
    } finally {
      vi.useRealTimers();
    }

    expect(screen.getByRole("tab", { name: "Worktree conversation to restore" })).toHaveAttribute(
      "aria-selected",
      "true",
    );
    expect(repositories.acpWorktreeRepo.removeWorktree).not.toHaveBeenCalled();
  });

  it("returns to the worktree conversation when deletion fails", async () => {
    const currentSession = conversationSummary(
      "s-current",
      "/tmp/project-a/worktree",
      "Worktree conversation with delete error",
    );
    const repositories = new TestRepositories({
      projects: [
        project("/tmp/project-a"),
        project("/tmp/project-a/worktree", {
          isWorktree: true,
          parentPath: "/tmp/project-a",
        }),
      ],
      conversations: [currentSession],
    });
    repositories.acpWorktreeRepo.removeWorktree.mockRejectedValueOnce(new Error("delete failed"));

    await renderDesktopPanel({
      repositories,
      initialState: state({ assistantHost: "desktop", defaultCwd: "/tmp/project-a" }),
    });

    await openHome("worktree");
    await selectHomeConversation("Worktree conversation with delete error");

    vi.useFakeTimers();
    try {
      await fireEvent.click(screen.getByRole("button", { name: "Delete workspace worktree" }));
      await vi.advanceTimersByTimeAsync(3000);
    } finally {
      vi.useRealTimers();
    }

    await waitFor(() => {
      expect(
        screen.getByRole("tab", { name: "Worktree conversation with delete error" }),
      ).toHaveAttribute("aria-selected", "true");
    });
  });

  it("keeps a newly selected conversation active while worktree deletion finishes", async () => {
    const deletingSession = conversationSummary(
      "s-deleting",
      "/tmp/project-a/worktree",
      "Deleting conversation",
    );
    const keptSession = conversationSummary("s-kept", "/tmp/project-a", "Conversation to keep");
    const repositories = new TestRepositories({
      projects: [
        project("/tmp/project-a"),
        project("/tmp/project-a/worktree", {
          isWorktree: true,
          parentPath: "/tmp/project-a",
        }),
      ],
      conversations: [deletingSession, keptSession],
    });
    let finishRemoval!: () => void;
    repositories.acpWorktreeRepo.removeWorktree.mockImplementation(
      () =>
        new Promise<void>((resolve) => {
          finishRemoval = resolve;
        }),
    );

    await renderDesktopPanel({
      repositories,
      initialState: state({ assistantHost: "desktop", defaultCwd: "/tmp/project-a" }),
    });

    await fireEvent.click(await screen.findByRole("button", { name: "worktree" }));
    await waitFor(() => expect(activePromptKey()).toHaveTextContent("s-deleting"));

    vi.useFakeTimers();
    try {
      await fireEvent.click(screen.getByRole("button", { name: "Delete workspace worktree" }));
      await vi.advanceTimersByTimeAsync(3000);
    } finally {
      vi.useRealTimers();
    }
    await waitFor(() =>
      expect(repositories.acpWorktreeRepo.removeWorktree).toHaveBeenCalledWith(
        "/tmp/project-a/worktree",
      ),
    );

    await selectHomeConversation("Conversation to keep");
    await waitFor(() => expect(activePromptKey()).toHaveTextContent("s-kept"));

    const refreshCountBeforeFinish = repositories.acpProjectRepo.refresh.mock.calls.length;
    finishRemoval();
    await waitFor(() =>
      expect(repositories.acpProjectRepo.refresh).toHaveBeenCalledTimes(
        refreshCountBeforeFinish + 1,
      ),
    );
    await tick();

    expect(activePromptKey()).toHaveTextContent("s-kept");
  });

  it("opens desktop settings inside the sidebar and switches settings sections", async () => {
    const repositories = new TestRepositories({
      projects: [project("/tmp/project-a"), project("/tmp/project-b")],
      conversations: [conversationSummary("s-current", "/tmp/project-a", "Current conversation")],
    });

    await renderDesktopPanel({
      repositories,
      initialState: state({ assistantHost: "desktop", defaultCwd: "/tmp/project-a" }),
    });

    expect(screen.queryByRole("button", { name: "Open user menu" })).toBeNull();
    expect(await screen.findByRole("button", { name: "Settings" })).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Configure Agents" })).toBeNull();

    await fireEvent.click(screen.getByRole("button", { name: "Settings" }));

    expect(await screen.findByRole("button", { name: "Back" })).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Hide sidebar" })).toBeDisabled();
    expect(screen.getByRole("button", { name: "Hide sidebar" })).toHaveAttribute(
      "title",
      "Cannot hide sidebar while showing settings",
    );
    const settingsNav = screen.getByRole("navigation", { name: "Settings sections" });
    expect(settingsNav).toHaveAttribute("data-tauri-drag-region", "deep");
    const settingsLabels = within(settingsNav)
      .getAllByRole("button")
      .map((button) => button.textContent?.trim());
    const remoteAccessIndex = settingsLabels.findIndex((label) =>
      label?.startsWith("Remote Access"),
    );
    expect(settingsLabels.indexOf("Archived Chats")).toBe(remoteAccessIndex - 1);
    expectSettingsHeader("General");
    expect(
      screen.getByText(
        "How much detail to show while the agent works. Finished replies always collapse, chat mode is always compact",
      ),
    ).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Return to conversation" })).toBeNull();

    await fireEvent.click(screen.getByRole("button", { name: "Projects" }));
    expectSettingsHeader("Projects");
    // Add-project now lives only in the sidebar, not the settings index.
    expect(screen.queryByRole("button", { name: "Add Project" })).toBeNull();
    await fireEvent.click(screen.getByRole("button", { name: "Show settings for project-a" }));
    expectSettingsHeader("Projects");
    const projectGuidelines = screen.getByRole("textbox", {
      name: "Project Guidelines for Agent",
    });
    expect(projectGuidelines).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Save" })).toBeNull();
    await waitFor(() => expect(projectGuidelines).toBeEnabled());
    const projectNameInput = screen.getByRole("textbox", { name: "Project name" });
    await fireEvent.input(projectNameInput, { target: { value: "Project Alpha" } });
    await waitFor(() =>
      expect(repositories.acpProjectRepo.renameProject).toHaveBeenCalledWith(
        "/tmp/project-a",
        "Project Alpha",
      ),
    );
    await fireEvent.input(projectGuidelines, { target: { value: "Use pnpm" } });
    await waitFor(() =>
      expect(repositories.acpProjectRepo.setProjectSettings).toHaveBeenCalledWith({
        path: "/tmp/project-a",
        setupScript: "",
        teardownScript: "",
        userPrompt: "Use pnpm",
      }),
    );
    await fireEvent.click(screen.getByRole("button", { name: "Show settings for project-b" }));
    expect(screen.getAllByRole("textbox", { name: "Project Guidelines for Agent" })).toHaveLength(
      2,
    );
    await fireEvent.click(screen.getByRole("button", { name: "Hide settings for Project Alpha" }));
    expectSettingsHeader("Projects");
    expect(
      await screen.findByRole("button", { name: "Show settings for Project Alpha" }),
    ).toHaveAttribute("aria-expanded", "false");
    expect(screen.getByRole("button", { name: "Hide settings for project-b" })).toHaveAttribute(
      "aria-expanded",
      "true",
    );
    await fireEvent.click(screen.getByRole("button", { name: "Show settings for Project Alpha" }));
    expect(
      await screen.findByRole("button", { name: "Hide settings for Project Alpha" }),
    ).toHaveAttribute("aria-expanded", "true");
    expect(screen.getAllByRole("textbox", { name: "Project Guidelines for Agent" })).toHaveLength(
      2,
    );

    await fireEvent.click(screen.getByRole("button", { name: "Keyboard Shortcuts" }));
    expectSettingsHeader("Keyboard Shortcuts");

    await fireEvent.click(screen.getByRole("button", { name: "Agents" }));
    expectSettingsHeader("Agents");

    await fireEvent.click(screen.getByRole("button", { name: "Back" }));

    expect(await screen.findByRole("button", { name: "Settings" })).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Back" })).toBeNull();
    expect(screen.getByText("1 conversation")).toBeInTheDocument();
  }, 30_000);

  it("uses the settings sidebar back button for desktop project settings", async () => {
    const repositories = new TestRepositories({
      projects: [project("/tmp/project-a")],
      conversations: [conversationSummary("s-current", "/tmp/project-a", "Current conversation")],
    });

    await renderDesktopPanel({
      repositories,
      initialState: state({ assistantHost: "desktop", defaultCwd: "/tmp/project-a" }),
    });

    await selectFromNativeClickMenu(
      await screen.findByRole("button", { name: "More actions for project-a" }),
      "Project Settings...",
      (items) => {
        expect(systemMenuAction(items, "New Conversation")?.accelerator).toBe("Cmd+N");
        expect(systemMenuAction(items, "New Workspace")?.accelerator).toBe("Cmd+Shift+W");
        expect(systemMenuAction(items, "Open Project")?.accelerator).toBe("Cmd+Shift+I");
      },
    );

    expect(await screen.findByRole("heading", { name: "Settings" })).toBeInTheDocument();
    expectSettingsHeader("Projects");
    expect(screen.getAllByRole("button", { name: "Back" })).toHaveLength(1);
    expect(
      screen.getByRole("textbox", { name: "Project Guidelines for Agent" }),
    ).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Hide sidebar" })).toBeDisabled();
    expect(screen.getByRole("button", { name: "Hide sidebar" })).toHaveAttribute(
      "title",
      "Cannot hide sidebar while showing settings",
    );
    expect(screen.queryByRole("button", { name: "Return to conversation" })).toBeNull();

    await fireEvent.click(screen.getByRole("button", { name: "Back" }));

    expect(await screen.findByRole("button", { name: "Settings" })).toBeInTheDocument();
    expect(screen.queryByRole("heading", { name: "Settings" })).toBeNull();
  });

  it("keeps project settings collapsible when opened from the project menu", async () => {
    const repositories = new TestRepositories({
      projects: [project("/tmp/project-a"), project("/tmp/project-b")],
      conversations: [conversationSummary("s-current", "/tmp/project-a", "Current conversation")],
    });

    await renderDesktopPanel({
      repositories,
      initialState: state({ assistantHost: "desktop", defaultCwd: "/tmp/project-a" }),
    });

    await selectFromNativeClickMenu(
      await screen.findByRole("button", { name: "More actions for project-a" }),
      "Project Settings...",
    );

    const expandedToggle = await screen.findByRole("button", {
      name: "Hide settings for project-a",
    });
    expect(expandedToggle).toHaveAttribute("aria-expanded", "true");

    await fireEvent.click(expandedToggle);

    const collapsedToggle = await screen.findByRole("button", {
      name: "Show settings for project-a",
    });
    expect(collapsedToggle).toHaveAttribute("aria-expanded", "false");

    await fireEvent.click(collapsedToggle);
    const reexpandedToggle = await screen.findByRole("button", {
      name: "Hide settings for project-a",
    });
    expect(reexpandedToggle).toHaveAttribute("aria-expanded", "true");
  });

  it("adds projects from the desktop sidebar", async () => {
    hostMessageSender.mockImplementation((method: string) => {
      if (method === "selectProjectFolder") {
        return Promise.resolve({ path: "/tmp/project-b", name: "project-b" });
      }
      return Promise.resolve(undefined);
    });
    const repositories = new TestRepositories({
      projects: [project("/tmp/project-a")],
      conversations: [conversationSummary("s-current", "/tmp/project-a", "Current conversation")],
    });

    await renderDesktopPanel({
      repositories,
      initialState: state({ assistantHost: "desktop", defaultCwd: "/tmp/project-a" }),
    });

    await fireEvent.click(await screen.findByRole("button", { name: "Add project" }));

    await waitFor(() =>
      expect(repositories.acpProjectRepo.upsertProject).toHaveBeenCalledWith({
        path: "/tmp/project-b",
        name: "project-b",
      }),
    );
    expect(repositories.acpConversationRepo.refresh).toHaveBeenCalled();
    expect(
      await screen.findByRole("button", { name: "More actions for project-b" }),
    ).toBeInTheDocument();
    // Adding a project drops the user into a ready-to-type draft conversation.
    await waitFor(() =>
      expect(repositories.acpRepo.createSession).toHaveBeenCalledWith(
        "/tmp/project-b",
        "poolside",
        null,
      ),
    );
  });

  it("deletes projects from desktop project settings after confirmation", async () => {
    const repositories = new TestRepositories({
      projects: [project("/tmp/project-a")],
      conversations: [conversationSummary("s-current", "/tmp/project-a", "Current conversation")],
    });

    await renderDesktopPanel({
      repositories,
      initialState: state({ assistantHost: "desktop", defaultCwd: "/tmp/project-a" }),
    });

    await fireEvent.click(await screen.findByRole("button", { name: "Settings" }));
    await fireEvent.click(screen.getByRole("button", { name: "Projects" }));
    await fireEvent.click(screen.getByRole("button", { name: "Show settings for project-a" }));

    await fireEvent.click(screen.getByRole("button", { name: "Delete Project" }));
    let dialog = within(screen.getByRole("dialog", { name: "Delete project?" }));
    await fireEvent.click(dialog.getByRole("button", { name: "Cancel" }));
    expect(repositories.acpProjectRepo.removeProject).not.toHaveBeenCalled();
    // The confirmation fades out before it leaves the DOM.
    await waitFor(() =>
      expect(screen.queryByRole("dialog", { name: "Delete project?" })).toBeNull(),
    );

    await fireEvent.click(screen.getByRole("button", { name: "Delete Project" }));
    dialog = within(screen.getByRole("dialog", { name: "Delete project?" }));
    await fireEvent.click(dialog.getByRole("button", { name: "Delete Project" }));

    await waitFor(() =>
      expect(repositories.acpProjectRepo.removeProject).toHaveBeenCalledWith("/tmp/project-a"),
    );
    expect(repositories.acpWorktreeRepo.closeProject).toHaveBeenCalledWith("/tmp/project-a");
    expect(repositories.acpConversationRepo.refresh).toHaveBeenCalled();
  });

  it("shows the workspace GitHub status on the pinned Home tab and clears it on workspace change", async () => {
    const path = "/tmp/project-a";
    const jsonrpcCall = vi.fn().mockImplementation(async (method) => {
      if (method === "camber/github/worktreeStatuses") {
        return {
          configured: true,
          statuses: [
            {
              path,
              branch: "team/topic",
              isRepo: true,
              supported: true,
              status: { state: "open", number: 42, checks: { status: "pending" } },
            },
          ],
        };
      }
      return {};
    });
    initializeHelperApi({ jsonrpcCall, jsonrpcNotify: vi.fn() });
    await renderDesktopPanel({
      repositories: new TestRepositories({ projects: [project(path), project("/tmp/project-b")] }),
      initialState: state({ assistantHost: "desktop", defaultCwd: path }),
    });
    const home = () => within(screen.getByRole("tab", { name: "Workspace home" }));
    const summary = "PR #42 open · checks running";
    const row = await screen.findByRole("button", { name: "team/topic" });
    expect(within(row).getByLabelText(summary)).toBeInTheDocument();
    expect(await home().findByLabelText(summary)).toBeInTheDocument();
    await fireEvent.click(screen.getByRole("button", { name: "Main checkout" }));
    await waitFor(() => expect(home().queryByLabelText(summary)).toBeNull());
  });

  it("offers the sidebar branch menu on Home and renames the branch in the heading", async () => {
    const path = "/tmp/project-a";
    let branch = "team/old";
    const jsonrpcCall = vi.fn(async (method, params) => {
      if (method === "camber/github/worktreeStatuses") {
        return { configured: false, statuses: [{ path, branch, isRepo: true, supported: false }] };
      }
      if (method === "camber/git/branches") return { branches: [{ name: "main" }] };
      if (method === "camber/git/renameBranch") branch = params.newBranch;
      return {};
    });
    initializeHelperApi({ jsonrpcCall, jsonrpcNotify: vi.fn() });
    await renderDesktopPanel({
      repositories: new TestRepositories({ projects: [project(path)] }),
      initialState: state({ assistantHost: "desktop", defaultCwd: path }),
    });
    const row = await screen.findByRole("button", { name: branch });
    await openHome();
    const home = within(screen.getByRole("region", { name: "Workspace home" }));
    const heading = await home.findByRole("heading", { name: branch });
    let sidebarItems: SystemMenuItem[] = [];
    await selectFromNativeContextMenu(row, "Copy Branch Name", (items) => (sidebarItems = items));
    await selectFromNativeContextMenu(heading, "Rename Branch", (items) =>
      expect(items).toEqual(sidebarItems),
    );
    const input = await home.findByRole("textbox", { name: "Rename branch" });
    expect(input).toHaveValue(branch);
    await fireEvent.input(input, { target: { value: "team/new" } });
    await fireEvent.keyDown(input, { key: "Enter" });
    expect(jsonrpcCall).toHaveBeenCalledWith("camber/git/renameBranch", {
      path,
      branch: "team/old",
      newBranch: "team/new",
    });
    expect(await home.findByRole("heading", { name: "team/new" })).toBeVisible();
    expect(await screen.findByRole("button", { name: "team/new" })).toBeVisible();
  });

  it("switches local branches and creates a generated branch in the same workspace", async () => {
    const path = "/tmp/project-a";
    let branch = "main";
    let finishSwitch!: () => void;
    const jsonrpcCall = vi.fn().mockImplementation(async (method, params) => {
      if (method === "camber/github/worktreeStatuses") {
        return {
          configured: false,
          statuses: [{ path, branch, isRepo: true, supported: false, status: { state: "none" } }],
        };
      }
      if (method === "camber/git/branches")
        return {
          suggestedBranch: "happy-hatch",
          branches: [
            { name: "busy", inUse: true },
            { name: branch === "main" ? "team/topic" : "main", inUse: false },
          ],
        };
      if (method === "camber/acpNav/getWorktreeBranchPrefix") return { prefix: "" };
      if (method === "camber/git/switchBranch") {
        await new Promise<void>((resolve) => {
          finishSwitch = resolve;
        });
        branch = params.branch ?? params.createBranch;
        return { branch };
      }
      return {};
    });
    initializeHelperApi({ jsonrpcCall, jsonrpcNotify: vi.fn() });
    await renderDesktopPanel({
      repositories: new TestRepositories({ projects: [project(path)] }),
      initialState: state({ assistantHost: "desktop", defaultCwd: path }),
    });
    await selectFromNativeContextMenu(
      await screen.findByRole("button", { name: "main" }),
      "team/topic",
      (items) => {
        expect(items).toContainEqual({
          kind: "submenu",
          label: "Switch Branch",
          enabled: true,
          items: [
            expect.objectContaining({
              label: "busy (checked out in another workspace)",
              enabled: false,
            }),
            expect.objectContaining({ label: "team/topic", enabled: true }),
            { kind: "separator" },
            expect.objectContaining({ label: "New Branch…", enabled: true }),
          ],
        });
      },
    );
    expect(await screen.findByRole("button", { name: "team/topic" })).toBeVisible();
    expect(branch).toBe("main");
    finishSwitch();
    await waitFor(() => expect(branch).toBe("team/topic"));
    await selectFromNativeContextMenu(
      await screen.findByRole("button", { name: "team/topic" }),
      "New Branch…",
    );
    expect(await screen.findByRole("button", { name: "happy-hatch" })).toBeVisible();
    expect(jsonrpcCall).toHaveBeenCalledWith("camber/git/switchBranch", {
      path,
      branch: "team/topic",
    });
    expect(jsonrpcCall).toHaveBeenCalledWith("camber/git/switchBranch", {
      path,
      createBranch: "happy-hatch",
    });
    expect(branch).toBe("team/topic");
    finishSwitch();
    await waitFor(() => expect(branch).toBe("happy-hatch"));
  });

  it("edits the checked-out branch inline and refreshes its heading after rename", async () => {
    const path = "/tmp/project-a";
    let branch = "team/old";
    let failRename!: (error: Error) => void;
    const jsonrpcCall = vi.fn().mockImplementation(async (method, params) => {
      if (method === "camber/acpNav/getWorktreeBranchPrefix") return { prefix: "team/" };
      if (method === "camber/github/worktreeStatuses") {
        return {
          configured: false,
          statuses: [{ path, branch, isRepo: true, supported: false, status: { state: "none" } }],
        };
      }
      if (method === "camber/git/renameBranch") {
        if (params.newBranch === "taken")
          return new Promise((_, reject) => {
            failRename = reject;
          });
        branch = params.newBranch;
      }
      return {};
    });
    initializeHelperApi({ jsonrpcCall, jsonrpcNotify: vi.fn() });
    await renderDesktopPanel({
      repositories: new TestRepositories({ projects: [project(path)] }),
      initialState: state({ assistantHost: "desktop", defaultCwd: path }),
    });
    const edit = async () => {
      await selectFromNativeContextMenu(
        await screen.findByRole("button", { name: "team/old" }),
        "Rename Branch",
      );
      return screen.findByRole("textbox", { name: "Rename branch" });
    };
    const cancelled = await edit();
    expect(cancelled).toHaveValue(branch);
    expect(cancelled).toMatchObject({
      selectionStart: "team/".length,
      selectionEnd: branch.length,
    });
    await fireEvent.input(cancelled, { target: { value: "discard" } });
    await fireEvent.keyDown(cancelled, { key: "Escape" });
    expect(jsonrpcCall).not.toHaveBeenCalledWith("camber/git/renameBranch", expect.anything());
    const rejected = await edit();
    await fireEvent.input(rejected, { target: { value: "taken" } });
    await fireEvent.blur(rejected);
    expect(await screen.findByRole("button", { name: "taken" })).toBeVisible();
    failRename(new Error("Branch already exists"));
    const input = await edit();
    await fireEvent.input(input, { target: { value: "team/new" } });
    await fireEvent.blur(input);
    await waitFor(() =>
      expect(jsonrpcCall).toHaveBeenCalledWith("camber/git/renameBranch", {
        path,
        branch: "team/old",
        newBranch: "team/new",
      }),
    );
    expect(await screen.findByRole("button", { name: "team/new" })).toBeVisible();
  });

  it("renames a project inline from the sidebar and confirms delete in a dialog", async () => {
    const repositories = new TestRepositories({
      projects: [project("/tmp/project-a")],
      conversations: [conversationSummary("s-current", "/tmp/project-a", "Current conversation")],
    });

    await renderDesktopPanel({
      repositories,
      initialState: state({ assistantHost: "desktop", defaultCwd: "/tmp/project-a" }),
    });

    await openProjectContextMenu("project-a", "Rename Project");

    // The row swaps to a Finder-style inline input; no dialog or settings view.
    const renameInput = await screen.findByRole("textbox", { name: "Rename project-a" });
    expect(screen.queryByRole("heading", { name: "Settings" })).toBeNull();
    await fireEvent.input(renameInput, { target: { value: "Project Alpha" } });
    await fireEvent.keyDown(renameInput, { key: "Enter" });
    await waitFor(() =>
      expect(repositories.acpProjectRepo.renameProject).toHaveBeenCalledWith(
        "/tmp/project-a",
        "Project Alpha",
      ),
    );
    expect(screen.queryByRole("textbox", { name: /^Rename / })).toBeNull();

    await openProjectContextMenu("Project Alpha", "Delete Project...");

    const dialog = within(screen.getByRole("dialog", { name: "Delete project?" }));
    await fireEvent.click(dialog.getByRole("button", { name: "Delete Project" }));

    await waitFor(() =>
      expect(repositories.acpProjectRepo.removeProject).toHaveBeenCalledWith("/tmp/project-a"),
    );
  });

  it("expands the hidden sidebar when desktop settings are opened from the host event", async () => {
    const repositories = new TestRepositories({
      projects: [project("/tmp/project-a")],
      conversations: [conversationSummary("s-current", "/tmp/project-a", "Current conversation")],
    });

    await renderDesktopPanel({
      repositories,
      initialState: state({ assistantHost: "desktop", defaultCwd: "/tmp/project-a" }),
    });

    await fireEvent.click(await screen.findByRole("button", { name: "Hide sidebar" }));
    expect(await screen.findByRole("button", { name: "Show sidebar" })).toBeInTheDocument();

    window.dispatchEvent(new CustomEvent("camber:desktop-open-settings-panel"));

    expect(await screen.findByRole("button", { name: "Back" })).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Hide sidebar" })).toBeDisabled();
    expect(screen.getByRole("button", { name: "Hide sidebar" })).toHaveAttribute(
      "title",
      "Cannot hide sidebar while showing settings",
    );
    expectSettingsHeader("General");
  });

  it("navigates back and forward between chat and settings", async () => {
    const navigationAvailability = vi.fn();
    const handleNavigationAvailability = (event: Event) => {
      navigationAvailability(
        (event as CustomEvent<{ canGoBack: boolean; canGoForward: boolean }>).detail,
      );
    };
    window.addEventListener("camber:desktop-navigation-availability", handleNavigationAvailability);
    const repositories = new TestRepositories({
      projects: [project("/tmp/project-a")],
      conversations: [conversationSummary("s-current", "/tmp/project-a", "Current conversation")],
    });

    try {
      await renderDesktopPanel({
        repositories,
        initialState: state({ assistantHost: "desktop", defaultCwd: "/tmp/project-a" }),
      });
      await waitFor(() =>
        expect(navigationAvailability).toHaveBeenLastCalledWith({
          canGoBack: false,
          canGoForward: false,
        }),
      );

      await fireEvent.click(await screen.findByRole("button", { name: "Settings" }));
      expect(await screen.findByRole("heading", { name: "Settings" })).toBeInTheDocument();
      await waitFor(() =>
        expect(navigationAvailability).toHaveBeenLastCalledWith({
          canGoBack: true,
          canGoForward: false,
        }),
      );

      window.dispatchEvent(new CustomEvent("camber:desktop-navigate-back"));
      expect(await screen.findByRole("button", { name: "Settings" })).toBeInTheDocument();
      expect(navigationAvailability).toHaveBeenLastCalledWith({
        canGoBack: false,
        canGoForward: true,
      });

      window.dispatchEvent(new CustomEvent("camber:desktop-navigate-forward"));
      expect(await screen.findByRole("heading", { name: "Settings" })).toBeInTheDocument();
      expect(navigationAvailability).toHaveBeenLastCalledWith({
        canGoBack: true,
        canGoForward: false,
      });
    } finally {
      window.removeEventListener(
        "camber:desktop-navigation-availability",
        handleNavigationAvailability,
      );
    }
  });

  it("restores remembered split locations once when navigating back", async () => {
    const navigationAvailability = vi.fn();
    const handleNavigationAvailability = (event: Event) => {
      navigationAvailability(
        (event as CustomEvent<{ canGoBack: boolean; canGoForward: boolean }>).detail,
      );
    };
    window.addEventListener("camber:desktop-navigation-availability", handleNavigationAvailability);
    const repositories = new TestRepositories({
      projects: [project("/tmp/project-a")],
      conversations: [conversationSummary("s-current", "/tmp/project-a", "Current conversation")],
    });

    try {
      await renderDesktopPanel({
        repositories,
        initialState: state({ assistantHost: "desktop", defaultCwd: "/tmp/project-a" }),
      });
      await waitFor(() => expect(navigationAvailability).toHaveBeenCalled());
      navigationAvailability.mockClear();

      window.dispatchEvent(
        new CustomEvent("camber:desktop-new-tab", {
          cancelable: true,
          detail: { kind: "files" },
        }),
      );
      const filesTab = await screen.findByRole("tab", { name: "project-a" });
      await waitFor(() => expect(filesTab).toHaveAttribute("aria-selected", "true"));
      await waitFor(() => expect(navigationAvailability).toHaveBeenCalled());

      await fireEvent.click(screen.getByRole("button", { name: "Settings" }));
      expect(await screen.findByRole("heading", { name: "Settings" })).toBeInTheDocument();
      await waitFor(() =>
        expect(navigationAvailability).toHaveBeenLastCalledWith({
          canGoBack: true,
          canGoForward: false,
        }),
      );

      window.dispatchEvent(new CustomEvent("camber:desktop-navigate-back"));
      const restoredFilesTab = await screen.findByRole("tab", { name: "project-a" });
      expect(restoredFilesTab).toHaveAttribute("aria-selected", "true");

      navigationAvailability.mockClear();
      const chatTab = screen.getByRole("tab", { name: "New conversation" });
      await fireEvent.click(chatTab);
      await waitFor(() => expect(chatTab).toHaveAttribute("aria-selected", "true"));
      await waitFor(() => expect(navigationAvailability).toHaveBeenCalled());

      window.dispatchEvent(new CustomEvent("camber:desktop-navigate-back"));
      await waitFor(() =>
        expect(screen.getByRole("tab", { name: "project-a" })).toHaveAttribute(
          "aria-selected",
          "true",
        ),
      );
    } finally {
      window.removeEventListener(
        "camber:desktop-navigation-availability",
        handleNavigationAvailability,
      );
    }
  });
});

/**
 * Simulate system-menu selection by intercepting its RPC and returning the
 * action id whose label matches `itemLabel`.
 *
 * The previous `hostMessageSender` implementation is restored afterward so
 * per-test customizations are not permanently clobbered.
 */
type SystemMenuAction = {
  kind: "action";
  id: string;
  label: string;
  enabled?: boolean;
  accelerator?: string;
};

type SystemMenuItem =
  | SystemMenuAction
  | { kind: "separator" }
  | { kind: "submenu"; label: string; enabled: boolean; items: SystemMenuItem[] };

async function selectFromSystemMenu(
  openMenu: () => void | Promise<unknown>,
  itemLabel: string,
  inspectItems?: (items: SystemMenuItem[]) => void,
) {
  const previousImpl = hostMessageSender.getMockImplementation();

  // Wait for the RPC call itself rather than counting microtask ticks.
  // Selection errors are captured and rethrown after the wait — thrown inside
  // the mock they would be swallowed by the menu transport's failure fallback.
  let selectionError: Error | undefined;
  let intercepted!: () => void;
  const interceptedPromise = new Promise<void>((resolve) => {
    intercepted = resolve;
  });

  hostMessageSender.mockImplementation((method: string, args: unknown[]) => {
    if (method === "showDesktopSystemContextMenu") {
      const request = (args as [{ items: SystemMenuItem[] }])[0];
      let selectedId: string | null = null;
      try {
        inspectItems?.(request.items);
      } catch (error) {
        selectionError = error instanceof Error ? error : new Error(String(error));
      }
      const item = systemMenuAction(request.items, itemLabel);
      if (!item) {
        selectionError = new Error(
          `Native context menu: no action item with label "${itemLabel}" found. Available: ${request.items
            .filter((i) => i.kind === "action")
            .map((i) => `"${i.label}"`)
            .join(", ")}`,
        );
      } else if (item.enabled === false) {
        selectionError = new Error(`Native context menu: item "${itemLabel}" is disabled`);
      } else {
        selectedId = item.id;
      }
      intercepted();
      return Promise.resolve(selectedId);
    }
    return previousImpl ? previousImpl(method, args) : Promise.resolve(undefined);
  });

  try {
    await openMenu();
    await interceptedPromise;

    // Let the selection round-trip complete and invoke the action callback.
    await Promise.resolve();
    await Promise.resolve();
    await Promise.resolve();

    if (selectionError) throw selectionError;
  } finally {
    hostMessageSender.mockImplementation(previousImpl ?? (() => Promise.resolve(undefined)));
  }
}

async function selectFromNativeContextMenu(
  target: HTMLElement,
  itemLabel: string,
  inspectItems?: (items: SystemMenuItem[]) => void,
) {
  await selectFromSystemMenu(() => fireEvent.contextMenu(target), itemLabel, inspectItems);
}

async function selectFromNativeClickMenu(
  target: HTMLElement,
  itemLabel: string,
  inspectItems?: (items: SystemMenuItem[]) => void,
) {
  await selectFromSystemMenu(() => fireEvent.click(target), itemLabel, inspectItems);
}

function systemMenuAction(items: SystemMenuItem[], label: string): SystemMenuAction | undefined {
  for (const item of items) {
    if (item.kind === "action" && item.label === label) return item;
    if (item.kind === "submenu" && item.enabled) {
      const child = systemMenuAction(item.items, label);
      if (child) return child;
    }
  }
  return undefined;
}

function expectNativeMenuSection(items: SystemMenuItem[], labels: string[]) {
  const indices = labels.map((label) =>
    items.findIndex((item) => item.kind === "action" && item.label === label),
  );
  expect(indices.every((index) => index >= 0)).toBe(true);
  expect(indices).toEqual(indices.map((_, offset) => indices[0]! + offset));
  expect(items[indices[0]! - 1]?.kind).toBe("separator");
  expect(items[indices.at(-1)! + 1]?.kind).toBe("separator");
}

async function openProjectContextMenu(projectName: string, itemLabel: string) {
  const projectGroup = await screen.findByRole("group", { name: projectName });
  const projectToggle = within(projectGroup).getByRole("button", {
    name: new RegExp(`(?:Collapse|Expand) ${escapeRegExp(projectName)}`),
  });
  await selectFromNativeContextMenu(projectToggle, itemLabel);
}

async function deleteConversationViaContextMenu(title: string) {
  await openHome();
  const row = screen.getByRole("button", { name: new RegExp(`^${escapeRegExp(title)} - `) });
  await selectFromNativeContextMenu(row, "Delete Conversation...");
  await fireEvent.click(await screen.findByRole("button", { name: "Delete Conversation" }));
  await waitFor(() =>
    expect(screen.queryByRole("dialog", { name: "Delete Conversation?" })).toBeNull(),
  );
}

async function archiveConversationViaContextMenu(title: string) {
  // Fake timers must be installed before the Archive action fires so that the
  // countdown setInterval is created under fake-timer control.
  vi.useFakeTimers();
  try {
    await beginArchiveConversationViaContextMenu(title);
    await vi.advanceTimersByTimeAsync(3000);
  } finally {
    vi.useRealTimers();
  }
}

async function openHome(workspace?: string | RegExp) {
  if (workspace) await fireEvent.click(await screen.findByRole("button", { name: workspace }));
  await fireEvent.click(screen.getByRole("tab", { name: "Workspace home" }));
}

async function selectHomeConversation(title: string) {
  await openHome();
  const home = within(screen.getByRole("region", { name: "Workspace home" }));
  await fireEvent.click(await home.findByText(title));
}

async function beginArchiveConversationViaContextMenu(title: string) {
  if (screen.queryByRole("tab", { name: "Workspace home" })) await openHome();
  const button = screen.getByRole("button", {
    name: new RegExp(`^${escapeRegExp(title)} - `),
  });
  await selectFromNativeContextMenu(button, "Archive Conversation");
  expect(screen.getByText("Archiving conversation...")).toBeInTheDocument();
}

function escapeRegExp(value: string) {
  return value.replace(/[.*+?^${}()|[\]\\]/g, "\\$&");
}

function expectSettingsHeader(...crumbs: string[]) {
  const heading = screen.getByRole("heading", { name: "Settings" });
  expect(heading).toBeInTheDocument();
  const header = settingsHeader();
  for (const crumb of crumbs) {
    expect(header.getByText(crumb)).toBeInTheDocument();
  }
}

function settingsHeader() {
  return within(screen.getByRole("heading", { name: "Settings" }).parentElement as HTMLElement);
}

function mockVerticalRects(items: HTMLElement[]) {
  items.forEach((item, index) => {
    const top = index * 30;
    item.getBoundingClientRect = () =>
      ({
        top,
        bottom: top + 30,
        height: 30,
        left: 0,
        right: 200,
        width: 200,
        x: 0,
        y: top,
        toJSON: () => ({}),
      }) as DOMRect;
  });
}

function reorderMotionContent(item: HTMLElement): HTMLElement {
  const content = Array.from(item.children).find((child) =>
    child.hasAttribute("data-reorderable-motion-content"),
  );
  if (!(content instanceof HTMLElement)) {
    throw new Error("Expected a direct reorder motion content wrapper");
  }
  return content;
}

function dispatchPointer(target: EventTarget, type: string, init: MouseEventInit) {
  target.dispatchEvent(
    new MouseEvent(type, {
      bubbles: true,
      cancelable: true,
      button: 0,
      ...init,
    }),
  );
}

async function renderDesktopPanel({
  repositories,
  initialState,
  onShellInteractive,
  onInitialScreenSettled,
  desktopFileViewerPanel,
  remoteHosts,
  connectHost,
  takeInitialWorkspaceTarget,
}: {
  repositories: TestRepositories;
  initialState: ReturnType<typeof state>;
  onShellInteractive?: () => void;
  onInitialScreenSettled?: () => void;
  desktopFileViewerPanel?: Component<DesktopFileViewerPanelProps>;
  remoteHosts?: RemoteHostsApi;
  connectHost?: import("./runtime/hostConnection").ConnectHost;
  takeInitialWorkspaceTarget?: () => Promise<DesktopWorkspaceTarget | null>;
}) {
  const { default: DesktopPanel } = await import("./DesktopPanel.svelte");
  return render(DesktopPanel, {
    props: {
      initialState,
      onShellInteractive,
      onInitialScreenSettled,
      desktopFileViewerPanel,
      remoteHosts,
      connectHost,
      takeInitialWorkspaceTarget,
      repositories: () => repositories.provide(),
      skipCoreEffects: true,
      rpcHostRequestHandler: hostMessageSender,
      rpcWebViewResponseHandler: vi.fn(),
    },
  });
}

function testConnection(repositories: TestRepositories, dispose = vi.fn()) {
  return {
    homeDirectory: "/remote",
    webviewRpcListener: new EventTarget(),
    composite: { retain: () => () => {} },
    dispose,
    rpcHostRequestHandler: hostMessageSender,
    rpcWebViewResponseHandler: vi.fn(),
    repositories: () => repositories.provide(),
    skipCoreEffects: true,
  };
}

class TestRepositories {
  acpRegistry!: ReturnType<typeof setACPAgentRegistryContext>;
  assistantTerminals!: ReturnType<typeof setAssistantTerminalContext>;
  readonly acpProjectRepo: any;
  readonly acpConversationRepo: any;
  readonly acpLocalHistoryRepo: any;
  readonly acpWorktreeRepo: any;
  acpContextRepo!: ReturnType<typeof setContextRepoContext>;
  notificationRepo!: ReturnType<typeof setNotificationContext>;
  acpConversationStatusRepo!: ReturnType<typeof setACPConversationStatusContext>;
  elicitation!: ReturnType<typeof setElicitationContext>;
  setupScriptOutputs!: ReturnType<typeof setACPSetupScriptOutputContext>;
  readonly acpRepo: any;
  readonly acpConnectionPool = {};
  readonly acpAgentServers: any;
  readonly acpAgentUpdates: any;
  readonly githubBranches: Record<string, string>;
  readonly githubNonRepos: string[];

  #sessions = new SvelteMap<string, any>();

  constructor({
    projects = [],
    conversations = [],
    localHistory = [],
    restoreConversation,
    githubBranches = {},
    githubNonRepos = [],
  }: {
    projects?: ACPNavProject[];
    conversations?: ACPConversationSummary[];
    localHistory?: ACPConversationSummary[];
    restoreConversation?: ReturnType<typeof vi.fn>;
    githubBranches?: Record<string, string>;
    githubNonRepos?: string[];
  } = {}) {
    this.acpRepo = makeSessionRepo(this.#sessions);
    this.acpProjectRepo = makeProjectRepo(projects);
    this.acpConversationRepo = makeConversationRepo(conversations, {
      restoreConversation,
    });
    this.acpLocalHistoryRepo = makeLocalHistoryRepo(localHistory);
    this.githubBranches = githubBranches;
    this.githubNonRepos = githubNonRepos;
    this.acpWorktreeRepo = {
      closeProject: vi.fn().mockResolvedValue(undefined),
      removeWorktree: vi.fn().mockResolvedValue(undefined),
      prepareWorktree: vi.fn().mockResolvedValue(null),
      createWorktree: vi.fn().mockResolvedValue(null),
      discardPreparedWorktree: vi.fn().mockResolvedValue(undefined),
    };
    this.acpAgentServers = {
      state: { status: "success" },
      refresh: vi.fn().mockResolvedValue(undefined),
      setDefaultAgentServer: vi.fn().mockResolvedValue(undefined),
    };
    this.acpAgentUpdates = {
      nativeOffers: [],
      nativeFor: vi.fn(),
      checkNativeProviders: vi.fn(),
      updates: [],
      busyAgentServer: null,
      stage: null,
      error: null,
      refresh: vi.fn().mockResolvedValue([]),
      updateFor: vi.fn(() => undefined),
      hasUpdate: vi.fn(() => false),
      progressFor: vi.fn(() => null),
      busyLabel: vi.fn(() => ""),
      update: vi.fn().mockResolvedValue(undefined),
    };
  }

  provide(): Repositories {
    _setACPContextForTests(this.acpRepo);
    this.acpRegistry = setACPAgentRegistryContext();
    this.assistantTerminals = setAssistantTerminalContext();
    this.setupScriptOutputs = setACPSetupScriptOutputContext();
    _setACPProjectContextForTests(this.acpProjectRepo);
    const github = setACPGithubContext();
    vi.spyOn(github, "branchFor").mockImplementation((path) => this.githubBranches[path] ?? "");
    vi.spyOn(github, "isRepoFor").mockImplementation((path) =>
      this.githubNonRepos.includes(path) ? false : undefined,
    );
    _setACPConversationContextForTests(this.acpConversationRepo);
    _setACPLocalHistoryContextForTests(this.acpLocalHistoryRepo);
    this.acpContextRepo = setContextRepoContext();
    _setACPWorktreeContextForTests(this.acpWorktreeRepo);
    _setACPAgentServersContextForTests(this.acpAgentServers);
    _setACPAgentUpdateContextForTests(this.acpAgentUpdates);
    setThemeContext();
    setACPHostStateStore(appState);
    setACPHostActions({ trackClick: vi.fn() });
    setACPConnectionPoolContext(this.acpConnectionPool as never);
    setACPMCPSettingsContext({} as never);
    this.notificationRepo = setNotificationContext(
      () => {},
      (agentServer: string) => agentServer,
      () => false,
      () => true,
    );
    this.acpConversationStatusRepo = setACPConversationStatusContext(
      this.notificationRepo.publicAPI(),
    );
    this.elicitation = setElicitationContext();
    return this as unknown as Repositories;
  }

  initialize() {}

  setSessionPrompting(conversationId: string, isPrompting: boolean): void {
    const session = this.#sessions.get(conversationId);
    if (session) {
      session.isPrompting = isPrompting;
    }
  }
}

function makeSessionRepo(sessions: Map<string, any>) {
  const repo: any = {
    conversationId: null,
    sessionId: null,
    sessionAgentServer: "poolside",
    emitter: new EventTarget(),
    agents: {
      defaultAgentServer: "poolside",
      agentServerNames: ["poolside"],
      configProbeSessionIdsByAgentServer: {},
      cachedConfigFor: vi.fn(() => undefined),
      isConfigCacheLoadingFor: vi.fn(() => false),
      authRequiredForAgent: vi.fn(() => false),
      authInProgressForAgent: vi.fn(() => false),
      authMethodsForAgent: vi.fn(() => []),
      authUriForAgent: vi.fn(() => null),
      authenticate: vi.fn().mockResolvedValue(undefined),
      supportsLogout: vi.fn(() => false),
      logout: vi.fn().mockResolvedValue(undefined),
      refreshCachedConfig: vi.fn().mockResolvedValue(undefined),
      getInitializeResponse: vi.fn(),
      capabilitiesFor: vi.fn(() => null),
      promptCapabilitiesFor: vi.fn(() => null),
      installedVersionFor: vi.fn(() => null),
      loadCachedConfigFromStore: vi.fn().mockResolvedValue(null),
      nonSessionErrorFor: vi.fn(() => null),
      ensureConfigProbe: vi.fn().mockResolvedValue(undefined),
      setConnectionPool: vi.fn(),
    },
    getSessionByConversationId: vi.fn((conversationId: string | null | undefined) =>
      conversationId ? (sessions.get(conversationId) ?? null) : null,
    ),
    getSessionById: vi.fn(),
    getConversationStatus: vi.fn(() => ({ working: false, waitingForUser: false, unread: false })),
    clearUnread: vi.fn(),
    clearDescendantUnread: vi.fn(),
    claimVisibleConversation: vi.fn(() => vi.fn()),
    unboundPermissionRequestsFor: vi.fn(() => []),
    pendingApprovals: [],
    cancel: vi.fn().mockResolvedValue(undefined),
    createSession: vi.fn(
      (
        cwd: string,
        agentServer = "poolside",
        pendingConversationId: string | null = null,
        options: { isChat?: boolean } = {},
      ) => {
        const conversationId = pendingConversationId ?? "conversation-local";
        const session = makeSession({
          conversationId,
          cwd,
          agentServer,
          isChat: options.isChat,
          repo,
        });
        sessions.set(conversationId, session);
        return session;
      },
    ),
    loadSessionRecord: vi.fn(
      async (
        sessionId: string,
        cwd: string,
        _conversationId?: string,
        agentServer = "poolside",
      ) => {
        const session = makeSession({
          conversationId: sessionId,
          sessionId,
          cwd,
          agentServer,
          repo,
        });
        sessions.set(sessionId, session);
        return session;
      },
    ),
  };
  return repo;
}

function makeSession({
  conversationId,
  sessionId = null,
  cwd,
  agentServer,
  isChat = false,
  repo,
}: {
  conversationId: string;
  sessionId?: string | null;
  cwd: string;
  agentServer: string;
  isChat?: boolean;
  repo: any;
}) {
  return {
    conversationId,
    sessionId,
    agentServer,
    isChat,
    pendingCwd: sessionId ? null : cwd,
    pendingConversationId: sessionId ? null : conversationId,
    persistPendingConversation: vi.fn(),
    requestPromptFocus: vi.fn(),
    promptFocusRequested: false,
    consumePromptFocusRequest: vi.fn(() => false),
    sessionInfo: sessionId
      ? {
          sessionId,
          cwd,
          title: conversationId,
          updatedAt: null,
          source: "native_session",
          readOnly: false,
          conversationId,
          conversationKind: null,
          _meta: {},
        }
      : null,
    loadState: { status: "idle" },
    loadIntent: null,
    setupStatus: null,
    isPrompting: false,
    isSending: false,
    queuedPrompt: null,
    events: [],
    turns: [],
    plan: null,
    compacting: false,
    promptError: null,
    pendingPermissionRequests: [],
    configOptions: [],
    availableCommands: [],
    availableModes: [],
    isPlanModeActive: false,
    canTogglePlanMode: false,
    pendingConfigOption: vi.fn(() => null),
    enqueuePrompt: vi.fn(),
    clearQueuedPrompt: vi.fn(),
    cancel: () => repo.cancel(),
    retryLastPrompt: vi.fn().mockResolvedValue(undefined),
    retryAfterError: vi.fn().mockResolvedValue(undefined),
    setConfigOption: vi.fn().mockResolvedValue(undefined),
    togglePlanMode: vi.fn().mockResolvedValue(undefined),
    send: vi.fn().mockResolvedValue(null),
  };
}

function makeProjectRepo(projects: ACPNavProject[]) {
  const writer = new ACPProjectRepositoryWriter();
  writer.replaceProjects(projects);
  const repo: any = writer.publicAPI();
  repo.refresh = vi.fn().mockResolvedValue(undefined);
  repo.upsertProject = vi.fn().mockImplementation(async (project: ACPNavProject) => {
    writer.replaceProjects([
      ...writer.projects,
      { ...project, isWorktree: project.isWorktree ?? false },
    ]);
  });
  repo.removeProject = vi.fn().mockImplementation(async (path: string) => {
    writer.replaceProjects(writer.projects.filter((project) => project.path !== path));
  });
  repo.renameProject = vi.fn().mockImplementation(async (path: string, name: string) => {
    const trimmed = name.trim();
    writer.replaceProjects(
      writer.projects.map((project) =>
        project.path === path
          ? project.isWorktree
            ? { ...project, nickname: trimmed }
            : { ...project, name: trimmed, nickname: project.nickname ? trimmed : project.nickname }
          : project,
      ),
    );
  });
  repo.setProjectCollapsed = vi
    .fn()
    .mockImplementation(async (path: string, collapsed: boolean) => {
      writer.replaceProjects(
        writer.projects.map((project) =>
          project.path === path ? { ...project, collapsed } : project,
        ),
      );
    });
  repo.reorderWorktrees = vi
    .fn()
    .mockImplementation(async (parentPath: string, paths: string[]) => {
      const orderByPath = new Map(paths.map((path, index) => [path, index]));
      writer.replaceProjects(
        writer.projects.map((project) =>
          project.isWorktree && project.parentPath === parentPath && orderByPath.has(project.path)
            ? { ...project, displayOrder: orderByPath.get(project.path) ?? project.displayOrder }
            : project,
        ),
      );
    });
  repo.getProjectSettings = vi.fn().mockResolvedValue(undefined);
  repo.setProjectSettings = vi.fn().mockImplementation(async (settings) => settings);
  return repo;
}

function makeConversationRepo(
  conversations: ACPConversationSummary[],
  {
    restoreConversation,
  }: {
    restoreConversation?: ReturnType<typeof vi.fn>;
  } = {},
) {
  const writer = new ACPConversationRepositoryWriter();
  writer.refreshState = success(conversations);
  const repo: any = writer.publicAPI();
  repo.refresh = vi.fn().mockResolvedValue(undefined);
  repo.createPendingConversation = vi.fn().mockResolvedValue({
    id: "pending-conversation",
    agentServer: "poolside",
  });
  repo.restoreConversation =
    restoreConversation ??
    vi.fn().mockImplementation(async (_workspacePath, session) => {
      writer.refreshState = success([...writer.sessions, session]);
      writer.emitter.dispatchEvent(
        new CustomEvent("camber:acp-desktop-conversations", {
          detail: { sessions: writer.sessions },
        }),
      );
      return session;
    });
  repo.archiveSession = vi.fn().mockResolvedValue(undefined);
  repo.deleteConversation = vi.fn(async (_id: string, sessionId: string, agentServer: string) => {
    writer.emitter.dispatchEvent(
      new CustomEvent("session:delete", { detail: { sessionId, agentServer } }),
    );
  });
  repo.deleteSession = vi.fn().mockResolvedValue(undefined);
  return repo;
}

function makeLocalHistoryRepo(sessions: ACPConversationSummary[]) {
  const writer = new ACPLocalHistoryRepositoryWriter();
  writer.state = success(sessions);
  const repo: any = writer.publicAPI();
  repo.refresh = vi.fn().mockResolvedValue(undefined);
  return repo;
}

function state({
  assistantHost,
  workspaces = [],
  defaultCwd,
  homeDirectory,
  isRemote = false,
  isEditorFocused = true,
  desktopInstance,
}: {
  assistantHost: string;
  workspaces?: { path: string; name: string; index: number }[];
  defaultCwd: string;
  homeDirectory?: string;
  isRemote?: boolean;
  isEditorFocused?: boolean;
  desktopInstance?: DesktopInstanceInfo;
}) {
  const base = get(appState);
  const next = {
    ...base,
    isEditorFocused,
    defaultCwd,
    homeDirectory: homeDirectory ?? base.homeDirectory,
    workspaces,
    environment: {
      ...base.environment,
      assistantEnv: "test" as const,
      assistantHost,
      isRemote,
      desktopInstance,
      capabilities: {
        ...base.environment.capabilities,
        terminalPanel: false,
        openWorkspace: true,
        addFolderToWorkspace: true,
      },
    },
  };
  appState.set(next);
  acpAppState.set(next);
  return next;
}

function project(path: string, overrides: Partial<ACPNavProject> = {}): ACPNavProject {
  return {
    path,
    name: path.split("/").filter(Boolean).at(-1) ?? path,
    isWorktree: false,
    collapsed: false,
    displayOrder: 0,
    createdAt: "2026-05-11T00:00:00Z",
    updatedAt: "2026-05-11T00:00:00Z",
    ...overrides,
  };
}

function activePromptKey() {
  return document.querySelector<HTMLElement>(
    '[data-desktop-chat-active="true"] [data-testid="prompt-session-key"]',
  );
}

function conversationSummary(
  id: string,
  cwd: string,
  title: string,
  overrides: Partial<ACPConversationSummary> = {},
): ACPConversationSummary {
  return {
    id,
    sessionId: id,
    cwd,
    title,
    updatedAt: "2026-05-15T00:00:00Z",
    agentServer: "poolside",
    source: "native_session",
    readOnly: false,
    errorMessage: null,
    cancellationReason: null,
    conversationId: id,
    conversationKind: null,
    workingDirectories: [cwd],
    agentId: null,
    _meta: {},
    ...overrides,
  };
}

// A saved default layout as "Save Layout as Default" captures it: a chat tab
// in main, a shape-only terminal in the right sidebar, sidebar visible.
function defaultLayoutWithSidebarTerminal(): PersistedDesktopLayout {
  const pane = (paneId: string, tabId: string, title: string) => ({
    type: "pane" as const,
    pane: {
      id: paneId,
      tabs: [{ id: tabId, title, icon: null, isDirty: false }],
      selectedTabId: tabId,
    },
  });
  return {
    version: 1,
    surfaces: {
      main: { version: 1, rootNode: pane("pane-main", "tab-chat", "Chatting with poolside") },
      rightSidebar: { version: 1, rootNode: pane("pane-sidebar", "tab-terminal", "Terminal") },
      bottomPanel: {
        version: 1,
        rootNode: { type: "pane", pane: { id: "pane-bottom", tabs: [] } },
      },
    },
    descriptors: {
      "tab-chat": { kind: "chat" },
      "tab-terminal": { kind: "terminal", worktreePath: "" },
    },
    rightSidebarVisible: true,
    bottomPanelVisible: false,
    activeSurface: "main",
  };
}

function historyArchiveButton(title: string): HTMLElement {
  const button = screen
    .getAllByRole("button", { name: `Archive ${title}` })
    .find((candidate) => candidate.textContent?.trim() === "Archive");
  if (!button) throw new Error(`Could not find history archive button for ${title}`);
  return button;
}

function historyConversationButton(title: string): HTMLElement {
  const button = screen
    .getAllByRole("button", { name: new RegExp(`^${title}`) })
    .find((candidate) => candidate.getAttribute("data-testid") !== "acp-conversation-row");
  if (!button) throw new Error(`Could not find history conversation button for ${title}`);
  return button;
}

async function openArchivedChats(): Promise<void> {
  await fireEvent.click(await screen.findByRole("button", { name: "Settings" }));
  await fireEvent.click(screen.getByRole("button", { name: "Archived Chats" }));
}
