import { expect, it, vi } from "vitest";
import { RemoteTerminals } from "./remoteTerminals";

it("delivers a warm attach snapshot before live output and deduplicates its boundary", async () => {
  let reply!: (result: unknown) => void;
  const request = vi.fn(
    async () =>
      new Promise((resolve) => {
        reply = resolve;
      }),
  );
  const emit = vi.fn();
  const terminals = new RemoteTerminals(request, emit, true);
  const write = (seq: number, data: string) =>
    terminals.notification("camber/remoteTerminal/didWrite", { terminalId: "t", seq, data });
  write(2, "é");
  const attaching = terminals.reattach();
  expect(request).toHaveBeenCalledWith("camber/remoteTerminal/attach", {
    sessions: [{ terminalId: "t", sinceSeq: 2 }],
  });
  write(3, "b");
  write(4, "c");
  reply({ sessions: [{ terminalId: "t", alive: true, seq: 3, data: "b" }] });
  await attaching;
  expect(emit.mock.calls.map((call) => call[1][0].data)).toEqual(["é", "b", "c"]);
});

it("retries a failed attach when listing a surviving terminal", async () => {
  const tabs = [{ id: "t" }];
  const request = vi
    .fn()
    .mockResolvedValueOnce({ tabs })
    .mockRejectedValueOnce(new Error("busy"))
    .mockResolvedValueOnce({ tabs })
    .mockResolvedValueOnce({ sessions: [{ terminalId: "t", alive: true }] });
  const terminals = new RemoteTerminals(request, vi.fn());
  await terminals.handle("listAssistantTerminals", []);
  await terminals.handle("listAssistantTerminals", []);
  expect(request.mock.calls.map(([method]) => method.split("/").pop())).toEqual([
    "list",
    "attach",
    "list",
    "attach",
  ]);
});

it("reattaches stale and live IDs in bounded groups", async () => {
  const request = vi.fn().mockResolvedValue({ sessions: [] });
  const terminals = new RemoteTerminals(request, vi.fn());
  const sessions = Array.from({ length: 17 }, (_, i) => ({ terminalId: String(i), sinceSeq: 0 }));
  await terminals.reattach(sessions);
  const groups = request.mock.calls.map(([, p]) => p.sessions);
  expect(groups.map((g) => g.length)).toEqual([8, 8, 1]);
  expect(groups.flat()).toEqual(sessions);
});
