import assert from "node:assert/strict";
import { existsSync, readFileSync, unlinkSync, writeFileSync } from "node:fs";
import { join } from "node:path";
import { inventory as approvalInventory, run as approvalScenario } from "./desktop.mjs";

export const priorHistory = true;
export const inventory = {
  ...approvalInventory,
  "queue-two": ["11"],
  "queue-removed": ["12"],
  "queue-settled": ["12", "14"],
  "queue-external-dispatch": ["11", "12", "14"],
  "captured-frames": ["47"],
  archived: ["39"],
  restored: ["04", "39"],
  "loaded-dump": ["47"],
  "after-restart": ["04", "52"],
};

export async function run(ctx) {
  await approvalScenario(ctx);
  const { qa, checkpoint, record, rpc, counter, gateDir, waitUntil } = ctx;
  const calls = () =>
    readFileSync(counter, "utf8")
      .trim()
      .split("\n")
      .map((line) => JSON.parse(line));
  const count = (method) => calls().filter((call) => call.method === method).length;
  const eventsButton = (await qa("snapshot", "--compact")).match(
    /^\s*(@e\d+) \[button\] "ACP Events"$/m,
  );
  assert(eventsButton, "ACP Events button is missing");
  await qa("click", eventsButton[1]);
  const toggle = '[aria-label="Collect ACP events for this conversation"]';
  await qa("wait", toggle, "30000");
  await qa("click", toggle);
  await qa("wait", toggle + '[aria-checked="true"]', "30000");
  await qa("selectConversation", "fixture approval");
  await qa("wait", "#prompt-editor", "30000");

  const before = count("session/prompt");
  const hold = join(gateDir, "prompt-received.hold");
  const deltaHold = join(gateDir, "first-delta.hold");
  writeFileSync(hold, "", { flag: "wx" });
  try {
    await qa("fill", "#prompt-editor", "Slow fixture turn");
    await qa("press", "Enter");
    await waitUntil(
      () => existsSync(join(gateDir, "prompt-received.reached")),
      "first prompt at the fixture barrier",
    );
    for (const message of ["Send this next", "Remove this item"]) {
      await qa("fill", "#prompt-editor", message);
      await qa("press", "Enter");
    }
    const cancel = '[aria-label="Cancel prompt"]';
    const queued = async () =>
      Number(await qa("js", `document.querySelectorAll('${cancel}').length`));
    await waitUntil(async () => (await queued()) === 2, "two queued items");
    await checkpoint("queue-two");
    assert.equal(count("session/prompt"), before + 1);
    // Click the last queued item's own trash button; a global click would
    // cancel the first item and exercise a different promotion.
    await qa("js", `document.querySelectorAll('${cancel}')[1].click(); true`);
    await waitUntil(async () => (await queued()) === 1, "queue after removal");
    await checkpoint("queue-removed");
    writeFileSync(deltaHold, "", { flag: "wx" });
    await qa("click", ".send-now-button");
    await waitUntil(
      () => count("session/prompt") === before + 2,
      "queued successor at the fixture",
    );
    unlinkSync(hold);
    await waitUntil(
      async () =>
        existsSync(join(gateDir, "first-delta.reached")) &&
        (await qa("getLastResponse")).trim() === "Fixture first.",
      "first visible successor delta",
    );
  } finally {
    if (existsSync(hold)) unlinkSync(hold);
    if (existsSync(deltaHold)) unlinkSync(deltaHold);
  }
  await waitUntil(async () => (await qa("isStreaming")) === "false", "successor turn settled");
  const completed = await checkpoint("queue-settled");
  assert(completed.view.userMessages.includes("Send this next"));
  assert(!completed.view.userMessages.includes("Remove this item"));
  assert.equal(count("session/prompt"), before + 2);
  record(
    "queue-external-dispatch",
    calls().filter((c) =>
      ["session/prompt", "session/cancel", "_session/steering"].includes(c.method),
    ),
  );

  const dumpEntries = JSON.parse(await qa("getACPDump"));
  const prompts = dumpEntries.filter((entry) => entry.method === "session/prompt");
  const requests = prompts.filter((entry) => entry._type === "request");
  const replies = prompts.filter((entry) => entry._type === "response");
  assert.equal(requests.length, 2, "Capture should contain both dispatched prompts");
  for (const { id } of requests)
    assert(
      replies.some((entry) => entry.id === id),
      "Captured prompt lacks a correlated reply",
    );
  // Only persist the frame shape. Outbound prompt metadata can contain
  // the helper's origin credentials even for a synthetic workspace.
  record(
    "captured-frames",
    dumpEntries.map((entry) => ({
      direction: entry._direction,
      type: entry._type,
      method: entry.method,
    })),
  );

  await qa("archiveConversation", "Prior fixture chat");
  await waitUntil(
    async () =>
      (await rpc("camber/acpNav/list", {})).conversations.some(
        (row) => row.id === "previous-chat" && row.archived,
      ),
    "archive countdown committed",
  );
  await qa("openHistory");
  await qa("wait", '[aria-label="Restore Prior fixture chat"]', "30000");
  await waitUntil(
    async () =>
      (await qa(
        "js",
        `![...document.querySelectorAll('[role="status"]')].some(el => el.textContent.trim() === "Refreshing archived conversations")`,
      )) === "true",
    "archive history reconciled",
  );
  await checkpoint("archived");
  await qa("restoreConversation", "Prior fixture chat");
  await qa("closeHistory");
  await qa("wait", `[aria-label="Prior fixture chat - ${ctx.agent}"]`, "30000");
  await qa("click", `[aria-label="Prior fixture chat - ${ctx.agent}"]`);
  await qa("assertMessage", "Prior fixture answer.");
  const restored = await checkpoint("restored");
  assert.deepEqual(restored.view.userMessages, ["Prior fixture question"]);

  const ids = async () =>
    (await rpc("camber/acpNav/list", {})).conversations.map((c) => c.id).sort();
  const prior = await ids();
  const dump = [
    {
      _direction: "incoming",
      _type: "notification",
      method: "session/update",
      params: {
        sessionId: "fixture-debug",
        update: {
          sessionUpdate: "agent_message_chunk",
          content: { type: "text", text: "Private debug fixture." },
        },
      },
    },
  ];
  await qa("loadACPDump", JSON.stringify(dump));
  await qa("assertMessage", "Private debug fixture.");
  await checkpoint("loaded-dump");
  assert.deepEqual(await ids(), prior, "Loading a debug dump persisted a navigation row");
  await qa("restartHelper");
  await waitUntil(
    async () =>
      (await rpc("camber/acpNav/list", {})).conversations.some((c) => c.id === "previous-chat"),
    "private helper back online",
  );
  await qa("selectConversation", "Prior fixture chat");
  await qa("assertMessage", "Prior fixture answer.");
  await checkpoint("after-restart");
  assert.deepEqual(await ids(), prior);
}
