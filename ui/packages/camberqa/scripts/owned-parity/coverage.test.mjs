import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { mkdtempSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { test } from "node:test";
import { fileURLToPath } from "node:url";

const coverage = fileURLToPath(new URL("./coverage.mjs", import.meta.url));
test("coverage rejects empty Go matches, skipped subtests and incomplete fixture or Vitest runs", (t) => {
  const root = mkdtempSync(join(tmpdir(), "coverage-"));
  t.after(() => rmSync(root, { recursive: true, force: true }));
  for (const [flag, result, reason] of [
    ["go-results", { Action: "pass", Package: "empty" }, "Missing pass"],
    ["go-results", { Action: "skip", Test: "TestOwnedActions/peer" }, "TestOwnedActions/peer skip"],
    ["fixture-results", [], "deep-equal"],
    ["vitest-results", { success: true, numTotalTests: 2, numPassedTests: 1 }, "skipped Vitest"],
  ]) {
    const path = join(root, flag);
    writeFileSync(path, JSON.stringify(result));
    const run = spawnSync(process.execPath, [coverage, "--" + flag, path], { encoding: "utf8" });
    assert.equal(run.status, 1);
    assert(run.stderr.includes(reason), run.stderr);
  }
});
