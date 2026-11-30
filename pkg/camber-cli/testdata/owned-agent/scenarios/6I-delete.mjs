// Opt-in child provider. Forward normal ACP requests to owned-agent, adding
// delete support for exactly the seeded synthetic history owned by this process.
import assert from "node:assert/strict";
import { spawn } from "node:child_process";
import { appendFileSync, existsSync, unlinkSync } from "node:fs";
import { join } from "node:path";
import { createInterface } from "node:readline";
const [fixture, counter, history] = process.argv.slice(2);
const file = join(history, "session-98.json");
const child = spawn(fixture, ["--history-dir", history, "--counter", counter], {
  stdio: ["pipe", "pipe", "inherit"],
});
const initializes = new Set();
const lists = new Set();
const send = (frame) => process.stdout.write(JSON.stringify(frame) + "\n");
createInterface({ input: child.stdout }).on("line", (line) => {
  const frame = JSON.parse(line);
  if (initializes.delete(frame.id)) frame.result.agentCapabilities.sessionCapabilities.delete = {};
  if (lists.delete(frame.id) && !existsSync(file))
    frame.result.sessions = frame.result.sessions.filter((row) => row.sessionId !== "session-98");
  send(frame);
});
child.on("exit", (code) => process.exit(code ?? 1));
const input = createInterface({ input: process.stdin });
input.on("line", (line) => {
  const req = JSON.parse(line);
  if (req.method === "session/delete") {
    assert.equal(req.params.sessionId, "session-98");
    unlinkSync(file);
    appendFileSync(
      counter,
      JSON.stringify({ method: req.method, sessionId: req.params.sessionId }) + "\n",
    );
    send({ jsonrpc: "2.0", id: req.id, result: {} });
  } else {
    if (req.method === "initialize") initializes.add(req.id);
    if (req.method === "session/list") lists.add(req.id);
    child.stdin.write(line + "\n");
  }
});
input.on("close", () => child.stdin.end());
