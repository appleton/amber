import { describe, expect, it } from "vitest";
import { codexQuestionReply, displayUserContent, pendingCodexQuestions } from "./codexQuestions";
import { TurnMaterializer } from "./TurnMaterializer";

describe("Codex async questions", () => {
  it("attaches questions after streamed text and preserves order and free text in replies", () => {
    const m = new TurnMaterializer("complete", "codex-acp");
    const chunk = {
      sessionUpdate: "agent_message_chunk" as const,
      messageId: "call_1",
      content: { type: "text" as const, text: "Which tests? Notes?" },
    };
    m.apply(chunk);
    expect(pendingCodexQuestions(m.events, "thread")).toBeUndefined();
    m.apply({
      ...chunk,
      content: { type: "text", text: "" },
      _meta: {
        codex: {
          questions: [
            { title: "Which tests?", options: ["Focused", "Full", "Focused"] },
            { title: "Notes?", options: null },
          ],
        },
      },
    });
    m.apply({ ...chunk, messageId: "next", content: { type: "text", text: "Still working" } });
    const request = pendingCodexQuestions(m.events, "thread");
    expect(request).toBeDefined();
    const reply = codexQuestionReply(request!, { q0: "Full", q1: 'Include "desktop"' });
    expect(reply.text).toBe('Which tests? Full\n\nNotes? Include "desktop"');
    expect(displayUserContent(reply.content, "codex-acp")[0]).toEqual({
      type: "text",
      text: reply.text,
    });
    expect(pendingCodexQuestions(m.events, "thread", [{ ...reply, cwd: "/" }])).toBeUndefined();
    const unrelated = {
      text: "Later",
      content: [{ type: "text" as const, text: "Later" }],
      cwd: "/",
    };
    expect(pendingCodexQuestions(m.events, "thread", [unrelated])?.id).toBe(request?.id);
    expect(JSON.parse(reply.content[0].text.split("\n")[1])).toEqual([
      {
        questionItemId: '["request_user_input_async","call_1",0]',
        question: "Which tests?",
        answer: "Full",
      },
      {
        questionItemId: '["request_user_input_async","call_1",1]',
        question: "Notes?",
        answer: 'Include "desktop"',
      },
    ]);
  });

  it("matches delayed replies to their question even when another question has arrived", () => {
    const ask = (messageId: string) => ({
      eventKind: "agent_message" as const,
      messageId,
      content: [],
      _meta: { codex: { questions: [{ title: "Which tests?" }] } },
    });
    const events = [ask("first"), ask("second")];
    const first = pendingCodexQuestions(events, "thread");
    expect(first?.messageId).toBe("first");
    expect(pendingCodexQuestions(events, "thread", [], new Set([first!.id]))?.messageId).toBe(
      "second",
    );
    const reply = (messageId: string) => ({
      eventKind: "user_message" as const,
      messageId: "reply-" + messageId,
      content: codexQuestionReply(pendingCodexQuestions([ask(messageId)], "thread")!, {
        q0: "Unit tests",
      }).content,
    });
    expect(pendingCodexQuestions([...events, reply("first")], "thread")?.messageId).toBe("second");
    expect(pendingCodexQuestions([...events, reply("second")], "thread")?.messageId).toBe("first");
    expect(
      pendingCodexQuestions([...events, reply("first"), reply("second")], "thread"),
    ).toBeUndefined();
  });

  it("leaves malformed questions and non-reply messages alone", () => {
    expect(
      pendingCodexQuestions(
        [
          {
            eventKind: "agent_message",
            messageId: "m1",
            content: [],
            _meta: { codex: { questions: [{ title: "Tests?", options: [1] }] } },
          },
        ],
        "thread",
      ),
    ).toBeUndefined();
    for (const text of [
      "What is <send_user_message_question_reply>?",
      "<send_user_message_question_reply>invalid</send_user_message_question_reply>",
      '<send_user_message_question_reply>[{"answer":"test"}]</send_user_message_question_reply>',
      '<send_user_message_question_reply>[{"answer":"test","question":"Q","questionItemId":"[]"}]</send_user_message_question_reply>',
    ]) {
      const block = { type: "text" as const, text };
      expect(displayUserContent([block], "codex-acp")[0]).toBe(block);
    }
  });
});
