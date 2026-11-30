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
  readdirSync,
  realpathSync,
  renameSync,
  writeFileSync,
} from "node:fs";
import { createServer } from "node:net";
import { homedir } from "node:os";
import { basename, dirname, join, resolve } from "node:path";
import { DatabaseSync } from "node:sqlite";
import { setTimeout as delay } from "node:timers/promises";
import { fileURLToPath, pathToFileURL } from "node:url";
import { parseArgs, promisify } from "node:util";
import { compareRuns, normalizeTree, pngDigest } from "./compare.mjs";
import { createSeed, seedHistory } from "./desktop-seed.mjs";
import { claimSlot, privateWebviewStore, verifyDesktopProcesses } from "./desktop-slot.mjs";

const exec = promisify(execFile);
const repo = fileURLToPath(new URL("../../../../..", import.meta.url));
const desktop = "ui/apps/desktop-assistant";
const binaries = join(desktop, "src-tauri/binaries");
const agent = "owned-parity-fixture";
const oracle = "312003d";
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
    scenario: { type: "string" },
    "working-tree": { type: "boolean" },
    online: { type: "boolean" },
    help: { type: "boolean" },
  },
});
const [mode] = positionals;
if (values.help) {
  console.log(
    "Usage: node ui/packages/camberqa/scripts/owned-parity/run.mjs baseline|compare|mobile [--scenario PATH] " +
      "[--main-ref REF] [--candidate-ref REF] [--runtime-binaries DIR] [--store-dir DIR] [--online] [--working-tree]",
  );
} else {
  assert(
    positionals.length === 1 && ["baseline", "compare", "mobile"].includes(mode),
    "Use baseline, compare, or mobile",
  );
  process.once("SIGINT", () => signal.abort());
  process.once("SIGTERM", () => signal.abort());
  await main();
}

async function main() {
  const root = realpathSync(mkdtempSync("/tmp/camber-owned-parity-"));
  console.log(`Evidence directory: ${root}`);
  const report = {
    schemaVersion: 1,
    mode,
    passed: false,
    scenario: values.scenario ?? (mode === "mobile" ? "mobile.mjs" : "fixtures/shell.mjs"),
    comparisons: {},
    failures: {},
  };
  try {
    await runBuilds(root, report);
    report.passed = true;
  } catch (error) {
    if (
      !Object.keys(report.failures).length &&
      !Object.values(report.comparisons).some((d) => d.length)
    )
      report.failures.runner = error.message;
    throw error;
  } finally {
    writeJSON(join(root, "comparison.json"), report);
    if (mode !== "baseline") {
      const pixelTool = fileURLToPath(new URL("./pixels.go", import.meta.url));
      const { stdout } = await exec("go", ["run", pixelTool, root], {
        env: { ...process.env, GOCACHE: "/tmp/camber-gocache" },
      });
      writeJSON(join(root, "pixels.json"), JSON.parse(stdout) ?? []);
    }
  }
}

async function runBuilds(root, report) {
  const scenarioURL = values.scenario
    ? pathToFileURL(resolve(values.scenario))
    : new URL(report.scenario, import.meta.url);
  const scenario = await import(scenarioURL);
  report.scenarioSHA256 = hash(fileURLToPath(scenarioURL));
  report.inventory = scenario.inventory ?? {};
  assert.equal(typeof scenario.run, "function");
  // Fail before claiming anything on hosts that cannot run a local QA server.
  const probe = createServer();
  try {
    await new Promise((ok, fail) => probe.once("error", fail).listen(0, "127.0.0.1", ok));
    await new Promise((ok) => probe.close(ok));
  } catch (error) {
    report.failures.preflight = error.message;
    throw error;
  }
  const env = {
    ...Object.fromEntries(
      Object.entries(process.env).filter(
        ([name]) => !/^(?:CAMBER_|CAMBERQA_|VITE_|TAURI_|GIT_)/.test(name),
      ),
    ),
    PATH: `${process.env.PATH}:${join(homedir(), ".local/bin")}`,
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
  const mainRev = await read(
    "git",
    ["rev-parse", "--verify", values["main-ref"] + "^{commit}"],
    repo,
    env,
  );
  const candidateRev =
    mode === "baseline"
      ? undefined
      : await read(
          "git",
          ["rev-parse", "--verify", values["candidate-ref"] + "^{commit}"],
          repo,
          env,
        );
  const clone = join(root, "repo");
  await run("git", ["clone", "--quiet", "--shared", "--no-checkout", repo, clone], root, env);

  const patch = join(root, "candidate.patch");
  const extra = [];
  if (values["working-tree"]) {
    assert.equal(values["candidate-ref"], "HEAD");
    const { stdout } = await exec("git", ["diff", "--binary", "HEAD"], {
      cwd: repo,
      encoding: "buffer",
      maxBuffer: 64 * 1024 * 1024,
    });
    writeFileSync(patch, stdout);
    const { stdout: files } = await exec(
      "git",
      ["ls-files", "--others", "--exclude-standard", "-z"],
      { cwd: repo },
    );
    for (const name of files.split("\0").filter(Boolean)) {
      const snapshot = join(root, "overlay", name);
      mkdirSync(dirname(snapshot), { recursive: true });
      copyFileSync(join(repo, name), snapshot);
      extra.push(name);
    }
    report.overlay = {
      patch: hash(patch),
      files: Object.fromEntries(extra.map((name) => [name, hash(join(root, "overlay", name))])),
    };
  }
  const workspace = join(root, project);
  const seed = join(root, "legacy-nav.db");
  const priorHistory = scenario.priorHistory === true;
  const clock =
    env.SOURCE_DATE_EPOCH === undefined ? Date.now() : Number(env.SOURCE_DATE_EPOCH) * 1000;
  assert(
    Number.isSafeInteger(clock) && Number.isFinite(new Date(clock).getTime()),
    "Invalid SOURCE_DATE_EPOCH",
  );
  let preferredSlot;
  let baseline;
  for (const label of mode === "baseline" ? ["main-off"] : ["main-off", "branch-on"]) {
    signal.signal.throwIfAborted();
    const observations = {
      label,
      order: [],
      trace: Object.create(null),
      images: Object.create(null),
    };
    try {
      await capture(label, label === "main-off" ? mainRev : candidateRev, observations);
    } catch (error) {
      report.failures[label] = error.message;
      console.error(label, error);
    }
    writeJSON(join(root, label, "trace.json"), observations);
    if (label === "main-off") baseline = observations;
    else report.comparisons[label] = compareRuns(baseline, observations);
    writeJSON(join(root, "comparison.json"), report);
    if (existsSync(workspace)) renameSync(workspace, join(root, label, project));
  }
  assert(
    !Object.keys(report.failures).length &&
      Object.values(report.comparisons).every((d) => !d.length),
    `Parity run failed. Inspect ${join(root, "comparison.json")}`,
  );

  async function capture(label, rev, observations) {
    const state = join(root, label);
    mkdirSync(state, { mode: 0o700 });
    const worktree = join(state, basename(root));
    await run("git", ["worktree", "add", "--quiet", "--detach", worktree, rev], clone, env);
    if (label !== "main-off" && values["working-tree"]) {
      if (readFileSync(patch).length) await run("git", ["apply", patch], worktree, env);
      for (const name of extra) {
        mkdirSync(dirname(join(worktree, name)), { recursive: true });
        copyFileSync(join(root, "overlay", name), join(worktree, name));
      }
    }
    if (label === "branch-on") {
      const host = join(worktree, desktop, "src/rpc/host.ts");
      const source = readFileSync(host, "utf8");
      const entry =
        "async function helperJsonRpc(method: string, params: object): Promise<unknown> {";
      assert.equal(source.split(entry).length, 2);
      // Instrument only this disposable webview. Keep the set across a reload
      // and record method names only, including primary-envelope requests.
      writeFileSync(
        host,
        source.replace(
          entry,
          entry +
            `
        const seen = new Set<string>(JSON.parse(sessionStorage.getItem("parity.methods") || "[]"));
        seen.add(method);
        sessionStorage.setItem("parity.methods", JSON.stringify([...seen]));
      `,
        ),
      );
    }
    const nativeSrc = join(worktree, desktop, "src-tauri/src");
    const navigation = join(nativeSrc, "navigation.rs");
    const window = readFileSync(navigation, "utf8");
    const buildWindow = "let window = builder.build()?;";
    assert.equal(window.split(buildWindow).length, 2);
    writeFileSync(
      navigation,
      window.replace(
        buildWindow,
        `let window = builder.data_store_identifier([${privateWebviewStore(state).join(",")}]).build()?;`,
      ),
    );
    const snapshotSrc = fileURLToPath(new URL("./desktop_snapshot.rs", import.meta.url));
    copyFileSync(snapshotSrc, join(nativeSrc, "parity_snapshot.rs"));
    const lib = join(nativeSrc, "lib.rs");
    const registration = ".invoke_handler(tauri::generate_handler![";
    const source = readFileSync(lib, "utf8");
    assert.equal(source.split(registration).length, 2);
    writeFileSync(
      lib,
      source.replace(registration, registration + "parity_snapshot::parity_snapshot,") +
        "\nmod parity_snapshot;\n",
    );
    report.snapshotAdapter = hash(snapshotSrc);
    const qaBin = join(worktree, "ui/packages/camberqa/camberqa.sh");

    const legacyPath = join(state, "nav.db");
    const dbPath = label === "branch-on" ? join(legacyPath + ".owned-v2", "nav.db") : legacyPath;
    const configPath = join(state, "assistant.json");
    const counter = join(state, "calls.jsonl");
    const control = join(state, "control");
    const gateDir = join(state, "gates");
    const historyDir = join(state, "history");
    if (label === "main-off")
      createSeed(
        seed,
        join(worktree, "pkg/camber-helper/internal/handler/acpnav/migrations"),
        workspace,
        agent,
        { priorHistory },
      );
    copyFileSync(seed, legacyPath);
    chmodSync(legacyPath, 0o600);
    const seedDigest = hash(legacyPath);
    assert.equal(seedDigest, hash(seed));
    for (const path of [control, workspace, gateDir, historyDir]) mkdirSync(path, { mode: 0o700 });
    if (priorHistory) writeJSON(join(historyDir, "session-99.json"), seedHistory(workspace));
    writeFileSync(counter, "", { mode: 0o600 });
    writeJSON(configPath, {
      default_agent_server: agent,
      default_agent_server_pinned: true,
      agent_servers: {
        [agent]: {
          type: "custom",
          command: fixture,
          args: [
            "--counter",
            counter,
            "--history-dir",
            historyDir,
            "--gate-dir",
            gateDir,
            ...(scenario.agentArgs ?? []),
          ],
        },
      },
    });
    const appEnv = {
      ...env,
      // Keep sidecars from using inherited paths or connecting to a user app.
      CAMBER_ACP_NAV_DB_PATH: legacyPath,
      CAMBER_ASSISTANT_CONFIG_PATH: configPath,
      CAMBER_CONTROL_DIR: control,
      CAMBER_LOCAL_INFERENCE_MODELS_DIR: join(state, "models"),
      CAMBER_REMOTE_ACCESS_STATE: join(state, "remote.json"),
      CAMBER_SHELL_ENV_CACHE_PATH: join(state, "shell-env.json"),
      CAMBERQA_CALLER_CWD: worktree,
      XDG_CACHE_HOME: join(state, "cache"),
      XDG_CONFIG_HOME: join(state, "config"),
      XDG_DATA_HOME: join(state, "data"),
      XDG_STATE_HOME: join(state, "xdg-state"),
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
    const cases = scenario.prepare
      ? await scenario.prepare({
          helper,
          fixture,
          state,
          workspace,
          dbPath: legacyPath,
          historyDir,
          label,
          agent,
        })
      : undefined;
    // Debug Tauri launches "go run" for the sidecar. Keep that command's
    // normal stdio and lifecycle, but execute the matching prebuilt helper.
    const tools = join(state, "bin");
    mkdirSync(tools);
    appEnv.OWNED_PARITY_GO = await read("/bin/sh", ["-c", "command -v go"], worktree, appEnv);
    appEnv.OWNED_PARITY_HELPER = helper;
    appEnv.OWNED_PARITY_AGENT_HOME = join(state, "home");
    mkdirSync(appEnv.OWNED_PARITY_AGENT_HOME, { mode: 0o700 });
    writeFileSync(
      join(tools, "go"),
      `#!/bin/sh
if [ "$#" -eq 3 ] && [ "$1" = run ] && [ "$2" = -tags=fts5 ] && [ "$3" = ./cmd/camber-helper/... ]; then
  exec env HOME="$OWNED_PARITY_AGENT_HOME" ZDOTDIR="$OWNED_PARITY_AGENT_HOME" "$OWNED_PARITY_HELPER"
fi
exec "$OWNED_PARITY_GO" "$@"
`,
      { mode: 0o700 },
    );
    appEnv.PATH = `${tools}:${appEnv.PATH}`;
    writeJSON(join(state, "build.json"), {
      revision: rev,
      seedDigest,
      clock,
      scenario: report.scenario,
      scenarioSHA256: report.scenarioSHA256,
      fixtureSHA256,
      helperSHA256: hash(helper),
      nav: dbPath,
      config: configPath,
    });

    let qaEnv;
    const { trace, images, order } = observations;
    const ids = new Map();
    // Use the matching CLI and only the discovery directory of this throwaway desktop.
    async function cli(args) {
      lease.running();
      const files = readdirSync(control).filter((file) => file.endsWith(".json"));
      assert.equal(files.length, 1, "Expected one private control endpoint");
      const instance = JSON.parse(readFileSync(join(control, files[0])));
      assert.equal(files[0], instance.instanceId + ".json");
      const cwd = await read(
        "lsof",
        ["-a", "-p", String(instance.pid), "-d", "cwd", "-Fn"],
        worktree,
        appEnv,
      );
      assert(
        cwd.split("\n").some((line) => line === `n${worktree}` || line.startsWith(`n${worktree}/`)),
        "Foreign CLI endpoint",
      );
      try {
        const { stdout, stderr } = await exec(
          join(worktree, binaries, "camber"),
          ["--instance", instance.instanceId, "--json", ...args],
          {
            cwd: worktree,
            env: appEnv,
            signal: signal.signal,
            timeout: 30000,
            maxBuffer: 8 * 1024 * 1024,
            encoding: "utf8",
          },
        );
        return { status: 0, stdout, stderr };
      } catch (error) {
        if (!Number.isInteger(error.code)) throw error;
        return { status: error.code, stdout: error.stdout, stderr: error.stderr };
      }
    }
    async function cliSnapshot(conversationId) {
      const result = await cli(["chat", "snapshot", conversationId]);
      assert.equal(result.status, 0, result.stderr);
      return JSON.parse(result.stdout);
    }
    function record(name, value) {
      assert.match(name, /^[a-zA-Z0-9_-]+$/);
      assert(!Object.hasOwn(trace, name), `Duplicate observation ${name}`);
      trace[name] = JSON.parse(JSON.stringify(value));
      order.push(name);
    }
    const lease = claimSlot(worktree, preferredSlot);
    preferredSlot = lease.slot;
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
    async function verifyServer(path) {
      const slot = lease.running();
      const running = JSON.parse(readFileSync(path));
      assert.equal(running.port, slot.ports.desktopCamberQA);
      const cwd = await read(
        "lsof",
        ["-a", "-p", String(running.pid), "-d", "cwd", "-Fn"],
        worktree,
        appEnv,
      );
      assert(cwd.split("\n").includes(`n${worktree}`), "Foreign CamberQA process");
      return running;
    }
    async function qa(...args) {
      assert(qaEnv, "Desktop commands require the newly allocated CamberQA slot");
      const server = await verifyServer(qaEnv.CAMBERQA_STATE_FILE);
      const response = await fetch(`http://127.0.0.1:${server.port}/command`, {
        method: "POST",
        headers: { "Content-Type": "application/json", Authorization: `Bearer ${server.token}` },
        body: JSON.stringify({ command: args[0], args: args.slice(1) }),
        signal: AbortSignal.any([signal.signal, AbortSignal.timeout(120000)]),
      });
      if (!response.ok)
        throw new Error(
          args[0] + " failed: " + (args[0] === "js" ? response.status : await response.text()),
        );
      const result = (await response.text()).trim();
      return args[0] === "webErrors"
        ? result.replace(/(camberqaBridgeToken=)[^&\s]+/g, "$1<redacted>")
        : result;
    }
    async function screenshot(path) {
      const bytes = Buffer.from(await invoke("parity_snapshot", {}), "base64");
      pngDigest(bytes);
      writeFileSync(path, bytes, { mode: 0o600 });
    }
    async function checkpoint(name) {
      assert.match(name, /^[a-zA-Z0-9_-]+$/);
      const navigation = await rpc("camber/acpNav/list", {});
      for (const { id } of navigation.conversations ?? []) {
        const uuid = id.match(/(?:^|^chat-)([0-9a-f-]{36})$/i)?.[1];
        if (uuid && !ids.has(uuid)) ids.set(uuid, `<uuid-${ids.size + 1}>`);
      }
      const snapshot = await qa("snapshot", "--compact");
      const screenshotPath = join(state, `${name}.png`);
      writeFileSync(join(state, `${name}.snapshot.txt`), `${snapshot}\n`);
      record(name, {
        tree: normalizeTree(snapshot, workspace, ids),
        view: JSON.parse(
          await qa(
            "js",
            `(() => {
              const submit = document.querySelector('[data-testid="prompt-submit-button"]');
              return {
                viewport:[innerWidth,innerHeight,devicePixelRatio],
                font:getComputedStyle(document.body).fontFamily,
                focused:document.hasFocus(),
                controls:[...document.querySelectorAll('button,input,textarea,[role="combobox"]')].filter(el=>el.getClientRects().length && !el.closest('[inert]')).map(el=>({
                  label:el.getAttribute('aria-label') ?? el.getAttribute('title') ?? el.innerText,
                  disabled:el.matches(':disabled,[aria-disabled="true"]'),
                  expanded:el.getAttribute('aria-expanded'), pressed:el.getAttribute('aria-pressed')
                })),
                composer:document.querySelector('#prompt-editor')?.innerText ?? null,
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
      });
      await screenshot(screenshotPath);
      images[name] = pngDigest(readFileSync(screenshotPath));
      return trace[name];
    }

    try {
      // Each path is unique and is a linked worktree in a disposable clone.
      // CamberQA reuses the live reservation for this checkout ID.
      lease.verify();
      verifyDesktopProcesses(lease.slot, worktree);
      await run(
        qaBin,
        ["desktop", "up", "--color", "#2563eb", "--worktree-name", basename(root)],
        worktree,
        appEnv,
      );
      const slot = lease.running();
      const manifestPath = join(state, "build.json");
      writeJSON(manifestPath, { ...JSON.parse(readFileSync(manifestPath)), slot: slot.slot });
      await run(qaBin, ["desktop", "status"], worktree, appEnv);

      assert.equal(slot.id, basename(worktree));
      assert(slot.slot > 0, "Refusing to drive desktop slot zero");
      const qaState = `/tmp/camberqa-server-${slot.ports.desktopCamberQA}.json`;
      await waitUntil(async () => {
        const running = await verifyServer(qaState);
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
      assert.deepEqual(
        nav.projects.map((p) => p.path),
        [workspace],
      );
      assert.deepEqual(
        (nav.conversations ?? []).map((c) => c.id).sort(),
        cases ? cases.map((c) => c.id).sort() : priorHistory ? ["previous-chat"] : [],
      );
      const agents = await rpc("camber/acpNav/listAgentServers", {});
      assert.equal(agents.defaultAgentServer, agent);
      assert.equal(agents.agentServers[agent].command, fixture);
      assert.deepEqual(
        agents.agentServers[agent].args,
        JSON.parse(readFileSync(configPath)).agent_servers[agent].args,
      );
      verifyOwnedTables(dbPath, label === "branch-on");
      await invoke("set_desktop_theme_preference", { themePreference: "light" });
      await qa("wait", `[aria-label="Collapse ${project}"]`, "30000");
      await qa(
        "js",
        `(() => {
        const NativeDate = Date;
        const started = performance.now();
        const now = () => ${clock} + Math.floor(performance.now()-started);
        window.Date = new Proxy(NativeDate, {
          construct(target,args,newTarget){return Reflect.construct(target,args.length ? args : [now()],newTarget)},
          apply(){return new NativeDate(now()).toString()},
          get(target,key){return key==='now' ? now : Reflect.get(target,key)}
        });
        return true;
      })()`,
      );
      record(
        "environment",
        JSON.parse(
          await qa(
            "js",
            "({viewport:[innerWidth,innerHeight],scale:devicePixelRatio,font:getComputedStyle(document.body).fontFamily,theme:document.documentElement.className})",
          ),
        ),
      );
      const description = await cli(["actions", "describe", "chat.snapshot"]);
      record("cli-describe", description);
      assert.equal(description.status, 0, description.stderr);
      const invalid = await cli(["actions", "describe", "missing-synthetic-action"]);
      record("cli-describe-error", invalid);
      assert.notEqual(invalid.status, 0);
      const beforeScenario = order.length;
      await scenario.run({
        cases,
        qa,
        rpc,
        invoke,
        cli,
        cliSnapshot,
        checkpoint,
        waitUntil,
        record,
        repo,
        worktree,
        state,
        workspace,
        dbPath,
        configPath,
        counter,
        gateDir,
        historyDir,
        control,
        label,
        agent,
        slot,
        env: qaEnv,
      });
      if (label === "branch-on") {
        const methods = JSON.parse(
          await qa("js", 'sessionStorage.getItem("parity.methods") || "[]"'),
        );
        const resources = JSON.parse(
          await qa(
            "js",
            'performance.getEntriesByType("resource").map(e => new URL(e.name).pathname)',
          ),
        );
        writeJSON(join(state, "webview-transport.json"), { methods, resources });
        assert(
          methods.some((method) => method.startsWith("camber/conversation/")),
          "Missing conversation traffic",
        );
        assert(
          !methods.some((method) =>
            /(?:^|\/)session\/(new|load|resume|prompt|cancel)$/.test(method),
          ),
        );
        assert(!resources.some((path) => /agentclientprotocol.*sdk/i.test(path)));
      }
      assert(order.length > beforeScenario, "Scenario produced no observations");
      for (const checkpoint of Object.keys(report.inventory))
        assert(Object.hasOwn(trace, checkpoint), "Missing declared checkpoint " + checkpoint);
      for (const name of readdirSync(state).filter((f) => f.endsWith(".png")))
        images[name.slice(0, -4)] = pngDigest(readFileSync(join(state, name)));
      assert(Object.keys(images).length > 0, "No screenshot checkpoints");
      if (images.draft && images.draft === images.settled)
        throw new Error("Desktop screenshot did not change between draft and settled states");
      record(
        "calls",
        readFileSync(counter, "utf8")
          .trim()
          .split("\n")
          .filter(Boolean)
          .map((line) => JSON.parse(line)),
      );
      const counts = {};
      for (const { method } of trace.calls) counts[method] = (counts[method] ?? 0) + 1;
      record("fixtureCounts", counts);
      const history = {};
      for (const name of readdirSync(historyDir)
        .filter((f) => /^session-\d+\.json$/.test(f))
        .sort())
        history[name] = JSON.parse(readFileSync(join(historyDir, name))).updates;
      record("transcripts", history);
      record("webErrors", await qa("webErrors"));
      assert.equal(trace.webErrors, "(no web errors captured)");
      verifyOwnedTables(dbPath, label === "branch-on");
    } catch (error) {
      if (qaEnv && !signal.signal.aborted) {
        const diagnostics = await Promise.allSettled([
          qa("snapshot", "--compact"),
          qa("webErrors"),
          screenshot(join(state, "failure.png")),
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
      if (existsSync(lease.lock)) {
        lease.verify();
        if (existsSync(join(worktree, ".worktree-env.json"))) {
          const envFile = JSON.parse(readFileSync(join(worktree, ".worktree-env.json")));
          assert.equal(envFile.id, basename(worktree));
          assert.equal(envFile.slot, lease.slot);
          verifyDesktopProcesses(lease.slot, worktree);
          await run(qaBin, ["desktop", "down"], worktree, appEnv, { cleanup: true });
        }
        if (existsSync(lease.lock)) lease.release();
      }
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

function verifyOwnedTables(path, owned) {
  const db = new DatabaseSync(path, { readOnly: true });
  try {
    const names = db
      .prepare(
        "SELECT name FROM sqlite_schema WHERE type = 'table' AND (name GLOB 'owned_*' OR name IN ('conversation_events', 'conversation_receipts'))",
      )
      .all()
      .map((row) => row.name);
    if (owned)
      assert(names.includes("conversation_events"), "Owned helper did not activate the private DB");
    else assert.deepEqual(names, [], "Flag-off helper activated owned storage");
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
