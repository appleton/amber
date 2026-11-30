import assert from "node:assert/strict";
import { mkdtempSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { test } from "node:test";
import { assertConsumed, manifest, readCase } from "./suite.mjs";

test("every requested inventory row has exactly one headless case", () => {
  assert.equal(manifest.version, 2);
  const sorted = manifest.cases
    .flatMap((file) => {
      const id = file.slice(0, -5);
      const scenario = readCase(id);
      assert.equal(scenario.id, id);
      assert(scenario.input.length > 0 && scenario.expectedACP.length > 0, id);
      return scenario.inventory;
    })
    .sort((a, b) => a - b);
  assert.deepEqual(
    sorted,
    [8, 9, 10, 21, 22, 23, 24, 25, 26, 27, 28, 29, 30, 31, 32, 33, 41, 42, 43, 44, 45, 46],
  );
});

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
  assert.deepEqual(assertConsumed(scenario, counter), completed);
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
