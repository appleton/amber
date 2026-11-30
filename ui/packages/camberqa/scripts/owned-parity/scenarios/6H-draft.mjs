import assert from "node:assert/strict";
import { mkdirSync, readFileSync, writeFileSync } from "node:fs";
import { join } from "node:path";

export const inventory = {
  "image-pasted": ["03", "08"],
  "file-picker": ["09"],
  "folder-picker": ["09"],
  "ready-to-submit": ["08", "09"],
  "keyboard-submitted": ["03", "08", "09", "10"],
};

export function prepare({ workspace, state }) {
  mkdirSync(join(workspace, "parity-folder"));
  writeFileSync(join(workspace, "parity-note.txt"), "Six H fixture context\n");
  writeFileSync(join(state, "gates", "config.enabled"), "");
}

export async function run(ctx) {
  const { qa } = ctx;
  await qa(
    "js",
    `document.querySelector('[aria-label="Collapse fixture-workspace"]').focus(); true`,
  );
  await qa("click", '[aria-label="New conversation in fixture-workspace"]');
  await submitAttachments(ctx);
}

export async function submitAttachments({ qa, checkpoint, waitUntil, record, counter }) {
  const editor = "#prompt-editor";
  await qa("wait", editor, "30000");
  await qa("fill", editor, "#paritySymbol");
  const symbol = await checkpoint("symbol-query");
  assert.equal(symbol.view.composer.trim(), "#paritySymbol");
  assert(!symbol.tree.includes("Add symbols"));
  await qa("fill", editor, "Inspect this fixture ");
  // Exercise the desktop editor's paste handler without changing the user's pasteboard.
  await qa(
    "js",
    `(() => {
    const image = atob("iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO+jRZkAAAAASUVORK5CYII=");
    const data = new DataTransfer();
    data.items.add(new File([Uint8Array.from(image, c => c.charCodeAt(0))], "parity-image.png", {type:"image/png"}));
    const event = new Event("paste", {bubbles:true, cancelable:true});
    Object.defineProperty(event, "clipboardData", {value:data});
    return document.activeElement.dispatchEvent(event);
  })()`,
  );
  await waitUntil(
    async () => (await qa("text", editor)).includes("parity-image.png"),
    "pasted chip",
  );
  await checkpoint("image-pasted");
  for (const [name, query] of [
    ["file", "parity-note.txt"],
    ["folder", "parity-folder"],
  ]) {
    await qa("type", " @" + query);
    const option = `[...document.querySelectorAll('[role="option"]')].find(el => el.getClientRects().length && el.textContent.includes(${JSON.stringify(query)}))`;
    await waitUntil(
      async () => (await qa("js", `Boolean(${option})`)) === "true",
      name + " mention result",
    );
    await checkpoint(name + "-picker");
    await qa("js", `${option}.click(); true`);
    await waitUntil(
      async () => !(await qa("text", editor)).includes("@" + query),
      name + " inserted",
    );
  }
  await qa("type", " @https://example.invalid/parity");
  await qa("wait", '[role="option"]', "30000");
  await qa("press", "Enter");
  const ready = await checkpoint("ready-to-submit");
  for (const label of [
    "parity-image.png",
    "parity-note.txt",
    "parity-folder/",
    "example.invalid/parity",
  ])
    assert(ready.view.composer.includes(label));
  await qa("press", "Enter");
  await qa("assertMessage", "Fixture final.");
  await waitUntil(async () => (await qa("isStreaming")) === "false", "keyboard submission settled");
  const settled = await checkpoint("keyboard-submitted");
  assert.equal(settled.view.userMessages.length, 1);
  const calls = readFileSync(counter, "utf8").trim().split("\n").map(JSON.parse);
  assert.equal(calls.filter((call) => call.method === "session/prompt").length, 1);
  record("external-calls", calls);
}
