import type { ContentBlock } from "@agentclientprotocol/sdk";
import { FormModel, type FieldModel } from "../elicitation";
import type { ACPQueuedPrompt } from "./features/session/types";
import { isRecord } from "./owned/wire";
import type { SessionEvent } from "./types";

const open = "<send_user_message_question_reply>";
const close = "</send_user_message_question_reply>";

export interface CodexQuestions {
  id: string;
  messageId: string;
  model: FormModel;
}

// Unlike item/tool/requestUserInput, these messages have no outstanding RPC.
// Codex may keep working after asking, or finish before the user replies.
export function pendingCodexQuestions(
  events: readonly SessionEvent[],
  sessionId: string,
  queue: readonly ACPQueuedPrompt[] = [],
): CodexQuestions | undefined {
  for (let i = events.length - 1; i >= 0; i--) {
    const event = events[i];
    if (event.eventKind === "user_message" || event.eventKind === "handoff") return;
    if (event.eventKind !== "agent_message" || !event.messageId) continue;
    const codex = event._meta?.codex;
    if (!isRecord(codex) || !Array.isArray(codex.questions) || !codex.questions.length) continue;

    // A steer can fall back to the queue as a turn finishes. Only hide
    // this form while its own reply is queued, so cancelling restores it.
    if (
      queue.some(({ content }) =>
        content.some((block) =>
          parseReply(block)?.some((answer) => answer.messageId === event.messageId),
        ),
      )
    )
      return;

    const properties: Record<string, FieldModel> = {};
    for (const [index, q] of codex.questions.entries()) {
      if (!isRecord(q) || typeof q.title !== "string" || !q.title.trim()) return;
      const options = q.options ?? [];
      if (!Array.isArray(options) || !options.every((o) => typeof o === "string")) return;
      const choices = [...new Set<string>(options)]
        .filter((o) => o.trim())
        .map((value) => ({ const: value }));
      properties[`q${index}`] = choices.length
        ? { description: q.title, anyOf: [{ oneOf: choices }, { type: "string" }] }
        : { description: q.title, type: "string" };
    }
    return {
      id: JSON.stringify([sessionId, event.messageId]),
      messageId: event.messageId,
      model: new FormModel({ type: "object", properties, required: Object.keys(properties) }),
    };
  }
}

type Answer = { question: string; answer: string };

function summary(answers: Answer[]): string {
  return answers
    .map(({ question, answer }) => (answers.length === 1 ? answer : `${question} ${answer}`))
    .join("\n\n");
}

// Match the ChatGPT client format, including the JSON-encoded tuple inside the reply.
export function codexQuestionReply(request: CodexQuestions, values: Record<string, unknown>) {
  const answers = request.model.fields.map(({ name, field }, index) => ({
    question: field.description!,
    answer: String(values[name]),
    questionItemId: JSON.stringify(["request_user_input_async", request.messageId, index]),
  }));
  const text = `${open}\n${JSON.stringify(answers)}\n${close}`;
  return { text: summary(answers), content: [{ type: "text" as const, text }] };
}

// Only unwrap a complete, valid reply. Keep ordinary text, examples and malformed
// envelopes verbatim, and leave the original blocks available for retries.
export function displayCodexReply(block: ContentBlock): ContentBlock {
  const answers = parseReply(block);
  return answers && block.type === "text" ? { ...block, text: summary(answers) } : block;
}

function parseReply(block: ContentBlock) {
  if (block.type !== "text") return;
  const text = block.text.trim();
  if (!text.startsWith(open) || !text.endsWith(close)) return;
  try {
    const replies: unknown = JSON.parse(text.slice(open.length, -close.length));
    if (!Array.isArray(replies) || !replies.length) return;
    const answers: (Answer & { messageId: string })[] = [];
    for (const reply of replies) {
      if (
        !isRecord(reply) ||
        typeof reply.answer !== "string" ||
        typeof reply.question !== "string" ||
        typeof reply.questionItemId !== "string"
      )
        return;
      const key: unknown = JSON.parse(reply.questionItemId.replaceAll("&quot;", '"'));
      if (
        !Array.isArray(key) ||
        key.length !== 3 ||
        key[0] !== "request_user_input_async" ||
        typeof key[1] !== "string" ||
        !Number.isSafeInteger(key[2]) ||
        key[2] < 0
      )
        return;
      answers.push({ messageId: key[1], question: reply.question, answer: reply.answer });
    }
    return answers;
  } catch {
    return;
  }
}
