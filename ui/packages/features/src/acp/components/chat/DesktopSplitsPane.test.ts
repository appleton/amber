import { initializeStatefulModule as initializeHelperApi } from "@camber/helperapi";
import { fireEvent, render, screen, waitFor, within } from "@testing-library/svelte";
import { tick } from "svelte";
import { get, writable } from "svelte/store";
import { beforeAll, beforeEach, describe, expect, it, vi } from "vitest";
import { appState } from "../../hostAdapter";
import { initializeStatefulModule } from "../../hostRpc";
import type { SessionEvent } from "../../types";
import { writeDesktopFilesTreePrefs } from "./desktopFilesTreePrefs";
import { desktopPanelFocus } from "./desktopPanelFocus";
import { DesktopSplitsCache } from "./desktopSplitsCache";
import Harness from "./DesktopSplitsPane.test.svelte";

const systemMenu = vi.hoisted(() => vi.fn());
vi.mock("./desktopSystemContextMenu", () => ({ showDesktopSystemContextMenu: systemMenu }));

const nativeMenu = vi.hoisted(() => vi.fn());
vi.mock("../ui/menuSpec", async (original) => ({
  ...(await original<typeof import("../ui/menuSpec")>()),
  presentNativeMenu: nativeMenu,
}));

const menu = vi.hoisted(() => vi.fn());
vi.mock("./desktopContextMenu", async (original) => ({
  ...(await original<typeof import("./desktopContextMenu")>()),
  showDesktopContextMenu: menu,
}));

vi.mock("./ChatPane.svelte", async () => ({
  default: (await import("./DesktopSplitsPane.chat.mock.svelte")).default,
}));

describe("DesktopSplitsPane subagent tabs", () => {
  beforeAll(() => {
    Element.prototype.getAnimations = vi.fn().mockReturnValue([]);
    Element.prototype.animate = vi.fn().mockImplementation(() => ({
      cancel: vi.fn(),
      finish: vi.fn(),
      pause: vi.fn(),
      play: vi.fn(),
      reverse: vi.fn(),
    }));
    HTMLElement.prototype.scrollTo = vi.fn();
    vi.stubGlobal("matchMedia", () => ({
      matches: true,
      addEventListener: vi.fn(),
      removeEventListener: vi.fn(),
    }));
    vi.stubGlobal(
      "ResizeObserver",
      vi.fn().mockImplementation(() => ({
        observe: vi.fn(),
        unobserve: vi.fn(),
        disconnect: vi.fn(),
      })),
    );
    vi.stubGlobal("requestAnimationFrame", (callback: FrameRequestCallback) => {
      window.setTimeout(() => callback(performance.now()), 0);
      return 0;
    });
  });

  beforeEach(() => {
    localStorage.clear();
    initializeStatefulModule(vi.fn().mockResolvedValue(undefined));
    initializeHelperApi({
      jsonrpcCall: vi.fn().mockResolvedValue({
        isRepo: true,
        branch: "main",
        detached: false,
        ahead: 0,
        behind: 0,
        staged: [],
        unstaged: [],
        untracked: [],
        stashCount: 0,
        additions: 0,
        deletions: 0,
      }),
      jsonrpcNotify: vi.fn().mockResolvedValue(undefined),
    });
  });

  it("updates the panel focus style without replacing the split layout", async () => {
    const splitsCache = new DesktopSplitsCache();
    const view = render(Harness, { props: { events: [], splitsCache } });
    const frame = view.container.querySelector(".desktop-splits-frame")!;
    const controller = splitsCache.get("conversation-test")!.mainController;
    controller.splitPane({ orientation: "horizontal", withTab: false });
    const panes = () => frame.querySelectorAll('[data-desktop-surface="main"] .splits-pane');
    await waitFor(() => expect(panes()).toHaveLength(2));
    const original = panes();
    expect(frame).toHaveAttribute("data-panel-focus", "fade");
    desktopPanelFocus.set("outline");
    await waitFor(() => expect(frame).toHaveAttribute("data-panel-focus", "outline"));
    expect(panes()[0]).toBe(original[0]);
    expect(panes()[1]).toBe(original[1]);
    desktopPanelFocus.set("fade");
    await waitFor(() => expect(frame).toHaveAttribute("data-panel-focus", "fade"));
  });

  it("preserves background tabs through archive undo and skips committed archives in Reopen Closed Tab", async () => {
    const splitsCache = new DesktopSplitsCache();
    const layoutKey = 'workspace:["local","/workspace"]';
    const rows = ["conversation-test", "background", "previous"].map((id) => ({
      id,
      sessionId: id,
      workspacePath: "/workspace",
      agentServer: "poolside",
      title: id,
    }));
    const view = render(Harness, {
      props: { events: [], rows, splitsCache, workspace: { layoutKey } },
    });
    const home = screen.getByRole("tab", { name: "Workspace home" });
    await fireEvent.click(home);
    const list = within(screen.getByRole("region", { name: "Workspace home" }));
    for (const id of ["background", "previous"]) {
      await fireEvent.click(list.getByText(id), { metaKey: true });
    }
    const entry = splitsCache.get(layoutKey)!;
    const previous = Object.entries(entry.descriptors).find(
      ([, d]) => d.kind === "chat" && d.conversationId === "previous",
    )![0];
    expect(entry.mainController.closeTab(previous)).toBe(true);
    const tab = screen.getByRole("tab", { name: "background" });
    await view.rerender({ archiving: ["background"] });
    expect(list.queryByText("background")).toBeNull();
    await view.rerender({ archiving: [] });
    expect(screen.getByRole("tab", { name: "background" })).toBe(tab);
    expect(home).toHaveAttribute("aria-selected", "true");
    await view.rerender({ archiving: ["background"] });
    await fireEvent.click(list.getByRole("button", { name: "1 archived conversation" }));
    const restore = list.getByRole("button", { name: "Restore background" });
    await view.rerender({
      archiving: [],
      rows: rows.filter((r) => r.id !== "background"),
      archived: [
        { ...rows[1]!, archived: true, cwd: "/workspace", active: false, workingDirectories: [] },
      ],
    });
    expect(list.getByRole("button", { name: "Restore background" })).toBe(restore);
    expect(list.getByRole("button", { name: "1 archived conversation" })).toBeVisible();
    expect(tab).not.toBeInTheDocument();
    window.dispatchEvent(new CustomEvent("camber:desktop-reopen-closed-tab", { cancelable: true }));
    expect(await screen.findByRole("tab", { name: "previous" })).toBeVisible();
    expect(screen.queryByRole("tab", { name: "background" })).toBeNull();
  });

  it("cancels a pending archive when using an already selected split", async () => {
    const cancelPendingArchive = vi.fn();
    const splitsCache = new DesktopSplitsCache();
    const layoutKey = 'workspace:["local","/workspace"]';
    const view = render(Harness, {
      props: { events: [], splitsCache, workspace: { layoutKey }, cancelPendingArchive },
    });
    const chat = screen.getByTestId("chat-mark-read");
    splitsCache
      .get(layoutKey)!
      .mainController.splitPane({ orientation: "horizontal", withTab: false });
    await view.rerender({ archiving: ["conversation-test"] });
    expect(cancelPendingArchive).not.toHaveBeenCalled();
    await fireEvent.pointerDown(chat);
    expect(cancelPendingArchive).toHaveBeenCalledWith("conversation-test");
  });

  it.each([false, true])(
    "skips pending tabs on automatic replacement and refuses reopen during commit (other chat: %s)",
    async (otherChat) => {
      const splitsCache = new DesktopSplitsCache();
      const layoutKey = 'workspace:["local","/workspace"]';
      const rows = ["conversation-test", "child", "available"].map((id) => ({
        id,
        sessionId: id,
        workspacePath: "/workspace",
        agentServer: "poolside",
        title: id,
      }));
      const cancelPendingArchive = vi.fn();
      const view = render(Harness, {
        props: { events: [], rows, splitsCache, workspace: { layoutKey }, cancelPendingArchive },
      });
      const home = screen.getByRole("tab", { name: "Workspace home" });
      await fireEvent.click(home);
      if (otherChat)
        await fireEvent.click(
          within(screen.getByRole("region", { name: "Workspace home" })).getByText("available"),
          { metaKey: true },
        );
      await fireEvent.click(
        within(screen.getByRole("region", { name: "Workspace home" })).getByText("child"),
      );
      await fireEvent.click(screen.getByRole("tab", { name: "conversation-test" }));
      await view.rerender({ archiving: ["conversation-test", "child"] });
      await fireEvent.click(screen.getByRole("button", { name: "Close conversation-test" }));
      await tick();
      expect(cancelPendingArchive).not.toHaveBeenCalled();
      const replacement = otherChat ? screen.getByRole("tab", { name: "available" }) : home;
      expect(replacement).toHaveAttribute("aria-selected", "true");
      await view.rerender({ archiving: [], committing: ["conversation-test", "child"] });
      window.dispatchEvent(
        new CustomEvent("camber:desktop-reopen-closed-tab", { cancelable: true }),
      );
      await tick();
      expect(screen.queryByRole("tab", { name: "conversation-test" })).toBeNull();
      expect(splitsCache.get(layoutKey)?.lastClosedTab).toBeUndefined();
    },
  );

  it("only offers background restore for a tab closed by the archive", async () => {
    const splitsCache = new DesktopSplitsCache();
    const layoutKey = 'workspace:["local","/workspace"]';
    const view = render(Harness, {
      props: { events: [], splitsCache, workspace: { layoutKey }, onNewWorkspaceDraft: vi.fn() },
    });
    const removal = view.component.closeForRemoval("conversation-test");
    expect(removal?.restoreBackground).toBeTypeOf("function");
    await removal?.replacement;
    const alreadyClosed = view.component.closeForRemoval("conversation-test");
    expect(alreadyClosed).toBeDefined();
    expect(alreadyClosed?.restoreBackground).toBeUndefined();
  });

  it("cancels pending archives on focus and rejects stale closed tabs after archive", async () => {
    const splitsCache = new DesktopSplitsCache();
    const layoutKey = 'workspace:["local","/workspace"]';
    const rows = ["conversation-test", "other"].map((id) => ({
      id,
      sessionId: id,
      workspacePath: "/workspace",
      agentServer: "poolside",
      title: id,
    }));
    const cancelPendingArchive = vi.fn();
    const view = render(Harness, {
      props: { events: [], rows, splitsCache, workspace: { layoutKey }, cancelPendingArchive },
    });
    await fireEvent.click(screen.getByRole("tab", { name: "Workspace home" }));
    await fireEvent.click(
      within(screen.getByRole("region", { name: "Workspace home" })).getByText("other"),
      { metaKey: true },
    );
    await view.rerender({ archiving: ["other"] });
    cancelPendingArchive.mockClear();
    await fireEvent.click(screen.getByRole("tab", { name: "other" }));
    expect(cancelPendingArchive).toHaveBeenCalledWith("other");
    await view.rerender({ archiving: [] });
    await fireEvent.click(screen.getByRole("button", { name: "Close other" }));
    const entry = splitsCache.get(layoutKey)!;
    expect(entry.lastClosedTab?.descriptor).toMatchObject({ conversationId: "other" });
    await view.rerender({
      rows: rows.slice(0, 1),
      archived: [
        { ...rows[1]!, archived: true, cwd: "/workspace", active: false, workingDirectories: [] },
      ],
    });
    window.dispatchEvent(new CustomEvent("camber:desktop-reopen-closed-tab", { cancelable: true }));
    await tick();
    expect(entry.lastClosedTab).toBeUndefined();
    expect(screen.queryByRole("tab", { name: "other" })).toBeNull();
  });

  it("limits the native menu to five recent closed root conversations", async () => {
    const previous = get(appState);
    try {
      appState.set({
        ...previous,
        environment: {
          ...previous.environment,
          assistantHost: "desktop",
          operatingSystem: "darwin",
        },
      });
      const rows = Array.from({ length: 9 }, (_, i) => ({
        id: String(i),
        sessionId: String(i),
        title: "Chat " + i,
        agentServer: "poolside",
        workspacePath: "/workspace",
        parentId: i === 1 ? "0" : undefined,
      }));
      render(Harness, {
        props: {
          events: [],
          rows,
          splitsCache: new DesktopSplitsCache(),
          workspace: { layoutKey: 'workspace:["local","/workspace"]' },
        },
      });
      nativeMenu.mockClear();
      await fireEvent.click(screen.getAllByRole("button", { name: "New tab" })[0]!);
      const items = nativeMenu.mock.calls[0]![0];
      expect(items.map((item: { label?: string }) => item.label)).toEqual([
        "New conversation",
        "Chat 0",
        "Chat 2",
        "Chat 3",
        "Chat 4",
        "Chat 5",
        undefined,
        "Terminal",
        "Files",
        "Review Diff",
      ]);
    } finally {
      nativeMenu.mockClear();
      appState.set(previous);
    }
  });

  it("offers only closed workspace conversations in the native tab menu and opens the selection", async () => {
    const previous = get(appState);
    try {
      appState.set({
        ...previous,
        environment: {
          ...previous.environment,
          assistantHost: "desktop",
          operatingSystem: "darwin",
        },
      });
      const splitsCache = new DesktopSplitsCache();
      const workspace = { layoutKey: 'workspace:["local","/workspace"]' };
      const rows = [
        {
          id: "conversation-test",
          agentServer: "poolside",
          workspacePath: "/workspace",
          title: "Open",
        },
        { id: "other", agentServer: "poolside", workspacePath: "/other", title: "Elsewhere" },
        {
          id: "closed",
          sessionId: "closed",
          agentServer: "poolside",
          workspacePath: "/workspace",
          title: "Closed",
        },
        {
          id: "blank",
          sessionId: null,
          agentServer: "poolside",
          workspacePath: "/workspace",
          title: "New conversation",
          draftPromptPresent: false,
        },
        {
          id: "draft",
          sessionId: null,
          agentServer: "poolside",
          workspacePath: "/workspace",
          title: "Unsent",
          draftPromptPresent: true,
        },
      ];
      const onNewWorkspaceDraft = vi.fn();
      render(Harness, { props: { workspace, events: [], splitsCache, rows, onNewWorkspaceDraft } });
      const entry = splitsCache.get(workspace.layoutKey)!;
      const main = entry.mainController;
      const bottom = entry.bottomPanelController;
      bottom.moveTabFromController(
        main,
        main.allTabIds[1]!,
        main.allPaneIds[0]!,
        bottom.allPaneIds[0]!,
      );
      nativeMenu.mockResolvedValueOnce("chat:closed");
      await fireEvent.click(screen.getAllByRole("button", { name: "New tab" })[0]!);
      expect(nativeMenu.mock.calls[0]?.[0]).toMatchObject([
        { label: "New conversation" },
        { label: "Closed", indent: 1 },
        { label: "Unsent", indent: 1 },
        { kind: "separator" },
        { label: "Terminal" },
        { label: "Files" },
        { label: "Review Diff" },
      ]);
      expect(nativeMenu.mock.calls[0]?.[2]).toMatchObject({
        standardItems: true,
        selectFirst: false,
      });
      await waitFor(() => expect(main.selectedTab(main.allPaneIds[0]!)?.title).toBe("Closed"));

      nativeMenu.mockResolvedValueOnce(nativeMenu.mock.calls[0]?.[0][0].id);
      const shortcut = new CustomEvent("camber:desktop-new-tab", { cancelable: true });
      window.dispatchEvent(shortcut);
      expect(shortcut.defaultPrevented).toBe(true);
      expect(nativeMenu.mock.calls[1]?.[1]).toEqual(nativeMenu.mock.calls[0]?.[1]);
      expect(nativeMenu.mock.calls[1]?.[2]).toMatchObject({
        standardItems: true,
        selectFirst: true,
      });
      expect(nativeMenu.mock.calls[1]?.[0][0]).toMatchObject({ label: "New conversation" });
      await waitFor(() => expect(onNewWorkspaceDraft).toHaveBeenCalledOnce());
    } finally {
      appState.set(previous);
    }
  });

  it.each(["mainController", "rightSidebarController"] as const)(
    "opens a new conversation in the pane whose new tab button was clicked in %s",
    async (surface) => {
      const previous = get(appState);
      try {
        appState.set({
          ...previous,
          environment: {
            ...previous.environment,
            assistantHost: "desktop",
            operatingSystem: "darwin",
          },
        });
        const splitsCache = new DesktopSplitsCache();
        const onNewWorkspaceDraft = vi.fn();
        const view = render(Harness, {
          props: { events: [], splitsCache, draftIds: ["draft"], onNewWorkspaceDraft },
        });
        const entry = splitsCache.get("conversation-test")!;
        const main = entry.mainController;
        const first = main.allPaneIds[0]!;
        const destination = entry[surface];
        const second =
          destination === main
            ? main.splitPane({ orientation: "horizontal", withTab: false })!
            : destination.allPaneIds[0]!;
        if (destination === main) main.moveTab(main.allTabIds[1]!, first, second);
        else await view.rerender({ showFiles: true });
        main.focusPane(first);
        const home = main.selectedTab(first)!.id;
        await tick();
        const pane = view.container.querySelector<HTMLElement>(`[data-pane-id="${second}"]`)!;
        nativeMenu.mockResolvedValueOnce("0");
        onNewWorkspaceDraft.mockImplementation(async () => {
          main.focusPane(first);
          await view.rerender({ activeConversationId: "draft" });
        });
        await fireEvent.click(within(pane).getByRole("button", { name: "New tab" }));
        await waitFor(() =>
          expect(entry.descriptors[destination.selectedTab(second)!.id]).toEqual({
            kind: "chat",
            conversationId: "draft",
          }),
        );
        expect(main.selectedTab(first)?.id).toBe(home);
        expect(destination.focusedPaneId).toBe(second);
      } finally {
        appState.set(previous);
      }
    },
  );

  it("closes the final chat without creating a draft and keeps Home open", async () => {
    const splitsCache = new DesktopSplitsCache();
    const onNewWorkspaceDraft = vi.fn();
    const onActiveConversationIdChange = vi.fn();
    const view = render(Harness, {
      props: { events: [], splitsCache, onActiveConversationIdChange, onNewWorkspaceDraft },
    });
    const entry = splitsCache.get("conversation-test")!;
    const controller = entry.mainController;
    const first = controller.allTabIds[1]!;
    const closeButtons = () => view.container.querySelectorAll(".splits-close");
    const home = controller.allTabIds[0]!;
    expect(entry.descriptors[home]).toEqual({ kind: "home" });
    expect(closeButtons()).toHaveLength(1);
    await view.rerender({ activeConversationId: "second" });
    await waitFor(() => expect(closeButtons()).toHaveLength(2));
    const second = controller.allTabIds[2]!;
    expect(entry.descriptors[second]).toEqual({ kind: "chat", conversationId: "second" });
    await view.rerender({ activeConversationId: "conversation-test" });
    expect(controller.allTabIds).toHaveLength(3);
    const main = controller.allPaneIds[0]!;
    expect(controller.selectedTab(main)?.id).toBe(first);
    const other = controller.splitPane({ orientation: "horizontal", withTab: false })!;
    expect(controller.moveTab(second, main, other)).toBe(true);
    controller.focusPane(main);
    controller.focusPane(other);
    expect(onActiveConversationIdChange).toHaveBeenCalledWith("second");
    await view.rerender({ activeConversationId: "second" });
    await waitFor(() =>
      expect(
        screen.getAllByTestId("chat-mark-read").filter((el) => el.dataset.markRead === "true"),
      ).toHaveLength(2),
    );
    expect(closeButtons()).toHaveLength(2);
    const shortcut = new KeyboardEvent("keydown", { key: "w", metaKey: true, cancelable: true });
    window.dispatchEvent(shortcut);
    expect(shortcut.defaultPrevented).toBe(true);
    expect(controller.allPaneIds).toEqual([main]);
    expect(controller.focusedPaneId).toBe(main);
    expect(controller.allTabIds).toEqual([home, first]);
    await waitFor(() =>
      expect(onActiveConversationIdChange).toHaveBeenLastCalledWith("conversation-test"),
    );
    expect(onNewWorkspaceDraft).not.toHaveBeenCalled();
    await view.rerender({ activeConversationId: "conversation-test" });
    await fireEvent.click(screen.getByRole("button", { name: "Close New conversation" }));
    expect(controller.allTabIds).toEqual([home]);
    expect(controller.selectedTab(main)?.id).toBe(home);
    expect(screen.getByRole("tab", { name: "Workspace home" })).toHaveAttribute(
      "aria-selected",
      "true",
    );
    expect(controller.closeTab(home)).toBe(false);
    expect(closeButtons()).toHaveLength(0);
    expect(onNewWorkspaceDraft).not.toHaveBeenCalled();
    await view.rerender({ conversationFocusToken: 1 });
    await waitFor(() => expect(controller.allTabIds).toHaveLength(2));
    expect(controller.selectedTab(main)?.id).not.toBe(home);
  });

  it("moves the live composer through the tab menu without remounting it", async () => {
    const splitsCache = new DesktopSplitsCache();
    const view = render(Harness, { props: { events: [], splitsCache } });
    const entry = splitsCache.get("conversation-test")!;
    await view.rerender({ activeConversationId: "second" });
    const id = entry.mainController.allTabIds[2]!;
    const content = () =>
      view.container.querySelector(
        '[data-desktop-tab-content-tab-id="' + id + '"] [data-testid="chat-mark-read"]',
      );
    await waitFor(() => expect(content()).not.toBeNull());
    const original = content();
    menu.mockResolvedValueOnce("move-to-panel");
    await fireEvent.contextMenu(view.container.querySelector('[data-splits-tab-id="' + id + '"]')!);
    await waitFor(() => expect(entry.bottomPanelController.allTabIds).toContain(id));
    expect(content()).toBe(original);
  });

  it.each(["header", "body"])(
    "activates the conversation when keyboard focus enters another split’s %s",
    async (targetKind) => {
      const splitsCache = new DesktopSplitsCache();
      const onActiveConversationIdChange = vi.fn();
      const view = render(Harness, {
        props: { events: [], splitsCache, onActiveConversationIdChange },
      });
      const controller = splitsCache.get("conversation-test")!.mainController;
      const main = controller.allPaneIds[0]!;
      await view.rerender({ activeConversationId: "second" });
      const second = controller.allTabIds[2]!;
      const split = controller.splitPane({ orientation: "horizontal", withTab: false })!;
      controller.moveTab(second, main, split);
      await view.rerender({ activeConversationId: "conversation-test" });
      controller.focusPane(main);
      const chat = await waitFor(() => {
        const target = view.container.querySelector<HTMLElement>(
          targetKind === "header"
            ? `[role="tab"][data-splits-tab-id="${second}"]`
            : `[data-desktop-tab-content-tab-id="${second}"] [data-testid="chat-mark-read"]`,
        );
        expect(target).toBeTruthy();
        return target!;
      });
      onActiveConversationIdChange.mockClear();
      chat.tabIndex = 0;
      chat.focus();
      expect(controller.focusedPaneId).toBe(split);
      expect(onActiveConversationIdChange).toHaveBeenCalledWith("second");
    },
  );

  it("keeps the chat as a prompt target while a file split owns keyboard focus", async () => {
    const splitsCache = new DesktopSplitsCache();
    render(Harness, { props: { events: [], splitsCache } });
    const controller = splitsCache.get("conversation-test")!.mainController;
    const main = controller.allPaneIds[0]!;
    window.dispatchEvent(
      new CustomEvent("camber:desktop-open-file-tab", { detail: { path: "/workspace/main.ts" } }),
    );
    await screen.findByText("/workspace/main.ts");
    const file = controller.selectedTab(main)!.id;
    const split = controller.splitPane({ orientation: "horizontal", withTab: false })!;
    expect(controller.moveTab(file, main, split)).toBe(true);
    controller.focusPane(split);
    await waitFor(() => {
      const chat = screen.getByTestId("chat-mark-read");
      expect(chat.dataset.promptTarget).toBe("true");
      expect(chat.dataset.shortcutsActive).toBe("false");
    });
    controller.focusPane(main);
    await waitFor(() => {
      expect(screen.getByTestId("chat-mark-read").dataset.shortcutsActive).toBe("true");
    });
  });

  it("keeps Home in the original split after closing its last conversation", async () => {
    const splitsCache = new DesktopSplitsCache();
    const view = render(Harness, { props: { events: [], splitsCache } });
    const controller = splitsCache.get("conversation-test")!.mainController;
    const main = controller.allPaneIds[0]!;
    const home = controller.allTabIds[0]!;
    const first = controller.allTabIds[1]!;
    await view.rerender({ activeConversationId: "second" });
    const second = controller.allTabIds[2]!;
    const split = controller.splitPane({ orientation: "horizontal", withTab: false })!;
    controller.moveTab(second, main, split);
    await waitFor(() => expect(controller.tabs(split)).toHaveLength(1));
    await fireEvent.click(
      view.container.querySelector(`[data-splits-tab-id="${first}"] .splits-close`)!,
    );
    expect(controller.allPaneIds).toEqual([main, split]);
    expect(controller.allTabIds).toEqual([home, second]);
    expect(controller.closeTab(second)).toBe(true);
    expect(controller.allPaneIds).toEqual([main]);
  });

  it.each(["rightSidebarController", "bottomPanelController"] as const)(
    "allows closing chats in %s and the last chat in main",
    async (surface) => {
      const splitsCache = new DesktopSplitsCache();
      const view = render(Harness, { props: { events: [], splitsCache } });
      const entry = splitsCache.get("conversation-test")!;
      const main = entry.mainController;
      const other = entry[surface];
      const first = main.allTabIds[1]!;
      await view.rerender({ activeConversationId: "second" });
      const second = main.allTabIds[2]!;
      expect(
        other.moveTabFromController(main, first, main.allPaneIds[0]!, other.allPaneIds[0]!),
      ).toBe(true);
      const closeSecond = () =>
        view.container.querySelector(`[data-splits-tab-id="${second}"] .splits-close`);
      await waitFor(() => expect(closeSecond()).not.toBeNull());
      expect(other.closeTab(first)).toBe(true);
      expect(closeSecond()).not.toBeNull();
      expect(main.closeTab(second)).toBe(true);
    },
  );

  it.each([false, true])(
    "chooses a live split on Cmd+W (sibling pending archive: %s)",
    async (pending) => {
      const splitsCache = new DesktopSplitsCache();
      const onActiveConversationIdChange = vi.fn();
      const view = render(Harness, {
        props: { events: [], splitsCache, onActiveConversationIdChange },
      });
      const controller = splitsCache.get("conversation-test")!.mainController;
      const main = controller.allPaneIds[0]!;
      await view.rerender({ activeConversationId: "second" });
      const second = controller.allTabIds[2]!;
      const other = controller.splitPane({ orientation: "horizontal", withTab: false })!;
      controller.moveTab(second, main, other);
      await view.rerender({ activeConversationId: "third" });
      const third = controller.selectedTab(main)!.id;
      controller.moveTab(third, main, other);
      controller.selectTab(third);
      if (pending) await view.rerender({ archiving: ["second"] });
      onActiveConversationIdChange.mockClear();
      window.dispatchEvent(
        new KeyboardEvent("keydown", { key: "w", metaKey: true, cancelable: true }),
      );
      await waitFor(() =>
        expect(onActiveConversationIdChange).toHaveBeenLastCalledWith(
          pending ? "conversation-test" : "second",
        ),
      );
      expect(controller.focusedPaneId).toBe(pending ? main : other);
      expect(controller.selectedTab(other)?.id).toBe(second);
      expect(controller.allTabIds).not.toContain(third);
    },
  );

  it("reopens a closed draft in a blank tab opened from Home", async () => {
    const splitsCache = new DesktopSplitsCache();
    const onActiveConversationIdChange = vi.fn();
    const onNewWorkspaceDraft = vi.fn();
    const view = render(Harness, {
      props: {
        events: [],
        draftIds: ["saved", "blank"],
        activeConversationId: "saved",
        splitsCache,
        onNewWorkspaceDraft,
        onActiveConversationIdChange,
      },
    });
    await fireEvent.click(screen.getByRole("button", { name: "Close New conversation" }));
    await tick();
    expect(onNewWorkspaceDraft).not.toHaveBeenCalled();
    await view.rerender({ activeConversationId: "blank" });
    const entry = splitsCache.get("conversation-test")!;
    const [home, replacement] = entry.mainController.allTabIds;
    window.dispatchEvent(new CustomEvent("camber:desktop-reopen-closed-tab"));
    await waitFor(() => expect(onActiveConversationIdChange).toHaveBeenLastCalledWith("saved"));
    expect(entry.mainController.allTabIds).toEqual([home, replacement]);
    expect(entry.descriptors[replacement!]).toEqual({ kind: "chat", conversationId: "saved" });
  });

  it("focuses the one draft in its split and reuses that slot for a saved draft", async () => {
    const splitsCache = new DesktopSplitsCache();
    const onNewWorkspaceDraft = vi.fn();
    const onActiveConversationIdChange = vi.fn();
    const view = render(Harness, {
      props: {
        events: [],
        draftIds: ["draft", "other"],
        splitsCache,
        onNewWorkspaceDraft,
        onActiveConversationIdChange,
      },
    });
    const entry = splitsCache.get("conversation-test")!;
    const controller = entry.mainController;
    await view.rerender({ activeConversationId: "draft" });
    const draftTab = controller.allTabIds[2]!;
    const main = controller.allPaneIds[0]!;
    const split = controller.splitPane({ orientation: "horizontal", withTab: false })!;
    controller.moveTab(draftTab, main, split);
    controller.focusPane(main);
    await view.rerender({ activeConversationId: "conversation-test" });
    for (let i = 0; i < 2; i++) {
      window.dispatchEvent(new CustomEvent("camber:desktop-new-tab", { detail: { kind: "chat" } }));
    }
    await waitFor(() => expect(controller.focusedPaneId).toBe(split));
    expect(onActiveConversationIdChange).toHaveBeenLastCalledWith("draft");
    expect(onNewWorkspaceDraft).not.toHaveBeenCalled();
    await view.rerender({ activeConversationId: "other" });
    expect(controller.allTabIds).toHaveLength(3);
    expect(entry.descriptors[draftTab]).toEqual({ kind: "chat", conversationId: "other" });
    expect(controller.selectedTab(split)?.id).toBe(draftTab);
  });

  it("only restores conversations from the current workspace and leaves Home selected", async () => {
    const restoreConversation = vi.fn().mockResolvedValue(undefined);
    const row = {
      id: "old",
      title: "Prior work",
      sessionId: "session-old",
      agentServer: "poolside",
      updatedAt: "2026-02-01T10:00:00Z",
      cwd: "/workspace/subdir",
      workspacePath: "/workspace",
      workingDirectories: ["/workspace"],
      archived: true,
      active: false,
    };
    const view = render(Harness, {
      props: {
        events: [],
        splitsCache: new DesktopSplitsCache(),
        workspace: { layoutKey: 'workspace:["local","/workspace"]' },
        archived: [row, { ...row, id: "other", title: "Other branch", workspacePath: "/other" }],
        restoreConversation,
      },
    });
    const home = screen.getByRole("tab", { name: "Workspace home" });
    await fireEvent.click(home);
    const disclosure = screen.getByRole("button", { name: "1 archived conversation" });
    expect(disclosure).toHaveAttribute("aria-expanded", "false");
    expect(screen.queryByText("Prior work")).toBeNull();
    await fireEvent.click(disclosure);
    expect(screen.queryByText("Other branch")).toBeNull();
    expect(screen.getByRole("time")).toHaveAttribute("datetime", row.updatedAt);
    await fireEvent.click(screen.getByRole("button", { name: "Restore Prior work" }));
    expect(restoreConversation).toHaveBeenCalledWith(
      "/workspace",
      expect.objectContaining({ id: "old" }),
    );
    await view.rerender({ archived: [] });
    expect(disclosure).not.toBeInTheDocument();
    expect(home).toHaveAttribute("aria-selected", "true");
  });

  it("opens the focused Home conversation on Enter and reuses its tab", async () => {
    const splitsCache = new DesktopSplitsCache();
    const layoutKey = 'workspace:["local","/workspace"]';
    render(Harness, {
      props: {
        events: [],
        workspace: { layoutKey },
        splitsCache,
        rows: [{ id: "other", workspacePath: "/workspace", title: "Other conversation" }],
      },
    });
    const entry = splitsCache.get(layoutKey)!;
    const main = entry.mainController;
    const pane = main.allPaneIds[0]!;
    const openFromHome = async () => {
      await fireEvent.click(screen.getByRole("tab", { name: "Workspace home" }));
      const page = screen.getByRole("region", { name: "Workspace home" });
      const other = within(page).getByRole("button", { name: /^Other conversation/ });
      expect(other).not.toHaveFocus();
      const home = page.closest(".workspace-home");
      expect(home).not.toHaveClass("pointer-moved");
      await fireEvent.pointerMove(other);
      expect(home).toHaveClass("pointer-moved");
      await fireEvent.keyDown(document.body, { key: "j" });
      expect(other).toHaveFocus();
      expect(home).not.toHaveClass("pointer-moved");
      await fireEvent.keyDown(other, { key: "Enter" });
      await waitFor(() =>
        expect(entry.descriptors[main.selectedTab(pane)!.id]).toMatchObject({
          kind: "chat",
          conversationId: "other",
        }),
      );
    };
    await openFromHome();
    const tabs = [...main.allTabIds];
    await openFromHome();
    expect(main.allTabIds).toEqual(tabs);

    const otherPane = main.splitPane({ orientation: "horizontal", withTab: false })!;
    main.moveTab(main.selectedTab(pane)!.id, pane, otherPane);
    await fireEvent.click(screen.getByRole("tab", { name: "Workspace home" }));
    main.focusPane(otherPane);
    await tick();
    expect(await fireEvent.keyDown(document.body, { key: "j" })).toBe(true);
  });

  it("opens and reuses All files in the right sidebar from the Home directory", async () => {
    const splitsCache = new DesktopSplitsCache();
    writeDesktopFilesTreePrefs("/workspace", { viewMode: "changes", expandedDirectoryPaths: [] });
    render(Harness, { props: { events: [], splitsCache } });
    const home = screen.getByRole("tab", { name: "Workspace home" });
    await fireEvent.click(home);
    const directory = screen.getByRole("button", { name: "Open /workspace in sidebar" });
    await fireEvent.click(directory);
    const sidebar = splitsCache.get("conversation-test")!.rightSidebarController;
    expect(sidebar.allTabIds).toHaveLength(1);
    const allFiles = await screen.findByRole("radio", { name: "All files" });
    expect(allFiles).toBeChecked();
    await fireEvent.click(screen.getByRole("radio", { name: "Changes" }));
    expect(allFiles).not.toBeChecked();
    await fireEvent.click(directory);
    expect(allFiles).toBeChecked();
    expect(sidebar.allTabIds).toHaveLength(1);
    expect(home).toHaveAttribute("aria-selected", "true");
  });

  it("opens the workspace directory in Finder on Option-click and offers native actions", async () => {
    const previous = get(appState);
    const send = vi.fn().mockResolvedValue(undefined);
    initializeStatefulModule(send);
    try {
      appState.set({
        ...previous,
        environment: {
          ...previous.environment,
          assistantHost: "desktop",
          operatingSystem: "darwin",
        },
      });
      const splitsCache = new DesktopSplitsCache();
      render(Harness, { props: { events: [], splitsCache } });
      await fireEvent.click(screen.getByRole("tab", { name: "Workspace home" }));
      const directory = screen.getByRole("button", { name: "Open /workspace in sidebar" });
      await fireEvent.click(directory, { altKey: true });
      expect(send).toHaveBeenCalledWith("openPathWithOpener", ["/workspace", "default"]);
      expect(splitsCache.get("conversation-test")!.rightSidebarController.allTabIds).toHaveLength(
        0,
      );
      systemMenu.mockResolvedValueOnce("copy");
      await fireEvent.contextMenu(directory);
      expect(systemMenu.mock.lastCall?.[0]).toEqual([
        { kind: "action", id: "files", label: "Open in Sidebar" },
        { kind: "action", id: "finder", label: "Open in Finder" },
        { kind: "action", id: "terminal", label: "Open in Terminal" },
        { kind: "separator" },
        { kind: "action", id: "copy", label: "Copy Path" },
      ]);
      expect(send).toHaveBeenCalledWith("writeToClipboard", ["/workspace"]);
    } finally {
      appState.set(previous);
    }
  });

  it("opens remote Files at the bound working directory when session info reports root", async () => {
    const local = get(appState);
    const localSend = vi.fn().mockResolvedValue(undefined);
    initializeStatefulModule(localSend);
    const localCall = vi.fn().mockRejectedValue(new Error("Unexpected local helper call"));
    initializeHelperApi({ jsonrpcCall: localCall, jsonrpcNotify: vi.fn() });
    const remoteSend = vi.fn(async (method: string) => {
      if (method === "listDirectoryTree") {
        return { entries: [], deferredDirectories: [], gitStatus: [] };
      }
      if (method === "jsonrpc") return { isRepo: false, staged: [], unstaged: [], untracked: [] };
      return {};
    });
    const state = writable({
      ...local,
      environment: { ...local.environment, isRemote: true, operatingSystem: "darwin" as const },
    });
    const view = render(Harness, {
      props: {
        events: [],
        splitsCache: new DesktopSplitsCache(),
        remote: { state, send: remoteSend },
      },
    });

    await view.rerender({ showFiles: true });
    await waitFor(() =>
      expect(remoteSend).toHaveBeenCalledWith("listDirectoryTree", ["/workspace", false]),
    );
    expect(localSend).not.toHaveBeenCalledWith("listDirectoryTree", expect.anything());
    for (const statusView of ["summary", "tree"]) {
      expect(remoteSend).toHaveBeenCalledWith("jsonrpc", [
        "camber/git/status",
        { path: "/workspace", view: statusView },
      ]);
    }
    // Opening Files must not load the hidden Changes list.
    expect(remoteSend).not.toHaveBeenCalledWith("jsonrpc", [
      "camber/git/status",
      { path: "/workspace" },
    ]);
    await fireEvent.click(view.getByRole("radio", { name: "Changes" }));
    await waitFor(() =>
      expect(remoteSend).toHaveBeenCalledWith("jsonrpc", [
        "camber/git/status",
        { path: "/workspace" },
      ]),
    );
    expect(localCall).not.toHaveBeenCalledWith("camber/git/status", expect.anything());

    await view.rerender({ showFiles: false });
    await fireEvent.click(screen.getByRole("tab", { name: "Workspace home" }));
    const directory = screen.getByRole("button", { name: "Open /workspace in sidebar" });
    systemMenu.mockResolvedValueOnce(undefined);
    await fireEvent.contextMenu(directory);
    expect(systemMenu.mock.lastCall?.[0]).not.toContainEqual(
      expect.objectContaining({ id: "finder" }),
    );
    await fireEvent.click(directory, { altKey: true });
    expect(await screen.findByRole("radio", { name: "All files" })).toBeChecked();
    expect(remoteSend).not.toHaveBeenCalledWith("openPathWithOpener", expect.anything());
    expect(localSend).not.toHaveBeenCalledWith("openPathWithOpener", expect.anything());
  });

  it("updates a remote tab when its conversation is named", async () => {
    const previous = get(appState);
    try {
      appState.set({ ...previous, environment: { ...previous.environment, isRemote: true } });
      const splitsCache = new DesktopSplitsCache();
      const view = render(Harness, { props: { events: [], splitsCache } });
      expect(await screen.findByRole("tab", { name: "New conversation" })).toBeInTheDocument();
      await view.rerender({ title: "Review the build" });
      expect(await screen.findByRole("tab", { name: "Review the build" })).toBeInTheDocument();
    } finally {
      appState.set(previous);
    }
  });

  it("loads later child pages and can still recover a delegation from older parent turns", async () => {
    const loadOlder = vi.fn().mockResolvedValue(undefined);
    const jsonrpcCall = vi.fn(
      async (method: string, params?: { cursor?: string; knownRevision?: string }) =>
        method === "camber/conversation/readSubagent"
          ? {
              revision: params?.cursor ?? "first",
              append: !!params?.knownRevision,
              updates: params?.knownRevision
                ? []
                : [
                    {
                      sessionUpdate: params?.cursor ? "agent_message_chunk" : "user_message_chunk",
                      messageId: params?.cursor ?? "first",
                      content: {
                        type: "text",
                        text: params?.cursor ? "Second reply" : "First request",
                      },
                    },
                  ],
              nextCursor: params?.cursor ? undefined : "second",
            }
          : {},
    );
    initializeHelperApi({ jsonrpcCall, jsonrpcNotify: vi.fn() });
    const rows = [
      {
        id: "other",
        workspacePath: "/workspace",
        title: "Older conversation",
        metadata: {
          subagents: [{ key: "codex:worker", title: "Old worker", status: "completed" }],
        },
      },
    ];
    const view = render(Harness, {
      props: {
        events: [],
        rows,
        loadOlder,
        splitsCache: new DesktopSplitsCache(),
        workspace: { layoutKey: 'workspace:["local","/workspace"]' },
      },
    });
    await fireEvent.click(screen.getByRole("tab", { name: "Workspace home" }));
    await fireEvent.click(await screen.findByRole("button", { name: "Old worker" }));
    await waitFor(() =>
      expect(jsonrpcCall).toHaveBeenCalledWith("camber/conversation/readSubagent", {
        conversationId: "other",
        threadId: "worker",
        cursor: "second",
      }),
    );
    expect(await screen.findByText("First request")).toBeVisible();
    expect(await screen.findByText("Second reply")).toBeVisible();
    await fireEvent.click(
      screen.getByRole("button", { name: "Load earlier history to find this subagent" }),
    );
    expect(loadOlder).toHaveBeenCalledOnce();
    await view.rerender({
      events: [
        {
          eventKind: "tool_call",
          toolCallId: "start",
          title: "Start",
          status: "completed",
          _meta: {
            codex: {
              subagent: { threadId: "worker", path: "/root/reviewer", activity: "completed" },
            },
          },
        },
      ],
    });
    expect(await screen.findByRole("textbox", { name: "Follow up with reviewer" })).toBeVisible();
    await waitFor(() =>
      expect(jsonrpcCall).toHaveBeenCalledWith("camber/conversation/readSubagent", {
        conversationId: "other",
        threadId: "worker",
        cursor: "second",
        knownRevision: "second",
      }),
    );
    expect(screen.getByText("First request")).toBeVisible();
    expect(screen.getByText("Second reply")).toBeVisible();
  });

  it("recovers nested history and follows Codex activity in the transcript and background tab", async () => {
    const loadOlder = vi.fn().mockResolvedValue(undefined);
    let status = "completed";
    let failParent = false;
    const sendPrompt = vi.fn(async (_text: string) => {
      status = "inProgress";
      return null;
    });
    const jsonrpcCall = vi.fn(async (method: string, params?: { threadId?: string }) => {
      if (
        method === "camber/conversation/readSubagent" &&
        params?.threadId === "worker" &&
        failParent
      ) {
        failParent = false;
        throw new Error("Transient parent read error");
      }
      return method !== "camber/conversation/readSubagent"
        ? {}
        : {
            updates:
              params?.threadId === "worker"
                ? [
                    {
                      sessionUpdate: "tool_call",
                      toolCallId: "nested",
                      title: "Started",
                      status: "completed",
                      _meta: {
                        "camber/codexTurnId": "nested-turn",
                        "camber/codexTurnStatus": status,
                        codex: {
                          subagent: {
                            threadId: "nested-worker",
                            path: "/root/worker/researcher",
                            activity: "started",
                          },
                        },
                      },
                    },
                  ]
                : [
                    {
                      sessionUpdate: "agent_message_chunk",
                      messageId: "result",
                      _meta: { "camber/codexTurnId": "follow-up-turn" },
                      content: {
                        type: "text",
                        text: status === "inProgress" ? "Follow-up findings" : "Nested findings",
                      },
                    },
                  ],
          };
    });
    initializeHelperApi({ jsonrpcCall, jsonrpcNotify: vi.fn() });
    const view = render(Harness, {
      props: {
        sendPrompt,
        events: [
          {
            eventKind: "tool_call",
            toolCallId: "late",
            title: "Completed",
            status: "completed",
            _meta: {
              codex: {
                subagent: { threadId: "worker", path: "/root/worker", activity: "completed" },
              },
            },
          },
        ],
        loadOlder,
        splitsCache: new DesktopSplitsCache(),
        workspace: { layoutKey: 'workspace:["local","/workspace"]' },
        rows: [{ id: "other", workspacePath: "/workspace", title: "Other" }],
      },
    });
    await fireEvent.click(screen.getByRole("tab", { name: "Workspace home" }));
    await fireEvent.click(await screen.findByRole("button", { name: "worker" }));
    // A later activity supplies a reference but not the original prompt.
    await fireEvent.click(
      await screen.findByRole("button", { name: "Load earlier history to find this subagent" }),
    );
    expect(loadOlder).toHaveBeenCalledOnce();
    await fireEvent.click(await screen.findByRole("button", { name: /1 step/ }));
    failParent = true;
    await fireEvent.click(
      await screen.findByRole("button", {
        name: /Open subagent transcript: researcher, Completed/,
      }),
    );
    expect(await screen.findByText("Nested findings")).toBeVisible();
    const input = await screen.findByRole(
      "textbox",
      { name: "Follow up with researcher" },
      { timeout: 3000 },
    );
    expect(input).toBeVisible();
    expect(failParent).toBe(false);
    expect(jsonrpcCall).toHaveBeenCalledWith("camber/conversation/readSubagent", {
      conversationId: "other",
      threadId: "nested-worker",
    });
    const tab = within(screen.getByRole("tab", { name: "researcher" }));
    expect(tab.queryByTestId("desktop-subagent-tab-status")).toBeNull();
    await fireEvent.input(input, { target: { value: "Dig deeper" } });
    await fireEvent.keyDown(input, { key: "Enter" });
    expect(await screen.findByText("Follow-up findings")).toBeVisible();
    expect(tab.getByTestId("desktop-subagent-tab-status")).toHaveAttribute(
      "data-status",
      "working",
    );
    // A direct send from the root is absent from the intermediate thread.
    await view.rerender({
      events: [
        {
          eventKind: "user_message",
          messageId: "follow-up",
          content: [{ type: "text", text: sendPrompt.mock.calls[0]![0] }],
        },
        ...["interacted", "completed"].map(
          (activity): SessionEvent => ({
            eventKind: "tool_call",
            toolCallId: "subagent-" + activity + "-follow-up-turn",
            title: activity,
            status: "completed",
            _meta: { codex: { subagent: { threadId: "nested-worker", activity } } },
          }),
        ),
      ],
    });
    expect(await screen.findByText("Dig deeper")).toBeVisible();
    await fireEvent.click(screen.getByRole("tab", { name: "Workspace home" }));
    status = "interrupted";
    await view.rerender({
      events: [
        {
          eventKind: "tool_call",
          toolCallId: "followup-done",
          title: "Completed",
          status: "completed",
          _meta: {
            codex: {
              subagent: { threadId: "worker", path: "/root/worker", activity: "completed" },
            },
          },
        },
      ],
    });
    await waitFor(() =>
      expect(tab.getByTestId("desktop-subagent-tab-status")).toHaveAttribute(
        "data-status",
        "unread",
      ),
    );
    await fireEvent.click(screen.getByRole("tab", { name: "researcher" }));
    await fireEvent.click(screen.getByRole("tab", { name: "Workspace home" }));
    expect(tab.queryByTestId("desktop-subagent-tab-status")).toBeNull();
    const direct = (activity: string): SessionEvent => ({
      eventKind: "tool_call",
      toolCallId: "subagent-" + activity + "-direct",
      title: activity,
      status: activity === "interacted" ? "in_progress" : "completed",
      _meta: { codex: { subagent: { threadId: "nested-worker", activity } } },
    });
    await view.rerender({ events: [direct("interacted")] });
    expect(tab.getByTestId("desktop-subagent-tab-status")).toHaveAttribute(
      "data-status",
      "working",
    );
    await view.rerender({ events: [direct("completed")] });
    expect(tab.getByTestId("desktop-subagent-tab-status")).toHaveAttribute("data-status", "unread");
    await fireEvent.click(screen.getByRole("tab", { name: "researcher" }));
    await fireEvent.click(screen.getByRole("tab", { name: "Workspace home" }));
    await view.rerender({ workspace: { layoutKey: "another-conversation" } });
    await view.rerender({ workspace: { layoutKey: 'workspace:["local","/workspace"]' } });
    const restored = await screen.findByRole("tab", { name: "researcher" });
    expect(restored).toHaveAttribute("aria-selected", "false");
    expect(within(restored).queryByTestId("desktop-subagent-tab-status")).toBeNull();
  });

  it("opens a nested Claude delegation under the source conversation from Home", async () => {
    const events: SessionEvent[] = [
      ...claudeEvents("completed"),
      {
        eventKind: "tool_call",
        toolCallId: "nested",
        title: "Nested",
        status: "completed",
        rawInput: { description: "Nested reviewer" },
        _meta: { claudeCode: { toolName: "Task", subagent: true, parentToolUseId: "task-auth" } },
      },
    ];
    const splitsCache = new DesktopSplitsCache();
    const layoutKey = 'workspace:["local","/workspace"]';
    render(Harness, {
      props: {
        events,
        splitsCache,
        workspace: { layoutKey },
        rows: [{ id: "other", workspacePath: "/workspace", title: "Other" }],
      },
    });
    await fireEvent.click(screen.getByRole("tab", { name: "Workspace home" }));
    await fireEvent.click(await screen.findByRole("button", { name: "Auth researcher" }));
    await fireEvent.click(
      await screen.findByRole("button", { name: /Open subagent transcript: Nested reviewer/ }),
    );
    expect(Object.values(splitsCache.get(layoutKey)!.descriptors)).toContainEqual(
      expect.objectContaining({
        kind: "subagent-chat",
        conversationId: "other",
        subagentKey: "claude:nested",
      }),
    );
  });

  it("reads a native transcript only when selecting the child and reuses the background tab", async () => {
    const sendPrompt = vi.fn().mockResolvedValue(null);
    const activity = (kind: string, toolCallId = kind): SessionEvent => ({
      eventKind: "tool_call",
      toolCallId,
      title: kind,
      status: "completed",
      _meta: {
        codex: { subagent: { threadId: "worker", path: "/root/reviewer", activity: kind } },
      },
    });
    const events = [activity("started"), activity("completed")];
    const jsonrpcCall = vi.fn(async (method: string) =>
      method === "camber/conversation/readSubagent"
        ? {
            updates: [
              {
                sessionUpdate: "agent_message_chunk",
                messageId: "a",
                content: { type: "text", text: "First child reply" },
              },
              ...(sendPrompt.mock.calls.length
                ? [
                    {
                      sessionUpdate: "agent_message_chunk",
                      messageId: "b",
                      _meta: { "camber/codexTurnId": "second" },
                      content: { type: "text", text: "Second child reply" },
                    },
                  ]
                : []),
            ],
          }
        : {},
    );
    initializeHelperApi({ jsonrpcCall, jsonrpcNotify: vi.fn() });
    const splitsCache = new DesktopSplitsCache();
    const layoutKey = 'workspace:["local","/workspace"]';
    const view = render(Harness, {
      props: {
        workspace: { layoutKey },
        splitsCache,
        rows: [{ id: "other", workspacePath: "/workspace", title: "Other conversation" }],
        sendPrompt,
        events,
      },
    });
    const home = screen.getByRole("tab", { name: "Workspace home" });
    await fireEvent.click(home);
    const disclosure = await screen.findByRole("button", {
      name: "1 subagent for Other conversation",
    });
    expect(disclosure).toHaveAttribute("aria-expanded", "true");
    const button = await screen.findByRole("button", { name: "reviewer" });
    await fireEvent.click(button, { metaKey: true });
    expect(home).toHaveAttribute("aria-selected", "true");
    const tab = await screen.findByRole("tab", { name: "reviewer" });
    expect(tab).toHaveAttribute("aria-selected", "false");
    expect(jsonrpcCall).not.toHaveBeenCalledWith(
      "camber/conversation/readSubagent",
      expect.anything(),
    );
    await fireEvent.click(button);
    expect(tab).toHaveAttribute("aria-selected", "true");
    expect(await screen.findByText("First child reply")).toBeVisible();
    expect(jsonrpcCall).toHaveBeenCalledWith("camber/conversation/readSubagent", {
      conversationId: "other",
      threadId: "worker",
    });
    expect(screen.queryByRole("list", { name: "Subagent activity" })).toBeNull();
    const input = screen.getByRole("textbox", { name: "Follow up with reviewer" });
    await fireEvent.click(screen.getByRole("button", { name: "Ask for task summary" }));
    expect((input as HTMLTextAreaElement).value).toContain("original assignment");
    expect(sendPrompt).not.toHaveBeenCalled();
    await fireEvent.input(input, { target: { value: "Check the second case." } });
    await fireEvent.keyDown(input, { key: "Enter", shiftKey: true });
    expect(sendPrompt).not.toHaveBeenCalled();
    await fireEvent.keyDown(input, { key: "Enter" });
    expect(sendPrompt).toHaveBeenCalledExactlyOnceWith(
      expect.stringMatching(
        /existing Codex subagent "\/root\/reviewer" .*worker.*\n\nCheck the second case\.$/,
      ),
    );
    await waitFor(() => expect(input).toHaveValue(""));
    await view.rerender({
      events: [
        ...events,
        {
          eventKind: "user_message",
          messageId: "p",
          content: [{ type: "text", text: sendPrompt.mock.calls[0]![0] }],
        },
        activity("interacted"),
        activity("completed", "subagent-completed-second"),
      ],
    });
    const secondReply = await screen.findByText("Second child reply");
    const followUp = await screen.findByText("Check the second case.");
    expect(
      followUp.compareDocumentPosition(secondReply) & Node.DOCUMENT_POSITION_FOLLOWING,
    ).toBeTruthy();
    expect(screen.getByRole("button", { name: "Ask for task summary" })).toBeVisible();
    const tabs = Object.values(splitsCache.get(layoutKey)!.descriptors).filter(
      (d) => d.kind === "subagent-chat",
    );
    expect(tabs).toEqual([
      {
        kind: "subagent-chat",
        conversationId: "other",
        subagentKey: "codex:worker",
        title: "reviewer",
      },
    ]);
    await fireEvent.click(home);
    const group = { name: "1 subagent for Other conversation" };
    await fireEvent.click(await screen.findByRole("button", group));
    await fireEvent.click(tab);
    await fireEvent.click(home);
    expect(await screen.findByRole("button", group)).toHaveAttribute("aria-expanded", "false");
  });

  it("shows the delegated Claude input and queues a follow-up through the busy parent", async () => {
    const enqueuePrompt = vi.fn().mockResolvedValueOnce(false).mockResolvedValueOnce(true);
    render(Harness, {
      props: {
        events: claudeEvents("in_progress"),
        splitsCache: new DesktopSplitsCache(),
        enqueuePrompt,
      },
    });
    await fireEvent.click(
      await screen.findByRole("button", {
        name: "Open subagent transcript: Auth researcher, Running",
      }),
    );
    expect(await screen.findByText("Investigate authentication")).toBeVisible();
    expect(screen.queryByRole("button", { name: "Ask for task summary" })).toBeNull();
    const input = screen.getByRole("textbox", { name: "Follow up with Auth researcher" });
    await fireEvent.input(input, { target: { value: "Any progress?" } });
    await fireEvent.click(screen.getByRole("button", { name: "Queue follow-up" }));
    expect(enqueuePrompt).toHaveBeenCalledExactlyOnceWith(
      expect.objectContaining({
        text: expect.stringMatching(/existing Claude subagent .*task-auth.*\n\nAny progress\?$/),
      }),
    );
    expect(await screen.findByRole("alert")).toHaveTextContent("Could not queue follow-up");
    expect(input).toHaveValue("Any progress?");
    await fireEvent.click(screen.getByRole("button", { name: "Queue follow-up" }));
    await waitFor(() => expect(input).toHaveValue(""));
    expect(screen.queryByRole("alert")).toBeNull();
  });

  it("restores the chat tab's visible state when reselected after a subagent tab", async () => {
    const splitsCache = new DesktopSplitsCache();
    render(Harness, { props: { events: claudeEvents("in_progress"), splitsCache } });

    expect(screen.getByTestId("chat-mark-read")).toHaveAttribute("data-mark-read", "true");

    await fireEvent.click(
      await screen.findByRole("button", {
        name: "Open subagent transcript: Auth researcher, Running",
      }),
    );
    await waitFor(() =>
      expect(screen.getByTestId("chat-mark-read")).toHaveAttribute("data-mark-read", "false"),
    );

    await fireEvent.click(screen.getByRole("tab", { name: "New conversation" }));
    await waitFor(() =>
      expect(screen.getByTestId("chat-mark-read")).toHaveAttribute("data-mark-read", "true"),
    );
  });

  it("returns from a third tab to the running chat that opened it", async () => {
    const splitsCache = new DesktopSplitsCache();
    const view = render(Harness, { props: { events: claudeEvents("in_progress"), splitsCache } });
    const open = (path: string) =>
      window.dispatchEvent(new CustomEvent("camber:desktop-open-file-tab", { detail: { path } }));
    open("/workspace/one.png");
    await screen.findByRole("tab", { name: "one.png" });
    const chat = screen.getByRole("tab", { name: "New conversation" });
    await fireEvent.click(chat);
    open("/workspace/two.png");
    await screen.findByRole("tab", { name: "two.png" });
    await view.rerender({ events: claudeEvents("in_progress", true) });
    await fireEvent.click(screen.getByRole("button", { name: "Close two.png" }));
    expect(chat).toHaveAttribute("aria-selected", "true");
    expect(screen.getByTestId("chat-mark-read")).toHaveAttribute("data-mark-read", "true");
  });

  it("keeps the previously visible file selected when a chat closes and its successor syncs", async () => {
    const splitsCache = new DesktopSplitsCache();
    const onActiveConversationIdChange = vi.fn();
    const view = render(Harness, {
      props: { events: [], splitsCache, onActiveConversationIdChange },
    });
    window.dispatchEvent(
      new CustomEvent("camber:desktop-open-file-tab", { detail: { path: "/workspace/image.png" } }),
    );
    const image = await screen.findByRole("tab", { name: "image.png" });
    await view.rerender({ activeConversationId: "second" });
    expect(image).toHaveAttribute("aria-selected", "false");
    window.dispatchEvent(
      new KeyboardEvent("keydown", { key: "w", metaKey: true, cancelable: true }),
    );
    await waitFor(() =>
      expect(onActiveConversationIdChange).toHaveBeenLastCalledWith("conversation-test"),
    );
    await view.rerender({ activeConversationId: "conversation-test" });
    expect(image).toHaveAttribute("aria-selected", "true");
    await waitFor(() => expect(screen.getByText("/workspace/image.png")).toHaveFocus());
    await view.rerender({ conversationFocusToken: 1 });
    expect(image).toHaveAttribute("aria-selected", "false");
  });

  it("keeps the image selected across workspace refreshes until the chat is explicitly requested", async () => {
    const splitsCache = new DesktopSplitsCache();
    const workspace = { layoutKey: "conversation-test" };
    const view = render(Harness, { props: { events: [], splitsCache, workspace } });
    window.dispatchEvent(
      new CustomEvent("camber:desktop-open-file-tab", { detail: { path: "/workspace/image.png" } }),
    );
    const image = await screen.findByRole("tab", { name: "image.png" });
    expect(image).toHaveAttribute("aria-selected", "true");

    for (const events of [
      claudeEvents("in_progress"),
      claudeEvents("in_progress", true),
      claudeEvents("completed"),
    ]) {
      await view.rerender({ workspace: { ...workspace }, events });
      expect(image).toHaveAttribute("aria-selected", "true");
      expect(screen.getByTestId("chat-mark-read")).toHaveAttribute("data-mark-read", "false");
    }

    await view.rerender({ conversationFocusToken: 1 });
    expect(screen.getByRole("tab", { name: "New conversation" })).toHaveAttribute(
      "aria-selected",
      "true",
    );
  });

  it("returns keyboard focus to the file viewer after switching conversations", async () => {
    const previous = get(appState);
    try {
      appState.set({ ...previous, isEditorFocused: true });
      const view = render(Harness, {
        props: { events: [], splitsCache: new DesktopSplitsCache() },
      });
      window.dispatchEvent(
        new CustomEvent("camber:desktop-open-file-tab", {
          detail: { path: "/workspace/main.ts" },
        }),
      );
      const viewer = await screen.findByText("/workspace/main.ts");
      viewer.focus();
      expect(viewer).toHaveFocus();
      await view.rerender({ workspace: { layoutKey: "another-conversation" } });
      await waitFor(() => expect(screen.queryByText("/workspace/main.ts")).toBeNull());
      await view.rerender({ workspace: { layoutKey: "conversation-test" } });
      await waitFor(() => expect(screen.getByText("/workspace/main.ts")).toHaveFocus());
    } finally {
      appState.set(previous);
    }
  });

  it("honors a sidebar chat click once when switching back to a mounted host's cache", async () => {
    const splitsCache = new DesktopSplitsCache();
    const mount = (conversationFocusToken: number) =>
      render(Harness, { props: { events: [], splitsCache, conversationFocusToken } });
    const openFile = async () => {
      window.dispatchEvent(
        new CustomEvent("camber:desktop-open-file-tab", { detail: { path: "/workspace/main.ts" } }),
      );
      await screen.findByText("/workspace/main.ts");
    };
    const first = mount(0);
    await openFile();
    first.unmount();
    const next = mount(1);
    await waitFor(() =>
      expect(screen.getByRole("tab", { name: "New conversation" })).toHaveAttribute(
        "aria-selected",
        "true",
      ),
    );
    await openFile();
    next.unmount();
    mount(1);
    expect(await screen.findByText("/workspace/main.ts")).toBeInTheDocument();
  });

  it("waits for confirmation before closing a modified file tab", async () => {
    const splitsCache = new DesktopSplitsCache();
    render(Harness, { props: { events: [], splitsCache } });
    window.dispatchEvent(
      new CustomEvent("camber:desktop-open-file-tab", {
        detail: { path: "/workspace/main.ts" },
      }),
    );
    await screen.findByText("/workspace/main.ts");
    await fireEvent.click(screen.getByRole("button", { name: "Modify file" }));
    const entry = splitsCache.get("conversation-test")!;
    const tabId = entry.mainController.allTabIds.find(
      (id) => entry.descriptors[id]?.kind === "file",
    )!;
    const edit = entry.fileEdits!.get(tabId)!;
    edit.confirmClose = vi.fn().mockResolvedValueOnce(false).mockResolvedValueOnce(true);

    const close = await screen.findByRole("button", { name: "Close main.ts, modified" });
    await fireEvent.click(close);
    await waitFor(() => expect(edit.confirmClose).toHaveBeenCalledTimes(1));
    expect(screen.getByText("/workspace/main.ts")).toBeInTheDocument();

    await fireEvent.click(close);
    await waitFor(() => expect(screen.queryByText("/workspace/main.ts")).toBeNull());
    expect(edit.confirmClose).toHaveBeenCalledTimes(2);
    expect(entry.lastClosedTab?.tab.isDirty).toBe(false);
  });

  it("creates, deduplicates, updates, closes, and reopens a Claude transcript tab", async () => {
    const splitsCache = new DesktopSplitsCache();
    const view = render(Harness, {
      props: { events: claudeEvents("in_progress"), splitsCache },
    });

    await fireEvent.click(
      await screen.findByRole("button", {
        name: "Open subagent transcript: Auth researcher, Running",
      }),
    );

    expect(screen.getByTestId("desktop-chat-tab-status")).toHaveAttribute("data-status", "working");
    let subagentTab = await screen.findByRole("tab", { name: "Auth researcher" });
    expect(subagentTab).toHaveAttribute("aria-selected", "true");
    expect(within(subagentTab).getByTestId("desktop-subagent-tab-status")).toHaveAttribute(
      "data-status",
      "working",
    );
    const visibleIcon = subagentTab.querySelector<HTMLElement>(
      '.desktop-chat-tab-icon > span[style*="claude.svg"]',
    );
    expect(visibleIcon).toBeInTheDocument();
    expect(visibleIcon).toHaveClass("text-[#d97757]");
    expect(screen.getByRole("button", { name: "Close Auth researcher" })).toBeInTheDocument();

    await fireEvent.click(screen.getByRole("tab", { name: "New conversation" }));
    await fireEvent.click(
      screen.getByRole("button", {
        name: "Open subagent transcript: Auth researcher, Running",
      }),
    );
    expect(screen.getAllByRole("tab", { name: "Auth researcher" })).toHaveLength(1);
    expect(subagentDescriptors(splitsCache)).toHaveLength(1);

    await fireEvent.click(screen.getByRole("tab", { name: "New conversation" }));
    await view.rerender({ events: claudeEvents("in_progress", true) });
    await waitFor(() =>
      expect(screen.getByTestId("desktop-subagent-tab-status")).toHaveAttribute(
        "data-status",
        "working",
      ),
    );

    await view.rerender({ events: claudeEvents("completed", true) });
    await waitFor(() =>
      expect(screen.getByTestId("desktop-subagent-tab-status")).toHaveAttribute(
        "data-status",
        "unread",
      ),
    );

    await fireEvent.click(screen.getByRole("button", { name: "Close Auth researcher" }));
    await waitFor(() =>
      expect(screen.queryByRole("tab", { name: "Auth researcher" })).not.toBeInTheDocument(),
    );

    window.dispatchEvent(new CustomEvent("camber:desktop-reopen-closed-tab"));
    subagentTab = await screen.findByRole("tab", { name: "Auth researcher" });
    expect(subagentTab).toHaveAttribute("aria-selected", "true");
    expect(
      subagentTab.querySelector('.desktop-chat-tab-icon > span[style*="claude.svg"]'),
    ).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Close Auth researcher" })).toBeInTheDocument();
    expect(subagentDescriptors(splitsCache)).toHaveLength(1);
  });
});

function claudeEvents(status: "in_progress" | "completed", withUpdate = false): SessionEvent[] {
  return [
    {
      eventKind: "tool_call",
      toolCallId: "task-auth",
      title: "Research auth",
      status,
      rawInput: { prompt: "Investigate authentication", description: "Auth researcher" },
      _meta: { claudeCode: { toolName: "Task", subagent: true } },
    },
    {
      eventKind: "agent_message",
      messageId: null,
      content: [{ type: "text", text: "The child transcript is here." }],
      _meta: { claudeCode: { parentToolUseId: "task-auth" } },
    },
    ...(withUpdate
      ? ([
          {
            eventKind: "agent_message",
            messageId: null,
            content: [{ type: "text", text: "The child transcript was updated." }],
            _meta: { claudeCode: { parentToolUseId: "task-auth" } },
          },
        ] satisfies SessionEvent[])
      : []),
  ];
}

function subagentDescriptors(splitsCache: DesktopSplitsCache) {
  const entry = splitsCache.get("conversation-test");
  return Object.values(entry?.descriptors ?? {}).filter(
    (descriptor) => descriptor.kind === "subagent-chat",
  );
}
