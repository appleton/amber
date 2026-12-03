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
