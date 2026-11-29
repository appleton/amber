import assert from "node:assert/strict";
import { execFile, spawn } from "node:child_process";
import { createHash } from "node:crypto";
import {
  chmodSync,
  copyFileSync,
  existsSync,
  mkdirSync,
  mkdtempSync,
  readFileSync,
  realpathSync,
  writeFileSync,
} from "node:fs";
import { homedir } from "node:os";
import { basename, dirname, join, resolve } from "node:path";
import { DatabaseSync } from "node:sqlite";
import { setTimeout as delay } from "node:timers/promises";
import { fileURLToPath } from "node:url";
import { parseArgs, promisify } from "node:util";

const exec = promisify(execFile);
const repo = fileURLToPath(new URL("../../../../..", import.meta.url));
const desktop = "ui/apps/desktop-assistant";
const binaries = join(desktop, "src-tauri/binaries");
const agent = "owned-parity-fixture";
const oracle = "4f201bd"; // Main at the time of the spike, also its parent.
const project = "fixture-workspace";
const approvalCard = '[data-testid="acp-permission-request"]';
const signal = new AbortController();

const { positionals, values } = parseArgs({
  allowPositionals: true,
  options: {
    "main-ref": { type: "string", default: oracle },
    "candidate-ref": { type: "string", default: "HEAD" },
    "runtime-binaries": { type: "string", default: join(repo, binaries) },
    "store-dir": { type: "string" },
    online: { type: "boolean" },
    help: { type: "boolean" },
  },
});
const [mode] = positionals;
if (values.help) {
  console.log(
    "Usage: node ui/packages/camberqa/scripts/owned-parity/run.mjs baseline|compare " +
      "[--main-ref REF] [--candidate-ref REF] [--runtime-binaries DIR] [--store-dir DIR] [--online]",
  );
} else {
  assert(
    positionals.length === 1 && ["baseline", "compare"].includes(mode),
    "Use baseline or compare",
  );
  process.once("SIGINT", () => signal.abort());
  process.once("SIGTERM", () => signal.abort());
  await main();
}

async function main() {
  const root = realpathSync(mkdtempSync("/tmp/camber-owned-parity-"));
  console.log(`Evidence directory: ${root}`);
  const env = {
    ...Object.fromEntries(
      Object.entries(process.env).filter(
        ([name]) => !/^(?:CAMBER_|CAMBERQA_|VITE_|TAURI_|GIT_)/.test(name),
      ),
    ),
    PATH: `${join(homedir(), ".local/bin")}:${process.env.PATH}`,
    GOCACHE: "/tmp/camber-gocache",
    TZ: "UTC",
  };
  const fixture = join(root, "owned-agent");
  await run(
    "go",
    ["build", "-tags=fts5", "-trimpath", "-o", fixture, "./pkg/camber-cli/testdata/owned-agent"],
    repo,
    env,
  );
  const fixtureSHA256 = hash(fixture);
  const clone = join(root, "repo");
  await run("git", ["clone", "--quiet", "--shared", "--no-checkout", repo, clone], root, env);

  const baseline = await capture("main-off", values["main-ref"]);
  if (mode === "compare") {
    const candidate = await capture("branch-off", values["candidate-ref"]);
    const imageDiffs = Object.keys(baseline.images).filter(
      (name) => baseline.images[name] !== candidate.images[name],
    );
    const comparison = {
      semanticMatch: JSON.stringify(baseline.trace) === JSON.stringify(candidate.trace),
      screenshotsWithDifferentBytes: imageDiffs,
    };
    writeJSON(join(root, "comparison.json"), comparison);
    console.log(JSON.stringify(comparison, null, 2));
    assert.deepEqual(candidate.trace, baseline.trace, "Flag-off semantic traces differ");
  }

  async function capture(label, ref) {
    const rev = await read("git", ["rev-parse", "--verify", `${ref}^{commit}`], repo, env);
    const worktree = join(root, `${basename(root)}-${label}`);
    const state = join(root, label);
    mkdirSync(state, { mode: 0o700 });
    await run("git", ["worktree", "add", "--quiet", "--detach", worktree, rev], clone, env);
    const qaBin = join(worktree, "ui/packages/camberqa/camberqa.sh");

    const dbPath = join(state, "nav.db");
    const configPath = join(state, "assistant.json");
    const counter = join(state, "calls.jsonl");
    const control = join(state, "control");
    const workspace = join(state, project);
    for (const path of [control, workspace]) mkdirSync(path, { mode: 0o700 });
    writeJSON(configPath, {
      default_agent_server: agent,
      default_agent_server_pinned: true,
      agent_servers: {
        [agent]: {
          type: "custom",
          command: fixture,
          args: ["--counter", counter, "--history-dir", join(state, "history")],
        },
      },
    });
    const appEnv = {
      ...env,
      VITE_CAMBER_SERVER_OWNED: "0",
      // Keep sidecars from using inherited paths or connecting to a user app.
      CAMBER_ACP_NAV_DB_PATH: dbPath,
      CAMBER_ASSISTANT_CONFIG_PATH: configPath,
      CAMBER_CONTROL_DIR: control,
      CAMBER_LOCAL_INFERENCE_MODELS_DIR: join(state, "models"),
      CAMBER_REMOTE_ACCESS_STATE: join(state, "remote.json"),
      CAMBER_SHELL_ENV_CACHE_PATH: join(state, "shell-env.json"),
      CAMBERQA_CALLER_CWD: worktree,
      XDG_CACHE_HOME: join(state, "cache"),
      XDG_CONFIG_HOME: join(state, "config"),
      XDG_DATA_HOME: join(state, "data"),
      // copy-helper.mjs will use the stamped local binaries below. A missing
      // asset fails locally instead of invoking gh for a release download.
      CAMBER_RUNTIME_ARTIFACT_DIR: state,
      CAMBER_RUNTIME_VERSION: rev,
    };

    const store = values["store-dir"] ?? installedPnpmStore();
    await run(
      "pnpm",
      [
        "install",
        "--frozen-lockfile",
        "--ignore-scripts",
        ...(values.online ? [] : ["--offline"]),
        "--filter",
        "@camber/desktop-assistant...",
        "--filter",
        "@camber/mobile-remote...",
        "--filter",
        "@camber/camberqa...",
        ...(store ? ["--store-dir", store] : []),
      ],
      worktree,
      appEnv,
    );
    await run(
      "pnpm",
      [
        "--filter",
        "@camber/vite-config",
        "--filter",
        "@camber/svelte-config",
        "--filter",
        "@camber/tailwind-config",
        "build",
      ],
      worktree,
      appEnv,
    );
    const helper = await prepareBinaries(worktree, appEnv, rev);
    // Debug Tauri launches "go run" for the sidecar. Keep that command's
    // normal stdio and lifecycle, but execute the matching prebuilt helper.
    const tools = join(state, "bin");
    mkdirSync(tools);
    appEnv.OWNED_PARITY_GO = await read("/bin/sh", ["-c", "command -v go"], worktree, appEnv);
    appEnv.OWNED_PARITY_HELPER = helper;
    writeFileSync(
      join(tools, "go"),
      `#!/bin/sh
if [ "$#" -eq 3 ] && [ "$1" = run ] && [ "$2" = -tags=fts5 ] && [ "$3" = ./cmd/camber-helper/... ]; then
  exec "$OWNED_PARITY_HELPER"
fi
exec "$OWNED_PARITY_GO" "$@"
`,
      { mode: 0o700 },
    );
    appEnv.PATH = `${tools}:${appEnv.PATH}`;
    writeJSON(join(state, "build.json"), {
      revision: rev,
      flag: 0,
      fixtureSHA256,
      helperSHA256: hash(helper),
      nav: dbPath,
      config: configPath,
    });

    let qaEnv;
    const trace = {};
    const images = {};
    async function invoke(method, args) {
      // CamberQA's JS command evaluates synchronously inside the webview.
      // Return the native result on a later read once its promise settles.
      await qa(
        "js",
        `(() => {
          delete window.__ownedParityResult;
          window.__TAURI_INTERNALS__.invoke(${JSON.stringify(method)}, ${JSON.stringify(args)})
            .then(value => { window.__ownedParityResult = { value }; },
                  error => { window.__ownedParityResult = { error: String(error?.message ?? error) }; });
          return true;
        })()`,
      );
      let result;
      await waitUntil(async () => {
        result = JSON.parse(await qa("js", "window.__ownedParityResult ?? null"));
        return result !== null;
      }, method);
      assert.equal(result.error, undefined, `${method} failed in the desktop`);
      return result.value;
    }
    const rpc = (method, params) => invoke("helper_jsonrpc", { method, params });
    function qa(...args) {
      assert(qaEnv, "Desktop commands require the newly allocated CamberQA slot");
      return read(qaBin, args, worktree, qaEnv);
    }
    const normalize = (value) =>
      value
        .replaceAll(workspace, "<fixture-workspace>")
        .replaceAll(/@e\d+\b/g, "@ref")
        .replaceAll(/\b[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}\b/gi, "<uuid>");
    async function checkpoint(name) {
      const snapshot = await qa("snapshot", "--compact");
      const screenshot = join(state, `${name}.png`);
      writeFileSync(join(state, `${name}.snapshot.txt`), `${snapshot}\n`);
      trace[name] = {
        tree: normalize(snapshot),
        view: JSON.parse(
          await qa(
            "js",
            `(() => {
              const submit = document.querySelector('[data-testid="prompt-submit-button"]');
              return {
                focus: document.activeElement?.getAttribute('id') || document.activeElement?.getAttribute('aria-label') || null,
                submit: submit && {label: submit.getAttribute('aria-label'), disabled: submit.disabled},
                userMessages: [...document.querySelectorAll('.user-bubble')].map(el => el.innerText),
                assistantText: [...document.querySelectorAll('.markdown')]
                  .filter(el => !el.closest('.user-bubble')).map(el => el.innerText),
                pendingApprovals: document.querySelectorAll(${JSON.stringify(approvalCard)}).length,
              };
            })()`,
          ),
        ),
      };
      await qa("screenshot", "-o", screenshot);
      assert(
        readFileSync(screenshot).subarray(0, 8).equals(Buffer.from("89504e470d0a1a0a", "hex")),
      );
      images[name] = hash(screenshot);
    }

    try {
      // Each path is unique and is a linked worktree in a disposable clone.
      // CamberQA assigns it a nonzero slot without reusing a user's service.
      await run(
        qaBin,
        ["desktop", "up", "--color", "#2563eb", "--worktree-name", basename(root)],
        worktree,
        appEnv,
      );
      await run(qaBin, ["desktop", "status"], worktree, appEnv);
      const slot = JSON.parse(readFileSync(join(worktree, ".worktree-env.json"), "utf8"));
      assert.equal(slot.id, basename(worktree));
      assert(slot.slot > 0, "Refusing to drive desktop slot zero");
      const qaState = `/tmp/camberqa-server-${slot.ports.desktopCamberQA}.json`;
      await waitUntil(async () => {
        const running = JSON.parse(readFileSync(qaState, "utf8"));
        const service = JSON.parse(
          readFileSync(`/tmp/camberqa-managed/desktop-s${slot.slot}.json`, "utf8"),
        );
        assert.equal(realpathSync(service.cwd), worktree);
        const cwd = await read(
          "lsof",
          ["-a", "-p", String(running.pid), "-d", "cwd", "-Fn"],
          worktree,
          appEnv,
        );
        assert(
          cwd.split("\n").includes(`n${worktree}`),
          "CamberQA server is in a different checkout",
        );
        assert.equal(running.port, slot.ports.desktopCamberQA);
        const response = await fetch(`http://127.0.0.1:${running.port}/health`, {
          signal: AbortSignal.timeout(1000),
        });
        return (await response.json()).targetRunning;
      }, "isolated desktop readiness");
      qaEnv = { ...appEnv, CAMBERQA_STATE_FILE: qaState };

      // Verify the DB after startup and before mutating anything through the
      // desktop. lsof verifies the exact file is open by the matching helper.
      assert.equal(realpathSync(dbPath), dbPath);
      assert.equal(realpathSync(configPath), configPath);
      const openFiles = await read("lsof", ["-Fp", dbPath], worktree, appEnv);
      const helperPID = openFiles.match(/^p(\d+)$/m)?.[1];
      assert(helperPID, "Private DB is not open by the desktop helper");
      const command = await read(
        "ps",
        ["-ww", "-p", helperPID, "-o", "command="],
        worktree,
        appEnv,
      );
      assert.equal(command, helper, "The private DB must be open in the matching prebuilt helper");
      const nav = await rpc("camber/acpNav/list", {});
      for (const key of ["projects", "conversations"]) {
        assert(Object.hasOwn(nav, key), `Missing navigation field ${key}`);
        assert.deepEqual(nav[key] ?? [], [], `Private navigation ${key} must start empty`);
      }
      const agents = await rpc("camber/acpNav/listAgentServers", {});
      assert.equal(agents.defaultAgentServer, agent);
      assert.equal(agents.agentServers[agent].command, fixture);
      checkNoOwnedTables(dbPath);

      await invoke("set_desktop_theme_preference", { themePreference: "light" });
      await rpc("camber/acpNav/upsertProject", {
        path: workspace,
        name: project,
        isWorktree: false,
      });
      await qa(
        "wait",
        `[aria-label="Collapse ${project}"],[aria-label="Expand ${project}"]`,
        "30000",
      );
      await qa("click", `[aria-label="New conversation in ${project}"]`);
      // The spike's owned UI has no legacy composer. This check verifies
      // the shell selected by the actual launch, including on pre-flag main.
      await qa("wait", "#prompt-editor", "30000");
      await checkpoint("draft");

      await qa("sendMessage", "fixture approval");
      await qa("wait", approvalCard, "30000");
      await qa("assertMessage", "Fixture first.");
      await checkpoint("approval");
      assert.equal(trace.approval.view.pendingApprovals, 1);
      await qa("click", `${approvalCard} [aria-label="Allow"]`);
      await qa("waitForMessageCount", "1", "30000");
      const response = await qa("getLastResponse");
      assert.match(response, /Fixture final\./);
      await qa("assertMessage", "Fixture final.");
      await checkpoint("settled");
      assert.equal(trace.settled.view.pendingApprovals, 0);
      assert.deepEqual(trace.settled.view.userMessages, ["fixture approval"]);
      trace.response = response;
      trace.webErrors = await qa("webErrors");
      trace.calls = readFileSync(counter, "utf8")
        .trim()
        .split("\n")
        .map((line) => JSON.parse(line));
      assert.equal(trace.calls.filter((call) => call.method === "session/prompt").length, 1);
      checkNoOwnedTables(dbPath);
      writeJSON(join(state, "trace.json"), trace);
      return { trace, images };
    } catch (error) {
      if (qaEnv && !signal.signal.aborted) {
        const diagnostics = await Promise.allSettled([
          qa("snapshot", "--compact"),
          qa("webErrors"),
        ]);
        writeJSON(
          join(state, "failure.json"),
          diagnostics.map((entry) =>
            entry.status === "fulfilled" ? entry.value : String(entry.reason),
          ),
        );
      }
      throw error;
    } finally {
      // down scopes teardown to processes whose cwd is this throwaway checkout.
      await run(qaBin, ["desktop", "down"], worktree, appEnv, { cleanup: true });
    }
  }
}

function installedPnpmStore() {
  const modules = join(repo, "node_modules/.modules.yaml");
  if (!existsSync(modules)) return undefined;
  const versionedPath = readFileSync(modules, "utf8").match(/^storeDir: (.+)$/m)?.[1];
  return versionedPath ? dirname(versionedPath) : undefined;
}

async function prepareBinaries(worktree, env, rev) {
  const triple = await read("rustc", ["--print", "host-tuple"], worktree, env);
  const dir = join(worktree, binaries);
  mkdirSync(dir, { recursive: true });
  if (triple === "aarch64-apple-darwin") {
    const template = resolve(values["runtime-binaries"]);
    for (const asset of [
      `camber-mlx-sidecar-${triple}`,
      `camber-whisper-server-${triple}`,
      "default.metallib",
      "mlx.metallib",
    ]) {
      copyFileSync(join(template, asset), join(dir, asset));
      if (asset.startsWith("camber-")) writeFileSync(join(dir, `${asset}.version`), `${rev}\n`);
    }
  }
  const helper = join(dir, `camber-helper-${triple}`);
  await run(
    "go",
    ["build", "-tags=fts5", "-trimpath", "-o", helper, "./cmd/camber-helper"],
    worktree,
    env,
  );
  chmodSync(helper, 0o500);
  writeFileSync(`${helper}.version`, `${rev}\n`);
  return helper;
}

function checkNoOwnedTables(path) {
  const db = new DatabaseSync(path, { readOnly: true });
  try {
    assert.deepEqual(
      db
        .prepare(
          "SELECT name FROM sqlite_schema WHERE type = 'table' AND (name GLOB 'owned_*' OR name IN ('conversation_events', 'conversation_receipts'))",
        )
        .all(),
      [],
    );
  } finally {
    db.close();
  }
}

async function waitUntil(check, description) {
  const deadline = Date.now() + 90_000;
  let lastError;
  while (Date.now() < deadline) {
    signal.signal.throwIfAborted();
    try {
      if (await check()) return;
    } catch (error) {
      lastError = error;
    }
    await delay(250, undefined, { signal: signal.signal });
  }
  throw new Error(`Timed out waiting for ${description}`, { cause: lastError });
}

async function read(bin, args, cwd, env) {
  const { stdout } = await exec(bin, args, {
    cwd,
    env,
    signal: signal.signal,
    timeout: 120_000,
    maxBuffer: 8 * 1024 * 1024,
  });
  return stdout.trim();
}

function run(bin, args, cwd, env, { cleanup = false } = {}) {
  return new Promise((resolve, reject) => {
    const child = spawn(bin, args, {
      cwd,
      env,
      stdio: "inherit",
      signal: cleanup ? undefined : signal.signal,
    });
    child.once("error", reject);
    child.once("exit", (code, signalName) => {
      if (code === 0) resolve();
      else reject(new Error(`${bin} ${args.join(" ")} failed (${signalName || code})`));
    });
  });
}

function hash(file) {
  return createHash("sha256").update(readFileSync(file)).digest("hex");
}

function writeJSON(file, data) {
  writeFileSync(file, `${JSON.stringify(data, null, 2)}\n`, { mode: 0o600 });
}
