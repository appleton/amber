import assert from "node:assert/strict";
import { readFileSync } from "node:fs";

export const priorHistory = true;
export const inventory = {
  "old-history": ["04", "50"],
  draft: ["03", "50"],
  approval: ["21", "30"],
  settled: ["02", "21", "30"],
  "cli-waiting": ["21", "49"],
  "cli-settled": ["02", "49"],
};

export async function run({
  qa,
  checkpoint,
  agent,
  counter,
  record,
  rpc,
  cliSnapshot,
  workspace,
  waitUntil,
}) {
  await qa("click", `[aria-label="Prior fixture chat - ${agent}"]`);
  await qa("assertMessage", "Prior fixture answer.");
  const old = await checkpoint("old-history");
  assert.deepEqual(old.view.userMessages, ["Prior fixture question"]);
  await qa(
    "js",
    `document.querySelector('[aria-label="Collapse fixture-workspace"]').focus(); true`,
  );
  await qa("click", '[aria-label="New conversation in fixture-workspace"]');
  await qa("wait", "#prompt-editor", "30000");
  const draft = await checkpoint("draft");
  assert.deepEqual(draft.view.userMessages, []);
  await qa("sendMessage", "fixture approval");
  const card = '[data-testid="acp-permission-request"]';
  await qa("wait", card, "30000");
  await qa("assertMessage", "Fixture first.");
  const waiting = await checkpoint("approval");
  assert.equal(waiting.view.pendingApprovals, 1);
  const nav = await rpc("camber/acpNav/list", {});
  const candidates = nav.conversations.filter(
    (row) => row.id !== "previous-chat" && row.cwd === workspace && row.sessionId,
  );
  assert.equal(candidates.length, 1);
  const id = candidates[0].id;
  async function captureCLI(name) {
    const { status, text, terminal, scope, pendingInteractions } = await cliSnapshot(id);
    record(name, { status, text, terminal, scope, pending: pendingInteractions?.length ?? 0 });
  }
  await captureCLI("cli-waiting");
  await qa("click", `${card} [aria-label="Allow"]`);
  await qa("waitForMessageCount", "1", "30000");
  await qa("assertMessage", "Fixture final.");
  await waitUntil(async () => (await qa("isStreaming")) === "false", "settled desktop turn");
  const settled = await checkpoint("settled");
  assert.equal(settled.view.pendingApprovals, 0);
  assert.deepEqual(settled.view.userMessages, ["fixture approval"]);
  const reply = await qa("getLastResponse");
  assert.equal(reply, "Fixture first. Permission allow. Fixture final.");
  record("response", reply);
  await captureCLI("cli-settled");
  const calls = readFileSync(counter, "utf8")
    .trim()
    .split("\n")
    .map((line) => JSON.parse(line));
  assert.equal(calls.filter((c) => c.method === "session/prompt").length, 1);
}
