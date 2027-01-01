import { fireEvent, render, screen, waitFor } from "@testing-library/svelte";
import { describe, expect, it, vi } from "vitest";
import { TurnMaterializer } from "../TurnMaterializer";
import type { SessionEvent } from "../types";
import SessionEventsRendererHarness from "./SessionEventsRenderer.test.svelte";
import type { GroupedItem } from "./SessionEventsState.svelte";

describe("SessionEventsRenderer", () => {
  it("keeps an open run mounted as tools arrive, then folds the work above the final answer", async () => {
    const message = agentMessageItem(3, "Checking the tests").event;
    const answer = agentMessageItem(6, "All tests passed").event;
    const command = (
      id: string,
      status: "completed" | "in_progress" = "completed",
    ): SessionEvent => ({
      eventKind: "tool_call",
      toolCallId: id,
      title: "exec_command",
      kind: "execute",
      status,
      rawInput: { cmd: id },
    });
    const events = [command("pnpm lint"), command("pnpm test", "in_progress")];
    const { rerender } = render(SessionEventsRendererHarness, {
      props: { events, isPrompting: true, toolActivity: "grouped" },
    });
    const run = screen.getByRole("button", { name: "Running pnpm test…" });
    expect(run).toHaveAttribute("aria-expanded", "false");
    await fireEvent.click(run);
    const updated = [events[0], command("pnpm test"), command("pnpm build")];
    await rerender({
      events: [...updated, message, command("pnpm check"), command("pnpm format")],
    });
    expect(screen.getByRole("button", { name: "Ran 3 commands" })).toBe(run);
    expect(run).toHaveAttribute("aria-expanded", "true");
    expect(screen.getByText("Checking the tests")).toBeVisible();
    expect(screen.getByRole("button", { name: "Ran 2 commands" })).toHaveAttribute(
      "aria-expanded",
      "false",
    );

    await rerender({
      events: [...updated, message, command("pnpm check"), command("pnpm format"), answer],
      turns: [
        {
          startIndex: 0,
          endIndex: 6,
          startedAt: "2026-01-01T00:00:00Z",
          endedAt: "2026-01-01T00:02:14Z",
        },
      ],
      isPrompting: false,
    });
    const work = screen.getByRole("button", { name: "Worked for 2m 14s" });
    expect(work).toHaveAttribute("aria-expanded", "false");
    expect(screen.queryByText("Checking the tests")).toBeNull();
    expect(screen.getByText("All tests passed")).toBeVisible();
    await fireEvent.click(work);
    const earlier = screen.getByRole("button", { name: "Ran 3 commands" });
    const progress = screen.getByText("Checking the tests");
    const later = screen.getByRole("button", { name: "Ran 2 commands" });
    expect(follows(progress, earlier)).toBe(true);
    expect(follows(later, progress)).toBe(true);
    await fireEvent.click(earlier);
    expect(earlier).toHaveAttribute("aria-expanded", "true");
    expect(later).toHaveAttribute("aria-expanded", "false");
    expect(screen.getByText("All tests passed")).toBeVisible();
  });

  it("keeps adjacent provider headings distinct during streaming and inside completed work", async () => {
    const transcript = new TurnMaterializer();
    transcript.startTurn();
    const activity = { id: "auth", summary: "Checking auth", past: "Checked auth" };
    for (const toolCallId of ["a", "b"]) {
      transcript.apply({
        sessionUpdate: "tool_call",
        toolCallId,
        title: toolCallId,
        kind: "execute",
        status: toolCallId === "a" ? "completed" : "in_progress",
        _meta: { "camber/toolActivity": activity },
      });
    }
    const { rerender } = render(SessionEventsRendererHarness, {
      props: { events: [...transcript.events], isPrompting: true, toolActivity: "grouped" },
    });
    const first = screen.getByRole("button", { name: "Checking auth" });
    transcript.apply({ sessionUpdate: "tool_call_update", toolCallId: "b", status: "completed" });
    for (const toolCallId of ["c", "d"]) {
      transcript.apply({
        sessionUpdate: "tool_call",
        toolCallId,
        title: toolCallId,
        kind: "execute",
        status: "completed",
      });
    }
    await rerender({ events: [...transcript.events] });
    expect(screen.getByRole("button", { name: "Checked auth" })).toBe(first);
    expect(screen.getByRole("button", { name: "Ran 2 commands" })).toBeVisible();

    // Claude reports a summary after the calls it describes.
    for (const toolCallId of ["c", "d"]) {
      transcript.apply({
        sessionUpdate: "tool_call_update",
        toolCallId,
        _meta: { "camber/toolActivity": { id: "c", past: "Ran auth tests" } },
      });
    }
    await rerender({ events: [...transcript.events] });
    expect(screen.getByRole("button", { name: "Ran auth tests" })).toBeVisible();
    await rerender({
      events: [...transcript.events, agentMessageItem(4, "Done").event],
      turns: [
        {
          startIndex: 0,
          endIndex: 4,
          startedAt: "2026-01-01T00:00:00Z",
          endedAt: "2026-01-01T00:00:30Z",
        },
      ],
      isPrompting: false,
    });
    expect(screen.queryByText("Checked auth")).toBeNull();
    await fireEvent.click(screen.getByRole("button", { name: "Worked for 30s" }));
    expect(follows(screen.getByText("Ran auth tests"), screen.getByText("Checked auth"))).toBe(
      true,
    );
    expect(screen.getByText("Done")).toBeVisible();
  });

  it("shows one duration around a visible steer", () => {
    const { container } = render(SessionEventsRendererHarness, {
      props: {
        toolActivity: "grouped",
        events: [
          toolCallItem(0, "run-1", "completed").event,
          {
            eventKind: "user_message",
            messageId: "steer",
            steer: true,
            content: [{ type: "text", text: "Check the tests" }],
          },
          toolCallItem(2, "run-2", "completed").event,
          agentMessageItem(3, "Done").event,
        ],
        turns: [
          {
            startIndex: 0,
            endIndex: 3,
            startedAt: "2026-01-01T00:00:00Z",
            endedAt: "2026-01-01T00:00:42Z",
          },
        ],
      },
    });
    const steer = screen.getByText("Check the tests");
    expect(follows(steer, screen.getByRole("button", { name: "Ran 1 command" }))).toBe(true);
    expect(follows(screen.getByRole("button", { name: "Worked for 42s" }), steer)).toBe(true);
    expect(container.querySelectorAll("[data-tool-group-rule]")).toHaveLength(1);
  });

  it("keeps earlier reasoning accessible when it overflows before any command folds", async () => {
    const command = (index: number) => toolCallItem(index, `inspect-${index}`, "completed").event;
    const events = [
      command(0),
      { eventKind: "agent_thought", messageId: "a", content: [{ type: "text", text: "First" }] },
      command(2),
      { eventKind: "agent_thought", messageId: "b", content: [{ type: "text", text: "Second" }] },
      command(4),
    ] satisfies SessionEvent[];
    const { rerender } = render(SessionEventsRendererHarness, {
      props: { events, toolActivity: "compact", isPrompting: true },
    });

    expect(screen.getAllByText(/^inspect-/)).toHaveLength(3);
    expect(screen.queryByText("Thought")).toBeNull();
    await fireEvent.click(screen.getByRole("button", { name: "2 thoughts" }));
    expect(await screen.findAllByText("Thought")).toHaveLength(2);

    await rerender({ events: [...events, command(5)] });
    expect(screen.getByRole("button", { name: "Ran 1 command" })).toHaveAttribute(
      "aria-expanded",
      "true",
    );
  });

  it("advances the compact fold and its three activity rows in one render", async () => {
    const transcript = new TurnMaterializer();
    transcript.startTurn();
    const { container, rerender } = render(SessionEventsRendererHarness, {
      props: { events: [], toolActivity: "compact", isPrompting: true },
    });
    const snapshot = () => ({
      rows: screen
        .queryAllByText(/^(inspect-\d+|Guardian Review|Thinking)$/)
        .map((node) => node.textContent),
      fold: screen.queryByText(/^Ran \d+ commands?$/)?.textContent,
    });
    const renders: ReturnType<typeof snapshot>[] = [];
    const observer = new MutationObserver(() => renders.push(snapshot()));
    observer.observe(container, { childList: true, subtree: true, characterData: true });
    const titles: string[] = [];
    async function publish(activity?: "Guardian Review" | "Thinking") {
      renders.length = 0;
      await rerender({ events: [...transcript.events] });
      const rows = activity ? [...titles, activity] : titles;
      const folded = Math.max(0, rows.length - 3);
      const expected = {
        rows: rows.slice(-3),
        fold: folded ? `Ran ${folded} command${folded === 1 ? "" : "s"}` : undefined,
      };
      for (const state of [...renders, snapshot()]) expect(state).toEqual(expected);
    }
    try {
      for (let i = 1; i <= 6; i++) {
        const title = `inspect-${i}`;
        titles.push(title);
        transcript.apply({
          sessionUpdate: "tool_call",
          toolCallId: title,
          title,
          kind: "execute",
          status: "in_progress",
        });
        await publish();
        transcript.apply({
          sessionUpdate: "tool_call_update",
          toolCallId: title,
          status: "completed",
        });
        await publish();
        transcript.apply({
          sessionUpdate: "tool_call",
          toolCallId: `guardian_assessment:${i}`,
          title: "Guardian Review",
          kind: "think",
          status: "in_progress",
        });
        await publish("Guardian Review");
        transcript.apply({
          sessionUpdate: "tool_call_update",
          toolCallId: `guardian_assessment:${i}`,
          status: "completed",
        });
        await publish("Guardian Review");
        transcript.apply({
          sessionUpdate: "agent_thought_chunk",
          content: { type: "text", text: "Choosing the next file" },
        });
        await publish("Thinking");
      }
    } finally {
      observer.disconnect();
    }
  });

  it.each([
    { toolActivity: "detailed", isPrompting: false },
    { toolActivity: "grouped", isPrompting: false },
    { toolActivity: "compact", isPrompting: false },
    { toolActivity: "compact", isPrompting: true },
  ] as const)(
    "keeps earlier replies visible during async follow-ups ($toolActivity, prompting=$isPrompting)",
    async ({ toolActivity, isPrompting }) => {
      const transcript = new TurnMaterializer();
      transcript.startTurn();
      transcript.apply({
        sessionUpdate: "agent_message_chunk",
        content: { type: "text", text: "Initial summary" },
      });
      transcript.completeOpenToolCalls(new Date());

      const { rerender } = render(SessionEventsRendererHarness, {
        props: { events: [...transcript.events], turns: transcript.turns, toolActivity },
      });
      expect(screen.getByText("Initial summary")).toBeVisible();

      for (const summary of ["First follow-up", "Second follow-up"]) {
        for (const step of [1, 2, 3, 4]) {
          transcript.apply({
            sessionUpdate: "tool_call",
            toolCallId: `${summary}-${step}`,
            title: "Read a file",
            kind: "read",
            status: "completed",
          });
        }
        transcript.apply({
          sessionUpdate: "agent_message_chunk",
          content: { type: "text", text: summary },
        });
        await rerender({ events: [...transcript.events], isPrompting });
      }

      const folds = screen.getAllByRole("button", {
        name: isPrompting ? /^Read (?:1 file|4 files)$/ : "4 steps",
      });
      const initial = screen.getByText("Initial summary");
      const first = screen.getByText("First follow-up");
      const second = screen.getByText("Second follow-up");
      expect(folds).toHaveLength(2);
      for (const fold of folds) expect(fold).toHaveAttribute("aria-expanded", "false");
      for (const summary of [initial, first, second]) expect(summary).toBeVisible();
      expect(follows(folds[0], initial)).toBe(true);
      expect(follows(first, folds[0])).toBe(true);
      expect(follows(folds[1], first)).toBe(true);
      expect(follows(second, folds[1])).toBe(true);
    },
  );

  it("renders the Codex transport warning as a status and copies only the reply", async () => {
    const warning = "Warning: Falling back from WebSockets to HTTPS transport. request timed out";
    const reply = "The connection recovered and the tests passed.";
    const m = new TurnMaterializer("complete", "codex-acp");
    m.apply({
      sessionUpdate: "user_message_chunk",
      content: { type: "text", text: "Please run the tests." },
    });
    m.startTurn();
    m.apply({
      sessionUpdate: "agent_message_chunk",
      content: { type: "text", text: warning + "\n\n" },
    });
    m.apply({
      sessionUpdate: "agent_message_chunk",
      messageId: "reply",
      content: { type: "text", text: reply },
    });
    m.completeOpenToolCalls(new Date());
    const { container } = render(SessionEventsRendererHarness, {
      props: { events: [...m.events], turns: m.turns },
    });
    const status = screen.getByRole("status");
    expect(status).toHaveTextContent(warning);
    expect(follows(screen.getByText(reply), status)).toBe(true);
    expect(container.querySelectorAll("[data-agent-message]")).toHaveLength(1);
    const writeText = vi.fn().mockResolvedValue(undefined);
    vi.stubGlobal("navigator", { ...navigator, clipboard: { writeText } });
    try {
      const buttons = responseCopyButtons(container);
      expect(buttons).toHaveLength(1);
      await fireEvent.click(buttons[0]!);
      expect(writeText).toHaveBeenCalledWith(reply);
    } finally {
      vi.unstubAllGlobals();
    }
  });

  it("renders a collapsed compaction summary between conversation messages", async () => {
    const { container } = render(SessionEventsRendererHarness, {
      props: {
        events: [],
        items: [
          agentMessageItem(0, "Before"),
          {
            id: "event-1",
            kind: "event",
            index: 1,
            event: {
              eventKind: "compaction",
              compactionId: "compact-1",
              status: "completed",
              summary: [{ type: "text", text: "Retained context" }],
            },
          },
          agentMessageItem(2, "After"),
        ],
      },
    });

    const row = screen.getByRole("button", { name: "Context compacted" });
    expect(row).toHaveAttribute("aria-expanded", "false");
    expect(
      container.querySelector("[data-session-compaction] [data-tool-group-rule]"),
    ).toBeInTheDocument();
    expect(follows(row, screen.getByText("Before"))).toBe(true);
    expect(follows(screen.getByText("After"), row)).toBe(true);
    expect(container.querySelector("[data-user-message]")).toBeNull();
    await fireEvent.click(row);
    expect(row).toHaveAttribute("aria-expanded", "true");
    expect(await screen.findByText("Retained context")).toBeVisible();
    await fireEvent.click(row);
    expect(row).toHaveAttribute("aria-expanded", "false");
    expect(screen.queryByText("Retained context")).toBeNull();
  });

  it("renders a generic compaction marker for an unknown status with no displayable summary", () => {
    render(SessionEventsRendererHarness, {
      props: {
        events: [],
        items: [
          {
            id: "event-0",
            kind: "event",
            index: 0,
            event: {
              eventKind: "compaction",
              compactionId: "compact-1",
              status: "_new_status",
              summary: [
                { type: "text", text: " \n" },
                { type: "audio", data: "AA==", mimeType: "audio/wav" },
              ],
              error: " ",
            },
          },
        ],
      },
    });

    expect(screen.getByText("Context compaction")).toBeVisible();
    expect(screen.queryByRole("button", { name: "Context compaction" })).toBeNull();
  });

  it("renders both agents in the handoff divider", () => {
    const { container } = render(SessionEventsRendererHarness, {
      props: {
        events: [],
        items: [
          {
            id: "event-0",
            kind: "event",
            index: 0,
            event: {
              eventKind: "handoff",
              sourceAgentServer: "poolside",
              sourceSessionId: "source-session",
              targetAgentServer: "codex-acp",
              createdAt: "2026-07-15T10:00:00.000Z",
            },
          },
        ],
      },
    });

    expect(screen.getByText("poolside")).toBeInTheDocument();
    expect(screen.getByText("Codex")).toBeInTheDocument();
    expect(screen.getByText("Session handed off")).toBeInTheDocument();
    expect(screen.queryByText("Handoff pending")).toBeNull();
    expect(container.querySelectorAll("[data-handoff-agent]")).toHaveLength(2);
    expect(
      container.querySelector('[data-handoff-agent="source"] [aria-hidden="true"]'),
    ).toBeInTheDocument();
    expect(
      container.querySelector('[data-handoff-agent="target"] [aria-hidden="true"]'),
    ).toBeInTheDocument();
  });

  it("renders the copy action only after the last assistant text item in a response", () => {
    const { container } = render(SessionEventsRendererHarness, {
      props: {
        events: [],
        items: [agentMessageItem(0, "First output."), agentMessageItem(1, "Final output.")],
      },
    });

    const copy = screen.getByRole("button", { name: "copy to clipboard" });
    const messages = Array.from(container.querySelectorAll<HTMLElement>("[data-agent-message]"));

    expect(messages).toHaveLength(2);
    expect(screen.getAllByRole("button", { name: "copy to clipboard" })).toHaveLength(1);
    expect(follows(copy, messages[1])).toBe(true);
    expect(copy).toHaveClass("rounded-full");
    expect(copy.closest("[data-response-actions]")).toHaveClass(
      "pointer-events-none",
      "opacity-0",
      "focus-within:pointer-events-auto",
      "focus-within:opacity-100",
      "group-hover/response:pointer-events-auto",
      "group-hover/response:opacity-100",
    );
    expect(copy.closest("[data-response-actions]")).not.toHaveClass(
      "transition-opacity",
      "duration-150",
    );
  });

  it("renders the copy action after the trailing tool row of an interrupted response", () => {
    const { container } = render(SessionEventsRendererHarness, {
      props: {
        events: [],
        items: [
          agentMessageItem(0, "Call 1 succeeded. Now calling 2nd time:"),
          toolCallItem(1, "run-1", "cancelled"),
        ],
      },
    });

    const copy = screen.getByRole("button", { name: "copy to clipboard" });
    const message = container.querySelector<HTMLElement>("[data-agent-message]");
    const tool = screen.getByText("run-1");

    expect(screen.getAllByRole("button", { name: "copy to clipboard" })).toHaveLength(1);
    expect(follows(copy, message!)).toBe(true);
    expect(follows(copy, tool)).toBe(true);
  });

  it("does not render the copy action when tools ran without any response text", () => {
    render(SessionEventsRendererHarness, {
      props: {
        events: [],
        items: [toolCallItem(0, "run-1", "cancelled")],
      },
    });

    expect(screen.queryByRole("button", { name: "copy to clipboard" })).not.toBeInTheDocument();
  });

  it("copies the response text untrimmed", async () => {
    const writeText = vi.fn().mockResolvedValue(undefined);
    vi.stubGlobal("navigator", { ...navigator, clipboard: { writeText } });
    try {
      const text = "  indented code line\n\ntrailing space  ";
      render(SessionEventsRendererHarness, {
        props: {
          events: [],
          items: [agentMessageItem(0, text)],
        },
      });

      await fireEvent.click(screen.getByRole("button", { name: "copy to clipboard" }));

      expect(writeText).toHaveBeenCalledWith(text);
    } finally {
      vi.unstubAllGlobals();
    }
  });

  it("does not render the copy action for a whitespace-only response", () => {
    render(SessionEventsRendererHarness, {
      props: {
        events: [],
        items: [agentMessageItem(0, "   \n\n  ")],
      },
    });

    expect(screen.queryByRole("button", { name: "copy to clipboard" })).not.toBeInTheDocument();
  });

  it("renders the copy action after a group that absorbed the response text (interrupted compact turn)", () => {
    render(SessionEventsRendererHarness, {
      props: {
        events: [],
        items: [
          {
            id: "group-0",
            kind: "event_group",
            live: true,
            events: [
              toolCallItem(0, "read-1", "completed").event,
              agentMessageItem(1, "Call 1 succeeded. Now calling 2nd time:").event,
              toolCallItem(2, "run-1", "cancelled").event,
            ].map((event, index) => ({ event, index })),
          },
        ],
      },
    });

    const copy = screen.getByRole("button", { name: "copy to clipboard" });
    const group = screen.getByRole("button", { name: /steps?|command|file/i });

    expect(screen.getAllByRole("button", { name: "copy to clipboard" })).toHaveLength(1);
    expect(follows(copy, group)).toBe(true);
  });

  it("renders a folded steer prompt when the tool group is expanded", async () => {
    const { container } = render(SessionEventsRendererHarness, {
      props: {
        events: [],
        items: [
          {
            id: "group-0",
            kind: "event_group",
            live: true,
            events: [
              toolCallItem(0, "read-1", "completed").event,
              {
                eventKind: "user_message" as const,
                messageId: "steer-1",
                content: [{ type: "text" as const, text: "Focus on the failing test" }],
                steer: true as const,
              },
              toolCallItem(2, "run-1", "completed").event,
            ].map((event, index) => ({ event, index })),
          },
        ],
      },
    });

    expect(container.querySelector("[data-user-message]")).not.toBeInTheDocument();
    const disclosure = container.querySelector<HTMLButtonElement>("[data-disclosure]");
    expect(disclosure).not.toBeNull();
    await fireEvent.click(disclosure!);

    expect(screen.getByText("Focus on the failing test")).toBeInTheDocument();
    expect(screen.queryByText("Steered")).not.toBeInTheDocument();
    expect(container.querySelector("[data-steer-message]")).toBeInTheDocument();
  });

  it("does not render the copy action while the response is streaming", () => {
    render(SessionEventsRendererHarness, {
      props: {
        events: [],
        isPrompting: true,
        items: [agentMessageItem(0, "Still working.")],
      },
    });

    expect(screen.queryByRole("button", { name: "copy to clipboard" })).not.toBeInTheDocument();
  });

  it("keeps completed response copy actions visible while a later response streams", () => {
    const { container } = render(SessionEventsRendererHarness, {
      props: {
        events: [],
        isPrompting: true,
        items: [
          agentMessageItem(0, "Complete output."),
          userMessageItem(1),
          agentMessageItem(2, "Streaming output."),
        ],
      },
    });

    const copies = responseCopyButtons(container);
    const messages = Array.from(container.querySelectorAll<HTMLElement>("[data-agent-message]"));

    expect(messages).toHaveLength(2);
    expect(copies).toHaveLength(1);
    expect(follows(copies[0], messages[0])).toBe(true);
    expect(follows(messages[1], copies[0])).toBe(true);
  });

  it("uses settled Markdown blocks only for the newest message in the live response", async () => {
    const { container } = render(SessionEventsRendererHarness, {
      props: {
        events: [],
        isPrompting: true,
        items: [
          agentMessageItem(0, "Previous response.\n\nStill one canonical renderer."),
          userMessageItem(1),
          agentMessageItem(2, "Settled paragraph.\n\nThe **styled live tail"),
        ],
      },
    });

    await waitFor(() => {
      const messages = container.querySelectorAll<HTMLElement>("[data-agent-message]");
      expect(messages).toHaveLength(2);
      expect(
        messages[0]?.querySelectorAll(":scope > [data-annotatable] > .markdown > .markdown"),
      ).toHaveLength(1);
      expect(
        messages[1]?.querySelectorAll(":scope > [data-annotatable] > .markdown > .markdown"),
      ).toHaveLength(2);
      expect(messages[1]?.querySelector("strong")?.textContent).toBe("styled live tail");
    });
  });

  // A turn should carry at most one wavy rule. An end-of-turn summary is always
  // its turn's single fold; so is compact mode's live fold, which is why it gets
  // one too. Grouped mode raises and drops several live folds while a turn
  // streams, so those stay plain.
  it.each([
    { toolActivity: "compact", live: true, expected: 1, what: "compact mode's live fold" },
    { toolActivity: "grouped", live: true, expected: 0, what: "grouped mode's live folds" },
    { toolActivity: "compact", live: false, expected: 1, what: "a compact end-of-turn summary" },
    { toolActivity: "grouped", live: false, expected: 1, what: "a grouped end-of-turn summary" },
  ] as const)("draws $expected rule(s) for $what", ({ toolActivity, live, expected }) => {
    const { container } = render(SessionEventsRendererHarness, {
      props: {
        events: [],
        toolActivity,
        items: [toolGroupItem(live)],
      },
    });

    expect(container.querySelectorAll("[data-tool-group-rule]")).toHaveLength(expected);
  });
});

function toolGroupItem(live: boolean): Extract<GroupedItem, { kind: "event_group" }> {
  return {
    id: "group-0",
    kind: "event_group",
    ...(live ? { live } : {}),
    events: [0, 1].map((index) => ({
      index,
      event: {
        eventKind: "tool_call",
        toolCallId: `tool-${index}`,
        title: `Tool ${index}`,
        kind: "execute",
        status: "completed",
      },
    })),
  };
}

/** Whether `node` appears after `anchor` in document order. */
function follows(node: Element, anchor: Element): boolean {
  return !!(anchor.compareDocumentPosition(node) & Node.DOCUMENT_POSITION_FOLLOWING);
}

/** The response-footer copy buttons, excluding each user bubble's own copy action. */
function responseCopyButtons(container: HTMLElement): HTMLElement[] {
  return screen
    .getAllByRole("button", { name: "copy to clipboard" })
    .filter((button) => !button.closest("[data-user-message]") && container.contains(button));
}

function toolCallItem(
  index: number,
  title: string,
  status: "completed" | "cancelled",
): Extract<GroupedItem, { kind: "event" }> {
  return {
    id: `event-${index}`,
    kind: "event",
    index,
    event: {
      eventKind: "tool_call",
      toolCallId: title,
      title,
      kind: "execute",
      status,
    },
  };
}

function agentMessageItem(index: number, text: string): Extract<GroupedItem, { kind: "event" }> {
  return {
    id: `event-${index}`,
    kind: "event",
    index,
    event: {
      eventKind: "agent_message",
      messageId: `message-${index}`,
      content: [{ type: "text", text }],
    },
  };
}

function userMessageItem(index: number): Extract<GroupedItem, { kind: "event" }> {
  return {
    id: `event-${index}`,
    kind: "event",
    index,
    event: {
      eventKind: "user_message",
      messageId: `message-${index}`,
      content: [{ type: "text", text: "Next" }],
    },
  };
}
