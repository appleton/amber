// Private second provider for draft switching. Delegate sessions, cancellation,
// prompt barriers and the request counter to the runner's real stdio fixture.
import assert from "node:assert/strict";
import { spawn } from "node:child_process";
import { appendFileSync, existsSync } from "node:fs";
import { join } from "node:path";
import { createInterface } from "node:readline";
import { DatabaseSync } from "node:sqlite";
const [fixture, state, ...args] = process.argv.slice(2);
const child = spawn(fixture, args, { stdio: ["pipe", "pipe", "inherit"] });
const pending = new Map();
const selections = new Map();
function log(value) {
  appendFileSync(join(state, "6H-provider.jsonl"), JSON.stringify(value) + "\n", { mode: 0o600 });
}
const options = [
  ["model", "model", "Model", ["Small", "Large"]],
  ["effort", "thought_level", "Effort", ["Low", "High"]],
  ["mode", "mode", "Mode", ["Ask", "Review"]],
];
function config(id) {
  return options.map(([key, category, name, names]) => ({
    id: key,
    type: "select",
    category,
    name,
    currentValue: selections.get(id)?.[key] ?? names[0].toLowerCase(),
    options: names.map((name) => ({ name, value: name.toLowerCase() })),
  }));
}
createInterface({ input: process.stdin })
  .on("line", (line) => {
    const req = JSON.parse(line);
    if (req.id !== undefined && req.method) pending.set(req.id, req);
    if (["session/prompt", "_session/steering"].includes(req.method)) {
      const blocks = req.params.prompt.map((block) => {
        if (block.type !== "resource" || block.resource.uri !== "camber://host-context.md")
          return block;
        // Verify the generated origin against the private DB and discovery directory
        // before replacing its three run-specific fields. Compare the rest verbatim.
        const context = block.resource.text.replace(/^\{"instanceId":.*\}$/gm, (line) => {
          const origin = JSON.parse(line);
          assert.match(origin.instanceId, /^[a-f0-9]{32}$/);
          assert(existsSync(join(state, "control", origin.instanceId + ".json")));
          // Each build has a fresh private profile. After copy-on-upgrade the
          // seeded legacy database deliberately has no row for this new turn.
          const owned = join(state, "nav.db.owned-v2", "nav.db");
          const db = new DatabaseSync(existsSync(owned) ? owned : join(state, "nav.db"), {
            readOnly: true,
          });
          try {
            const row = db
              .prepare("select agent_server, session_id, cwd from conversations where id=?")
              .get(origin.conversationId);
            assert.equal(row.agent_server, origin.agentServer);
            assert.equal(row.session_id, req.params.sessionId);
            assert.equal(row.cwd, origin.workspacePath);
          } finally {
            db.close();
          }
          assert(typeof origin.callerToken === "string" && origin.callerToken.length >= 16);
          return JSON.stringify({
            ...origin,
            instanceId: "<instance>",
            conversationId: "<conversation>",
            callerToken: "<private>",
          });
        });
        assert(!/"callerToken":"(?!<private>)/.test(context), "unrecognized origin envelope");
        return { ...block, resource: { ...block.resource, text: context } };
      });
      log({ method: req.method, blocks });
    }
    child.stdin.write(line + "\n");
  })
  .on("close", () => child.stdin.end());
createInterface({ input: child.stdout }).on("line", (line) => {
  const frame = JSON.parse(line);
  const req = pending.get(frame.id);
  if (req && frame.result) {
    pending.delete(frame.id);
    if (req.method === "initialize") {
      frame.result._meta = { steering: { supported: true } };
      frame.result.agentCapabilities.promptCapabilities.image = true;
    }
    if (req.method === "session/set_config_option") {
      const { sessionId, configId, value } = req.params;
      selections.set(sessionId, { ...selections.get(sessionId), [configId]: value });
      log({ method: req.method, configId, value });
      frame.result.configOptions = config(sessionId);
    }
    if (req.method === "session/new") frame.result.configOptions = config(frame.result.sessionId);
  }
  process.stdout.write(JSON.stringify(frame) + "\n");
});
child.on("exit", (code, signal) => process.exit(code ?? (signal ? 1 : 0)));
