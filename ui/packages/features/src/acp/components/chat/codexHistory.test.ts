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
