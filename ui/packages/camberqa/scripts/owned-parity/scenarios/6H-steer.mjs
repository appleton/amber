import assert from "node:assert/strict";
import { existsSync, readFileSync, unlinkSync, writeFileSync } from "node:fs";
import { join } from "node:path";
import { fileURLToPath } from "node:url";
import { installMenuDriver, useMenu } from "./6H-native-menu.mjs";

import {
  inventory as draftInventory,
  prepare as prepareDraft,
  submitAttachments,
} from "./6H-draft.mjs";

const second = "parity-steering";
const provider = fileURLToPath(
  new URL(
    "../../../../../../pkg/camber-cli/testdata/owned-agent/scenarios/6H-provider.mjs",
    import.meta.url,
  ),
);
const picker = '[aria-label="Agent, model and options"]';
const editor = "#prompt-editor";
const submit = '[data-testid="prompt-submit-button"]';
export const inventory = {
  ...draftInventory,
  "change-agent": ["19"],
  "pin-model": ["17"],
  "select-model": ["17"],
  "select-effort": ["17"],
  "select-mode": ["16"],
  configured: ["17", "18"],
  "queue-first": ["11", "13"],
  "steer-first": ["11", "13"],
  "queue-first-menu": ["12", "13"],
  "steer-first-menu": ["12", "13"],
  "queue-first-settled": ["12", "14"],
  "steer-first-settled": ["12", "14"],
};

export function prepare({ state, fixture, agent, workspace }) {
  prepareDraft({ state, workspace });
  installMenuDriver(state);
  const path = join(state, "assistant.json");
  const config = JSON.parse(readFileSync(path));
  config.agent_servers[second] = {
    type: "custom",
    command: process.execPath,
    args: [provider, fixture, state, ...config.agent_servers[agent].args],
  };
  writeFileSync(path, JSON.stringify(config));
}

export async function run(ctx) {
  const { qa, checkpoint, waitUntil, configPath, gateDir, invoke, state, record } = ctx;
  await qa(
    "js",
    `document.querySelector('[aria-label="Collapse fixture-workspace"]').focus(); true`,
  );
  await qa("click", '[aria-label="New conversation in fixture-workspace"]');
  await qa("wait", picker, "30000");
  await checkpoint("draft-before-switch"); // Also installs the process-local AppKit observer.
  const clickPicker = async () => {
    const closed = picker + '[aria-expanded="false"]';
    await qa("wait", closed, "30000");
    await qa("click", closed);
  };
  await useMenu(ctx, "change-agent", second, clickPicker);
  await waitUntil(
    async () => (await qa("snapshot", "--compact")).includes("Chatting with " + second),
    "new draft provider",
  );
  await qa("wait", '[aria-label="Mode: Ask"]', "30000");
  await useMenu(ctx, "pin-model", "Large", clickPicker, true);
  await waitUntil(() => {
    const server = JSON.parse(readFileSync(configPath)).agent_servers[second];
    return (
      server.default_config_options?.model === "large" &&
      server.pinned_config_options?.includes("model")
    );
  }, "model pinned in private settings");
  await useMenu(ctx, "select-model", "Large", clickPicker);
  await useMenu(ctx, "select-effort", "High", clickPicker);
  await useMenu(ctx, "select-mode", "Review", () => qa("click", '[aria-label="Mode: Ask"]'));
  await qa("wait", '[aria-label="Mode: Review"]', "30000");
  await checkpoint("configured");
  await ctx.rpc("camber/acpNav/setProjectSettings", {
    path: ctx.workspace,
    userPrompt: "Compare 6H context once.",
    setupScript: "",
    teardownScript: "",
  });
  await submitAttachments(ctx);
  const rows = () =>
    readFileSync(join(state, "6H-provider.jsonl"), "utf8").trim().split("\n").map(JSON.parse);
  const count = (method) => rows().filter((r) => r.method === method).length;
  const first = rows().find((r) => r.method === "session/prompt");
  record("provider-first-send", first);
  assert.equal(first.blocks.filter((b) => b.type === "image").length, 1);
  const host = first.blocks.filter((block) => block.resource?.uri === "camber://host-context.md");
  assert.equal(host.length, 1);
  assert.equal(host[0].resource.text.split("Compare 6H context once.").length, 2);
  const events = (await qa("snapshot", "--compact")).match(/^\s*(@e\d+) \[button\] "ACP Events"$/m);
  assert(events);
  await qa("click", events[1]);
  const toggle = '[aria-label="Collect ACP events for this conversation"]';
  await qa("wait", toggle, "30000");
  await qa("click", toggle);
  await qa("wait", toggle + '[aria-checked="true"]', "30000");
  const queued = async () =>
    Number(await qa("js", `document.querySelectorAll('[aria-label="Cancel prompt"]').length`));
  const key = async (modified) => {
    if (!modified) return qa("press", "Enter");
    await qa(
      "js",
      `document.activeElement.dispatchEvent(new KeyboardEvent("keydown",{key:"Enter",code:"Enter",metaKey:true,bubbles:true,cancelable:true})); true`,
    );
  };
  for (const steerFirst of [false, true]) {
    const name = steerFirst ? "steer-first" : "queue-first";
    assert.equal(
      (await invoke("set_desktop_steer_with_enter", { steerWithEnter: steerFirst })).steerWithEnter,
      steerFirst,
    );
    const hold = join(gateDir, "prompt-received.hold");
    writeFileSync(hold, "", { flag: "wx" });
    try {
      const before = existsSync(join(state, "6H-provider.jsonl")) ? count("session/prompt") : 0;
      await qa("fill", editor, name + " active");
      await key(false);
      await waitUntil(() => count("session/prompt") === before + 1, "prompt at provider");
      await qa("fill", editor, name + " queued");
      await qa(
        "wait",
        submit + '[aria-label="' + (steerFirst ? "Steer" : "Enqueue") + '"]',
        "30000",
      );
      await key(steerFirst);
      await qa("wait", '[aria-label="Cancel prompt"]', "30000");
      await qa("fill", editor, name + " removed");
      await key(steerFirst);
      await waitUntil(async () => (await queued()) === 2, "both items enqueued");
      await checkpoint(name);
      await qa("js", `document.querySelectorAll('[aria-label="Cancel prompt"]')[1].click(); true`);
      await waitUntil(async () => (await queued()) === 1, "second item removed");
      const steers = count("_session/steering");
      await qa("fill", editor, name + " injected");
      await key(!steerFirst);
      await waitUntil(() => count("_session/steering") === steers + 1, "keyboard steer");
      await qa("fill", editor, name + " menu");
      await useMenu(ctx, name + "-menu", "Steer", () =>
        qa(
          "js",
          `document.querySelector('${submit}').dispatchEvent(new MouseEvent('contextmenu',{button:2,bubbles:true,cancelable:true})); true`,
        ),
      );
      await waitUntil(() => count("_session/steering") === steers + 2, "context-menu steer");
      await qa("fill", editor, name + " prioritized");
      await key(steerFirst);
      await waitUntil(async () => (await queued()) === 2, "prioritizable second item");
      await qa("js", `document.querySelectorAll(".send-now-button")[1].click(); true`);
      await waitUntil(
        () => count("_session/steering") === steers + 3,
        "prioritized item steered into active turn",
      );
      await qa("click", '[aria-label="Stop"]');
      await waitUntil(
        () => count("session/prompt") === before + 2,
        "interrupted turn promoted successor",
      );
    } finally {
      unlinkSync(hold);
    }
    await qa("assertMessage", name + " queued");
    await waitUntil(
      async () =>
        (await qa("isStreaming")) === "false" &&
        (await qa("js", `document.querySelectorAll('[aria-label="Cancel prompt"]').length`)) ===
          "0",
      "queued successor settled",
    );
    const view = (await checkpoint(name + "-settled")).view;
    for (const suffix of ["active", "queued", "injected", "menu", "prioritized"]) {
      assert.equal(view.userMessages.filter((text) => text === name + " " + suffix).length, 1);
    }
  }
  // The unscoped debug dump selects the default agent. This conversation
  // switched agents in its draft, so export the selected provider explicitly.
  await qa(
    "js",
    `(() => {
    const id = crypto.randomUUID();
    const receive = ({detail}) => {
      if (detail.id !== id) return;
      window.removeEventListener("camber:debug-rpc-response", receive);
      window.__sixHFrames = detail.ok ? JSON.parse(detail.result).map(e => ({
        id:e.id, method:e.method, _type:e._type, _direction:e._direction
      })) : {error:detail.error};
    };
    window.addEventListener("camber:debug-rpc-response", receive);
    window.dispatchEvent(new CustomEvent("camber:debug-rpc-request", {detail:{
      id, method:"acp.dumpJSON", params:{agentServer:${JSON.stringify(second)}}
    }}));
    return true;
  })()`,
  );
  await waitUntil(
    async () => (await qa("js", "Boolean(window.__sixHFrames)")) === "true",
    "selected provider debug export",
  );
  const frames = JSON.parse(await qa("js", "window.__sixHFrames"));
  assert(Array.isArray(frames));
  const requests = frames.filter((e) => e.method === "session/prompt" && e._type === "request");
  assert.equal(requests.length, 4);
  for (const request of requests)
    assert(
      frames.some(
        (e) => e._type === "response" && e.method === "session/prompt" && e.id === request.id,
      ),
    );
  record(
    "captured-frames",
    frames.map((e) => ({ method: e.method, type: e._type, direction: e._direction })),
  );
  const prompts = rows().filter((row) => row.method === "session/prompt");
  assert.deepEqual(
    prompts.map((row) => JSON.stringify(row.blocks).split("Compare 6H context once.").length - 1),
    [1, 0, 0, 0, 0],
  );
  record("provider", rows());
  assert.equal(count("session/prompt"), 5);
  assert.equal(count("_session/steering"), 6);
}
