import assert from "node:assert/strict";
import { randomUUID } from "node:crypto";
import { readFileSync, unlinkSync, writeFileSync } from "node:fs";
import { join } from "node:path";
import { setTimeout as delay } from "node:timers/promises";
import { fileURLToPath } from "node:url";

export const directory = fileURLToPath(new URL(".", import.meta.url));
const readJSON = (path) => JSON.parse(readFileSync(path, "utf8"));
export const manifest = readJSON(join(directory, "index.json"));
export function readCase(id) {
  const filename = manifest.cases.find((file) => file === id + ".json");
  assert(filename, "unknown parity case " + id);
  return { ...readJSON(join(directory, filename)), path: join(directory, filename) };
}

function jsonLines(path) {
  try {
    return readFileSync(path, "utf8").split("\n").filter(Boolean).map(JSON.parse);
  } catch (error) {
    if (error.code === "ENOENT") return [];
    throw error;
  }
}

export function assertConsumed(testCase, counter) {
  const methods = testCase.expectedACP.map(({ method }) => method);
  assert.deepEqual(
    jsonLines(counter).map(({ method }) => method),
    methods,
    testCase.id,
  );
  const completed = jsonLines(counter + ".scenario").sort((a, b) => a.step - b.step);
  assert.deepEqual(
    completed,
    methods.map((method, index) => ({ step: index + 1, method })),
    testCase.id + " has unconsumed or failed fixture steps",
  );
  return completed;
}

export function subset(want, got) {
  if (Array.isArray(want)) {
    return (
      Array.isArray(got) &&
      want.length === got.length &&
      want.every((value, i) => subset(value, got[i]))
    );
  }
  if (want && typeof want === "object") {
    if (Array.isArray(want.$includes))
      return (
        Array.isArray(got) &&
        want.$includes.every((value) => got.some((item) => subset(value, item)))
      );
    return (
      got &&
      typeof got === "object" &&
      Object.entries(want).every(
        ([key, value]) => Object.hasOwn(got, key) && subset(value, got[key]),
      )
    );
  }
  return Object.is(want, got);
}

async function until(read, description) {
  const deadline = Date.now() + 5000;
  for (;;) {
    const value = await read();
    if (value) return value;
    assert(Date.now() < deadline, "Timed out waiting for " + description);
    await delay(20);
  }
}

// The driver intentionally uses each mode's native RPC entry points. Capture
// is read through the owned subscription API or the legacy host notifications.
export async function runCase(testCase, { helper, owned, workspace, state, counter, storeId }) {
  const agentServer = testCase.agentServer ?? "fixture";
  const conversationId = "parity-case";
  const variables = { agentServer, workspace, conversationId };
  const command = () => ({ conversationId, commandId: randomUUID() });
  const acp = (method, params = {}) =>
    helper.call("camber/acp/" + method, { agentServer, ...params });
  const driver = (method, params = {}) =>
    helper.call("camber/primary/request", {
      endpoint: "parity",
      method: "camber/conversation/" + method,
      params,
    });
  const expand = (value) => {
    if (Array.isArray(value)) return value.map(expand);
    if (value && typeof value === "object")
      return Object.fromEntries(Object.entries(value).map(([key, item]) => [key, expand(item)]));
    if (value === "$uuid") return randomUUID();
    if (typeof value === "string" && value.startsWith("$")) {
      const key = value.slice(1);
      if (Object.hasOwn(variables, key)) return variables[key];
      assert(!["sessionId", "legId"].includes(key), "unbound variable " + value);
    }
    return value;
  };
  async function events() {
    const subscriptionId = randomUUID();
    const params = { conversationId, storeId, subscriptionId, afterSeq: 0 };
    const page = await driver("subscribeV2", params);
    await driver("unsubscribe", { subscriptionId });
    assert.equal(page.events.at(-1)?.seq ?? 0, page.headSeq, "case exceeded one event page");
    return page.events;
  }
  const pending = async ({ id, expect }) => {
    const result = owned ? await driver("overview") : await acp("approvals/list");
    return result.pending?.find((entry) => {
      const card = owned ? entry.approval : entry;
      return card.agentServer === agentServer && (id ? card.id === id : subset(expect, card));
    });
  };
  const raw = async () => {
    const legacy = helper.notifications.flatMap(({ method, params }) => {
      if (method === "camber/jsonrpc/notify" && params.agentServer === agentServer) {
        const message = params.message;
        if (message.method === "camber/acp/compaction_update")
          return [{ ...message, method: "_poolside/compaction_update" }];
        return [message];
      }
      if (method === "camber/acp/compaction_update")
        return [{ method: "_poolside/compaction_update", params }];
      return [];
    });
    if (!owned) return legacy;
    return (await events()).filter((row) => row.kind === "acp").map((row) => row.data);
  };
  let prompt;
  let turnCount = 0;
  const results = [];
  const globalNotifications = helper.notifications;
  for (const step of testCase.input) {
    if (step.only && step.only !== (owned ? "owned" : "off")) continue;
    try {
      switch (step.action) {
        case "open":
          if (owned) {
            await driver("open", {
              conversationId,
              agentServer,
              intent: "draft",
              cwd: workspace,
              workspace,
              ...expand(step.owned ?? {}),
            });
          } else {
            await acp("initialize", { protocolVersion: 1, clientCapabilities: {} });
            const session = await acp("session/new", {
              cwd: workspace,
              mcpServers: [],
              ...expand(step.off ?? {}),
            });
            variables.sessionId = session.sessionId;
            await helper.call("camber/acpNav/upsertConversation", {
              conversation: {
                id: conversationId,
                agentServer,
                sessionId: session.sessionId,
                cwd: workspace,
                workspacePath: workspace,
                title: "Parity case",
                workingDirectories: [],
              },
            });
          }
          break;
        case "prompt": {
          assert(!prompt, "previous prompt was not settled");
          const content = expand(step.content);
          if (owned) {
            const send = () =>
              driver("sendBlocks", {
                ...command(),
                dispatch: "start",
                text: step.text ?? "",
                content,
                ...expand(step.owned ?? {}),
              });
            if (step.error) await assert.rejects(send, new RegExp(step.error));
            else await send();
          } else {
            prompt = acp("session/prompt", {
              sessionId: variables.sessionId,
              prompt: expand(step.off?.content ?? content),
            }).then(
              (result) => ({ result }),
              (error) => ({ error }),
            );
          }
          break;
        }
        case "settle": {
          if (owned) {
            const row = await until(
              async () => (await events()).filter(({ kind }) => kind === "turnEnded")[turnCount],
              "turn settlement",
            );
            assert.equal(
              row.data.status,
              step.ownedStatus ?? step.status ?? "completed",
              JSON.stringify(row.data),
            );
            if (!variables.sessionId) {
              const binding = (await events())
                .filter(({ kind }) => kind === "sessionBound")
                .at(-1)?.data;
              variables.sessionId = binding?.sessionId;
              variables.legId = binding?.legId;
            }
          } else {
            assert(prompt, "no prompt to settle");
            const { result, error } = await prompt;
            if (step.status === "failed" || step.status === "interrupted") {
              assert(error, JSON.stringify(result));
            } else {
              if (error) throw error;
              assert.equal(result.stopReason, "end_turn");
            }
            prompt = undefined;
          }
          turnCount++;
          break;
        }
        case "absentFromHistory":
          assert(
            !JSON.stringify(await events()).includes(step.text),
            "ephemeral data was persisted",
          );
          break;
        case "stored":
        case "visible": {
          const messages = (await events()).filter(({ kind }) => kind === "userMessage");
          assert.deepEqual(messages.at(-1)?.data.content, expand(step.content));
          break;
        }
        case "card": {
          const entry = await until(
            () => pending(step),
            (step.id ?? step.expect.elicitation.message) + " approval",
          );
          const card = owned ? entry.approval : entry;
          if (step.expect) assert(subset(step.expect, card), JSON.stringify(card));
          if (step.answer) {
            const { kind, id, sessionId } = card;
            const answer = { kind, id, sessionId, agentServer, ...step.answer };
            if (owned)
              await driver("respond", { ...command(), requestSeq: entry.requestSeq, answer });
            else assert.equal((await acp("approvals/respond", answer)).outcome, "accepted");
          }
          break;
        }
        case "gate": {
          const path = join(state, step.name + ".hold");
          if (step.release) {
            await until(async () => {
              try {
                readFileSync(join(state, step.name + ".reached"));
                return true;
              } catch (error) {
                if (error.code === "ENOENT") return false;
                throw error;
              }
            }, step.name + " gate");
            unlinkSync(path);
          } else writeFileSync(path, "", { mode: 0o600 });
          break;
        }
        case "call": {
          const spec = step[owned ? "owned" : "off"] ?? step;
          const params = expand(spec.params ?? {});
          const invoke = () =>
            spec.driver ? driver(spec.method, params) : helper.call(spec.method, params);
          if (spec.error) await assert.rejects(invoke, new RegExp(spec.error));
          else {
            const result = await invoke();
            if (spec.expect) assert(subset(spec.expect, result), JSON.stringify(result));
            if (spec.record) results.push({ method: spec.method, result });
          }
          break;
        }
        case "observe": {
          const expected = step.emitted?.flatMap((n) =>
            testCase.expectedACP[n - 1].actions.flatMap(({ update, frame, answer }) => {
              if (update)
                return [{ method: "session/update", params: { sessionId: "$sessionId", update } }];
              return frame && !answer ? [frame] : [];
            }),
          );
          const want = expand(step[owned ? "owned" : "off"] ?? step.frames ?? expected);
          assert(want.length, "observe needs expected frames");
          const read = step.live ? () => globalNotifications : raw;
          const found = await until(async () => {
            const frames = await read();
            const selected = [];
            let next = 0;
            for (const frame of frames) {
              if (subset(want[next], frame)) {
                selected.push(frame);
                if (++next === want.length) return selected;
              }
            }
            return false;
          }, JSON.stringify(want)).catch(async (error) => {
            const received = (await read()).map(({ method, params }) => ({
              method,
              update: params?.update?.sessionUpdate,
              phase: params?.phase,
            }));
            throw Error(error.message + " | observed: " + JSON.stringify(received));
          });
          assert.equal(found.length, want.length);
          results.push(...want);
          break;
        }
        default:
          assert.fail("unsupported case action " + step.action);
      }
    } catch (error) {
      const failures = jsonLines(counter + ".scenario").filter((row) => row.error);
      throw Error(
        testCase.id +
          " " +
          step.action +
          ": " +
          error.message +
          (failures.length ? " | " + JSON.stringify(failures) : ""),
        { cause: error },
      );
    }
  }
  assert(!prompt, "case left a pending prompt");
  return results;
}
