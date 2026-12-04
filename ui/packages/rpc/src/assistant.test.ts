import { describe, expect, it } from "vitest";
import {
  coalesceACPTextChunkNotificationBatch,
  webviewCommandForHelperNotification,
} from "./assistant";

function textChunk(
  text: string,
  sequence: number,
  options: { messageId?: string; sessionId?: string; kind?: string } = {},
) {
  return {
    agentServer: "codex-acp",
    sessionEpoch: "epoch-1",
    sessionSeq: sequence,
    message: {
      jsonrpc: "2.0",
      method: "session/update",
      params: {
        sessionId: options.sessionId ?? "session-1",
        update: {
          sessionUpdate: options.kind ?? "agent_message_chunk",
          content: { type: "text", text },
          messageId: options.messageId ?? "message-1",
        },
      },
    },
  };
}

function chunkText(value: unknown): string | undefined {
  return (value as any)?.message?.params?.update?.content?.text;
}

describe("coalesceACPTextChunkNotificationBatch", () => {
  it("keeps debug messages ordered across text, tools and message IDs", () => {
    const toolUpdate = {
      agentServer: "codex-acp",
      message: {
        jsonrpc: "2.0",
        method: "session/update",
        params: {
          sessionId: "session-1",
          update: { sessionUpdate: "tool_call_update", toolCallId: "tool-1" },
        },
      },
    };

    const result = coalesceACPTextChunkNotificationBatch([
      textChunk("a", 1),
      textChunk("b", 2),
      textChunk("c", 3),
      toolUpdate,
      textChunk("d", 4, { messageId: "message-2" }),
      textChunk("e", 5, { messageId: "message-2" }),
    ]);

    expect(result.notifications).toHaveLength(3);
    expect(chunkText(result.notifications[0])).toBe("abc");
    expect(result.notifications[1]).toBe(toolUpdate);
    expect(chunkText(result.notifications[2])).toBe("de");
  });
});

describe("conversation invalidation routing", () => {
  it.each([
    ["camber/conversation/overviewDidChange", "conversationOverviewDidChange"],
    ["camber/conversation/agent/didChange", "conversationAgentDidChange"],
    ["camber/conversation/debug/didChange", "conversationDebugDidChange"],
  ])("routes %s to its webview listener", (method, command) => {
    expect(webviewCommandForHelperNotification(method)).toBe(command);
  });
});

it.each([
  ["authenticate/update", "jsonrpcNotify"],
  ["_authenticate/update", "jsonrpcNotify"],
  ["session/update", undefined],
])("routes only live auth progress from wrapped messages (%s)", (method, command) => {
  expect(
    webviewCommandForHelperNotification("camber/jsonrpc/notify", { message: { method } }),
  ).toBe(command);
});
