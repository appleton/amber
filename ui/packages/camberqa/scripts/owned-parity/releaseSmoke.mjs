import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";
import { mkdirSync, mkdtempSync, rmSync, writeFileSync } from "node:fs";
import { join, resolve } from "node:path";
import { fileURLToPath } from "node:url";
import { launch } from "./rollback-stdio.mjs";

// Release smoke intentionally uses only synthetic state and fixture data.
const repo = fileURLToPath(new URL("../../../../..", import.meta.url));
const root = mkdtempSync("/tmp/camber-release-smoke-");
const path = (name) => join(root, name);
const helper = path("camber-helper");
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
  if (![desktop, cli, mobile].some(Boolean)) return false;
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
    if (label === "bundled CLI") execFileSync(artifact, ["--version"], { stdio: "pipe" });
    else {
      const stat = execFileSync("file", ["-b", artifact], { encoding: "utf8" });
      assert(stat.trim(), `${label} is not a readable packaged artifact`);
    }
  }
  return true;
}

async function smoke(flag, ownedExpected) {
  const child = launch(
    helper,
    { ...env, ...(flag === undefined ? {} : { VITE_CAMBER_SERVER_OWNED: flag }) },
    path(`helper-${flag ?? "default"}.log`),
  );
  try {
    const init = await child.call("initialize", {
      capabilities: {},
      initializationOptions: { assistantHost: "desktop" },
    });
    assert.equal(
      init.capabilities.experimental?.conversation,
      undefined,
      "release default/off must not advertise owned conversations",
    );
    await child.call("camber/primary/attach", { endpoint: "stale-phone" });
    await assert.rejects(
      child.call("camber/primary/request", {
        endpoint: "stale-phone",
        method: "session/prompt",
        params: { sessionId: "synthetic", prompt: [{ type: "text", text: "synthetic" }] },
      }),
      /owned|legacy|not allowed|unsupported|forbidden/i,
      "stale phone raw ACP request must be refused",
    );
    assert.equal(ownedExpected, false);
  } finally {
    await child.close();
  }
}

try {
  mkdirSync(path("control"));
  writeFileSync(path("assistant.json"), JSON.stringify({ agent_servers: {} }));
  execFileSync("go", ["build", "-tags=fts5", "-o", helper, "./cmd/camber-helper"], {
    cwd: repo,
    env,
    stdio: "inherit",
  });
  const packaged = inspectArtifacts();
  await smoke(undefined, false);
  await smoke("0", false);
  console.log(
    `Release smoke passed (synthetic helper state; default and explicit 0; stale raw ACP refused; packaged artifacts ${packaged ? "checked" : "not supplied"}).`,
  );
} finally {
  rmSync(root, { recursive: true, force: true });
}
