import assert from "node:assert/strict";
import { execFileSync, spawn } from "node:child_process";
import { once } from "node:events";
import {
  copyFileSync,
  existsSync,
  mkdirSync,
  mkdtempSync,
  readFileSync,
  realpathSync,
  rmSync,
  writeFileSync,
} from "node:fs";
import { join } from "node:path";
import { createInterface } from "node:readline";
import { DatabaseSync } from "node:sqlite";
import test from "node:test";
import { fileURLToPath } from "node:url";
import { compareRuns, normalizeTree, pngDigest } from "./compare.mjs";
import { createSeed, seedHistory } from "./desktop-seed.mjs";
import { claimSlot, privateWebviewStore } from "./desktop-slot.mjs";
import { run } from "./fixtures/desktop.mjs";

const repo = fileURLToPath(new URL("../../../../..", import.meta.url));
const agent = "owned-parity-fixture";
function temporary(t) {
  const path = realpathSync(mkdtempSync("/tmp/camber-parity-unit-"));
  t.after(() => rmSync(path, { recursive: true, force: true }));
  return path;
}

test("WebKit preserves the profile on restart and isolates both builds in a reused slot", () => {
  const id = privateWebviewStore("/run/main-off");
  assert.equal(id.length, 16);
  assert.deepEqual(id, privateWebviewStore("/run/main-off"));
  assert.notDeepEqual(id, privateWebviewStore("/run/branch-on"));
  assert.notDeepEqual(id, privateWebviewStore("/another-run/main-off"));
});

test("slot requires an exclusive nonzero lock and matching service checkout through release", (t) => {
  const root = temporary(t);
  const worktree = join(root, "private-checkout");
  mkdirSync(worktree);
  const lease = claimSlot(worktree, 1, root);
  assert.throws(() => claimSlot(worktree, 1, root), /No empty/);
  const info = { id: "private-checkout", slot: 1, ports: { desktopCamberQA: 9515 } };
  writeFileSync(join(worktree, ".worktree-env.json"), JSON.stringify(info));
  const managed = join(root, "camberqa-managed");
  mkdirSync(managed);
  const file = join(managed, "desktop-s1.json");
  writeFileSync(file, JSON.stringify({ cwd: worktree }));
  assert.deepEqual(lease.running(), info);
  assert.throws(() => lease.release(), /still has managed/);
  writeFileSync(file, JSON.stringify({ cwd: root }));
  assert.throws(() => lease.running(), /Foreign service/);
  assert.throws(() => lease.release(), /Foreign service/);
  rmSync(file);
  writeFileSync(lease.lock, JSON.stringify({ id: "someone-else" }));
  assert.throws(() => lease.release(), /ownership changed/);
  assert(existsSync(lease.lock));
});

test("reports every missing, added, reordered, semantic and visual difference", () => {
  const left = {
    label: "main-off",
    order: ["a", "b"],
    trace: { a: { focus: "editor" }, b: {} },
    images: { a: "old", b: "same" },
  };
  const right = {
    label: "branch-on",
    order: ["c", "a"],
    trace: { a: { focus: null }, c: {} },
    images: { a: "new", c: "other" },
  };
  const diffs = compareRuns(left, right);
  assert.deepEqual(
    diffs.map((d) => [d.field, d.name]),
    [
      ["order", undefined],
      ["trace", "a"],
      ["trace", "b"],
      ["trace", "c"],
      ["images", "a"],
      ["images", "b"],
      ["images", "c"],
    ],
  );
  assert.deepEqual([diffs[1].before, diffs[1].after], ["main-off/a.png", "branch-on/a.png"]);
  assert.deepEqual(compareRuns(left, structuredClone(left)), []);
});

test("requires a complete PNG before comparing image digests", () => {
  const png = Buffer.from(
    "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO+aH1kAAAAASUVORK5CYII=",
    "base64",
  );
  assert.match(pngDigest(png), /^[0-9a-f]{64}$/);
  assert.throws(() => pngDigest(png.subarray(0, -1)), /Truncated PNG/);
  assert.throws(() => pngDigest(Buffer.alloc(0)), /Missing PNG signature/);
});

test("normalizing the tree retains distinct UUID relationships, text, order and disabled state", () => {
  const a = "1f37a410-d4e6-4c5f-8677-ded35f477518",
    b = "1f37a410-d4e6-4c5f-8677-ded35f477519";
  assert.equal(
    normalizeTree(
      `@e23 ${a} ${b} ${a} /private/project disabled`,
      "/private/project",
      new Map([
        [a, "<uuid-1>"],
        [b, "<uuid-2>"],
      ]),
    ),
    "@ref <uuid-1> <uuid-2> <uuid-1> <fixture-workspace> disabled",
  );
});

// Run the actual scenario file twice. The transport below substitutes for
// CamberQA's UI only; history, ACP messages, permission IDs and replies are
// produced by the real fixture subprocess. No Camber socket is used.
test(
  "desktop scenario repeats all four checkpoints from identical independent DBs over fixture stdio",
  { timeout: 30000 },
  async (t) => {
    const root = temporary(t);
    const workspace = join(root, "fixture-workspace");
    mkdirSync(workspace);
    const binary = join(root, "owned-agent");
    execFileSync(
      "go",
      ["build", "-tags=fts5", "-trimpath", "-o", binary, "./pkg/camber-cli/testdata/owned-agent"],
      { cwd: repo, env: { ...process.env, GOCACHE: "/tmp/camber-gocache" } },
    );
    const seed = join(root, "legacy.db");
    createSeed(
      seed,
      join(repo, "pkg/camber-helper/internal/handler/acpnav/migrations"),
      workspace,
      agent,
    );
    const results = [];
    for (const label of ["first", "second"]) {
      const state = join(root, label);
      mkdirSync(state);
      const lease = claimSlot(state, 1, root);
      lease.verify();
      const path = join(state, "nav.db");
      copyFileSync(seed, path);
      assert.deepEqual(readFileSync(path), readFileSync(seed));
      const db = new DatabaseSync(path);
      let previous;
      try {
        previous = db
          .prepare("SELECT session_id FROM conversations WHERE id='previous-chat'")
          .get().session_id;
        db.exec("DELETE FROM conversations");
      } finally {
        db.close();
      }
      writeFileSync(join(state, previous + ".json"), JSON.stringify(seedHistory(workspace)));
      const counter = join(state, "calls.jsonl");
      const child = spawn(binary, ["--counter", counter, "--history-dir", state], {
        stdio: ["pipe", "pipe", "inherit"],
      });
      const closed = once(child, "close");
      const frames = createInterface({ input: child.stdout })[Symbol.asyncIterator]();
      const history = [];
      let pending, sessionId;
      const observations = { label, trace: {}, images: {}, order: [] };
      const write = (frame) => child.stdin.write(JSON.stringify(frame) + "\n");
      async function through(predicate) {
        for (;;) {
          const { value, done } = await frames.next();
          assert(!done, "Fixture exited before barrier");
          const frame = JSON.parse(value);
          assert(!frame.error, JSON.stringify(frame.error));
          if (frame.method === "session/update") history.push(frame.params.update);
          if (predicate(frame)) return frame;
        }
      }
      const text = (kind) =>
        history
          .filter((update) => update.sessionUpdate === kind)
          .map((update) => update.content.text);
      const record = (name, value) => {
        observations.order.push(name);
        observations.trace[name] = value;
      };
      try {
        await run({
          agent,
          counter,
          record,
          workspace,
          async waitUntil(predicate) {
            assert(await predicate());
          },
          async rpc(method) {
            assert.equal(method, "camber/acpNav/list");
            return { conversations: [{ id: "new-id", cwd: workspace, sessionId }] };
          },
          async cliSnapshot(id) {
            assert.equal(id, "new-id");
            return {
              status: pending ? "waiting_for_input" : "completed",
              text: text("agent_message_chunk").join(""),
              terminal: !pending,
              scope: "retained_session",
            };
          },
          async qa(command, arg) {
            if (command === "click" && arg.includes("Prior fixture chat")) {
              write({
                id: 1,
                method: "session/load",
                params: { sessionId: previous, cwd: workspace },
              });
              await through((f) => f.id === 1);
            } else if (command === "click" && arg.includes("New conversation")) {
              history.length = 0;
            } else if (
              command === "js" &&
              arg.includes("Collapse fixture-workspace") &&
              arg.includes(".focus()")
            ) {
              return "true";
            } else if (command === "sendMessage") {
              write({ id: 2, method: "session/new", params: { cwd: workspace } });
              sessionId = (await through((f) => f.id === 2)).result.sessionId;
              write({
                id: 3,
                method: "session/prompt",
                params: { sessionId, prompt: [{ type: "text", text: arg }] },
              });
              pending = await through((f) => f.method === "session/request_permission");
            } else if (command === "click" && arg.includes("Allow")) {
              write({
                id: pending.id,
                result: { outcome: { outcome: "selected", optionId: "allow" } },
              });
              assert.equal((await through((f) => f.id === 3)).result.stopReason, "end_turn");
              pending = undefined;
            } else if (command === "isStreaming") return String(Boolean(pending));
            else if (command === "getLastResponse") return text("agent_message_chunk").join("");
            else if (command === "assertMessage")
              assert(text("agent_message_chunk").join("").includes(arg));
            else if (command === "waitForMessageCount")
              assert.equal(
                new Set(
                  history
                    .filter((u) => u.sessionUpdate === "agent_message_chunk")
                    .map((u) => u.messageId),
                ).size,
                Number(arg),
              );
            else if (command === "wait")
              assert(arg === "#prompt-editor" || (pending && arg.includes("permission")));
            else assert.fail(`Unexpected QA command ${command}`);
          },
          async checkpoint(name) {
            const view = {
              pendingApprovals: Number(Boolean(pending)),
              userMessages: sessionId ? [readLatestUser()] : text("user_message_chunk"),
              assistantText: text("agent_message_chunk"),
            };
            function readLatestUser() {
              const transcript = JSON.parse(readFileSync(join(state, sessionId + ".json")));
              return transcript.updates.find((u) => u.sessionUpdate === "user_message_chunk")
                .content.text;
            }
            record(name, { view });
            return { view };
          },
        });
        record("calls", readFileSync(counter, "utf8"));
        assert.deepEqual(observations.order, [
          "old-history",
          "draft",
          "approval",
          "cli-waiting",
          "settled",
          "response",
          "cli-settled",
          "calls",
        ]);
      } finally {
        child.stdin.end();
        assert.deepEqual(await closed, [0, null]);
      }
      lease.release();
      results.push(observations);
    }
    assert.deepEqual(compareRuns(...results), []);
  },
);
