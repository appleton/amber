import assert from "node:assert/strict";
import { glob, readFile } from "node:fs/promises";
import { join } from "node:path";
import test from "node:test";
import { fileURLToPath } from "node:url";

test("release connect-src permits the registry, registry icons and rendered image downloads", async () => {
  const config = JSON.parse(
    await readFile(new URL("../src-tauri/tauri.conf.json", import.meta.url), "utf8"),
  );
  const sources = config.app.security.csp["connect-src"].split(/\s+/);
  for (const url of [
    "https://cdn.agentclientprotocol.com/registry/v1/latest/registry.json",
    "https://registry-icon.example/icon.svg",
    "http://image.example/image.png",
  ]) {
    const { origin, protocol } = new URL(url);
    assert.ok(sources.includes(origin) || sources.includes(protocol), url);
  }
});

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

test("the shipped UI recognizes both native provider IDs", async () => {
  // Vite resolves @camber/features to its packaged output in production.
  // A stale package can pass source tests and still ship a generic picker.
  const dist =
    process.env.CAMBER_RELEASE_DIST ?? fileURLToPath(new URL("../dist", import.meta.url));
  const missing = new Set(["claude-native", "codex-native"]);
  for await (const asset of glob("assets/**/*.js", { cwd: dist })) {
    const code = await readFile(join(dist, asset), "utf8");
    for (const id of missing) {
      if (code.includes(id)) missing.delete(id);
    }
    if (missing.size === 0) break;
  }
  assert.equal(
    missing.size,
    0,
    `Missing ${[...missing].join(", ")}. Rebuild @camber/features before building the desktop UI.`,
  );
});
