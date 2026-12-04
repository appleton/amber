import { expect, it } from "vitest";
import type { SessionRow } from "./sessionEvents";
import { SessionProjection } from "./sessionProjection.svelte";

// Legacy ACPSession only exposes Camber extensions for the default Poolside
// agent, so another agent's _poolside/compaction_update shows no banner.
it.each([
  ["poolside", [true, false]],
  ["fixture-compact", [false, false]],
])("applies Pool compaction updates from %s like the legacy session", (agentServer, expected) => {
  const projection = new SessionProjection();
  let seq = 0;
  const reduce = (kind: string, data: unknown) =>
    projection.reduce(
      { conversationId: "chat", seq: ++seq, at: "2026-01-01T00:00:00Z", kind, data } as SessionRow,
      true,
    );
  const pool = (phase: string) =>
    reduce("acp", {
      jsonrpc: "2.0",
      method: "_poolside/compaction_update",
      params: { sessionId: "session-1", id: "pool-1", phase },
    });
  reduce("sessionBound", {
    legId: "leg",
    agentServer,
    sessionId: "session-1",
    cwd: "/repo",
    workingDirectories: [],
  });
  reduce("turnStarted", { turnId: "turn" });
  pool("started");
  const started = projection.compacting;
  pool("completed");
  expect([started, projection.compacting]).toEqual(expected);
  pool("started");
  reduce("turnEnded", { turnId: "turn", status: "completed" });
  expect(projection.compacting).toBe(false);
});
