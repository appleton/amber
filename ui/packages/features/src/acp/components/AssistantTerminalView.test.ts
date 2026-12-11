import type { AssistantTerminalTab } from "@camber/rpc";
import { render, waitFor } from "@testing-library/svelte";
import { FitAddon } from "@xterm/addon-fit";
import { Terminal } from "@xterm/xterm";
import { tick, type ComponentProps } from "svelte";
import {
  afterEach,
  beforeAll,
  beforeEach,
  describe,
  expect,
  it,
  vi,
  type MockInstance,
} from "vitest";
import { AssistantTerminalRepositoryWriter } from "../features/AssistantTerminalRepository.svelte";
import { initializeStatefulModule } from "../hostRpc";
import Harness from "./AssistantTerminalView.test.svelte";

// Capability queries a TUI typically sends at startup. xterm answers each of
// them through onData when they are parsed.
const CAPABILITY_QUERIES = "\x1b[c\x1b[?2026$p\x1b]11;?\x07";
// DSR "report device status" — xterm replies "\x1b[0n". Sent through the live
// path after a replay, its reply doubles as a barrier: xterm parses writes in
// order, so once this reply arrives the replayed buffer has been fully parsed.
const LIVE_PROBE = "\x1b[5n";
const LIVE_PROBE_REPLY = "\x1b[0n";

describe("AssistantTerminalView", () => {
  let hostMessageSender: ReturnType<typeof vi.fn>;
  let focusTerminal: MockInstance<Terminal["focus"]>;
  let notifyResize: () => void;

  beforeAll(() => {
    vi.stubGlobal(
      "ResizeObserver",
      vi.fn().mockImplementation((callback: ResizeObserverCallback) => {
        const observer = { observe: vi.fn(), unobserve: vi.fn(), disconnect: vi.fn() };
        notifyResize = () => callback([], observer);
        return observer;
      }),
    );
    vi.stubGlobal("requestAnimationFrame", (callback: FrameRequestCallback) => {
      window.setTimeout(() => callback(performance.now()), 0);
      return 0;
    });
    // jsdom cannot host xterm's renderer, but the parser (and its onData query
    // replies) runs fine without a mounted element.
    vi.spyOn(Terminal.prototype, "open").mockImplementation(() => {});
    focusTerminal = vi.spyOn(Terminal.prototype, "focus").mockImplementation(() => {});
  });

  beforeEach(() => {
    hostMessageSender = vi.fn().mockResolvedValue(undefined);
    initializeStatefulModule(hostMessageSender);
    focusTerminal.mockClear();
  });

  function makeRepo(tabId: string, buffer: string) {
    const repo = new AssistantTerminalRepositoryWriter();
    const tab: AssistantTerminalTab = {
      id: tabId,
      title: "zsh",
      cwd: "/workspace",
      worktreePath: "/workspace",
      createdAt: new Date().toISOString(),
    };
    repo.tabs = [tab];
    repo.buffers = { [tabId]: buffer };
    repo.bufferStartOffsets = { [tabId]: 0 };
    return repo;
  }

  function ptyWrites() {
    return hostMessageSender.mock.calls.filter(([method]) => method === "writeAssistantTerminal");
  }

  it("does not send xterm's replies to replayed capability queries back to the PTY", async () => {
    const repo = makeRepo("t1", `$ claude\r\n${CAPABILITY_QUERIES}`);
    hostMessageSender.mockResolvedValueOnce([{ ...repo.tabs[0], buffer: repo.buffers.t1 }]);
    delete repo.buffers.t1;
    await repo.setWorktreePath("/workspace");
    render(Harness, { props: { repo, terminalId: "t1" } });
    await waitFor(() =>
      expect(hostMessageSender).toHaveBeenCalledWith("resizeAssistantTerminal", expect.anything()),
    );

    repo.terminalDidWrite("t1", LIVE_PROBE);
    await waitFor(() => expect(ptyWrites()).toHaveLength(1));

    // Only the live probe's reply reached the PTY — the replies to the three
    // replayed queries were suppressed.
    expect(ptyWrites()).toEqual([["writeAssistantTerminal", ["t1", LIVE_PROBE_REPLY]]]);
  });

  it("renders device-code output without accepting input", async () => {
    const repo = makeRepo("t1", "EXAMPLE-CODE");
    render(Harness, { props: { repo, terminalId: "t1", readOnly: true } });
    await waitFor(() =>
      expect(hostMessageSender).toHaveBeenCalledWith("resizeAssistantTerminal", expect.anything()),
    );
    const terminal = vi.mocked(Terminal.prototype.open).mock.contexts.at(-1);
    if (!(terminal instanceof Terminal)) throw new Error("Expected xterm to be open");
    await waitFor(() =>
      expect(terminal.buffer.active.getLine(0)?.translateToString(true)).toBe("EXAMPLE-CODE"),
    );
    expect(terminal.options.cursorInactiveStyle).toBe("none");
    expect(terminal.options.cursorBlink).toBe(false);
    terminal.input("x");
    expect(ptyWrites()).toEqual([]);
  });

  it("answers a startup query once across two views and a remount", async () => {
    const repo = makeRepo("t1", "");
    await repo.resize("previous", 191, 53);
    hostMessageSender.mockResolvedValueOnce(repo.tabs[0]);
    await repo.createTab("/workspace");
    repo.terminalDidWrite("t1", "\x1b[0c");
    const props = { repo, terminalId: "t1" };
    const first = render(Harness, { props });
    const second = render(Harness, { props });
    await waitFor(() => expect(ptyWrites()).toHaveLength(1));
    expect(ptyWrites()[0]).toEqual(["writeAssistantTerminal", ["t1", "\x1b[?1;2c"]]);
    expect(hostMessageSender).not.toHaveBeenCalledWith("clearAssistantTerminal", expect.anything());
    first.unmount();
    second.unmount();

    repo.terminalDidWrite("t1", LIVE_PROBE);
    render(Harness, { props });
    await waitFor(() => expect(ptyWrites()).toHaveLength(2));
    expect(ptyWrites()[1]).toEqual(["writeAssistantTerminal", ["t1", LIVE_PROBE_REPLY]]);
  });

  it("treats cold-attach scrollback as history and answers the next live query", async () => {
    const repo = makeRepo("t1", "");
    render(Harness, { props: { repo, terminalId: "t1" } });
    repo.terminalDidWrite("t1", CAPABILITY_QUERIES, true);
    repo.terminalDidWrite("t1", LIVE_PROBE);
    await waitFor(() =>
      expect(ptyWrites()).toEqual([["writeAssistantTerminal", ["t1", LIVE_PROBE_REPLY]]]),
    );
  });

  it("coalesces pending output and drops pre-clear bytes before parsing the new prompt", async () => {
    const repo = makeRepo("t1", "");
    const original = Terminal.prototype.write;
    let finish: (() => void) | undefined;
    const writes = vi.spyOn(Terminal.prototype, "write").mockImplementation(function (
      this: Terminal,
      data,
      done,
    ) {
      if (data === "hold") finish = done;
      else original.call(this, data, done);
    });
    try {
      render(Harness, { props: { repo, terminalId: "t1" } });
      repo.terminalDidWrite("t1", "hold");
      await waitFor(() => expect(finish).toBeDefined());
      repo.terminalDidWrite("t1", "obsolete");
      await tick();
      await repo.clear("t1");
      repo.terminalDidWrite("t1", LIVE_PROBE);
      finish?.();
      await waitFor(() => expect(ptyWrites()).toHaveLength(1));
      expect(writes.mock.calls.map(([data]) => data)).toEqual(["hold", LIVE_PROBE]);
    } finally {
      writes.mockRestore();
    }
  });

  describe("focus", () => {
    // requestAnimationFrame is stubbed to a timeout, so a macrotask turn is
    // enough to let any deferred focus land.
    const flushDeferredFocus = () => new Promise((resolve) => window.setTimeout(resolve, 0));

    async function renderAndWaitForTerminal(
      props: Omit<ComponentProps<typeof Harness>, "terminalId">,
    ) {
      const result = render(Harness, { props: { ...props, terminalId: "t1" } });
      await waitFor(() =>
        expect(hostMessageSender).toHaveBeenCalledWith(
          "resizeAssistantTerminal",
          expect.anything(),
        ),
      );
      await flushDeferredFocus();
      return result;
    }

    function addTab(repo: ReturnType<typeof makeRepo>, tabId: string) {
      repo.tabs = [
        ...repo.tabs,
        {
          id: tabId,
          title: "zsh",
          cwd: "/workspace",
          worktreePath: "/workspace",
          createdAt: new Date().toISOString(),
        },
      ];
      repo.buffers = { ...repo.buffers, [tabId]: "$ " };
      repo.bufferStartOffsets = { ...repo.bufferStartOffsets, [tabId]: 0 };
    }

    // Terminal.open is mocked, so the live xterm textarea never mounts; plant
    // a focusable stand-in where it would live to give the view real focus.
    function focusInsideTerminal(view: HTMLElement): HTMLTextAreaElement {
      const host = view.querySelector<HTMLElement>(".terminal-xterm");
      expect(host).not.toBeNull();
      const input = document.createElement("textarea");
      host!.appendChild(input);
      input.focus();
      expect(input).toHaveFocus();
      return input;
    }

    it("does not take focus when it renders without a focus request", async () => {
      const repo = makeRepo("t1", "$ ");
      const { rerender } = await renderAndWaitForTerminal({ repo });

      expect(focusTerminal).not.toHaveBeenCalled();

      // The same view focuses as soon as a request arrives, so it really had
      // finished rendering above — it just declined to take focus unasked.
      await rerender({ repo, terminalId: "t1", focusToken: 1 });
      await waitFor(() => expect(focusTerminal).toHaveBeenCalledTimes(1));
    });

    it("takes focus for a request made before it finished rendering", async () => {
      const repo = makeRepo("t1", "$ ");
      await renderAndWaitForTerminal({ repo, focusToken: 1 });

      await waitFor(() => expect(focusTerminal).toHaveBeenCalledTimes(1));
    });

    it("does not re-take focus when the host retitles the terminal", async () => {
      const repo = makeRepo("t1", "$ ");
      await renderAndWaitForTerminal({ repo, focusToken: 1 });
      await waitFor(() => expect(focusTerminal).toHaveBeenCalledTimes(1));

      // A long-running setup script retitles its terminal as it works, giving
      // `tab` a fresh identity. That used to re-apply the request the terminal
      // opened with and pull focus out of the prompt the user moved on to.
      repo.terminalDidUpdate({ terminalId: "t1", title: "git pull" });
      repo.terminalDidUpdate({ terminalId: "t1", title: "zsh" });
      // Two flushes: the first lets the focus effect run, the second lets any
      // focus it (wrongly) deferred through requestAnimationFrame land — the
      // effect flush schedules that timer after the first flush's own.
      await flushDeferredFocus();
      await flushDeferredFocus();

      expect(focusTerminal).toHaveBeenCalledTimes(1);
    });

    it("leaves focus on the composer through output, resize and remote attach backfill", async () => {
      const repo = makeRepo("t1", "");
      const composer = document.createElement("textarea");
      document.body.append(composer);
      const fit = vi.spyOn(FitAddon.prototype, "fit");
      const write = vi.spyOn(Terminal.prototype, "write");
      try {
        const { container } = await renderAndWaitForTerminal({ repo, focusToken: 1 });
        await waitFor(() => expect(focusTerminal).toHaveBeenCalledTimes(1));
        composer.focus();

        repo.terminalDidWrite("t1", "ordinary output");
        await waitFor(() =>
          expect(write).toHaveBeenCalledWith("ordinary output", expect.anything()),
        );
        const terminal = container.querySelector(".terminal-xterm")!;
        Object.defineProperties(terminal, {
          clientWidth: { value: 400 },
          clientHeight: { value: 200 },
        });
        fit.mockClear();
        notifyResize();
        await waitFor(() => expect(fit).toHaveBeenCalled());

        // RemoteTerminals emits this historical output event on cold reattach.
        repo.terminalDidWrite("t1", "reattached output", true);
        await waitFor(() =>
          expect(write).toHaveBeenCalledWith("reattached output", expect.anything()),
        );
        await flushDeferredFocus();
        expect(composer).toHaveFocus();
        expect(focusTerminal).toHaveBeenCalledTimes(1);
      } finally {
        fit.mockRestore();
        write.mockRestore();
        composer.remove();
      }
    });

    it("hands focus back when a render replaces the terminal the user was typing in", async () => {
      const repo = makeRepo("t1", "$ ");
      addTab(repo, "t2");
      const { container, rerender } = await renderAndWaitForTerminal({ repo });
      expect(focusTerminal).not.toHaveBeenCalled();
      focusInsideTerminal(container);

      // Replacing the rendered tab disposes the xterm the user was typing
      // into, dropping DOM focus to <body>; the completed render must repair
      // that — across the render restart that disposing itself triggers.
      await rerender({ repo, terminalId: "t2" });

      await waitFor(() => expect(focusTerminal).toHaveBeenCalledTimes(1));
    });

    it("keeps focus where the user moved it while a replacement render was in flight", async () => {
      const repo = makeRepo("t1", "$ ");
      addTab(repo, "t2");
      const outside = document.createElement("input");
      document.body.appendChild(outside);
      try {
        const { container, rerender } = await renderAndWaitForTerminal({ repo });
        focusInsideTerminal(container);

        await rerender({ repo, terminalId: "t2" });
        // The user reaches the prompt while the replacement is still
        // rendering; the held-focus debt must not be collected from them.
        outside.focus();

        await waitFor(() =>
          expect(hostMessageSender).toHaveBeenCalledWith(
            "resizeAssistantTerminal",
            expect.arrayContaining(["t2"]),
          ),
        );
        await flushDeferredFocus();
        await flushDeferredFocus();

        expect(focusTerminal).not.toHaveBeenCalled();
        expect(outside).toHaveFocus();
      } finally {
        outside.remove();
      }
    });
  });

  describe("mac text navigation", () => {
    let platformDescriptor: PropertyDescriptor | undefined;

    beforeEach(() => {
      platformDescriptor = Object.getOwnPropertyDescriptor(navigator, "platform");
      Object.defineProperty(navigator, "platform", { value: "MacIntel", configurable: true });
    });

    afterEach(() => {
      if (platformDescriptor) {
        Object.defineProperty(navigator, "platform", platformDescriptor);
      } else {
        // jsdom serves platform from Navigator.prototype, so the override above
        // is an own property shadowing it; dropping that restores the getter.
        Reflect.deleteProperty(navigator, "platform");
      }
    });

    async function captureKeyEventHandler() {
      const attach = vi.spyOn(Terminal.prototype, "attachCustomKeyEventHandler");
      try {
        render(Harness, { props: { repo: makeRepo("t1", "$ "), terminalId: "t1" } });
        await waitFor(() => expect(attach).toHaveBeenCalled());
        const handler = attach.mock.calls.at(-1)?.[0];
        expect(handler).toBeDefined();
        return handler!;
      } finally {
        attach.mockRestore();
      }
    }

    function keydown(key: string, init: KeyboardEventInit) {
      const event = new KeyboardEvent("keydown", { key, cancelable: true, bubbles: true, ...init });
      return { event, stopPropagation: vi.spyOn(event, "stopPropagation") };
    }

    it("stops a mapped Cmd shortcut from escaping the terminal", async () => {
      const handler = await captureKeyEventHandler();
      const { event, stopPropagation } = keydown("ArrowLeft", { metaKey: true });

      expect(handler(event)).toBe(false);
      // Returning false skips the cancel() xterm's own key path ends with, so
      // the keydown used to bubble on to the splits container and move pane
      // focus (PE-2470).
      expect(event.defaultPrevented).toBe(true);
      expect(stopPropagation).toHaveBeenCalled();
    });

    it("leaves Option+Arrow to xterm, which cancels the event itself", async () => {
      const handler = await captureKeyEventHandler();
      const { event, stopPropagation } = keydown("ArrowLeft", { altKey: true });

      expect(handler(event)).toBe(true);
      expect(event.defaultPrevented).toBe(false);
      expect(stopPropagation).not.toHaveBeenCalled();
    });
  });
});
