import assert from "node:assert/strict";
import { readFileSync, readdirSync } from "node:fs";
import { parseArgs } from "node:util";
import { directory, manifest, readCase } from "./cases/suite.mjs";

const { values } = parseArgs({
  options: {
    "go-filter": { type: "boolean" },
    "go-results": { type: "string" },
    "fixture-results": { type: "string" },
    "vitest-results": { type: "string" },
  },
});
const rows = new Map();
const go = {
  "01": "TestAttachEndToEnd",
  "02": "TestOwnedSidecarTransport",
  "03": "TestOwnedActions",
  "04": "TestOwnedAdoption",
  "05": "TestOwnedOpenIdleTwoViewersAndRestore",
  "06": "TestOwnedOpenConcurrentSend",
  "07": "TestOwnedSettingsCacheHistory",
  11: "TestOwnedTurnConcurrentQueue",
  12: "TestOwnedTurnDispatchQueuedSteer",
  13: "TestOwnedCLIIdleSteerFromLiveOrigin",
  14: "TestOwnedActions",
  15: "TestOwnedTurnRetry",
  16: "TestOwnedSettingsConfigure",
  17: "TestOwnedSettingsDraftConfiguration",
  18: "TestOwnedSettingsConcurrentProbe",
  19: "TestOwnedOpenDraftAndInspect",
  20: "TestOwnedAdoption",
  34: "TestOwnedSubagentBesideRunningParent",
  35: "TestOwnedProjectionReadAfterCommit",
  36: "TestOwnedProjectionImportMetadataKeepsRecency",
  37: "TestOwnedProjectionReadDescendantsAndWaiting",
  38: "TestOwnedProjectionKilledBeforeNotify",
  39: "TestOwnedActions",
  40: "TestOwnedOpenIdleTwoViewersAndRestore",
  47: "TestOwnedActions",
  48: "TestOwnedCLIIdleSteerFromLiveOrigin",
  49: "TestOwnedActions",
  50: "TestOwnedSidecarTransport",
  51: "TestOwnedSidecarTransport",
  54: "TestOwnedTurnCrash",
  55: "TestOwnedSidecarTransport",
};
for (const [id, test] of Object.entries(go)) rows.set(id, test);
rows.set("52", "fixtures/shell.mjs after-restart");
rows.set("53", "mobile.mjs mobile-terminal-reattached");
const ids = manifest.cases.map((file) => file.replace(/\.json$/, ""));
assert.deepEqual(
  readdirSync(directory)
    .filter((f) => f.endsWith(".json") && f !== "index.json")
    .sort(),
  [...manifest.cases].sort(),
);
for (const id of ids) {
  const fixture = readCase(id);
  assert.equal(fixture.id, id);
  assert(fixture.input.length && fixture.expectedACP.length);
  for (const row of fixture.inventory) {
    const key = String(row).padStart(2, "0");
    assert(!rows.has(key), "Duplicate inventory mapping " + key);
    rows.set(key, "cases/" + id);
  }
}
const plan = readFileSync(
  new URL("../../../../../docs/thick-helper/PLAN.md", import.meta.url),
  "utf8",
);
const inventory = [...plan.matchAll(/^\| (\d{2}) [^\n]+?\| ([^|\n]+) \|$/gm)].map(
  ([, id, witness]) => {
    assert.equal(rows.get(id), witness, "Inventory witness differs for " + id);
    return id;
  },
);
assert.equal(inventory.length, 55);
assert.deepEqual([...rows.keys()].sort(), inventory);
const required = [
  ...new Set([
    ...Object.values(go),
    "TestOwnedUpgrade",
    "TestOwnedUpgradeFutureLedger",
    "TestOwnedFault",
    "TestOwnedFaultConsent",
    "TestOwnedFaultMixedProtocol",
    "TestOwnedFaultSealBatch",
  ]),
];
if (values["go-results"]) {
  const passed = new Set();
  for (const line of readFileSync(values["go-results"], "utf8").trim().split("\n")) {
    const event = JSON.parse(line);
    if (!required.includes(event.Test?.split("/")[0])) continue;
    assert(!["fail", "skip"].includes(event.Action), event.Test + " " + event.Action);
    if (event.Action === "pass") passed.add(event.Test);
  }
  for (const test of required) assert(passed.has(test), "Missing pass for " + test);
}
if (values["fixture-results"]) {
  const results = JSON.parse(readFileSync(values["fixture-results"]));
  const expected = ["off", "owned"].flatMap((mode) =>
    ids.map((id) => ({ mode, id, outcome: "passed" })),
  );
  assert.deepEqual(results, expected);
}
if (values["vitest-results"]) {
  const result = JSON.parse(readFileSync(values["vitest-results"]));
  assert(result.success && result.numTotalTests > 0);
  assert.equal(result.numTotalTests, result.numPassedTests, "Missing or skipped Vitest case");
}
console.log(
  values["go-filter"]
    ? "^(" + required.join("|") + ")$"
    : JSON.stringify(Object.fromEntries([...rows].sort()), null, 2),
);
