import assert from "node:assert/strict";
import { copyFileSync, mkdirSync, readFileSync, writeFileSync } from "node:fs";
import { join } from "node:path";
import { DatabaseSync } from "node:sqlite";
import { fileURLToPath } from "node:url";
import { installMenuDriver, useMenu } from "./6H-native-menu.mjs";
import { installAppKit, nativeResult, requestNative } from "./6I-appkit.mjs";

export const priorHistory = true;
export const inventory = {
  "prior-history": ["04"],
  "undone-cascade": ["39"],
  "renamed-chat": ["07"],
  "archive-preview": ["04", "07", "39"],
  "archived-family": ["39"],
  "deleted-child": ["39"],
  "handoff-confirm": ["20"],
  "handoff-redirect": ["20"],
  "handoff-committed": ["20"],
};

const child = "6i-child";
const parent = "previous-chat";
const title = "Prior fixture chat";
const childTitle = "Fixture child";
const targets = ["fixture-target-one", "fixture-target-two"];

export function prepare({ state, historyDir, dbPath, agent, workspace, fixture }) {
  installMenuDriver(state);
  installAppKit(state);
  const configFile = join(state, "assistant.json");
  const config = JSON.parse(readFileSync(configFile));
  for (const name of targets) {
    const history = join(state, name);
    mkdirSync(history, { mode: 0o700 });
    writeFileSync(join(history, "config.enabled"), "");
    config.agent_servers[name] = {
      type: "custom",
      command: fixture,
      args: [
        "--counter",
        join(state, "calls.jsonl"),
        "--history-dir",
        history,
        "--gate-dir",
        history,
      ],
    };
  }
  const childAgent = "fixture-child-agent";
  const childHistory = join(state, childAgent);
  mkdirSync(childHistory, { mode: 0o700 });
  const provider = fileURLToPath(
    new URL(
      "../../../../../../pkg/camber-cli/testdata/owned-agent/scenarios/6I-delete.mjs",
      import.meta.url,
    ),
  );
  config.agent_servers[childAgent] = {
    type: "custom",
    command: process.execPath,
    args: [provider, fixture, join(state, "calls.jsonl"), childHistory],
  };
  writeFileSync(configFile, JSON.stringify(config));
  copyFileSync(join(historyDir, "session-99.json"), join(childHistory, "session-98.json"));
  const db = new DatabaseSync(dbPath);
  try {
    db.prepare(
      "INSERT INTO conversations(id,workspace_path,agent_server,session_id,cwd,title,created_at,touched_at) SELECT ?,workspace_path,?,'session-98',cwd,?,created_at,touched_at FROM conversations WHERE id=? AND workspace_path=? AND agent_server=?",
    ).run(child, childAgent, childTitle, parent, workspace, agent);
    db.prepare("INSERT INTO metadata(key,value) VALUES (?,?)").run(
      "control/conversation/" + child,
      JSON.stringify({ parentId: parent, rootId: parent }),
    );
  } finally {
    db.close();
  }
  return [{ id: parent }, { id: child }];
}

export async function run(ctx) {
  const { qa, rpc, checkpoint, waitUntil } = ctx;
  const family = async () =>
    (await rpc("camber/acpNav/list", {})).conversations.filter((row) =>
      [parent, child].includes(row.id),
    );
  await qa("selectConversation", title);
  await qa("assertMessage", "Prior fixture answer.");
  await checkpoint("prior-history");
  await qa("archiveConversation", title);
  await qa("click", '[aria-label^="Cancel archiving conversation and 1 sub-agent"]');
  await qa("wait", '[aria-label="Archive Prior fixture chat"]');
  assert.deepEqual(
    (await family()).map((row) => !!row.archived),
    [false, false],
  );
  await checkpoint("undone-cascade");
  await qa("archiveConversation", title);
  await waitUntil(
    async () => (await family()).filter((row) => row.archived).length === 2,
    "parent and child archived",
  );
  await qa("openHistory");
  await qa("wait", '[aria-label="Restore Fixture child"]');
  await checkpoint("archived-family");
  await qa(
    "js",
    `(() => {
    const group=document.querySelector('[aria-label="fixture-workspace conversations"]');
    const row=[...group.querySelectorAll('button')].find(el=>el.textContent.trim()==="Prior fixture chat");
    if (!row || row.disabled) throw Error("Archived parent unavailable");
    row.click(); return true;
  })()`,
  );
  await qa("wait", '[aria-label="Close archived conversation"]');
  await waitUntil(
    async () =>
      (await qa(
        "js",
        `document.querySelector('[role="dialog"]').innerText.includes("Prior fixture answer.")`,
      )) === "true",
    "read-only archive transcript",
  );
  await checkpoint("archive-preview");
  await qa("click", '[aria-label="Close archived conversation"]');
  assert.deepEqual(
    (await family()).map((row) => !!row.archived),
    [true, true],
  );
  requestNative(
    ctx,
    "confirm",
    "confirm-delete-child",
    "Delete Conversation?",
    "Delete Conversation",
  );
  await qa("click", '[aria-label="Delete Fixture child"]');
  await nativeResult(ctx, "confirm-delete-child");
  await waitUntil(async () => !(await family()).some((row) => row.id === child), "child deletion");
  assert.equal((await family())[0].id, parent);
  await checkpoint("deleted-child");
  await qa("restoreConversation", title);
  await qa("closeHistory");
  await qa("selectConversation", title);
  await qa("assertMessage", "Prior fixture answer.");

  await useMenu(ctx, "rename-action", "Rename Conversation", () =>
    qa(
      "js",
      `(() => {
    const row=document.querySelector('[data-testid="acp-conversation-row"][aria-label^="Prior fixture chat -"]');
    const r=row.getBoundingClientRect();
    row.dispatchEvent(new MouseEvent("contextmenu",{bubbles:true,cancelable:true,clientX:r.x+4,clientY:r.y+4}));
    return true;
  })()`,
    ),
  );
  const editor = 'input[aria-label="Rename Prior fixture chat"]';
  await qa("wait", editor, "15000");
  await qa("fill", editor, "Renamed fixture chat");
  await qa("press", "Enter");
  await waitUntil(
    async () => (await family())[0].nickname === "Renamed fixture chat",
    "saved nickname",
  );
  await checkpoint("renamed-chat");

  const missingControls = [];
  for (const [index, name] of targets.entries()) {
    const confirm = index === 0 ? "handoff-confirm" : "handoff-redirect";
    requestNative(ctx, "confirm", confirm, "Hand off to " + name + "?", "Hand Off");
    await useMenu(ctx, "choose-" + name, index === 0 ? name + " (handoff)" : name, () =>
      qa("click", '[aria-label="Agent, model and options"]'),
    );
    await nativeResult(ctx, confirm);
    await waitUntil(
      async () =>
        (await qa(
          "js",
          `[...document.querySelectorAll('[data-handoff-agent="target"]')].map(el=>el.textContent.trim()).at(-1)`,
        )) === name,
      "staged handoff " + name,
    );
    try {
      await qa("wait", '[aria-label="Mode: Ask"]', "15000");
    } catch {
      missingControls.push(name);
      const state = await rpc("camber/conversation/agent/state", { agentServer: name });
      ctx.record("missing-mode-" + name, state);
    }
    await checkpoint("staged-" + name);
  }
  await qa("sendMessage", "fixture hello");
  await qa("assertMessage", "Fixture final.");
  await waitUntil(async () => (await qa("isStreaming")) === "false", "handoff settled");
  const final = await checkpoint("handoff-committed");
  assert(final.view.assistantText.some((text) => text.includes("Prior fixture answer.")));
  assert.equal((await family())[0].agentServer, targets[1]);
  assert.deepEqual(missingControls, [], "each staged target supplies its mode picker");
}
