import type { SessionUpdate } from "@agentclientprotocol/sdk";
import { describe, expect, it } from "vitest";
import { getToolIcon } from "./components/shared/toolIcon";
import {
  getToolName,
  getToolNameLabel,
  getWrittenFileContents,
  getWrittenFileDiff,
  isDirectoryListing,
  isFileWrite,
} from "./components/shared/toolPaths";
import { handoffContextText } from "./features/session/handoffContext";
import { hostContextBlock } from "./features/session/hostContext";
import { EMPTY_ACP_SESSION_METADATA } from "./features/session/SessionMetadata";
import {
  USER_MESSAGE_END_BOUNDARY,
  USER_MESSAGE_START_BOUNDARY,
} from "./features/session/userMessageBoundary";
import {
  MAX_AGENT_THOUGHT_CONTENT_BYTES,
  MAX_AGENT_THOUGHT_TEXT_CHARS,
  TurnMaterializer,
  type SessionEvent,
} from "./TurnMaterializer";

describe("Codex adapter warnings", () => {
  it("keeps failed connector details separate from replies, including on replay", () => {
    const m = new TurnMaterializer("complete", "codex-native");
    m.apply(textChunk("agent_message_chunk", "Actual reply"));
    m.apply({
      sessionUpdate: "session_info_update",
      _meta: { codex: { mcpStartupFailure: { name: "calendar", error: "timeout" } } },
    });
    expect(m.events).toMatchObject([
      { eventKind: "agent_message", content: [{ text: "Actual reply" }] },
      {
        eventKind: "agent_notice",
        text: "MCP server calendar failed to start",
        details: "timeout",
      },
    ]);
    const old = new TurnMaterializer("complete", "codex-native");
    old.apply(textChunk("agent_message_chunk", "MCP server calendar failed to start: timeout\n"));
    expect(old.events).toEqual(m.events.slice(1));
    old.apply({
      ...textChunk("agent_message_chunk", "MCP server calendar failed to start: timeout\n"),
      messageId: "real",
    } as SessionUpdate);
    expect(old.events[1]?.eventKind).toBe("agent_message");
  });

  const prefix = "Warning: Falling back from WebSockets to HTTPS transport. ";
  const warnings = [
    prefix + "request timed out",
    prefix + "stream disconnected before completion: Network is unreachable (os error 51)",
    "Warning: This session was recorded with model `saved` but is resuming with `other`. Consider switching back to `saved` as it may affect Codex performance.",
    "Config warning: configuration option ignored\n\nSelect another option.",
  ] as const;
  it.each(warnings)("isolates %s from the next anonymous reply", (text) => {
    const m = new TurnMaterializer("complete", "codex-acp");
    m.apply(textChunk("agent_message_chunk", text + "\n\n"));
    m.apply(textChunk("agent_message_chunk", "Here is the reply."));
    expect(m.events).toMatchObject([
      { eventKind: "agent_notice", text: text + "\n\n" },
      { eventKind: "agent_message", content: [{ text: "Here is the reply." }] },
    ]);
  });

  it.each([
    ["claude-acp", "", warnings[0], null],
    ["codex-acp", "", warnings[0], "model-item"],
    ["codex-acp", "", "The log says Warning: retrying", null],
    ["codex-acp", "The log says ", warnings[0], null],
    ["codex-acp", "", "Reconnecting...", null],
    ["codex-acp", "", "Warning: retrying\n\nHere is my answer.", null],
  ] as const)("preserves prose from %s (%s%s, id %s)", (server, before, text, id) => {
    const m = new TurnMaterializer("complete", server);
    if (before) m.apply(textChunk("agent_message_chunk", before, id));
    m.apply(textChunk("agent_message_chunk", text, id));
    expect(m.events).toMatchObject([
      { eventKind: "agent_message", content: [{ text: before + text }] },
    ]);
  });

  it.each([
    "Warning: ",
    "Warning: this migration deletes drafts.\n\n",
    "Config warning: review these settings.",
  ])("retains anonymous prose in handoff: %s", (opening) => {
    const m = new TurnMaterializer("complete", "codex-acp");
    m.apply(textChunk("agent_message_chunk", opening));
    m.apply(textChunk("agent_message_chunk", "Check the backup."));
    expect(m.events).toMatchObject([
      { eventKind: "agent_message", content: [{ text: opening + "Check the backup." }] },
    ]);
    expect(
      handoffContextText(
        {
          agentServer: "codex-acp",
          sessionId: "s",
          cwd: "/",
          events: m.events,
          plan: m.plan,
          metadata: EMPTY_ACP_SESSION_METADATA,
        },
        "b",
      ),
    ).toContain(opening + "Check the backup.");
  });
  it("recognizes the transport fallback on the codex server alias", () => {
    const m = new TurnMaterializer("complete", "codex");
    m.apply(textChunk("agent_message_chunk", warnings[0]));
    expect(m.events[0]?.eventKind).toBe("agent_notice");
  });

  it("keeps turn indexes and named continuations identical after prepend", () => {
    const prefixPage = new TurnMaterializer("page", "codex-acp");
    const suffix = new TurnMaterializer("page", "codex-acp");
    const full = new TurnMaterializer("complete", "codex-acp");
    const applyTurn = (m: TurnMaterializer, updates: SessionUpdate[]) => {
      m.startTurn("start");
      for (const update of updates) m.apply(update);
      m.completeOpenToolCalls("end");
    };
    const first = [textChunk("agent_message_chunk", "Earlier", "item")];
    const second = [
      textChunk("agent_message_chunk", warnings[0]),
      textChunk("agent_message_chunk", warnings[1]),
      textChunk("agent_message_chunk", " continuation", "item"),
      textChunk("agent_message_chunk", "Final reply", "final"),
    ];
    applyTurn(prefixPage, first);
    applyTurn(suffix, second);
    applyTurn(full, first);
    applyTurn(full, second);
    expect(suffix.prependFromSources(prefixPage).next().done).toBe(true);
    expect(suffix.events).toEqual(full.events);
    expect(suffix.turns).toEqual(full.turns);
    expect(full.turns[1]).toMatchObject({ startIndex: 1, endIndex: 3 });
  });
});

describe("Transcript compaction", () => {
  it("keeps streamed summary blocks in one row at the compaction boundary", () => {
    const materializer = new TurnMaterializer();
    const compactionId = "compact-1";
    const status = (status: string) =>
      materializer.apply({ sessionUpdate: "compaction_update", compactionId, status });
    const chunk = (text: string) =>
      materializer.apply({
        sessionUpdate: "compaction_summary_chunk",
        compactionId,
        content: { type: "text", text },
      });

    materializer.apply(textChunk("agent_message_chunk", "Before"));
    status("in_progress");
    expect(materializer.compacting).toBe(true);
    chunk("Previous ");
    materializer.apply(textChunk("agent_message_chunk", "After"));
    chunk("context");
    status("completed");

    expect(materializer.compacting).toBe(false);
    expect(materializer.events).toMatchObject([
      { eventKind: "agent_message", content: [{ text: "Before" }] },
      {
        eventKind: "compaction",
        compactionId,
        status: "completed",
        summary: [{ text: "Previous context" }],
      },
      { eventKind: "agent_message", content: [{ text: "After" }] },
    ]);
  });

  it("applies replay and replacement summaries idempotently and honors explicit clears", () => {
    const materializer = new TurnMaterializer();
    const update = {
      sessionUpdate: "compaction_update",
      compactionId: "compact-1",
      status: "completed",
      summary: [{ type: "text", text: "Retained context" }],
    } as const;
    materializer.apply({ ...update, summary: [...update.summary] });
    materializer.apply({ ...update, summary: [...update.summary] });
    expect(materializer.compacting).toBe(false);
    expect(materializer.events).toMatchObject([{ summary: [{ text: "Retained context" }] }]);

    materializer.apply({ ...update, summary: null });
    expect(materializer.events).toMatchObject([{ summary: [] }]);
  });
});

it.each(["user_message_chunk", "agent_message_chunk", "agent_thought_chunk"] as const)(
  "re-reads consecutive %s chunks from their source positions when the original row arrives",
  (kind) => {
    const full = new TurnMaterializer();
    const prefix = new TurnMaterializer();
    const partial = new TurnMaterializer();
    partial.discardBoundaryEvents();
    const start = textChunk(kind, "start", "same");
    prefix.apply(start);
    full.apply(start);
    const body =
      kind === "user_message_chunk"
        ? USER_MESSAGE_START_BOUNDARY + "continued" + USER_MESSAGE_END_BOUNDARY
        : "continued";
    const block = { type: "text" as const, text: body };
    const update = textChunk(kind, body, "same");
    for (const seq of [51, 52, 53]) {
      partial.apply(update, seq);
      full.apply(update);
    }
    const merge = partial.prependFromSources(prefix);
    expect(merge.next().value).toBe(51);
    expect(merge.next(block).value).toBe(52);
    expect(merge.next(block).value).toBe(53);
    expect(merge.next(block).done).toBe(true);
    expect(partial.events).toEqual(full.events);
  },
);

it("preserves a cancelled tool across a subsequent completed turn in paged and full histories", () => {
  const prefix = new TurnMaterializer();
  const full = new TurnMaterializer();
  for (const model of [prefix, full]) {
    model.startTurn("1");
    model.apply(toolCall("t", "Read"));
    model.cancelOpenToolCalls("2");
  }
  const tail = new TurnMaterializer();
  tail.discardBoundaryEvents();
  for (const model of [tail, full]) {
    model.startTurn("3");
    model.completeOpenToolCalls("4");
  }
  expect(tail.prependFromSources(prefix).next().done).toBe(true);
  expect(tail.events).toEqual(full.events);
  expect(full.events[0]).toMatchObject({ status: "cancelled" });
});

it("serializes cross-page message continuations and turn boundaries like full replay", () => {
  const parent = { claudeCode: { parentToolUseId: "task", label: "old" } };
  const earlier = (m: TurnMaterializer) => {
    m.startTurn("1");
    m.apply(textChunk("agent_message_chunk", "begin", "M", parent));
    m.completeOpenToolCalls("2");
  };
  const later = (m: TurnMaterializer) => {
    m.startTurn("3");
    m.apply(textChunk("agent_message_chunk", "+next", "M", { extra: true }));
    m.apply(imageChunk("agent_message_chunk", "img", "M"));
    m.completeOpenToolCalls("4");
    m.startTurn("5");
    m.apply(textChunk("agent_thought_chunk", "different kind", "M"));
    m.apply(
      textChunk("agent_message_chunk", "sibling", "M", {
        claudeCode: { parentToolUseId: "other" },
      }),
    );
  };
  const full = new TurnMaterializer();
  earlier(full);
  later(full);
  const prefix = new TurnMaterializer();
  earlier(prefix);
  const paged = new TurnMaterializer();
  paged.discardBoundaryEvents();
  later(paged);
  expect(paged.prependFromSources(prefix).next().done).toBe(true);
  expect(paged.events).toEqual(full.events);
  expect(paged.currentTurnStartIndex).toEqual(full.currentTurnStartIndex);
  for (const m of [paged, full]) {
    m.apply(textChunk("agent_message_chunk", "+live", "M", parent));
    m.completeOpenToolCalls("6");
  }
  expect(JSON.parse(JSON.stringify({ events: paged.events, turns: paged.turns }))).toEqual(
    JSON.parse(JSON.stringify({ events: full.events, turns: full.turns })),
  );
});

it("resolves inherited parent identity in chronological order over successive prepends", () => {
  const parent = { claudeCode: { parentToolUseId: "task" } };
  const chunks = [
    textChunk("agent_message_chunk", "A", "M", parent),
    textChunk("agent_message_chunk", "B", "M"),
    textChunk("agent_message_chunk", "C", "M", parent),
  ];
  const full = new TurnMaterializer();
  const pages = chunks.map((chunk, index) => {
    full.apply(chunk);
    const page = new TurnMaterializer();
    if (index > 0) page.discardBoundaryEvents();
    page.apply(chunk);
    return page;
  });
  const paged = pages[2]!;
  expect(paged.prependFromSources(pages[1]!).next().done).toBe(true);
  expect(paged.prependFromSources(pages[0]!).next().done).toBe(true);
  expect(paged.events).toEqual(full.events);
});

it.each(["before prepend", "after prepend"])(
  "replays the bounded thought and handoff when the continuation arrives %s",
  (arrival) => {
    const prefix = new TurnMaterializer();
    const tail = new TurnMaterializer();
    tail.discardBoundaryEvents();
    const full = new TurnMaterializer();
    for (const m of [prefix, full]) {
      m.apply(textChunk("agent_thought_chunk", "prefix", "thought"));
      m.apply(textChunk("agent_message_chunk", "before", "message"));
    }
    for (const m of [tail, full]) m.apply(textChunk("user_message_chunk", "question", "q"));
    if (arrival === "after prepend") expect(tail.prependFromSources(prefix).next().done).toBe(true);
    for (const m of [tail, full]) {
      m.apply(textChunk("agent_thought_chunk", "s".repeat(65536), "thought"));
      m.apply(imageChunk("agent_thought_chunk", "i".repeat(100000), "thought"));
      m.apply(textChunk("agent_message_chunk", "+after", "message"));
    }
    if (arrival === "before prepend")
      expect(tail.prependFromSources(prefix).next().done).toBe(true);
    const handoff = (m: TurnMaterializer) =>
      handoffContextText(
        {
          agentServer: "a",
          sessionId: "s",
          cwd: "/",
          events: m.events,
          plan: m.plan,
          metadata: EMPTY_ACP_SESSION_METADATA,
        },
        "b",
      );
    for (const live of [false, true]) {
      if (live)
        for (const m of [tail, full]) m.apply(textChunk("agent_message_chunk", "+live", "message"));
      expect(handoff(tail)).toEqual(handoff(full));
      expect(tail.events).toEqual(full.events);
    }
  },
);

function textChunk(
  sessionUpdate: "user_message_chunk" | "agent_message_chunk" | "agent_thought_chunk",
  text: string,
  messageId?: string | null,
  meta?: Record<string, unknown>,
): SessionUpdate {
  return {
    sessionUpdate,
    content: { type: "text", text },
    ...(messageId !== undefined ? { messageId } : {}),
    ...(meta !== undefined ? { _meta: meta } : {}),
  } as SessionUpdate;
}

function imageChunk(
  sessionUpdate: "user_message_chunk" | "agent_message_chunk" | "agent_thought_chunk",
  data: string,
  messageId?: string | null,
): SessionUpdate {
  return {
    sessionUpdate,
    content: { type: "image", data, mimeType: "image/png" },
    ...(messageId !== undefined ? { messageId } : {}),
  } as SessionUpdate;
}

function toolCall(toolCallId: string, title: string): SessionUpdate {
  return { sessionUpdate: "tool_call", toolCallId, title } as SessionUpdate;
}

function toolCallUpdate(toolCallId: string, fields: Record<string, unknown>): SessionUpdate {
  return { sessionUpdate: "tool_call_update", toolCallId, ...fields } as SessionUpdate;
}

function plan(
  entries: Array<{ content: string; priority: string; status: string }>,
): SessionUpdate {
  return { sessionUpdate: "plan", entries } as SessionUpdate;
}

function modeUpdate(currentModeId: string): SessionUpdate {
  return { sessionUpdate: "current_mode_update", currentModeId } as SessionUpdate;
}

function applyAll(updates: SessionUpdate[]): readonly SessionEvent[] {
  const m = new TurnMaterializer();
  for (const u of updates) m.apply(u);
  return m.events;
}

function firstTool(updates: SessionUpdate[]): Extract<SessionEvent, { eventKind: "tool_call" }> {
  const event = applyAll(updates)[0];
  expect(event.eventKind).toBe("tool_call");
  if (event.eventKind !== "tool_call") throw new Error("expected tool_call");
  return event;
}

function acpTool(fields: Record<string, unknown>): SessionUpdate {
  return {
    sessionUpdate: "tool_call",
    toolCallId: "tool-1",
    title: "Tool",
    ...fields,
  } as SessionUpdate;
}

function acpToolUpdate(toolCallId: string, fields: Record<string, unknown>): SessionUpdate {
  return { sessionUpdate: "tool_call_update", toolCallId, ...fields } as SessionUpdate;
}

describe("TurnMaterializer", () => {
  it("starts with empty items", () => {
    const m = new TurnMaterializer();
    expect(m.events).toEqual([]);
  });

  it("materializes a single text chunk into one message", () => {
    const items = applyAll([textChunk("agent_message_chunk", "hello")]);
    expect(items).toHaveLength(1);
    expect(items[0]).toMatchObject({
      eventKind: "agent_message",
      content: [{ type: "text", text: "hello" }],
    });
  });

  it("preserves message metadata and keeps parallel Claude subagent streams separate", () => {
    const items = applyAll([
      textChunk("agent_message_chunk", "alpha ", null, {
        claudeCode: { parentToolUseId: "task-a" },
      }),
      textChunk("agent_message_chunk", "bravo", null, {
        claudeCode: { parentToolUseId: "task-b" },
      }),
      textChunk("agent_message_chunk", "done", null, {
        claudeCode: { parentToolUseId: "task-a", phase: "complete" },
      }),
    ]);

    expect(items).toHaveLength(3);
    expect(items[0]).toMatchObject({
      content: [{ type: "text", text: "alpha " }],
      _meta: { claudeCode: { parentToolUseId: "task-a" } },
    });
    expect(items[1]).toMatchObject({
      content: [{ type: "text", text: "bravo" }],
      _meta: { claudeCode: { parentToolUseId: "task-b" } },
    });
    expect(items[2]).toMatchObject({
      content: [{ type: "text", text: "done" }],
      _meta: { claudeCode: { parentToolUseId: "task-a", phase: "complete" } },
    });
  });

  it("merges metadata on chunks from the same Claude subagent message", () => {
    const items = applyAll([
      textChunk("agent_message_chunk", "alpha ", "message-a", {
        claudeCode: { parentToolUseId: "task-a", phase: "running" },
      }),
      textChunk("agent_message_chunk", "done", "message-a", {
        claudeCode: { parentToolUseId: "task-a", phase: "complete" },
      }),
    ]);

    expect(items).toHaveLength(1);
    expect(items[0]).toMatchObject({
      content: [{ type: "text", text: "alpha done" }],
      _meta: { claudeCode: { parentToolUseId: "task-a", phase: "complete" } },
    });
  });

  it("keeps an explicit message attached when later chunks omit metadata", () => {
    const items = applyAll([
      textChunk("agent_message_chunk", "alpha ", "message-a", {
        claudeCode: { parentToolUseId: "task-a" },
      }),
      textChunk("agent_message_chunk", "done", "message-a"),
    ]);

    expect(items).toHaveLength(1);
    expect(items[0]).toMatchObject({
      content: [{ type: "text", text: "alpha done" }],
      _meta: { claudeCode: { parentToolUseId: "task-a" } },
    });
  });

  it("marks steering user chunks without marking ordinary user messages", () => {
    const items = applyAll([
      textChunk("user_message_chunk", "initial prompt", "u1"),
      textChunk("user_message_chunk", "focus on tests", "u2", {
        "camber/steer": true,
      }),
    ]);

    expect(items[0]).toMatchObject({
      eventKind: "user_message",
      messageId: "u1",
    });
    expect(items[0]).not.toHaveProperty("steer");
    expect(items[1]).toMatchObject({
      eventKind: "user_message",
      messageId: "u2",
      steer: true,
    });
  });

  it("drops Amber host context user chunks replayed as resource blocks", () => {
    const m = new TurnMaterializer();
    const context = hostContextBlock({
      assistantVersion: "4.3.8",
      userPrompt: "Always reply like a pirate.",
    });
    m.apply(textChunk("user_message_chunk", "hello", "m1"));
    m.apply({
      sessionUpdate: "user_message_chunk",
      messageId: "m1",
      content: context,
    } as SessionUpdate);

    expect(m.events).toHaveLength(1);
    expect(m.events[0]).toMatchObject({
      eventKind: "user_message",
      messageId: "m1",
      content: [{ type: "text", text: "hello" }],
    });
  });

  it("drops Amber host context user chunks replayed as resource links", () => {
    const m = new TurnMaterializer();
    m.apply(textChunk("user_message_chunk", "hello"));
    m.apply({
      sessionUpdate: "user_message_chunk",
      content: {
        type: "resource_link",
        name: "camber://host-context.md",
        uri: "camber://host-context.md",
      },
    } as SessionUpdate);

    expect(m.events).toHaveLength(1);
    expect(m.events[0]).toMatchObject({
      eventKind: "user_message",
      content: [{ type: "text", text: "hello" }],
    });
  });

  it("drops replayed handoff context user chunks", () => {
    const m = new TurnMaterializer();
    m.apply(textChunk("user_message_chunk", "hello", "m1"));
    m.apply({
      sessionUpdate: "user_message_chunk",
      messageId: "m1",
      content: {
        type: "resource",
        resource: {
          uri: "camber://handoff/source-session.md",
          mimeType: "text/markdown",
          text: "<camber-handoff>\nprior transcript\n</camber-handoff>",
        },
      },
    } as SessionUpdate);

    expect(m.events).toHaveLength(1);
    expect(m.events[0]).toMatchObject({
      eventKind: "user_message",
      messageId: "m1",
      content: [{ type: "text", text: "hello" }],
    });
  });

  it("strips flattened host context from loaded user chunks", () => {
    const context = hostContextBlock({
      assistantVersion: "4.3.8",
      userPrompt: "Always reply like a pirate.",
    });
    const resourceText =
      context.type === "resource" && "text" in context.resource ? context.resource.text : "";
    const items = applyAll([
      textChunk(
        "user_message_chunk",
        [
          "What is 2 plus 2?camber://host-context.md",
          '<context ref="camber://host-context.md">',
          resourceText,
          "</context>",
        ].join("\n"),
      ),
    ]);

    expect(items).toEqual([
      expect.objectContaining({
        eventKind: "user_message",
        content: [{ type: "text", text: "What is 2 plus 2?" }],
      }),
    ]);
  });

  it("strips host context replayed as separate trailing user chunks", () => {
    // claude-agent-acp replays the prompt as one chunk per block: the user
    // text, the bare resource URI, then the <context>-wrapped resource text.
    const context = hostContextBlock({
      assistantVersion: "4.3.8",
      userPrompt: "Always reply like a pirate.",
    });
    const resourceText =
      context.type === "resource" && "text" in context.resource ? context.resource.text : "";
    const items = applyAll([
      textChunk("user_message_chunk", "What is 2 plus 2?"),
      textChunk("user_message_chunk", "camber://host-context.md"),
      textChunk(
        "user_message_chunk",
        `\n<context ref="camber://host-context.md">\n${resourceText}\n</context>`,
      ),
    ]);

    expect(items).toEqual([
      expect.objectContaining({
        eventKind: "user_message",
        content: [{ type: "text", text: "What is 2 plus 2?" }],
      }),
    ]);
  });

  it("strips a raw inlined system instructions tag from loaded user chunks", () => {
    const context = hostContextBlock({ assistantVersion: "4.3.8" });
    const resourceText =
      context.type === "resource" && "text" in context.resource ? context.resource.text : "";
    const items = applyAll([textChunk("user_message_chunk", `What is 2 plus 2?\n${resourceText}`)]);

    expect(items).toEqual([
      expect.objectContaining({
        eventKind: "user_message",
        content: [{ type: "text", text: "What is 2 plus 2?" }],
      }),
    ]);
  });

  it("unwraps loaded user chunks and discards text outside the client boundary", () => {
    const items = applyAll([
      textChunk(
        "user_message_chunk",
        [
          `raw prefix ${USER_MESSAGE_START_BOUNDARY}What is 2 plus 2?${USER_MESSAGE_END_BOUNDARY}camber://host-context.md`,
          '<context ref="camber://host-context.md">',
          "# Amber Host Context",
          "",
          "You are running within Amber via the Agent Client Protocol (ACP).",
          "",
          "## Project Guidelines for Agent",
          "",
          "Always reply like a pirate.",
          "",
          "</context>",
        ].join("\n"),
      ),
    ]);

    expect(items).toEqual([
      expect.objectContaining({
        eventKind: "user_message",
        content: [{ type: "text", text: "What is 2 plus 2?" }],
      }),
    ]);
  });

  it("keeps loaded user chunks unchanged when there is no client boundary pair", () => {
    const text = "What is 2 plus 2?\ncamber://host-context.md\n<context>raw</context>";
    const items = applyAll([textChunk("user_message_chunk", text)]);

    expect(items).toEqual([
      expect.objectContaining({
        eventKind: "user_message",
        content: [{ type: "text", text }],
      }),
    ]);
  });

  it("keeps loaded user chunks unchanged when only one client boundary is present", () => {
    const text = `${USER_MESSAGE_START_BOUNDARY}What is 2 plus 2?`;
    const items = applyAll([textChunk("user_message_chunk", text)]);

    expect(items).toEqual([
      expect.objectContaining({
        eventKind: "user_message",
        content: [{ type: "text", text }],
      }),
    ]);
  });

  it("concatenates two text chunks with the same messageId", () => {
    const items = applyAll([
      textChunk("agent_message_chunk", "hel", "m1"),
      textChunk("agent_message_chunk", "lo", "m1"),
    ]);
    expect(items).toHaveLength(1);
    expect(items[0]).toMatchObject({
      eventKind: "agent_message",
      messageId: "m1",
      content: [{ type: "text", text: "hello" }],
    });
  });

  it("keeps text and image as separate content blocks in same message", () => {
    const items = applyAll([
      textChunk("agent_message_chunk", "see image:", "m1"),
      imageChunk("agent_message_chunk", "abc123", "m1"),
    ]);
    expect(items).toHaveLength(1);
    const msg = items[0] as SessionEvent & { eventKind: "agent_message" };
    expect(msg.content).toHaveLength(2);
    expect(msg.content[0]).toMatchObject({ type: "text", text: "see image:" });
    expect(msg.content[1]).toMatchObject({ type: "image", data: "abc123" });
  });

  it("creates separate messages for different messageIds", () => {
    const items = applyAll([
      textChunk("agent_message_chunk", "first", "m1"),
      textChunk("agent_message_chunk", "second", "m2"),
    ]);
    expect(items).toHaveLength(2);
    expect(items[0]).toMatchObject({ messageId: "m1", content: [{ text: "first" }] });
    expect(items[1]).toMatchObject({ messageId: "m2", content: [{ text: "second" }] });
  });

  it("uses camber/step_id as the message identity when messageId is absent", () => {
    const items = applyAll([
      textChunk("agent_message_chunk", "hel", undefined, { "camber/step_id": "step-1" }),
      textChunk("agent_message_chunk", "lo", undefined, { "camber/step_id": "step-1" }),
      textChunk("agent_message_chunk", "new", undefined, { "camber/step_id": "step-2" }),
    ]);

    expect(items).toHaveLength(2);
    expect(items[0]).toMatchObject({
      eventKind: "agent_message",
      messageId: "step-1",
      content: [{ type: "text", text: "hello" }],
    });
    expect(items[1]).toMatchObject({
      eventKind: "agent_message",
      messageId: "step-2",
      content: [{ type: "text", text: "new" }],
    });
  });

  it("groups null messageId chunks when contiguous, breaks on tool call", () => {
    const items = applyAll([
      textChunk("agent_message_chunk", "a"),
      textChunk("agent_message_chunk", "b"),
      toolCall("tc1", "Run test"),
      textChunk("agent_message_chunk", "c"),
    ]);
    expect(items).toHaveLength(3);
    expect(items[0]).toMatchObject({
      eventKind: "agent_message",
      messageId: null,
      content: [{ type: "text", text: "ab" }],
    });
    expect(items[1]).toMatchObject({ eventKind: "tool_call" });
    expect(items[2]).toMatchObject({
      eventKind: "agent_message",
      messageId: null,
      content: [{ type: "text", text: "c" }],
    });
  });

  it("merges tool_call_update into existing tool call", () => {
    const items = applyAll([
      toolCall("tc1", "Read file"),
      toolCallUpdate("tc1", { status: "completed", title: "Read file (done)" }),
    ]);
    expect(items).toHaveLength(1);
    expect(items[0]).toMatchObject({
      eventKind: "tool_call",
      toolCallId: "tc1",
      title: "Read file (done)",
      status: "completed",
    });
  });

  it("normalizes loaded sed shell calls to read tools", () => {
    const items = applyAll([
      {
        sessionUpdate: "tool_call",
        toolCallId: "tc1",
        title: "exec_command",
        kind: "execute",
        rawInput: { command: "sed -n '1,120p' ui/packages/features/src/acp/TurnMaterializer.ts" },
      } as SessionUpdate,
    ]);

    expect(items[0]).toMatchObject({
      eventKind: "tool_call",
      kind: "read",
      title: "Read TurnMaterializer.ts",
      locations: [{ path: "ui/packages/features/src/acp/TurnMaterializer.ts" }],
    });
  });

  it("normalizes loaded rg shell calls to search tools", () => {
    const items = applyAll([
      {
        sessionUpdate: "tool_call",
        toolCallId: "tc1",
        title: "shell",
        kind: "execute",
        rawInput: { command: ["bash", "-lc", 'rg -n "tool_call" ui/packages/features/src/acp'] },
      } as SessionUpdate,
    ]);

    expect(items[0]).toMatchObject({
      eventKind: "tool_call",
      kind: "search",
      title: "Search tool_call in ui/packages/features/src/acp",
    });
  });

  it("normalizes loaded find shell calls to search tools", () => {
    const items = applyAll([
      {
        sessionUpdate: "tool_call",
        toolCallId: "tc1",
        title: "container.exec",
        kind: "execute",
        rawInput: { command: ["find", "ui/packages/features/src/acp", "-name", "*.ts"] },
      } as SessionUpdate,
    ]);

    expect(items[0]).toMatchObject({
      eventKind: "tool_call",
      kind: "search",
      title: "List ui/packages/features/src/acp",
      locations: [{ path: "ui/packages/features/src/acp" }],
    });
  });

  it("leaves non-read/search shell calls unchanged", () => {
    const items = applyAll([
      {
        sessionUpdate: "tool_call",
        toolCallId: "tc1",
        title: "exec_command",
        kind: "execute",
        rawInput: { command: "pnpm test" },
      } as SessionUpdate,
    ]);

    expect(items[0]).toMatchObject({
      eventKind: "tool_call",
      kind: "execute",
      title: "exec_command",
    });
  });

  it("completes open tool calls when a turn is finalized", () => {
    const m = new TurnMaterializer();
    m.apply(toolCall("tc1", "Generate image"));
    m.apply(toolCallUpdate("tc1", { status: "in_progress" }));
    m.apply(toolCall("tc2", "Read file"));
    m.apply(toolCallUpdate("tc2", { status: "failed" }));

    m.completeOpenToolCalls();

    expect(m.events[0]).toMatchObject({ toolCallId: "tc1", status: "completed" });
    expect(m.events[1]).toMatchObject({ toolCallId: "tc2", status: "failed" });
  });

  it("tracks turn ranges from prompt lifecycle metadata", () => {
    const m = new TurnMaterializer();
    m.startTurn("2026-06-02T10:00:00.000Z");
    expect(m.currentTurnStartIndex).toBe(0);
    m.apply(toolCall("tc1", "Read file"));
    m.apply(textChunk("agent_message_chunk", "done"));

    m.completeOpenToolCalls("2026-06-02T10:03:00.000Z");
    expect(m.currentTurnStartIndex).toBeNull();

    expect(m.events[0]).toMatchObject({
      eventKind: "tool_call",
    });
    expect(m.turns).toEqual([
      {
        startedAt: "2026-06-02T10:00:00.000Z",
        endedAt: "2026-06-02T10:03:00.000Z",
        startIndex: 0,
        endIndex: 1,
      },
    ]);
    expect(m.events[1]).toEqual({
      eventKind: "agent_message",
      messageId: null,
      content: [{ type: "text", text: "done" }],
    });
  });

  it("cancels open tool calls when a turn is cancelled", () => {
    const m = new TurnMaterializer();
    m.apply(toolCall("tc1", "Generate image"));
    m.apply(toolCallUpdate("tc1", { status: "in_progress" }));
    m.apply(toolCall("tc2", "Read file"));
    m.apply(toolCallUpdate("tc2", { status: "failed" }));

    m.cancelOpenToolCalls();

    expect(m.events[0]).toMatchObject({ toolCallId: "tc1", status: "cancelled" });
    expect(m.events[1]).toMatchObject({ toolCallId: "tc2", status: "failed" });
  });

  it("marks the turn as interrupted when cancelled", () => {
    const m = new TurnMaterializer();
    m.startTurn("2026-06-02T10:00:00.000Z");
    m.apply(toolCall("tc1", "Read file"));

    m.cancelOpenToolCalls("2026-06-02T10:03:00.000Z");

    expect(m.turns).toEqual([
      {
        startedAt: "2026-06-02T10:00:00.000Z",
        endedAt: "2026-06-02T10:03:00.000Z",
        startIndex: 0,
        endIndex: 0,
        interrupted: true,
      },
    ]);
  });

  it("ignores tool_call_update for unknown toolCallId", () => {
    const items = applyAll([toolCallUpdate("unknown", { status: "completed" })]);
    expect(items).toHaveLength(0);
  });

  it("tracks plan separately from events", () => {
    const m = new TurnMaterializer();
    expect(m.plan).toBeNull();

    m.apply(plan([{ content: "step 1", priority: "high", status: "pending" }]));
    expect(m.events).toHaveLength(0);
    expect(m.plan).toMatchObject({
      entries: [{ content: "step 1", status: "pending" }],
    });

    m.apply(
      plan([
        { content: "step 1", priority: "high", status: "completed" },
        { content: "step 2", priority: "medium", status: "in_progress" },
      ]),
    );
    expect(m.events).toHaveLength(0);
    expect(m.plan).toMatchObject({
      entries: [
        { content: "step 1", status: "completed" },
        { content: "step 2", status: "in_progress" },
      ],
    });
  });

  describe("plan entry reconciliation", () => {
    it("keeps entries at their first-seen position when an update reorders them", () => {
      const m = new TurnMaterializer();
      m.apply(
        plan([
          { content: "gather ingredients", priority: "medium", status: "completed" },
          { content: "boil water", priority: "medium", status: "in_progress" },
          { content: "cut guanciale", priority: "medium", status: "pending" },
          { content: "whisk eggs", priority: "medium", status: "pending" },
        ]),
      );
      m.apply(
        plan([
          { content: "cut guanciale", priority: "medium", status: "completed" },
          { content: "whisk eggs", priority: "medium", status: "in_progress" },
          { content: "gather ingredients", priority: "medium", status: "completed" },
          { content: "boil water", priority: "medium", status: "completed" },
        ]),
      );
      expect(m.plan?.entries.map((e) => e.content)).toEqual([
        "gather ingredients",
        "boil water",
        "cut guanciale",
        "whisk eggs",
      ]);
      expect(m.plan?.entries.map((e) => e.status)).toEqual([
        "completed",
        "completed",
        "completed",
        "in_progress",
      ]);
    });

    it("appends new entries at the end in update order", () => {
      const m = new TurnMaterializer();
      m.apply(plan([{ content: "step 1", priority: "medium", status: "in_progress" }]));
      m.apply(
        plan([
          { content: "step 3", priority: "medium", status: "pending" },
          { content: "step 1", priority: "medium", status: "completed" },
          { content: "step 2", priority: "medium", status: "pending" },
        ]),
      );
      expect(m.plan?.entries.map((e) => e.content)).toEqual(["step 1", "step 3", "step 2"]);
    });

    it("drops entries missing from an update", () => {
      const m = new TurnMaterializer();
      m.apply(
        plan([
          { content: "keep", priority: "medium", status: "pending" },
          { content: "remove", priority: "medium", status: "pending" },
        ]),
      );
      m.apply(plan([{ content: "keep", priority: "medium", status: "completed" }]));
      expect(m.plan?.entries).toEqual([
        { content: "keep", priority: "medium", status: "completed" },
      ]);
    });

    it("replaces the plan when an update shares no entries", () => {
      const m = new TurnMaterializer();
      m.apply(
        plan([
          { content: "old a", priority: "medium", status: "completed" },
          { content: "old b", priority: "medium", status: "completed" },
        ]),
      );
      m.apply(
        plan([
          { content: "new b", priority: "medium", status: "pending" },
          { content: "new a", priority: "medium", status: "pending" },
        ]),
      );
      expect(m.plan?.entries.map((e) => e.content)).toEqual(["new b", "new a"]);
    });

    it("takes the first plan after reset verbatim", () => {
      const m = new TurnMaterializer();
      m.apply(
        plan([
          { content: "a", priority: "medium", status: "pending" },
          { content: "b", priority: "medium", status: "pending" },
        ]),
      );
      m.reset();
      m.apply(
        plan([
          { content: "b", priority: "medium", status: "pending" },
          { content: "a", priority: "medium", status: "pending" },
        ]),
      );
      expect(m.plan?.entries.map((e) => e.content)).toEqual(["b", "a"]);
    });
  });

  it("appends mode_change event for current_mode_update", () => {
    const items = applyAll([modeUpdate("code")]);
    expect(items).toHaveLength(1);
    expect(items[0]).toEqual({ eventKind: "mode_change", currentModeId: "code" });
  });

  it("appends multiple mode_change events (not replace)", () => {
    const items = applyAll([modeUpdate("code"), modeUpdate("debug"), modeUpdate("chat")]);
    expect(items).toHaveLength(3);
    expect(items[0]).toEqual({ eventKind: "mode_change", currentModeId: "code" });
    expect(items[1]).toEqual({ eventKind: "mode_change", currentModeId: "debug" });
    expect(items[2]).toEqual({ eventKind: "mode_change", currentModeId: "chat" });
  });

  it("excludes session-level updates from output", () => {
    const items = applyAll([
      { sessionUpdate: "config_option_update", configOptions: [] } as SessionUpdate,
      { sessionUpdate: "usage_update", size: 100, used: 50 } as SessionUpdate,
      { sessionUpdate: "session_info_update", title: "test" } as SessionUpdate,
      { sessionUpdate: "available_commands_update", availableCommands: [] } as SessionUpdate,
    ]);
    expect(items).toHaveLength(0);
  });

  it("maintains first-appearance order for interleaved items", () => {
    const items = applyAll([
      textChunk("user_message_chunk", "hello", "m1"),
      textChunk("agent_message_chunk", "thinking...", "m2"),
      toolCall("tc1", "Search"),
      toolCallUpdate("tc1", { status: "completed" }),
      textChunk("agent_message_chunk", "done", "m3"),
    ]);
    expect(items.map((i) => i.eventKind)).toEqual([
      "user_message",
      "agent_message",
      "tool_call",
      "agent_message",
    ]);
    expect(items[0]).toMatchObject({ eventKind: "user_message" });
    expect(items[1]).toMatchObject({
      eventKind: "agent_message",
      content: [{ text: "thinking..." }],
    });
    expect(items[2]).toMatchObject({ eventKind: "tool_call", status: "completed" });
    expect(items[3]).toMatchObject({ eventKind: "agent_message", content: [{ text: "done" }] });
  });

  it("handles thought chunks with correct eventKind", () => {
    const items = applyAll([textChunk("agent_thought_chunk", "hmm", "t1")]);
    expect(items[0]).toMatchObject({ eventKind: "agent_thought", messageId: "t1" });
  });

  it("keeps only the newest bounded tail of an oversized thought", () => {
    const items = applyAll([
      textChunk("agent_thought_chunk", "a".repeat(MAX_AGENT_THOUGHT_TEXT_CHARS), "t1"),
      textChunk("agent_thought_chunk", "latest", "t1"),
    ]);
    const thought = items[0];
    expect(thought.eventKind).toBe("agent_thought");
    if (thought.eventKind !== "agent_thought") throw new Error("expected agent_thought");

    const text = thought.content[0];
    expect(text?.type).toBe("text");
    if (text?.type !== "text") throw new Error("expected text");
    expect(text.text).toHaveLength(MAX_AGENT_THOUGHT_TEXT_CHARS);
    expect(text.text.endsWith("latest")).toBe(true);
    expect(thought.truncated).toBe(true);
  });

  it("caps a single oversized thought chunk without affecting assistant messages", () => {
    const oversized = "x".repeat(MAX_AGENT_THOUGHT_TEXT_CHARS + 100);
    const items = applyAll([
      textChunk("agent_thought_chunk", oversized, "t1"),
      textChunk("agent_message_chunk", oversized, "m1"),
    ]);
    const thought = items[0];
    const message = items[1];
    expect(thought).toMatchObject({ eventKind: "agent_thought", truncated: true });
    if (thought.eventKind !== "agent_thought") throw new Error("expected agent_thought");
    expect(thought.content[0]).toMatchObject({ text: "x".repeat(MAX_AGENT_THOUGHT_TEXT_CHARS) });
    expect(message).toMatchObject({
      eventKind: "agent_message",
      content: [{ text: oversized }],
    });
  });

  it("bounds non-text thought blocks without affecting assistant content", () => {
    const imageData = "x".repeat(MAX_AGENT_THOUGHT_CONTENT_BYTES / 4);
    const thoughtChunks = Array.from({ length: 8 }, (_, index) =>
      imageChunk("agent_thought_chunk", `${index}${imageData}`, "t1"),
    );
    const items = applyAll([...thoughtChunks, imageChunk("agent_message_chunk", imageData, "m1")]);
    const thought = items[0];
    const message = items[1];
    expect(thought.eventKind).toBe("agent_thought");
    if (thought.eventKind !== "agent_thought") throw new Error("expected agent_thought");

    expect(thought.truncated).toBe(true);
    expect(thought.content.length).toBeGreaterThan(0);
    expect(thought.content.length).toBeLessThan(thoughtChunks.length);
    expect(thought.content.at(-1)).toMatchObject({ type: "image", data: `7${imageData}` });
    expect(message).toMatchObject({
      eventKind: "agent_message",
      content: [{ type: "image", data: imageData }],
    });
  });

  it("drops an individual non-text thought block larger than the whole budget", () => {
    const items = applyAll([
      imageChunk("agent_thought_chunk", "x".repeat(MAX_AGENT_THOUGHT_CONTENT_BYTES), "t1"),
    ]);

    expect(items[0]).toMatchObject({
      eventKind: "agent_thought",
      content: [],
      truncated: true,
    });
  });

  describe("reset", () => {
    it("clears all state", () => {
      const m = new TurnMaterializer();
      m.apply(textChunk("agent_message_chunk", "hello", "m1"));
      m.apply(toolCall("tc1", "Run"));
      m.apply(plan([{ content: "step", priority: "high", status: "pending" }]));
      expect(m.events).toHaveLength(2);
      expect(m.plan).not.toBeNull();

      m.reset();
      expect(m.events).toHaveLength(0);
      expect(m.plan).toBeNull();

      m.apply(textChunk("agent_message_chunk", "fresh", "m2"));
      expect(m.events).toHaveLength(1);
      expect(m.events[0]).toMatchObject({ content: [{ text: "fresh" }] });
    });

    it("does not merge with pre-reset messages", () => {
      const m = new TurnMaterializer();
      m.apply(textChunk("agent_message_chunk", "old", "m1"));
      m.reset();
      m.apply(textChunk("agent_message_chunk", "new", "m1"));
      expect(m.events).toHaveLength(1);
      expect(m.events[0]).toMatchObject({ content: [{ text: "new" }] });
    });
  });

  describe("tool_name-driven rendering", () => {
    it("detects directory listings by Pool and Claude tool names", () => {
      for (const meta of [{ tool_name: "list_directory" }, { claudeCode: { toolName: "LS" } }]) {
        const event = firstTool([
          acpTool({ kind: "read", rawInput: { path: "/repo" }, _meta: meta }),
        ]);

        expect(getToolName(event)).toBe("list_directory");
        expect(isDirectoryListing(event)).toBe(true);
        expect(getToolIcon(event)).toBe("folder");
      }
    });

    it("leaves ordinary reads as file reads", () => {
      for (const fields of [
        { rawInput: { path: "/repo/a.ts" }, _meta: { tool_name: "read" } },
        { title: "List `.`", rawInput: { path: "/repo" } },
      ]) {
        const event = firstTool([acpTool({ kind: "read", ...fields })]);

        expect(isDirectoryListing(event)).toBe(false);
        expect(getToolIcon(event)).toMatchObject({ type: "file" });
      }
    });

    it("labels Pool and Claude writes as creates", () => {
      for (const meta of [{ tool_name: "write" }, { claudeCode: { toolName: "Write" } }]) {
        const event = firstTool([acpTool({ kind: "edit", _meta: meta })]);

        expect(getToolName(event)).toBe("write");
        expect(getToolNameLabel(event)).toBe("Create");
        expect(isFileWrite(event)).toBe(true);
      }
    });

    it("applies a late live update when prepend reveals its original tool", () => {
      const head = new TurnMaterializer();
      head.discardBoundaryEvents();
      head.apply({
        sessionUpdate: "tool_call_update",
        toolCallId: "old",
        title: "updated",
        status: "in_progress",
      });
      head.completeOpenToolCalls();
      const earlier = new TurnMaterializer();
      earlier.apply({
        sessionUpdate: "tool_call",
        toolCallId: "old",
        title: "original",
        kind: "read",
      });
      expect(head.prependFromSources(earlier).next().done).toBe(true);
      expect(head.events).toMatchObject([
        { eventKind: "tool_call", title: "updated", kind: "read", status: "completed" },
      ]);
    });

    it("keeps tool names across partial metadata updates", () => {
      const event = firstTool([
        acpTool({
          toolCallId: "w1",
          kind: "edit",
          _meta: { "camber/step_id": "step-1", tool_name: "write" },
        }),
        acpToolUpdate("w1", {
          status: "completed",
          _meta: { "camber/step_id": "step-1" },
        }),
      ]);

      expect(event.status).toBe("completed");
      expect(getToolName(event)).toBe("write");
      expect(getToolNameLabel(event)).toBe("Create");
    });

    it("keeps nested Claude tool names across partial metadata updates", () => {
      const event = firstTool([
        acpTool({
          toolCallId: "claude-w1",
          kind: "edit",
          _meta: { claudeCode: { toolName: "Write", id: "1" } },
        }),
        acpToolUpdate("claude-w1", {
          status: "completed",
          _meta: { claudeCode: { id: "1" } },
        }),
      ]);

      expect(getToolName(event)).toBe("write");
      expect(getToolNameLabel(event)).toBe("Create");
    });

    it("leaves real edits without a label override", () => {
      const event = firstTool([acpTool({ kind: "edit", _meta: { tool_name: "edit" } })]);

      expect(getToolNameLabel(event)).toBeUndefined();
    });

    it("recovers write contents and synthetic diff from raw input after completion", () => {
      const event = firstTool([
        acpTool({
          toolCallId: "w1",
          kind: "edit",
          rawInput: { path: "/repo/fb8/index.html", contents: "<!doctype html>\n<html></html>" },
          _meta: { "camber/step_id": "s1", tool_name: "write" },
        }),
        acpToolUpdate("w1", {
          status: "completed",
          content: [
            { type: "content", content: { type: "text", text: "Created file index.html" } },
          ],
          _meta: { "camber/step_id": "s1" },
        }),
      ]);

      expect(getWrittenFileContents(event)).toBe("<!doctype html>\n<html></html>");
      expect(getWrittenFileDiff(event)).toEqual({
        type: "diff",
        path: "/repo/fb8/index.html",
        oldText: "",
        newText: "<!doctype html>\n<html></html>",
      });
    });

    it("resolves a Claude write's synthetic diff from file_path/content without locations", () => {
      const event = firstTool([
        acpTool({
          toolCallId: "claude-w1",
          kind: "edit",
          rawInput: { file_path: "/repo/fb/index.html", content: "<!doctype html>" },
          _meta: { claudeCode: { toolName: "Write" } },
        }),
      ]);

      expect(getWrittenFileContents(event)).toBe("<!doctype html>");
      expect(getWrittenFileDiff(event)).toEqual({
        type: "diff",
        path: "/repo/fb/index.html",
        oldText: "",
        newText: "<!doctype html>",
      });
    });

    it("does not treat reads as file writes", () => {
      const event = firstTool([acpTool({ kind: "read", _meta: { tool_name: "read" } })]);

      expect(isFileWrite(event)).toBe(false);
      expect(getWrittenFileContents(event)).toBeUndefined();
      expect(getWrittenFileDiff(event)).toBeUndefined();
    });
  });
});
