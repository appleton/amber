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

  it("keeps the standard chat tab label when a remote conversation title changes", async () => {
    const previous = get(appState);
    try {
      appState.set({ ...previous, environment: { ...previous.environment, isRemote: true } });
      const splitsCache = new DesktopSplitsCache();
      const view = render(Harness, { props: { events: [], splitsCache } });
      expect(await screen.findByRole("tab", { name: "Chatting with Claude" })).toBeInTheDocument();
      await view.rerender({ title: "Review the build" });
      expect(await screen.findByRole("tab", { name: "Chatting with Claude" })).toBeInTheDocument();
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

    await fireEvent.click(screen.getByRole("tab", { name: "Chatting with Claude" }));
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

    let subagentTab = await screen.findByRole("tab", { name: "Auth researcher" });
    expect(subagentTab).toHaveAttribute("aria-selected", "true");
    expect(within(subagentTab).getByTestId("desktop-subagent-tab-status")).toHaveAttribute(
      "data-status",
      "waiting",
    );
    const visibleIcon = subagentTab.querySelector<HTMLElement>(
      '.desktop-chat-tab-icon > span[style*="claude.svg"]',
    );
    expect(visibleIcon).toBeInTheDocument();
    expect(visibleIcon).toHaveClass("text-[#d97757]");
    expect(screen.getByRole("button", { name: "Close Auth researcher" })).toBeInTheDocument();

    await fireEvent.click(screen.getByRole("tab", { name: "Chatting with Claude" }));
    await fireEvent.click(
      screen.getByRole("button", {
        name: "Open subagent transcript: Auth researcher, Running",
      }),
    );
    expect(screen.getAllByRole("tab", { name: "Auth researcher" })).toHaveLength(1);
    expect(subagentDescriptors(splitsCache)).toHaveLength(1);

    await fireEvent.click(screen.getByRole("tab", { name: "Chatting with Claude" }));
    await view.rerender({ events: claudeEvents("in_progress", true) });
    await waitFor(() =>
      expect(screen.getByTestId("desktop-subagent-tab-status")).toHaveAttribute(
        "data-status",
        "waiting",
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
