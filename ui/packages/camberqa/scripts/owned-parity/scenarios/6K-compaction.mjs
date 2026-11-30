import assert from "node:assert/strict";
import { existsSync, readFileSync, unlinkSync, writeFileSync } from "node:fs";
import { join } from "node:path";
import { setTimeout as delay } from "node:timers/promises";
import { prompt, scriptedChat, selectScriptedChat } from "./6I-script.mjs";

// Row 29: the Pool extension and standard compaction in one live turn, an
// unfinished standard compaction when its turn ends, and an unscoped legacy
// Pool notification that only the unique prompting session may claim.
export const priorHistory = true;
export const inventory = {
  "pool-live": ["29"],
  "pool-done": ["29"],
  "standard-open": ["29"],
  "open-at-exit": ["29"],
  "unscoped-live": ["29"],
  "unscoped-ended": ["29"],
};
const pool = (params) => ({ frame: { method: "_poolside/compaction_update", params } });
const say = (messageId, text) => ({
  update: { sessionUpdate: "agent_message_chunk", messageId, content: { type: "text", text } },
});
const gates = ["pool-started", "pool-finished", "standard-open", "unscoped-started"];

export function prepare(ctx) {
  return scriptedChat(ctx, "compact", [
    prompt("Compaction pool and standard", [
      say("before", "Before compaction."),
      pool({ sessionId: "$sessionId", id: "pool-1", phase: "started" }),
      { gate: "pool-started" },
      pool({ sessionId: "$sessionId", id: "pool-1", phase: "completed", summary: "Pool summary." }),
      say("after-pool", "After pool compaction."),
      { gate: "pool-finished" },
      {
        update: {
          sessionUpdate: "compaction_update",
          compactionId: "std-open",
          status: "in_progress",
        },
      },
      {
        update: {
          sessionUpdate: "compaction_summary_chunk",
          compactionId: "std-open",
          content: { type: "text", text: "Unfinished standard summary." },
        },
      },
      { gate: "standard-open" },
      say("ending", "Ending with an open compaction."),
    ]),
    prompt("Compaction unscoped", [
      pool({ id: "pool-2", phase: "started" }),
      { gate: "unscoped-started" },
      say("unscoped-end", "Unscoped turn ended."),
    ]),
  ]);
}

export async function run(ctx) {
  const { qa, checkpoint, record, state, gateDir, waitUntil } = ctx;
  for (const gate of gates) writeFileSync(join(gateDir, gate + ".hold"), "", { flag: "wx" });
  const surface = async () =>
    JSON.parse(
      await qa(
        "js",
        `({
      banner:[...document.querySelectorAll("span")].some(el=>el.textContent.trim()==="Compacting conversation…" && el.checkVisibility()),
      folds:[...document.querySelectorAll("[data-session-compaction]")].map(el=>el.innerText.trim().replace(/\\s+/g," ")),
      streaming: !!document.querySelector('[aria-label="Stop"],[aria-label="Interrupt"]')
    })`,
      ),
    );
  // Wait for the gate, then poll briefly so a late banner still counts.
  const atGate = async (gate, expectBanner) => {
    await waitUntil(() => existsSync(join(gateDir, gate + ".reached")), gate);
    let seen;
    for (let i = 0; i < 20; i++) {
      seen = await surface();
      if (seen.banner === expectBanner) break;
      await delay(150);
    }
    return seen;
  };
  const release = (gate) => unlinkSync(join(gateDir, gate + ".hold"));
  const audit = () =>
    existsSync(join(state, "compact.jsonl.scenario"))
      ? readFileSync(join(state, "compact.jsonl.scenario"), "utf8").trim().split("\n")
      : [];
  try {
    await selectScriptedChat(qa);
    await qa("assertMessage", "Prior fixture answer.");
    await qa("sendMessage", "Compaction pool and standard");
    const states = {};
    states.poolLive = await atGate("pool-started", true);
    await checkpoint("pool-live");
    release("pool-started");
    await qa("assertMessage", "After pool compaction.");
    states.poolDone = await atGate("pool-finished", false);
    await checkpoint("pool-done");
    release("pool-finished");
    states.standardOpen = await atGate("standard-open", true);
    await checkpoint("standard-open");
    release("standard-open");
    await qa("assertMessage", "Ending with an open compaction.");
    await waitUntil(() => audit().length >= 3, "first provider reply");
    await waitUntil(async () => (await qa("isStreaming")) === "false", "first turn idle");
    await delay(1000);
    states.openAtExit = await surface();
    await checkpoint("open-at-exit");

    await qa("sendMessage", "Compaction unscoped");
    states.unscopedLive = await atGate("unscoped-started", true);
    await checkpoint("unscoped-live");
    release("unscoped-started");
    await qa("assertMessage", "Unscoped turn ended.");
    await waitUntil(() => audit().length >= 4, "second provider reply");
    await waitUntil(async () => (await qa("isStreaming")) === "false", "second turn idle");
    await delay(1000);
    states.unscopedEnded = await surface();
    await checkpoint("unscoped-ended");
    record("compaction-surfaces", states);
    const calls = audit().map((line) => JSON.parse(line));
    record("script-audit", calls);
    assert.deepEqual(
      calls.map((row) => row.method),
      ["initialize", "session/load", "session/prompt", "session/prompt"],
    );
    assert(calls.every((row) => !row.error));
    // The 312003d oracle shows no banner for a scoped Pool start and keeps the
    // standard banner after its turn cancels the fold. compaction-surfaces and
    // the screenshots compare each build against that, not a fixed expectation.
  } finally {
    for (const gate of gates)
      if (existsSync(join(gateDir, gate + ".hold"))) unlinkSync(join(gateDir, gate + ".hold"));
  }
}
