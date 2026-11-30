import assert from "node:assert/strict";
import { mkdtempSync, readFileSync, writeFileSync } from "node:fs";
import { join } from "node:path";
import { DatabaseSync } from "node:sqlite";
import { runMode } from "../cases/headless.mjs";
import { manifest, readCase } from "../cases/suite.mjs";

const cases = manifest.cases.map((file) => readCase(file.slice(0, -5)));
export const inventory = Object.fromEntries(cases.map((c) => [c.id, c.inventory]));
// Run each real ACP script against this build, then open its saved provider
// history in the desktop. Live interaction assertions belong to the stdio run.
export async function prepare({
  helper,
  fixture,
  state,
  workspace,
  dbPath,
  historyDir,
  label,
  agent,
}) {
  const root = mkdtempSync("/tmp/camber-6g-");
  const mode = label === "branch-on" ? "owned" : "off";
  const db = new DatabaseSync(dbPath);
  const rows = [];
  try {
    const insert = db.prepare(
      "INSERT INTO conversations(id,workspace_path,agent_server,session_id,cwd,title,created_at,touched_at) VALUES(?,?,?,?,?,?,?,?)",
    );
    for (const [i, c] of cases.entries()) {
      await runMode(root, helper, fixture, c, mode);
      const source = join(root, c.id + "-" + mode);
      const history = JSON.parse(readFileSync(join(source, "history/session-1.json")));
      const session = "session-" + (i + 1);
      writeFileSync(
        join(historyDir, session + ".json"),
        JSON.stringify({ ...history, cwd: workspace }),
      );
      const time = new Date(Date.UTC(2025, 0, 1, 0, i)).toISOString();
      insert.run(c.id, workspace, agent, session, workspace, c.id, time, time);
      const trace = JSON.parse(readFileSync(join(source, "trace.json")));
      writeFileSync(join(state, c.id + ".case.json"), JSON.stringify(trace, null, 2));
      rows.push({ id: c.id, completed: trace.completed, session });
    }
  } finally {
    db.close();
  }
  return rows;
}

export async function run({
  cases,
  qa,
  rpc,
  checkpoint,
  record,
  agent,
  historyDir,
  waitUntil,
  counter,
}) {
  // Select the fixture project explicitly. An unscoped startup draft can
  // still refer to the built-in agent while the agent list is loading.
  await qa(
    "js",
    `document.querySelector('[aria-label="Collapse fixture-workspace"]').focus(); true`,
  );
  await qa("click", '[aria-label="New conversation in fixture-workspace"]');
  // Opening a saved conversation can cancel the project draft's config
  // probe. Start navigation at the same observed provider boundary.
  await waitUntil(
    async () =>
      readFileSync(counter, "utf8")
        .split("\n")
        .filter(Boolean)
        .map(JSON.parse)
        .some((call) => call.method === "session/new"),
    "initial draft config probe",
  );
  const more = (await qa("snapshot", "--compact")).match(
    /^\s*(@e\d+) \[button\] "Show \d+ more"$/m,
  );
  if (more) await qa("click", more[1]);
  for (const c of cases) {
    const history = JSON.parse(readFileSync(join(historyDir, c.session + ".json")));
    await qa("click", `[aria-label="${c.id} - ${agent}"]`);
    await waitUntil(
      async () =>
        readFileSync(counter, "utf8")
          .split("\n")
          .filter(Boolean)
          .map(JSON.parse)
          .some((call) => call.method === "session/load" && call.sessionId === c.session),
      c.id + " real history load",
    );
    const final = history.updates
      .filter((u) => u.sessionUpdate === "agent_message_chunk" && u.content?.type === "text")
      .at(-1);
    if (final?.content.text.trim()) await qa("assertMessage", final.content.text.trim());
    await checkpoint(c.id);
    record(c.id + "-calls", c.completed);
  }
  assert.equal((await rpc("camber/acpNav/list", {})).conversations.length, cases.length);
}
