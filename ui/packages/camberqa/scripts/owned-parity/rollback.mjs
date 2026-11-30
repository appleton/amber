import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";
import { createHash, randomUUID } from "node:crypto";
import { mkdirSync, mkdtempSync, readFileSync, writeFileSync } from "node:fs";
import { join } from "node:path";
import { DatabaseSync } from "node:sqlite";
import { setTimeout as delay } from "node:timers/promises";
import { fileURLToPath } from "node:url";
import { createSeed, seedHistory } from "./desktop-seed.mjs";
import { launch } from "./rollback-stdio.mjs";

const repo = fileURLToPath(new URL("../../../../..", import.meta.url));
const root = mkdtempSync("/tmp/camber-rollback-");
console.log("Rollback evidence", root);
const file = (name) => join(root, name);
const save = (name, data) => writeFileSync(file(name), JSON.stringify(data, null, 2));
const workspace = file("workspace");
mkdirSync(workspace);
const agent = "fixture-source",
  target = "fixture-target",
  active = "new-chat",
  archived = "previous-chat";
const helper = file("camber-helper"),
  fixture = file("agent"),
  oracle = file("main-helper");
const buildEnv = { ...process.env, GOCACHE: "/tmp/camber-gocache" };
function build(cwd, pkg, dest) {
  execFileSync("go", ["build", "-tags=fts5", "-o", dest, pkg], {
    cwd,
    env: buildEnv,
    stdio: "inherit",
  });
}
const oracleRef = "312003d4eec3264876f8c9950cfc99e3639a8b35";
mkdirSync(file("main"));
execFileSync("git", ["archive", "-o", file("main.tar"), oracleRef], { cwd: repo });
execFileSync("tar", ["-xf", file("main.tar"), "-C", file("main")]);
build(file("main"), "./cmd/camber-helper", oracle);
build(repo, "./cmd/camber-helper", helper);
build(repo, "./pkg/camber-cli/testdata/owned-agent", fixture);
save("build.json", {
  oracleRef,
  binaries: Object.fromEntries(
    [helper, oracle, fixture].map((path) => [
      path,
      createHash("sha256").update(readFileSync(path)).digest("hex"),
    ]),
  ),
});
const config = {};
for (const name of [agent, target]) {
  const history = file(name);
  mkdirSync(history);
  config[name] = {
    type: "custom",
    command: fixture,
    args: ["--counter", file("calls.jsonl"), "--history-dir", history, "--gate-dir", root],
  };
}
save("assistant.json", { agent_servers: config });
writeFileSync(file("config.enabled"), "");
createSeed(
  file("nav.db"),
  join(repo, "pkg/camber-helper/internal/handler/acpnav/migrations"),
  workspace,
  agent,
);
save(agent + "/session-99.session.json", seedHistory(workspace));
const env = {
  PATH: process.env.PATH,
  HOME: root,
  TMPDIR: root,
  XDG_CONFIG_HOME: root,
  XDG_CACHE_HOME: root,
  XDG_STATE_HOME: root,
  CAMBER_ACP_NAV_DB_PATH: file("nav.db"),
  CAMBER_ASSISTANT_CONFIG_PATH: file("assistant.json"),
  CAMBER_CONTROL_DIR: file("control"),
  CAMBER_INSTANCE_ID: randomUUID(),
  CAMBER_REMOTE_ACCESS_STATE: file("remote.json"),
  CAMBER_SHELL_ENV_CACHE_PATH: file("shell.json"),
  CAMBER_LOCAL_INFERENCE_MODELS_DIR: file("models"),
};
const db = new DatabaseSync(file("nav.db"));
db.exec("PRAGMA busy_timeout=5000");
const trace = [];
let storeId;
async function stage(label, binary, owned, body, seal = false) {
  const child = launch(
    binary,
    { ...env, VITE_CAMBER_SERVER_OWNED: owned ? "1" : "0" },
    file(label + ".log"),
  );
  try {
    const result = await child.call("initialize", {
      capabilities: {},
      initializationOptions: {
        assistantHost: "desktop",
        serverOwnedConversations: owned,
        ...(owned ? { conversationProtocolVersion: 2 } : {}),
      },
    });
    const capability = result.capabilities.experimental?.conversation;
    if (owned) {
      assert.equal(capability.protocolVersion, 2);
      storeId ??= capability.storeId;
      assert.equal(storeId, capability.storeId);
      await child.call("camber/primary/attach", { endpoint: "rollback" });
    } else assert.equal(capability, undefined);
    const call = (method, params) =>
      child.call("camber/primary/request", {
        endpoint: "rollback",
        method: "camber/conversation/" + method,
        params,
      });
    await body(child, call);
    await child.call("shutdown", seal ? { sealOwnedConversations: true } : null);
    trace.push(label);
  } finally {
    await child.close();
    save("trace.json", trace);
  }
}
function binding({ legId, agentServer, sessionId }) {
  return { legId, agentServer, sessionId };
}
const cmd = (conversationId) => ({ conversationId, commandId: randomUUID() });
const textBlock = (text) => ({ type: "text", text });
async function wait(check, description) {
  const until = Date.now() + 10000;
  while (!check()) {
    assert(Date.now() < until, description);
    await delay(20);
  }
}
const events = (id) =>
  db
    .prepare(
      "SELECT seq,kind,CAST(data_json AS TEXT) AS data FROM conversation_events WHERE conversation_id=? ORDER BY seq",
    )
    .all(id);
async function send(call, id, extra = {}) {
  await call("sendBlocks", {
    ...cmd(id),
    dispatch: "start",
    text: "fixture hello",
    content: [textBlock("fixture hello")],
    ...extra,
  });
  await wait(
    () =>
      events(id).some(
        (row) => row.kind === "turnEnded" && JSON.parse(row.data).status === "completed",
      ),
    "fixture turn failed to complete",
  );
}
const expected = new Map();
let frozen;
let priorPrefix;
function selected(row) {
  return {
    id: row.id,
    sessionId: row.sessionId,
    agentServer: row.agentServer,
    title: row.title,
    nickname: row.nickname,
    archived: row.archived,
    config: row.metadata?.sessionConfig,
  };
}
async function nav(child) {
  return (await child.call("camber/acpNav/list", {})).conversations;
}
try {
  // Read the source with the previous binary before the migration, then use
  // its delivered transcript as the handoff content oracle.
  await stage("main-before", oracle, false, async (child) => {
    const source = (await nav(child)).find((row) => row.id === archived);
    assert.equal(source.sessionId, "session-99");
    await child.call("camber/acp/initialize", {
      agentServer: agent,
      protocolVersion: 1,
      clientCapabilities: {},
    });
    await child.call("camber/acp/session/load", {
      agentServer: agent,
      sessionId: source.sessionId,
      cwd: workspace,
      mcpServers: [],
    });
    const prefix = () =>
      child.updates
        .filter(
          (u) =>
            u.agentServer === agent &&
            u.sessionId === source.sessionId &&
            u.update.content?.type === "text",
        )
        .map((u) => u.update.content.text);
    await wait(() => prefix().length >= 2, "missing pre-upgrade source history");
    priorPrefix = prefix();
    assert.deepEqual(priorPrefix, ["Prior fixture question", "Prior fixture answer."]);
  });
  await stage(
    "forward",
    helper,
    true,
    async (child, call) => {
      // A follower on this private DB cannot sign off for the elected writer.
      await assert.rejects(
        stage("follower-seal", helper, true, async () => {}, true),
        /rollback must be sealed on the elected writer/,
      );
      const source = await call("open", { conversationId: archived, intent: "view" });
      const updates = events(archived)
        .filter((e) => e.kind === "acp")
        .map((e) => JSON.parse(e.data).params.update);
      assert.deepEqual(
        updates.map((u) => u.content.text),
        priorPrefix,
      );
      const snapshot = {
        schemaVersion: 1,
        events: updates.map((u) => ({
          eventKind: u.sessionUpdate === "user_message_chunk" ? "user_message" : "agent_message",
          messageId: u.messageId ?? null,
          content: [u.content],
        })),
        turns: [{ startIndex: 0, endIndex: 1 }],
        plan: null,
        context: textBlock("<camber-handoff>Prior fixture question and answer</camber-handoff>"),
      };
      await call("stageHandoff", {
        ...cmd(archived),
        expectedLeg: source.binding.legId,
        targetAgentServer: target,
        sourceHeadSeq: events(archived).at(-1).seq,
        snapshot,
      });
      await send(call, archived);
      await call("open", {
        conversationId: active,
        intent: "draft",
        agentServer: agent,
        cwd: workspace,
      });
      await send(call, active, { draftConfig: { selections: { model: "large" } } });
      for (const id of [active, archived]) {
        const view = await call("open", { conversationId: id, intent: "view" });
        await call("rename", {
          ...cmd(id),
          expectedBinding: binding(view.binding),
          title: "Rollback " + id,
        });
        if (id === archived)
          await call("manage", {
            ...cmd(id),
            expectedBinding: binding(view.binding),
            action: "archive",
          });
      }
      for (const row of await nav(child)) expected.set(row.id, selected(row));
      assert.equal(expected.get(active).archived, false);
      assert.equal(expected.get(archived).archived, true);
      for (const id of [active, archived])
        assert.equal(expected.get(id).nickname || expected.get(id).title, "Rollback " + id);
      assert.equal(expected.get(active).config.selections.model, "large");
      frozen = await child.call("camber/acpNav/getConversationHistory", {
        conversationId: archived,
      });
      assert.equal(frozen.legs.length, 1);
      assert.deepEqual(frozen.legs[0].events, snapshot.events);
    },
    true,
  );
  const original = new Map();
  for (const [id] of expected) {
    const rows = events(id);
    save(id + "-events.json", rows);
    original.set(id, rows);
    const seal = db
      .prepare("SELECT value FROM metadata WHERE key=?")
      .get("control/ownedSeal/" + id);
    assert.equal(JSON.parse(seal.value).Head, rows.at(-1).seq);
  }
  db.prepare("VACUUM INTO ?").run(file("sealed.db"));
  for (const [label, bin] of [
    ["main-off", oracle],
    ["explicit-off", helper],
  ]) {
    await stage(label, bin, false, async (child) => {
      const listed = await nav(child);
      for (const [id, want] of expected) {
        const row = listed.find((r) => r.id === id);
        assert.deepEqual(selected(row), want);
        assert.deepEqual(events(id), original.get(id));
        const legs = await child.call("camber/acpNav/getConversationHistory", {
          conversationId: id,
        });
        assert.deepEqual(legs.legs, id === archived ? frozen.legs : []);
        await child.call("camber/acp/initialize", {
          agentServer: row.agentServer,
          protocolVersion: 1,
          clientCapabilities: {},
        });
        await child.call("camber/acp/session/load", {
          agentServer: row.agentServer,
          sessionId: row.sessionId,
          cwd: workspace,
          mcpServers: [],
        });
        const transcript = () =>
          child.updates
            .filter(
              (u) =>
                u.agentServer === row.agentServer &&
                u.sessionId === row.sessionId &&
                u.update.content?.type === "text",
            )
            .map((u) => [u.update.sessionUpdate, u.update.content.text]);
        await wait(() => transcript().length >= 3, "missing legacy transcript " + id);
        assert.deepEqual(transcript(), [
          ["user_message_chunk", "fixture hello"],
          ["agent_message_chunk", "Fixture first."],
          ["agent_message_chunk", " Fixture final."],
        ]);
        trace.push({ label, row: want, transcript: transcript() });
      }
      if (label === "explicit-off") {
        const row = expected.get(active);
        await child.call("camber/acp/session/prompt", {
          agentServer: row.agentServer,
          sessionId: row.sessionId,
          prompt: [textBlock("fixture hello")],
        });
      }
    });
  }
  const failures = [];
  await stage("re-enabled", helper, true, async (child, call) => {
    for (const [id, want] of expected) {
      let view;
      try {
        view = await call("open", {
          conversationId: id,
          intent: want.archived ? "inspect" : "view",
        });
      } catch (error) {
        failures.push(id + ": " + error.message);
        // A failed validation may never publish partial replay or disturb a
        // previous cursor. Record a second failure if recovery was destructive.
        assert.deepEqual(events(id), original.get(id), "rejected reopen changed " + id);
        const pending = db
          .prepare("SELECT count(*) AS n FROM owned_imports WHERE conversation_id=?")
          .get(id);
        assert.equal(pending.n, 0);
      }
      const prefix = original.get(id);
      const cursor = prefix.at(-1).seq;
      const subscriptionId = randomUUID();
      const resumed = await call("subscribeV2", {
        storeId,
        subscriptionId,
        conversationId: id,
        afterSeq: cursor,
      });
      await call("unsubscribe", { subscriptionId });
      const rows = events(id);
      assert.equal(resumed.headSeq, rows.at(-1).seq);
      assert.deepEqual(
        resumed.events.map((e) => e.seq),
        rows.slice(prefix.length, prefix.length + resumed.events.length).map((e) => e.seq),
      );
      if (!view) {
        assert.equal(resumed.headSeq, cursor);
        continue;
      }
      assert.deepEqual(selected((await nav(child)).find((row) => row.id === id)), want);
      assert.equal(view.binding.sessionId, want.sessionId);
      assert.deepEqual(rows.slice(0, prefix.length), prefix);
      const rebased = rows.slice(prefix.length).filter((e) => e.kind === "historyRebased");
      assert.equal(rebased.length, 1);
      const { stagedReplayRange, legacyLegs } = JSON.parse(rebased[0].data);
      const replay = rows
        .filter(
          (e) =>
            e.seq >= stagedReplayRange.firstSeq &&
            e.seq <= stagedReplayRange.lastSeq &&
            e.kind === "acp",
        )
        .map((e) => JSON.parse(e.data).params.update);
      const transcript = replay.map((u) => [u.sessionUpdate, u.content.text]);
      const turn = [
        ["user_message_chunk", "fixture hello"],
        ["agent_message_chunk", "Fixture first."],
        ["agent_message_chunk", " Fixture final."],
      ];
      assert.deepEqual(transcript, id === active ? [...turn, ...turn] : turn);
      assert.equal(replay[0].messageId, "fixture-user-0");
      assert.equal(replay[0]._meta.fixture.original, true);
      trace.push({ label: "re-enabled", id, cursor, head: resumed.headSeq, transcript });
      assert.equal(legacyLegs.length, id === archived ? 1 : 0);
    }
  });
  assert.equal(db.prepare("PRAGMA integrity_check").get().integrity_check, "ok");
  assert.deepEqual(db.prepare("PRAGMA foreign_key_check").all(), []);
  assert.equal(
    readFileSync(file("calls.jsonl"), "utf8")
      .trim()
      .split("\n")
      .map((s) => JSON.parse(s))
      .filter((c) => c.method === "session/prompt").length,
    3,
  );
  save("reopen-errors.json", failures);
  assert.deepEqual(failures, []);
} finally {
  db.close();
}
