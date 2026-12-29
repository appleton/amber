import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";
import { mkdtempSync, rmSync, writeFileSync } from "node:fs";
import { join, resolve } from "node:path";
import { fileURLToPath } from "node:url";
import { launch } from "./cases/stdio.mjs";

// Release smoke intentionally uses only synthetic state and fixture data.
const repo = fileURLToPath(new URL("../../../../..", import.meta.url));
const root = mkdtempSync("/tmp/amber-release-smoke-");
const path = (name) => join(root, name);
const env = {
  PATH: process.env.PATH,
  HOME: root,
  XDG_CONFIG_HOME: root,
  XDG_CACHE_HOME: root,
  XDG_STATE_HOME: root,
  TMPDIR: root,
  AMBER_CONTROL_DIR: path("control"),
  AMBER_ACP_NAV_DB_PATH: path("nav.db"),
  AMBER_ASSISTANT_CONFIG_PATH: path("assistant.json"),
  AMBER_REMOTE_ACCESS_STATE: path("remote.json"),
  AMBER_SHELL_ENV_CACHE_PATH: path("shell.json"),
};

async function smoke(helper) {
  const child = launch(helper, env, path("helper.log"));
  try {
    const init = await child.call("initialize", {
      capabilities: {},
      initializationOptions: { assistantHost: "desktop" },
    });
    assert.equal(init.capabilities.experimental?.conversation?.protocolVersion, 2);
    await child.call("amber/primary/attach", { endpoint: "stale-phone" });
    await assert.rejects(
      child.call("amber/primary/request", {
        endpoint: "stale-phone",
        method: "amber/acp/session/prompt",
        params: { sessionId: "synthetic", prompt: [{ type: "text", text: "synthetic" }] },
      }),
      /invalid primary conversation envelope/,
      "stale phone raw ACP request must be refused",
    );
    await checkProjectIcons(child);
  } finally {
    await child.close();
  }
}

async function checkProjectIcons(child) {
  const project = { path: root, name: "Project icon smoke test" };
  // A valid 1×1 PNG, sent as base64 just as the desktop file picker sends it.
  const iconData =
    "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAIAAACQd1PeAAAADElEQVR4nGNgaPgPAAIDAYAkYfWXAAAAAElFTkSuQmCC";
  await child.call("amber/acpNav/upsertProject", project);
  await child.call("amber/acpNav/listProjectIcons", { path: project.path });
  const { icon } = await child.call("amber/acpNav/setProjectIcon", {
    path: project.path,
    iconPath: "image.png",
    iconData,
  });
  assert.equal(icon.path, "image.png");
  assert.match(icon.dataUrl, /^data:image\/png;base64,/);
}

try {
  writeFileSync(path("assistant.json"), JSON.stringify({ agent_servers: {} }), { mode: 0o600 });
  const binary = process.env.AMBER_HELPER_BIN ?? process.env.CAMBER_HELPER_BIN;
  const helper = binary ? resolve(binary) : path("amber-helper");
  if (!binary) {
    execFileSync("go", ["build", "-tags=fts5", "-o", helper, "./cmd/amber-helper"], {
      cwd: repo,
      stdio: "inherit",
    });
  }
  await smoke(helper);
  console.log(
    "Release smoke passed (conversation protocol v2, stale raw ACP refused, project icon saved).",
  );
} finally {
  rmSync(root, { recursive: true, force: true });
}
