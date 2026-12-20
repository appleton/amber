import type { ACPNavConversationLeg } from "@camber/helperapi/schemas";
import { describe, expect, it } from "vitest";
import { TurnMaterializer } from "../../TurnMaterializer";
import { handoffSnapshotEvent } from "../../codexNotice";
import { materializeConversationHistory } from "./handoffHistory";

describe("materializeConversationHistory", () => {
  it("restores Codex warnings from schema-v1 handoffs using the source leg", () => {
    const transcript = new TurnMaterializer("complete", "codex-acp");
    const content = {
      type: "text",
      text: "Warning: Falling back from WebSockets to HTTPS transport. request timed out\n\n",
    } as const;
    transcript.startTurn("start");
    transcript.apply({ sessionUpdate: "agent_message_chunk", content });
    transcript.apply({
      sessionUpdate: "agent_message_chunk",
      messageId: "final",
      content: { type: "text", text: "Done." },
    });
    transcript.completeOpenToolCalls("end");
    const events = JSON.parse(JSON.stringify(transcript.events.map(handoffSnapshotEvent)));
    expect(events[0]).toEqual({ eventKind: "agent_message", messageId: null, content: [content] });
    const leg = {
      handoffId: "handoff",
      ordinal: 0,
      agentServer: "codex-acp",
      targetAgentServer: "claude-acp",
      sessionId: "source",
      schemaVersion: 1,
      createdAt: "end",
      events,
      turns: transcript.turns,
    };
    const restored = materializeConversationHistory({ legs: [leg] });
    expect(restored.events.slice(0, -1)).toEqual(transcript.events);
    expect(restored.turns).toEqual(transcript.turns);
    const claude = materializeConversationHistory({
      legs: [{ ...leg, agentServer: "claude-acp" }],
    });
    expect(claude.events.slice(0, -1)).toEqual(events);
  });

  it("drops legacy connector warnings without shifting replies into another turn", () => {
    const warning = "MCP server calendar failed to start: timeout\n";
    const events = [warning, "First", warning, "Second"].map((text) => ({
      eventKind: "agent_message",
      messageId: null,
      content: [{ type: "text", text }],
    }));
    const turn = (startIndex: number, endIndex: number) => ({
      startedAt: "start",
      endedAt: "end",
      startIndex,
      endIndex,
    });
    const restored = materializeConversationHistory({
      legs: [
        {
          handoffId: "handoff",
          ordinal: 0,
          agentServer: "codex-native",
          targetAgentServer: "claude-acp",
          sessionId: "source",
          schemaVersion: 1,
          createdAt: "end",
          events,
          turns: [turn(0, 0), turn(1, 2), turn(3, 3)],
        },
      ],
    });
    expect(restored.events.slice(0, -1)).toEqual([events[1], events[3]]);
    expect(restored.turns).toEqual([turn(0, 0), turn(1, 1)]);
  });

  it("joins frozen agent legs with handoff boundaries and offsets turns", () => {
    const legs: ACPNavConversationLeg[] = [
      {
        handoffId: "handoff-a",
        ordinal: 0,
        agentServer: "poolside",
        sessionId: "session-a",
        targetAgentServer: "codex-acp",
        targetSessionId: "session-b",
        schemaVersion: 1,
        createdAt: "2026-07-16T10:02:00.000Z",
        events: [
          { eventKind: "user_message", messageId: null, content: [{ type: "text", text: "A" }] },
          {
            eventKind: "agent_message",
            messageId: null,
            content: [{ type: "text", text: "B" }],
          },
          {
            eventKind: "compaction",
            compactionId: "compact-a",
            status: "completed",
            summary: [{ type: "text", text: "Retained context" }],
          },
        ],
        turns: [
          {
            startedAt: "2026-07-16T10:00:00.000Z",
            endedAt: "2026-07-16T10:01:00.000Z",
            startIndex: 0,
            endIndex: 2,
          },
        ],
        plan: null,
      },
      {
        handoffId: "handoff-b",
        ordinal: 1,
        agentServer: "codex-acp",
        sessionId: "session-b",
        targetAgentServer: "claude-acp",
        targetSessionId: "session-c",
        schemaVersion: 1,
        createdAt: "2026-07-16T10:05:00.000Z",
        events: [
          {
            eventKind: "agent_message",
            messageId: null,
            content: [{ type: "text", text: "C" }],
          },
        ],
        turns: [
          {
            startedAt: "2026-07-16T10:03:00.000Z",
            endedAt: "2026-07-16T10:04:00.000Z",
            startIndex: 0,
            endIndex: 0,
          },
        ],
        plan: { entries: [{ content: "Ship it", priority: "high", status: "in_progress" }] },
      },
    ];

    const result = materializeConversationHistory({ legs });

    expect(result.events.map((event) => event.eventKind)).toEqual([
      "user_message",
      "agent_message",
      "compaction",
      "handoff",
      "agent_message",
      "handoff",
    ]);
    expect(result.turns).toEqual([
      expect.objectContaining({ startIndex: 0, endIndex: 2 }),
      expect.objectContaining({ startIndex: 4, endIndex: 4 }),
    ]);
    expect(result.plan).toEqual(
      expect.objectContaining({ entries: [expect.objectContaining({ content: "Ship it" })] }),
    );
    expect(result.skippedLegs).toBe(0);
  });

  it("drops invalid turn metadata without losing the leg's events", () => {
    const result = materializeConversationHistory({
      legs: [
        {
          handoffId: "handoff-a",
          ordinal: 0,
          agentServer: "poolside",
          sessionId: "session-a",
          targetAgentServer: "codex-acp",
          createdAt: "2026-07-16T10:02:00.000Z",
          schemaVersion: 1,
          events: [
            { eventKind: "user_message", messageId: null, content: [{ type: "text", text: "A" }] },
          ],
          turns: [
            // A turn cancelled before any event materialized (endIndex < startIndex),
            // an out-of-range turn, and a malformed entry.
            {
              startedAt: "2026-07-16T10:00:00.000Z",
              endedAt: "2026-07-16T10:00:30.000Z",
              startIndex: 1,
              endIndex: 0,
            },
            {
              startedAt: "2026-07-16T10:00:00.000Z",
              endedAt: "2026-07-16T10:01:00.000Z",
              startIndex: 0,
              endIndex: 5,
            },
            { bogus: true },
            {
              startedAt: "2026-07-16T10:00:00.000Z",
              endedAt: "2026-07-16T10:01:00.000Z",
              startIndex: 0,
              endIndex: 0,
            },
          ],
          plan: null,
        },
      ],
    });

    expect(result.events.map((event) => event.eventKind)).toEqual(["user_message", "handoff"]);
    expect(result.turns).toEqual([expect.objectContaining({ startIndex: 0, endIndex: 0 })]);
    expect(result.skippedLegs).toBe(0);
  });

  it("skips unsupported or corrupt legs without hiding valid history", () => {
    const result = materializeConversationHistory({
      legs: [
        {
          handoffId: "old",
          ordinal: 0,
          agentServer: "poolside",
          sessionId: "a",
          targetAgentServer: "codex-acp",
          createdAt: "now",
          schemaVersion: 99,
          events: [],
          turns: [],
        },
        {
          handoffId: "valid",
          ordinal: 1,
          agentServer: "codex-acp",
          sessionId: "b",
          targetAgentServer: "claude-acp",
          createdAt: "later",
          schemaVersion: 1,
          events: [],
          turns: [],
          plan: null,
        },
      ],
    });

    expect(result.events).toEqual([
      expect.objectContaining({ eventKind: "handoff", sourceSessionId: "b" }),
    ]);
    expect(result.skippedLegs).toBe(1);
  });
});
