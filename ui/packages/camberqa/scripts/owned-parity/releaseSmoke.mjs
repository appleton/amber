import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";
import { mkdirSync, mkdtempSync, rmSync, statSync, writeFileSync } from "node:fs";
import { dirname, join, resolve } from "node:path";
import { fileURLToPath } from "node:url";
import { launch } from "./helper-stdio.mjs";

// Release smoke intentionally uses only synthetic state and fixture data.
const repo = fileURLToPath(new URL("../../../../..", import.meta.url));
const root = mkdtempSync("/tmp/camber-release-smoke-");
const path = (name) => join(root, name);
const env = {
  ...process.env,
  GOCACHE: "/tmp/camber-gocache",
  HOME: root,
  XDG_CONFIG_HOME: root,
  XDG_CACHE_HOME: root,
  XDG_STATE_HOME: root,
  TMPDIR: root,
  CAMBER_CONTROL_DIR: path("control"),
  CAMBER_ACP_NAV_DB_PATH: path("nav.db"),
  CAMBER_ASSISTANT_CONFIG_PATH: path("assistant.json"),
  CAMBER_REMOTE_ACCESS_STATE: path("remote.json"),
};

function inspectArtifacts() {
  const desktop = process.env.CAMBER_PACKAGED_DESKTOP;
  const cli = process.env.CAMBER_BUNDLED_CLI;
  const mobile = process.env.CAMBER_EMBEDDED_MOBILE_ASSETS;
  if (![desktop, cli, mobile].some(Boolean)) return;
  for (const [label, value] of [
    ["packaged desktop", desktop],
    ["bundled CLI", cli],
    ["embedded mobile assets", mobile],
  ]) {
    assert(
      value,
      `Set CAMBER_${label.toUpperCase().replaceAll(" ", "_")} to the release artifact path`,
    );
    const artifact = resolve(value);
    statSync(artifact);
    if (label === "bundled CLI") {
      const help = execFileSync(artifact, ["attach", "--help"], { encoding: "utf8", env });
      assert.match(help, /camber attach/);
    }
  }
  // Tauri places the helper and CLI side by side in the macOS app bundle.
  return join(dirname(resolve(cli)), "camber-helper");
}

async function smoke(helper) {
  const child = launch(helper, env, path("helper.log"));
  try {
    const init = await child.call("initialize", {
      capabilities: {},
      initializationOptions: { assistantHost: "desktop" },
    });
    assert.equal(init.capabilities.experimental?.conversation?.protocolVersion, 2);
    await child.call("camber/primary/attach", { endpoint: "stale-phone" });
    await assert.rejects(
      child.call("camber/primary/request", {
        endpoint: "stale-phone",
        method: "camber/acp/session/prompt",
        params: { sessionId: "synthetic", prompt: [{ type: "text", text: "synthetic" }] },
      }),
      /invalid primary conversation envelope/,
      "stale phone raw ACP request must be refused",
    );
  } finally {
    await child.close();
  }
}

try {
  mkdirSync(path("control"));
  writeFileSync(path("assistant.json"), JSON.stringify({ agent_servers: {} }));
  const packaged = inspectArtifacts();
  const helper = packaged ?? path("camber-helper");
  if (!packaged) {
    execFileSync("go", ["build", "-tags=fts5", "-o", helper, "./cmd/camber-helper"], {
      cwd: repo,
      env: { ...process.env, GOCACHE: env.GOCACHE },
      stdio: "inherit",
    });
  }
  await smoke(helper);
  console.log(
    `Release smoke passed (synthetic helper state; conversation protocol v2; stale raw ACP refused; packaged artifacts ${packaged ? "checked" : "not supplied"}).`,
  );
} finally {
  rmSync(root, { recursive: true, force: true });
}
