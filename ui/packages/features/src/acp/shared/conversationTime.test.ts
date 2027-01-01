import { expect, it, vi } from "vitest";
import { batchConversationTimes, formatConversationTime } from "./time";

it("uses local time today and the system calendar date on earlier days", () => {
  const now = new Date(2027, 0, 1, 23, 55);
  const morning = new Date(2027, 0, 1, 8, 4);
  const yesterday = new Date(2026, 11, 31, 23, 59);
  expect(formatConversationTime(morning.toISOString(), now)).toBe(
    new Intl.DateTimeFormat(undefined, { timeStyle: "short" }).format(morning),
  );
  expect(formatConversationTime(yesterday.toISOString(), now)).toBe(yesterday.toLocaleDateString());
  expect(formatConversationTime(morning.toISOString(), new Date(2027, 0, 2))).toBe(
    morning.toLocaleDateString(),
  );
  expect(formatConversationTime("invalid", now)).toBe("");
});

it("batches visible timestamps and preserves the Mac's clock and date overrides", async () => {
  const today = { label: "7:15 pm", title: "01/01/2027, 7:15:00 pm" };
  const earlier = { label: "03/12/2026", title: "03/12/2026, 7:15:00 pm" };
  const formatConversationTimes = vi
    .fn()
    .mockResolvedValueOnce([today, earlier])
    .mockResolvedValueOnce([{ ...today, label: "19:15" }]);
  const format = batchConversationTimes({ formatConversationTimes });
  const timestamps = [Date.UTC(2027, 0, 1, 19, 15), Date.UTC(2026, 11, 3, 19, 15)];
  expect(await Promise.all(timestamps.map(format))).toEqual([today, earlier]);
  expect(formatConversationTimes).toHaveBeenCalledExactlyOnceWith(timestamps);
  expect((await format(timestamps[0]!))?.label).toBe("19:15");
});

it("allows the webview fallback when native formatting is unavailable", async () => {
  const format = batchConversationTimes({
    formatConversationTimes: vi.fn().mockRejectedValue(new Error("unavailable")),
  });
  expect(await format(0)).toBeUndefined();
});
