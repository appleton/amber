import assert from "node:assert/strict";
import { randomUUID } from "node:crypto";
import { readFileSync, readdirSync, unlinkSync, writeFileSync } from "node:fs";
import { join } from "node:path";
import { setTimeout as delay } from "node:timers/promises";
import { fileURLToPath } from "node:url";

const directory = fileURLToPath(new URL(".", import.meta.url));
export const caseIds = readdirSync(directory)
  .filter((file) => file.endsWith(".json"))
  .map((file) => file.slice(0, -5))
  .sort();

export function readCase(id) {
  assert(caseIds.includes(id), "unknown fixture case " + id);
  const path = join(directory, id + ".json");
  const scenario = JSON.parse(readFileSync(path, "utf8"));
  assert.equal(scenario.id, id, "fixture ID must match its filename");
  return { ...scenario, path };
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
}

function subset(want, got) {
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

export async function runCase(testCase, { helper, workspace, state, counter, storeId }) {
  const agentServer = testCase.agentServer ?? "fixture";
  const conversationId = "parity-case";
  const variables = { agentServer, workspace, conversationId };
  const command = () => ({ conversationId, commandId: randomUUID() });
  const driver = (method, params = {}) =>
    helper.call("camber/primary/request", {
      endpoint: "fixture",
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
    const { pending } = await driver("overview");
    return pending?.find(
      ({ approval }) =>
        approval.agentServer === agentServer &&
        (id ? approval.id === id : subset(expect, approval)),
    );
  };
  const raw = async () =>
    (await events()).filter((row) => row.kind === "acp").map((row) => row.data);
  let turnCount = 0;
  for (const step of testCase.input) {
    try {
      switch (step.action) {
        case "open":
          await driver("open", {
            conversationId,
            agentServer,
            intent: "draft",
            cwd: workspace,
            workspace,
            ...expand(step.owned ?? {}),
          });
          break;
        case "prompt": {
          const send = () =>
            driver("sendBlocks", {
              ...command(),
              dispatch: "start",
              text: step.text ?? "",
              content: expand(step.content),
              ...expand(step.owned ?? {}),
            });
          if (step.error) await assert.rejects(send, new RegExp(step.error));
          else await send();
          break;
        }
        case "settle": {
          const row = await until(
            async () => (await events()).filter(({ kind }) => kind === "turnEnded")[turnCount],
            "turn settlement",
          );
          assert.equal(row.data.status, step.status ?? "completed", JSON.stringify(row.data));
          if (!variables.sessionId) {
            const binding = (await events())
              .filter(({ kind }) => kind === "sessionBound")
              .at(-1)?.data;
            variables.sessionId = binding?.sessionId;
            variables.legId = binding?.legId;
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
        case "stored": {
          const messages = (await events()).filter(({ kind }) => kind === "userMessage");
          assert.deepEqual(messages.at(-1)?.data.content, expand(step.content));
          break;
        }
        case "card": {
          const entry = await until(
            () => pending(step),
            (step.id ?? step.expect.elicitation.message) + " approval",
          );
          const { approval: card, requestSeq } = entry;
          if (step.expect) assert(subset(step.expect, card), JSON.stringify(card));
          if (step.answer) {
            const { kind, id, sessionId } = card;
            const answer = { kind, id, sessionId, agentServer, ...step.answer };
            await driver("respond", { ...command(), requestSeq, answer });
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
          const params = expand(step.params ?? {});
          const invoke = () =>
            step.driver ? driver(step.method, params) : helper.call(step.method, params);
          if (step.error) await assert.rejects(invoke, new RegExp(step.error));
          else {
            const result = await invoke();
            if (step.expect) assert(subset(step.expect, result), JSON.stringify(result));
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
          const want = expand(step.frames ?? expected);
          assert(want.length, "observe needs expected frames");
          const read = step.live ? () => helper.notifications : raw;
          await until(async () => {
            let next = 0;
            for (const frame of await read()) {
              if (subset(want[next], frame) && ++next === want.length) return true;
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
}
