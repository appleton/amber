import assert from "node:assert/strict";
import { readFileSync, unlinkSync } from "node:fs";
import { join } from "node:path";
import { run as exerciseQueue, inventory as shell } from "../fixtures/shell.mjs";

export const priorHistory = true;
export const inventory = { ...shell, "round-trip": ["52", "54"] };

export async function run(ctx) {
  // Retain the queue promotion frame-order check and restart observation.
  await exerciseQueue(ctx);
  const { qa, rpc, state, waitUntil, checkpoint } = ctx;
  const events = (await qa("snapshot", "--compact")).match(/^\s*(@e\d+) \[button\] "ACP Events"$/m);
  // The Events pane can already be open after restart. Its state is captured above.
  if (events) await qa("click", events[1]);
  const toggle = '[aria-label="Collect ACP events for this conversation"]';
  await qa("wait", toggle, "30000");
  if (
    (await qa("js", `document.querySelector('${toggle}').getAttribute('aria-checked')`)) !== "true"
  )
    await qa("click", toggle);
  await qa("wait", toggle + '[aria-checked="true"]', "30000");
  await qa("selectConversation", "Prior fixture chat");
  await qa("sendMessage", "6J debug round trip");
  await qa("assertMessage", "Fixture final.");
  await waitUntil(async () => (await qa("isStreaming")) === "false", "captured prompt settled");

  const path = join(state, "6J-export.json");
  const ids = async () =>
    (await rpc("camber/acpNav/list", {})).conversations.map((c) => c.id).sort();
  const before = await ids();
  try {
    await qa("getACPDump", path);
    const entries = JSON.parse(readFileSync(path, "utf8"));
    const request = entries.find(
      (e) =>
        e.method === "session/prompt" &&
        e._type === "request" &&
        e.params.prompt.some((block) => block.text === "6J debug round trip"),
    );
    assert(request, "File contains the new outgoing prompt");
    assert(
      entries.some(
        (e) => e._type === "response" && e.id === request.id && e.method === request.method,
      ),
    );
    await qa("loadACPDump", path);
    await qa("wait", '[aria-label="Dismiss read-only notice"]', "30000");
    const imported = await checkpoint("round-trip");
    await qa("assertMessage", "Fixture final.");
    assert(imported.view.userMessages.includes("6J debug round trip"));
    assert.deepEqual(await ids(), before);
  } finally {
    try {
      unlinkSync(path);
    } catch (error) {
      if (error.code !== "ENOENT") throw error;
    }
  }
}
