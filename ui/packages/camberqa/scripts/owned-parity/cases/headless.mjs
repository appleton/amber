import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";
import { randomUUID } from "node:crypto";
import { mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { dirname, join, resolve } from "node:path";
import { fileURLToPath, pathToFileURL } from "node:url";
import { launch } from "./stdio.mjs";
import { assertConsumed, caseIds, readCase, runCase } from "./suite.mjs";

const repo = fileURLToPath(new URL("../../../../../..", import.meta.url));

async function runHeadless(ids) {
  const root = mkdtempSync("/tmp/camber-fixture-");
  const build = (env, name, pkg) => {
    if (process.env[env]) return resolve(process.env[env]);
    const path = join(root, name);
    execFileSync("go", ["build", "-tags=fts5", "-o", path, pkg], {
      cwd: repo,
      stdio: "inherit",
    });
    return path;
  };
  const fixture = build("CAMBER_OWNED_AGENT_BIN", "agent", "./pkg/camber-cli/testdata/owned-agent");
  const binary = build("CAMBER_HELPER_BIN", "helper", "./cmd/camber-helper");
  for (const id of ids) {
    try {
      await runFixture(root, binary, fixture, readCase(id));
      console.log("PASS", id);
    } catch (error) {
      console.error("FAIL", id, error.message);
      process.exitCode = 1;
    }
  }
  if (process.exitCode) console.error("Fixture logs:", root);
  else rmSync(root, { recursive: true });
}

async function runFixture(root, binary, fixture, testCase) {
  const state = join(root, testCase.id);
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
  const settings = {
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
  };
  writeFileSync(config, JSON.stringify(settings), { mode: 0o600 });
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
    },
    file("helper.log"),
  );
  let closed = false;
  try {
    const init = await helper.call("initialize", {
      capabilities: {},
      workspaceFolders: [{ uri: pathToFileURL(workspace).href, name: "fixture-workspace" }],
      initializationOptions: {
        assistantHost: "desktop",
      },
    });
    const capability = init.capabilities.experimental?.conversation;
    assert.equal(
      capability?.protocolVersion,
      2,
      "conversation capability missing: " + readFileSync(file("helper.log"), "utf8").slice(-1200),
    );
    await helper.call("camber/primary/attach", { endpoint: "fixture" });
    await runCase(testCase, { helper, workspace, state, counter, storeId: capability.storeId });
    await helper.call("shutdown", null);
    const code = await helper.close(true);
    closed = true;
    assert.equal(code, 0, "helper did not exit cleanly");
    assertConsumed(testCase, counter);
  } finally {
    if (!closed) await helper.close();
  }
}

// TestFixtureHelperScenarios still passes "owned" as its first argument.
const requested = process.argv.slice(2);
if (requested[0] === "owned") requested.shift();
await runHeadless(requested.length ? requested : caseIds);
