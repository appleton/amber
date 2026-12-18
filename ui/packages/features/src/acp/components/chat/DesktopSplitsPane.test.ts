import { initializeStatefulModule as initializeHelperApi } from "@camber/helperapi";
import { fireEvent, render, screen, waitFor, within } from "@testing-library/svelte";
import { get, writable } from "svelte/store";
import { beforeAll, beforeEach, describe, expect, it, vi } from "vitest";
import { appState } from "../../hostAdapter";
import { initializeStatefulModule } from "../../hostRpc";
import type { SessionEvent } from "../../types";
import { DesktopSplitsCache } from "./desktopSplitsCache";
import Harness from "./DesktopSplitsPane.test.svelte";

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

  it("protects the last tab in each split and allows closing a sibling chat", async () => {
    const splitsCache = new DesktopSplitsCache();
    const onNewWorkspaceDraft = vi.fn();
    const onActiveConversationIdChange = vi.fn();
    const view = render(Harness, {
      props: { events: [], splitsCache, onActiveConversationIdChange, onNewWorkspaceDraft },
    });
    const entry = splitsCache.get("conversation-test")!;
    const controller = entry.mainController;
    const first = controller.allTabIds[0]!;
    const closeButtons = () => view.container.querySelectorAll(".splits-close");
    expect(closeButtons()).toHaveLength(0);
    await view.rerender({ activeConversationId: "second" });
    await waitFor(() => expect(closeButtons()).toHaveLength(2));
    const second = controller.allTabIds[1]!;
    expect(entry.descriptors[second]).toEqual({ kind: "chat", conversationId: "second" });
    await view.rerender({ activeConversationId: "conversation-test" });
    expect(controller.allTabIds).toHaveLength(2);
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
    expect(closeButtons()).toHaveLength(0);
    const shortcut = new KeyboardEvent("keydown", { key: "w", metaKey: true, cancelable: true });
    window.dispatchEvent(shortcut);
    expect(shortcut.defaultPrevented).toBe(true);
    expect(controller.tabs(other).map((tab) => tab.id)).toEqual([second]);
    expect(controller.moveTab(second, other, main)).toBe(true);
    controller.selectTab(second);
    expect(controller.closeTab(second)).toBe(true);
    await waitFor(() =>
      expect(onActiveConversationIdChange).toHaveBeenLastCalledWith("conversation-test"),
    );
    expect(onNewWorkspaceDraft).not.toHaveBeenCalled();
    await view.rerender({ activeConversationId: "conversation-test" });
    expect(controller.closeTab(first)).toBe(false);
    expect(closeButtons()).toHaveLength(0);
    expect(onNewWorkspaceDraft).not.toHaveBeenCalled();

    window.dispatchEvent(
      new CustomEvent("camber:desktop-open-file-tab", { detail: { path: "/workspace/main.ts" } }),
    );
    await screen.findByText("/workspace/main.ts");
    expect(controller.closeTab(first)).toBe(true);
    await waitFor(() => expect(onNewWorkspaceDraft).toHaveBeenCalledTimes(1));
    await view.rerender({ activeConversationId: "fresh" });
    expect(Object.values(entry.descriptors).filter((d) => d.kind === "chat")).toEqual([
      { kind: "chat", conversationId: "fresh" },
    ]);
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
    const draftTab = controller.allTabIds[1]!;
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
    expect(controller.allTabIds).toHaveLength(2);
    expect(entry.descriptors[draftTab]).toEqual({ kind: "chat", conversationId: "other" });
    expect(controller.selectedTab(split)?.id).toBe(draftTab);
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
    const state = writable({ ...local, environment: { ...local.environment, isRemote: true } });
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
    expect(remoteSend).toHaveBeenCalledWith("jsonrpc", [
      "camber/git/status",
      { path: "/workspace" },
    ]);
    expect(localCall).not.toHaveBeenCalledWith("camber/git/status", expect.anything());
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
      await view.rerender({ layoutKey: "another-conversation" });
      await waitFor(() => expect(screen.queryByText("/workspace/main.ts")).toBeNull());
      await view.rerender({ layoutKey: "conversation-test" });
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
