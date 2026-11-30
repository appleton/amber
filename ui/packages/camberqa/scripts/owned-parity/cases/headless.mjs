import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";
import { randomUUID } from "node:crypto";
import { mkdirSync, mkdtempSync, readFileSync, writeFileSync } from "node:fs";
import { dirname, join, resolve } from "node:path";
import { fileURLToPath, pathToFileURL } from "node:url";
import { launch } from "./stdio.mjs";
import { assertConsumed, manifest, readCase, runCase } from "./suite.mjs";

const repo = fileURLToPath(new URL("../../../../../..", import.meta.url));

export async function runHeadless({ modes, ids }) {
  const root = mkdtempSync("/tmp/camber-6g-");
  console.log("Parity evidence " + root);
  const build = (env, name, pkg) => {
    if (process.env[env]) return resolve(process.env[env]);
    const path = join(root, name);
    execFileSync("go", ["build", "-tags=fts5", "-o", path, pkg], {
      cwd: repo,
      env: { ...process.env, GOCACHE: "/tmp/camber-gocache" },
      stdio: "inherit",
    });
    return path;
  };
  const fixture = build("CAMBER_OWNED_AGENT_BIN", "agent", "./pkg/camber-cli/testdata/owned-agent");
  const binary = build("CAMBER_HELPER_BIN", "helper", "./cmd/camber-helper");
  const results = [];
  for (const mode of modes) {
    for (const id of ids) {
      try {
        await runMode(root, binary, fixture, readCase(id), mode);
        console.log("PASS", mode, id);
        results.push({ mode, id, outcome: "passed" });
      } catch (error) {
        console.error("FAIL", mode, id, error.message);
        results.push({ mode, id, outcome: "failed", error: error.message });
      }
    }
  }
  writeJSON(join(root, "results.json"), results);
  return results;
}

function writeJSON(path, value) {
  writeFileSync(path, JSON.stringify(value, null, 2) + "\n", { mode: 0o600 });
}

export async function runMode(root, binary, fixture, testCase, mode) {
  const owned = mode === "owned";
  const state = join(root, testCase.id + "-" + mode);
  const file = (name) => join(state, name);
  const workspace = file("workspace");
  const counter = file("calls.jsonl");
  const agentServer = testCase.agentServer ?? "fixture";
  mkdirSync(workspace, { recursive: true, mode: 0o700 });
  for (const [path, data] of Object.entries(testCase.files ?? {})) {
    assert(!path.startsWith("/") && !path.split("/").includes(".."), "invalid fixture path");
    mkdirSync(dirname(file(path)), { recursive: true, mode: 0o700 });
    writeFileSync(file(path), data, { mode: 0o600 });
  }
  const config = file("assistant.json");
  writeJSON(config, {
    agent_servers: {
      [agentServer]: {
        type: "custom",
        command: fixture,
        args: [
          "--counter",
          counter,
          "--scenario",
          testCase.path,
          "--history-dir",
          file("history"),
          "--gate-dir",
          state,
        ],
        env: { CAMBER_FIXTURE_WORKSPACE: workspace },
      },
    },
  });
  const helper = launch(
    binary,
    {
      PATH: process.env.PATH,
      HOME: state,
      TMPDIR: state,
      XDG_CONFIG_HOME: state,
      XDG_CACHE_HOME: state,
      XDG_STATE_HOME: state,
      CAMBER_FIXTURE_WORKSPACE: workspace,
      CAMBER_ASSISTANT_CONFIG_PATH: config,
      CAMBER_ACP_NAV_DB_PATH: file("nav.db"),
      CAMBER_CONTROL_DIR: file("control"),
      CAMBER_INSTANCE_ID: randomUUID(),
      CAMBER_REMOTE_ACCESS_STATE: file("remote.json"),
      CAMBER_LOCAL_INFERENCE_MODELS_DIR: file("models"),
      CAMBER_SHELL_ENV_CACHE_PATH: file("shell.json"),
      ...(owned ? { VITE_CAMBER_SERVER_OWNED: "1" } : {}),
    },
    file("helper.log"),
  );
  let closed = false;
  try {
    const init = await helper.call("initialize", {
      capabilities: {},
      clientInfo: { name: "6G parity case", version: "fixture-6g" },
      workspaceFolders: [{ uri: pathToFileURL(workspace).href, name: "fixture-workspace" }],
      initializationOptions: {
        assistantHost: "desktop",
        ...(owned ? { serverOwnedConversations: true, conversationProtocolVersion: 2 } : {}),
      },
    });
    const capability = init.capabilities.experimental?.conversation;
    if (owned) {
      assert.equal(
        capability?.protocolVersion,
        2,
        "owned initialization failed: " + readFileSync(file("helper.log"), "utf8").slice(-1200),
      );
      await helper.call("camber/primary/attach", { endpoint: "parity" });
    } else assert.equal(capability, undefined);
    const trace = await runCase(testCase, {
      helper,
      owned,
      workspace,
      state,
      counter,
      storeId: capability?.storeId,
    });
    await helper.call("shutdown", null);
    const code = await helper.close(true);
    closed = true;
    assert.equal(code, 0, "helper did not exit cleanly");
    const completed = assertConsumed(testCase, counter);
    writeJSON(file("trace.json"), {
      inventory: testCase.inventory,
      completed,
      observations: trace,
    });
  } finally {
    if (!closed) await helper.close();
  }
}

if (process.argv[1] && import.meta.url === pathToFileURL(resolve(process.argv[1])).href) {
  const [, , mode = "both", ...requested] = process.argv;
  assert(["off", "owned", "both"].includes(mode), "use off, owned or both");
  const ids = requested.length ? requested : manifest.cases.map((file) => file.slice(0, -5));
  const results = await runHeadless({ modes: mode === "both" ? ["off", "owned"] : [mode], ids });
  if (results.some(({ outcome }) => outcome !== "passed")) process.exitCode = 1;
}
