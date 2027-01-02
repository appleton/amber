import { expect, it, vi } from "vitest";
import { codexHistoryUpdates, readCodexHistory } from "./codexHistory";

it("only polls the mutable tail and follows new pages", async () => {
  const previous = new Map(
    ["", "second", "third"].map((key) => [key, { revision: key, updates: [{ messageId: key }] }]),
  );
  const fetchPage = vi
    .fn()
    .mockResolvedValueOnce({ append: true, updates: [{ messageId: "new" }], nextCursor: "fourth" })
    .mockResolvedValueOnce({ updates: [{ messageId: "last" }] });
  const pages = await readCodexHistory(fetchPage, previous, true, () => false);
  expect(fetchPage.mock.calls).toEqual([
    ["third", "third"],
    ["fourth", undefined],
  ]);
  expect([...codexHistoryUpdates(pages!)]).toEqual(
    ["", "second", "third", "new", "last"].map((messageId) => ({ messageId })),
  );
});

it("refreshes the start of a live turn spanning multiple pages", async () => {
  const previous = new Map([
    ["", { revision: "one", updates: [{ messageId: "closed" }] }],
    ["two", { revision: "two", updates: [{ _meta: { "camber/codexTurnStatus": "inProgress" } }] }],
    ["three", { revision: "three", updates: [{ messageId: "tail" }] }],
  ]);
  const fetchPage = vi
    .fn()
    .mockResolvedValueOnce({
      updates: [{ _meta: { "camber/codexTurnStatus": "completed" } }],
      nextCursor: "three",
    })
    .mockResolvedValueOnce({ append: true, updates: [] });
  const pages = await readCodexHistory(fetchPage, previous, true, () => false);
  expect(fetchPage.mock.calls).toEqual([
    ["two", "two"],
    ["three", "three"],
  ]);
  expect(pages?.get("two")?.updates[0]?._meta).toEqual({ "camber/codexTurnStatus": "completed" });
});

it("joins oversized updates before rendering them", () => {
  const event = { sessionUpdate: "agent_message_chunk", content: { type: "text", text: "a🪵b" } };
  const raw = JSON.stringify(event);
  expect([
    ...codexHistoryUpdates(
      new Map([
        ["", { updates: [{ historyFragment: raw.slice(0, 22), final: false }] }],
        ["next", { updates: [{ historyFragment: raw.slice(22), final: true }] }],
      ]),
    ),
  ]).toEqual([event]);
});
