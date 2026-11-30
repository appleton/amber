import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { join } from "node:path";
import { setTimeout as delay } from "node:timers/promises";
import { run as render, inventory as splits } from "./6I-splits.mjs";
export { prepare, priorHistory } from "./6I-splits.mjs";
export const inventory = { ...splits, "idle-restored": ["05", "40"] };
export async function run(ctx) {
  await render(ctx, restore);
}
async function restore(ctx) {
  const { qa, checkpoint, record, state } = ctx;
  await qa(
    "js",
    `document.querySelector('[aria-label="Collapse fixture-workspace"]').focus(); true`,
  );
  await qa("click", '[aria-label="New conversation in fixture-workspace"]');
  await qa("wait", '[aria-label="Change chat, project, or worktree — current: fixture-workspace"]');
  await checkpoint("idle-away");
  const calls = () =>
    readFileSync(join(state, "render.jsonl"), "utf8").trim().split("\n").map(JSON.parse);
  const started = Date.now();
  while (!calls().some((call) => call.method === "session/close")) {
    assert(
      Date.now() - started < 12 * 60_000,
      "idle sweep never closed the hidden fixture session",
    );
    await delay(1_000);
  }
  await qa("selectConversation", "Prior fixture chat");
  await ctx.waitUntil(
    () => calls().some((call) => call.method === "session/resume"),
    "restored by provider resume",
  );
  await qa("assertMessage", "Fixture streamed answer.");
  assert.equal(
    await qa(
      "js",
      `document.querySelector('[role="tab"][title="Inspect fixture"][aria-selected="true"]')?.checkVisibility()`,
    ),
    "true",
  );
  const restored = await checkpoint("idle-restored");
  const rows = [
    ...restored.tree.matchAll(
      /\[button\] "(New conversation - owned-parity-fixture|Prior fixture chat - fixture-render)"/g,
    ),
  ];
  assert.deepEqual(
    rows.map((match) => match[1]),
    ["New conversation - owned-parity-fixture", "Prior fixture chat - fixture-render"],
  );
  const methods = calls().map((call) => call.method);
  record("idle-agent-calls", methods);
  assert.deepEqual(methods, [
    "initialize",
    "session/load",
    "session/prompt",
    "session/close",
    "session/resume",
  ]);
}
