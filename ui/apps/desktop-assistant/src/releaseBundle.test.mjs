import assert from "node:assert/strict";
import { glob, readFile } from "node:fs/promises";
import { join } from "node:path";
import test from "node:test";
import { fileURLToPath } from "node:url";

// Run against the output of build:frontend, including lazy-loaded chunks.
test("the shipped JavaScript excludes the CamberQA command bridge", async () => {
  const dist =
    process.env.CAMBER_RELEASE_DIST ?? fileURLToPath(new URL("../dist", import.meta.url));
  const assets = await Array.fromAsync(glob("assets/**/*.js", { cwd: dist }));
  assert.ok(assets.length, "Build the desktop release assets before running this check");
  for (const asset of assets) {
    const code = await readFile(join(dist, asset), "utf8");
    for (const marker of ["camberqaBridgeUrl", "camberqa bridge polling failed"]) {
      assert.ok(!code.includes(marker), `QA bridge marker in ${asset}`);
    }
  }
});
