import assert from "node:assert/strict";
import { createHash } from "node:crypto";
import { isDeepStrictEqual } from "node:util";

// Each difference names both retained artifacts. Never short-circuit after the
// first bad checkpoint: reviewers also need later/missing/extra observations.
export function compareRuns(expected, actual) {
  const differences = [];
  for (const field of ["order", "trace", "images"]) {
    const left = expected[field];
    const right = actual[field];
    if (field === "order") {
      if (!isDeepStrictEqual(left, right))
        differences.push({ field, expected: left, actual: right });
      continue;
    }
    for (const name of new Set([...Object.keys(left), ...Object.keys(right)])) {
      if (isDeepStrictEqual(left[name], right[name])) continue;
      differences.push({
        field,
        name,
        expected: left[name] ?? null,
        actual: right[name] ?? null,
        ...(Object.hasOwn(expected.images, name) || Object.hasOwn(actual.images, name)
          ? {
              before: Object.hasOwn(expected.images, name) ? `${expected.label}/${name}.png` : null,
              after: Object.hasOwn(actual.images, name) ? `${actual.label}/${name}.png` : null,
            }
          : {}),
      });
    }
  }
  return differences;
}

export function normalizeTree(tree, workspace, ids = new Map()) {
  return tree
    .replaceAll(workspace, "<fixture-workspace>")
    .replaceAll(/^(\s*)@e\d+\b/gm, "$1@ref")
    .replaceAll(/\b[0-9a-f]{8}(?:-[0-9a-f]{4}){3}-[0-9a-f]{12}\b/gi, (id) => ids.get(id) ?? id);
}

// A failed webview render can leave an empty file or a partial PNG.
export function pngDigest(bytes) {
  assert(
    bytes.subarray(0, 8).equals(Buffer.from("89504e470d0a1a0a", "hex")),
    "Missing PNG signature",
  );
  assert.equal(bytes.toString("ascii", 12, 16), "IHDR", "Missing PNG header");
  assert(bytes.readUInt32BE(16) > 0 && bytes.readUInt32BE(20) > 0, "PNG has empty dimensions");
  assert(
    bytes.subarray(-12).equals(Buffer.from("0000000049454e44ae426082", "hex")),
    "Truncated PNG",
  );
  return createHash("sha256").update(bytes).digest("hex");
}
