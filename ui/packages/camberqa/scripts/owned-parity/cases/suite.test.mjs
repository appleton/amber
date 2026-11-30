import assert from "node:assert/strict";
import { mkdtempSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { test } from "node:test";
import { assertConsumed } from "./suite.mjs";

test("the counter and completion log reject missing, reordered, extra and failed steps", (t) => {
  const root = mkdtempSync(join(tmpdir(), "fixture-consumed-"));
  t.after(() => rmSync(root, { recursive: true, force: true }));
  const counter = join(root, "calls");
  const expectedACP = [{ method: "initialize" }, { method: "session/prompt" }];
  const completed = expectedACP.map(({ method }, index) => ({ step: index + 1, method }));
  const scenario = { id: "test", expectedACP };
  const write = (file, rows) =>
    writeFileSync(file, rows.map((row) => JSON.stringify(row)).join("\n"));
  write(counter, expectedACP);
  write(counter + ".scenario", [...completed].reverse());
  assert.doesNotThrow(() => assertConsumed(scenario, counter));
  for (const calls of [
    [],
    expectedACP.slice(0, 1),
    [...expectedACP].reverse(),
    [...expectedACP, { method: "session/prompt" }],
  ]) {
    write(counter, calls);
    assert.throws(() => assertConsumed(scenario, counter));
  }
  write(counter, expectedACP);
  for (const progress of [
    completed.slice(0, 1),
    [...completed, completed[1]],
    [completed[0], { ...completed[1], error: "wrong elicitation answer" }],
  ]) {
    write(counter + ".scenario", progress);
    assert.throws(() => assertConsumed(scenario, counter), /unconsumed or failed/);
  }
});
