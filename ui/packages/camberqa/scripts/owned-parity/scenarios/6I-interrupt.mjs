import assert from "node:assert/strict";
import { existsSync, readFileSync, unlinkSync, writeFileSync } from "node:fs";
import { join } from "node:path";
import { setTimeout as delay } from "node:timers/promises";
import { prompt, scriptedChat, selectScriptedChat } from "./6I-script.mjs";

export const priorHistory = true;
export const inventory = { "hidden-form-interrupted": ["22"] };
const text = "Interrupt the pending fixture form";
export function prepare(ctx) {
  const turn = prompt(text, [
    {
      frame: {
        method: "elicitation/create",
        params: {
          sessionId: "$sessionId",
          mode: "form",
          message: "Interrupt fixture form",
          requestedSchema: { type: "object", properties: { first: { type: "string" } } },
        },
      },
      answer: { action: "decline" },
    },
    { gate: "finish-interrupt" },
  ]);
  turn.reply = { stopReason: "cancelled" };
  return scriptedChat(ctx, "interrupt", [
    turn,
    { method: "session/cancel", params: { sessionId: "session-99" } },
  ]);
}
export async function run({
  qa,
  checkpoint,
  waitUntil,
  gateDir,
  record,
  state,
  cliSnapshot,
  cases,
}) {
  const gate = join(gateDir, "finish-interrupt.hold");
  writeFileSync(gate, "", { flag: "wx" });
  const methods = () =>
    readFileSync(join(state, "interrupt.jsonl"), "utf8")
      .trim()
      .split("\n")
      .map(JSON.parse)
      .map((row) => row.method);
  try {
    await selectScriptedChat(qa);
    await qa("assertMessage", "Prior fixture answer.");
    await qa("sendMessage", text);
    await qa("wait", '[name="first"]');
    await qa("fill", '[name="first"]', "partial");
    await qa("click", '[aria-label="New tab"]');
    const files = '.desktop-conversation-search-item[data-value^="Files"]';
    await qa("wait", files);
    await qa("click", files);
    await waitUntil(
      async () =>
        (await qa("js", `!document.querySelector('[name="first"]')?.checkVisibility()`)) === "true",
      "form hidden behind Files",
    );
    await qa(
      "js",
      `document.activeElement.dispatchEvent(new KeyboardEvent("keydown",{key:"Escape",code:"Escape",bubbles:true,cancelable:true})); true`,
    );
    await waitUntil(() => methods().includes("session/cancel"), "provider received the interrupt");
    await waitUntil(
      () => existsSync(join(gateDir, "finish-interrupt.reached")),
      "provider received exactly the decline",
    );
    unlinkSync(gate);
    await qa("click", '[role="tab"][title="Chatting with fixture-interrupt"]');
    await waitUntil(async () => (await qa("isStreaming")) === "false", "cancelled turn settled");
    assert.deepEqual(methods(), ["initialize", "session/load", "session/prompt", "session/cancel"]);
    record("interrupt-methods", methods());
    await checkpoint("hidden-form-interrupted");
    const snap = await cliSnapshot(cases[0].id);
    assert.equal(snap.pendingInteractions.length, 0);
    const status = () =>
      qa(
        "js",
        `document.querySelector('[data-testid="desktop-chat-tab-status"]')?.dataset.status ?? "default"`,
      );
    const samples = [await status()];
    await delay(1000);
    samples.push(await status());
    await delay(4000);
    samples.push(await status());
    record("settled-tab-status", samples);
    await checkpoint("interrupted-after-settle");
  } finally {
    if (existsSync(gate)) unlinkSync(gate);
  }
}
