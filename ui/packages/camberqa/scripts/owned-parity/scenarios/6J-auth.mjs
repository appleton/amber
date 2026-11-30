import assert from "node:assert/strict";
import { existsSync, mkdirSync, readFileSync, unlinkSync, writeFileSync } from "node:fs";
import { join } from "node:path";
import { DatabaseSync } from "node:sqlite";
import { fileURLToPath } from "node:url";
import { clickButton } from "./6J-settings.mjs";

const fixtureDir = new URL(
  "../../../../../../pkg/camber-cli/testdata/owned-agent/scenarios/",
  import.meta.url,
);
const loginAgent = "6j-login";
export const inventory = {
  "login-required": ["41"],
  "login-progress": ["41"],
  "logged-in": ["41"],
  "fixture-exited": ["42"],
  reconnected: ["42", "54"],
};

export function prepare({ state, dbPath, workspace, agent, fixture }) {
  const gates = join(state, "gates");
  for (const marker of ["authenticate.hold", "before-agent-exit.hold"])
    writeFileSync(join(gates, marker), "", { flag: "wx" });
  const configPath = join(state, "assistant.json");
  const config = JSON.parse(readFileSync(configPath));
  const args = [...config.agent_servers[agent].args];
  args[args.indexOf("--counter") + 1] = join(state, "login-calls.jsonl");
  const history = join(state, "login-history");
  mkdirSync(history, { mode: 0o700 });
  args[args.indexOf("--history-dir") + 1] = history;
  writeFileSync(join(state, "login-calls.jsonl"), "", { flag: "wx" });
  config.agent_servers[loginAgent] = {
    type: "custom",
    command: process.execPath,
    args: [fileURLToPath(new URL("6J-login.mjs", fixtureDir)), fixture, gates, ...args],
  };
  writeFileSync(configPath, JSON.stringify(config));
  const db = new DatabaseSync(dbPath);
  try {
    db.prepare(
      "INSERT INTO conversations(id,workspace_path,agent_server,cwd,title,created_at,touched_at) VALUES('login-draft',?,?,?,'Fixture login draft',?,?)",
    ).run(workspace, loginAgent, workspace, "2025-01-01T12:00:00Z", "2025-01-01T12:00:00Z");
  } finally {
    db.close();
  }
  return [{ id: "login-draft" }];
}

export async function run({ qa, checkpoint, gateDir, state, record, waitUntil }) {
  const counter = join(state, "login-calls.jsonl");
  await qa("selectConversation", "Fixture login draft");
  await qa("wait", '[title="Fixture login"]', "20000");
  await checkpoint("login-required");
  await qa("click", '[title="Fixture login"]');
  await waitUntil(
    () => existsSync(join(gateDir, "authenticate.reached")),
    "fixture authentication",
  );
  await checkpoint("login-progress");
  unlinkSync(join(gateDir, "authenticate.hold"));
  await waitUntil(
    async () =>
      !(await qa("snapshot", "--compact")).includes("requires authentication before it can start"),
    "login panel dismissed",
  );
  await qa("wait", "#prompt-editor", "30000");
  await checkpoint("logged-in");
  await qa("sendMessage", "fixture exit");
  await qa("assertMessage", "Fixture output before exit.");
  unlinkSync(join(gateDir, "before-agent-exit.hold"));
  await waitUntil(
    async () => (await qa("snapshot", "--compact")).includes('[button] "Reconnect"'),
    "agent exit banner",
  );
  await checkpoint("fixture-exited");
  await clickButton(qa, "Reconnect");
  const calls = () =>
    readFileSync(counter, "utf8")
      .trim()
      .split("\n")
      .map((s) => JSON.parse(s));
  await waitUntil(
    () => calls().some((c) => c.method === "session/load"),
    "reconnect loading the same fixture history",
  );
  await qa("assertMessage", "Fixture output before exit.");
  await qa("sendMessage", "fixture restarted");
  await qa("assertMessage", "Fixture final.");
  await checkpoint("reconnected");
  const history = calls();
  record("auth-external-calls", history);
  const prompts = history.filter((c) => c.method === "session/prompt");
  assert.equal(prompts.length, 2);
  const sessionId = prompts[0].sessionId;
  assert(sessionId);
  assert.equal(prompts[1].sessionId, sessionId);
  const betweenPrompts = history.slice(
    history.indexOf(prompts[0]) + 1,
    history.indexOf(prompts[1]),
  );
  assert.deepEqual(
    betweenPrompts.filter((c) => c.method === "session/load").map((c) => c.sessionId),
    [sessionId],
  );
  const audit = readFileSync(counter + ".scenario", "utf8")
    .trim()
    .split("\n")
    .map((s) => JSON.parse(s));
  assert.deepEqual(
    audit.sort((left, right) => left.step - right.step).map((s) => [s.method, s.error]),
    JSON.parse(readFileSync(new URL("6J-login.json", fixtureDir))).expectedACP.map((s) => [
      s.method,
      undefined,
    ]),
  );
}
