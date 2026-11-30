import assert from "node:assert/strict";
import { existsSync, mkdirSync, readFileSync, unlinkSync, writeFileSync } from "node:fs";
import { dirname, join } from "node:path";

import { installMenuDriver, useMenu } from "./6H-native-menu.mjs";

export const priorHistory = true;
export const inventory = {
  "busy-connectors": ["43"],
  "busy-connector-form": ["43"],
  "idle-connectors": ["43"],
  "local-choice": ["46"],
  "on-device-models": ["46"],
};

export function prepare({ state, agent }) {
  installMenuDriver(state);
  const configPath = join(state, "assistant.json");
  const config = JSON.parse(readFileSync(configPath));
  config.agent_servers.local = { ...config.agent_servers[agent], type: "local" };
  writeFileSync(configPath, JSON.stringify(config));
  const { files } = JSON.parse(
    readFileSync(new URL("../cases/46-local-inference.json", import.meta.url)),
  );
  for (const [path, content] of Object.entries(files)) {
    mkdirSync(dirname(join(state, path)), { recursive: true });
    writeFileSync(join(state, path), content);
    const second = join(state, path.replace("Local-4bit", "Second-4bit"));
    mkdirSync(dirname(second), { recursive: true });
    writeFileSync(
      second,
      content
        .replaceAll("Local-4bit", "Second-4bit")
        .replace("Fixture local model", "Second fixture local model"),
    );
  }
  writeFileSync(join(state, "gates/config.enabled"), "", { flag: "wx" });
}

export async function clickButton(qa, label) {
  const row = (await qa("snapshot", "--compact"))
    .split("\n")
    .find((line) => line.trimEnd().endsWith("[button] " + JSON.stringify(label)));
  assert(row, "Expected visible button " + label);
  await qa("click", row.match(/@e\d+/)[0]);
}

export async function run(ctx) {
  const { qa, rpc, checkpoint, gateDir, waitUntil, record, counter } = ctx;
  const connector = "6j-disabled-connector";
  await rpc("camber/mcpServers/upsert", {
    server: { name: connector, enabled: false, command: connector },
  });
  const actions = `[data-connector-id="${connector}"] [aria-label="Connector actions"]`;
  const methods = () =>
    readFileSync(counter, "utf8")
      .trim()
      .split("\n")
      .filter(Boolean)
      .map((line) => JSON.parse(line).method);
  await qa("selectConversation", "Prior fixture chat");
  await qa("assertMessage", "Prior fixture answer.");
  const hold = join(gateDir, "prompt-received.hold");
  writeFileSync(hold, "", { flag: "wx" });
  try {
    await qa("sendMessage", "6J busy connectors");
    await waitUntil(() => existsSync(join(gateDir, "prompt-received.reached")), "busy fixture");
    await clickButton(qa, "Connectors");
    await qa("wait", actions, "30000");
    await checkpoint("busy-connectors");
    record("calls-while-busy", methods());
    await useMenu(ctx, "busy-connector-actions", "Delete", () => qa("click", actions));
    await waitUntil(
      async () =>
        !(await rpc("camber/mcpServers/list", {})).servers?.some((s) => s.name === connector),
      "native connector deletion in the private settings store",
    );
    await clickButton(qa, "Add Custom MCP");
    await checkpoint("busy-connector-form");
    await clickButton(qa, "Cancel");
  } finally {
    unlinkSync(hold);
  }
  await qa("selectConversation", "Prior fixture chat");
  await qa("assertMessage", "Fixture final.");
  await clickButton(qa, "Connectors");
  assert.equal(await qa("js", `!!document.querySelector('${actions}')`), "false");
  await checkpoint("idle-connectors");
  record("calls-after-settlement", methods());
  assert.equal(methods().filter((method) => method === "session/prompt").length, 1);
  await clickButton(qa, "Settings");
  await clickButton(qa, "On-Device Models");
  await waitUntil(
    async () =>
      (await qa(
        "js",
        `document.body.innerText.includes("Loading models") || !document.body.innerText.match(/Download|No local model catalog|Models Error|No recommended models/)`,
      )) === "false",
    "on-device model availability",
  );
  await waitUntil(
    async () =>
      (await qa("js", 'document.body.innerText.includes("Fixture local model")')) === "true",
    "installed fixture catalog entry",
  );
  await checkpoint("on-device-models");
  await qa(
    "js",
    `document.querySelector('[aria-label="Collapse fixture-workspace"]').focus(); true`,
  );
  await qa("click", '[aria-label="New conversation in fixture-workspace"]');
  await qa("wait", "#prompt-editor", "30000");
  const picker = '[aria-label="Agent, model and options"][aria-expanded="false"]';
  const open = async () => {
    await qa("wait", picker, "30000");
    await qa("click", picker);
  };
  await useMenu(ctx, "local-agent-menu", "Camber Local", open);
  await waitUntil(
    async () => (await qa("snapshot", "--compact")).includes("Chatting with Camber Local"),
    "draft switched to local agent",
  );
  await useMenu(ctx, "local-second-model-menu", "fixture/Second-4bit", open);
  await useMenu(ctx, "local-first-model-menu", "fixture/Local-4bit", open);
  await checkpoint("local-choice");
  await waitUntil(async () => {
    const { conversations } = await rpc("camber/acpNav/list", {});
    return conversations.some((c) => !c.sessionId && c.agentServer === "local");
  }, "local agent persisted on the project draft");
}
