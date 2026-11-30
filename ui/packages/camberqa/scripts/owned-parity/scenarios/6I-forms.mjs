import assert from "node:assert/strict";
import { existsSync, readFileSync, unlinkSync, writeFileSync } from "node:fs";
import { createServer } from "node:net";
import { join } from "node:path";
import { chromium } from "playwright";
import {
  installAppKit,
  installNotificationObserver,
  nativeResult,
  requestNative,
} from "./6I-appkit.mjs";
import { prompt, scriptedChat, selectScriptedChat } from "./6I-script.mjs";

export const priorHistory = true;
const text = "Fixture form and repeated permission";
const card = '[data-testid="acp-permission-request"]';
const tool = {
  toolCallId: "fixture-repeat",
  title: "Repeated fixture tool",
  kind: "execute",
  status: "pending",
};
const input = '[name="first"]';
export const inventory = {
  "form-draft": ["22"],
  "form-away": ["22", "37", "38"],
  "form-restored": ["22"],
  "permission-allow": ["21", "51"],
  "permission-deny": ["21", "51"],
  "phone-settled": ["21", "51"],
};

export function prepare(ctx) {
  installAppKit(ctx.state);
  installNotificationObserver(ctx.state);
  const form = {
    frame: {
      method: "elicitation/create",
      params: {
        sessionId: "$sessionId",
        mode: "form",
        message: "Complete fixture fields",
        requestedSchema: {
          type: "object",
          properties: { first: { type: "string" }, second: { type: "string" } },
          required: ["first", "second"],
        },
      },
    },
    answer: { action: "accept", content: { first: "partial", second: "finished" } },
  };
  const actions = [form];
  for (const optionId of ["allow", "deny"]) {
    if (optionId === "deny") actions.push({ gate: "repeat-permission" });
    actions.push(
      { update: { sessionUpdate: "tool_call", ...tool } },
      {
        frame: {
          method: "session/request_permission",
          params: {
            sessionId: "$sessionId",
            toolCall: tool,
            options: [
              { kind: "allow_once", optionId: "allow", name: "Allow" },
              { kind: "reject_once", optionId: "deny", name: "Deny" },
            ],
          },
        },
        answer: { outcome: { outcome: "selected", optionId } },
      },
      {
        update: {
          sessionUpdate: "tool_call_update",
          toolCallId: tool.toolCallId,
          status: "completed",
        },
      },
      {
        update: {
          sessionUpdate: "agent_message_chunk",
          messageId: "reply-" + optionId,
          content: { type: "text", text: "Fixture received " + optionId + "." },
        },
      },
    );
  }
  return scriptedChat(ctx, "forms", [prompt(text, actions)]);
}

export async function run(ctx) {
  const { qa, rpc, checkpoint, record, state, slot, waitUntil } = ctx;
  const temp = createServer();
  await new Promise((ok, fail) => temp.once("error", fail).listen(0, "127.0.0.1", ok));
  const port = temp.address().port;
  await new Promise((ok) => temp.close(ok));
  const origin = "http://127.0.0.1:" + port;
  const browser = await chromium.launch();
  let enabled = false;
  const hold = join(ctx.gateDir, "repeat-permission.hold");
  writeFileSync(hold, "", { flag: "wx" });
  try {
    const status = await rpc("camber/remoteAccess/enable", {
      bind: "loopback",
      port,
      devServerUrl: "http://localhost:" + slot.ports.mobileVite,
    });
    enabled = true;
    assert.equal(status.port, port);
    const page = await browser.newPage({
      viewport: { width: 390, height: 844 },
      isMobile: true,
      hasTouch: true,
      reducedMotion: "reduce",
    });
    const errors = [];
    page.on("pageerror", (e) => errors.push(e.message));
    const { code } = await rpc("camber/remoteAccess/createPairingCode", {});
    const pairing = page.waitForResponse(
      (r) => r.url() === origin + "/api/pair" && r.request().method() === "POST",
    );
    await page.goto(origin);
    await page.evaluate((code) => {
      location.hash = new URLSearchParams({ pair: code }).toString();
    }, code);
    const reply = await pairing;
    assert.equal(reply.status(), 200);
    const { pairingId, confirmationCode } = await reply.json();
    await page.locator(".confirmation-code").waitFor();
    assert.equal(await page.locator(".confirmation-code").textContent(), confirmationCode);
    await rpc("camber/remoteAccess/confirmPairing", { pairingId, code: confirmationCode });
    await page.getByLabel("Projects and conversations").waitFor();
    await selectScriptedChat(qa);
    await qa("assertMessage", "Prior fixture answer.");
    await checkpoint("form-ready");
    requestNative(ctx, "focus", "window-focus");
    const focused = (await nativeResult(ctx, "window-focus")).focused;
    record("notification-permission", {
      web: await qa("js", "Notification.permission"),
      native: await ctx.invoke("plugin:notification|is_permission_granted", {}),
    });
    let unfocused;
    const notificationCalls = () =>
      readFileSync(join(state, "notification-calls.txt"), "utf8").split("\n").filter(Boolean);
    const baseline = notificationCalls().length;
    const notifications = () => notificationCalls().slice(baseline);
    await qa("sendMessage", text);
    await qa("wait", input, "30000");
    await qa("fill", input, "partial");
    await checkpoint("form-draft");
    await qa("click", '[aria-label="New tab"]');
    await qa("wait", '.desktop-conversation-search-item[data-value^="Files"]');
    await qa("click", '.desktop-conversation-search-item[data-value^="Files"]');
    await waitUntil(
      async () =>
        (await qa("js", `!document.querySelector('[name="first"]')?.checkVisibility()`)) === "true",
      "form is off screen",
    );
    // Escape belongs to the open search panel. With no overlay it is the
    // desktop interrupt shortcut and legitimately cancels the fixture turn.
    await qa("click", '[aria-label="New tab"]');
    await qa("wait", '[role="dialog"][aria-label="Search conversations"]');
    await qa(
      "js",
      `document.activeElement.dispatchEvent(new KeyboardEvent("keydown",{key:"Escape",code:"Escape",bubbles:true,cancelable:true})); true`,
    );
    await waitUntil(
      async () =>
        (await qa(
          "js",
          `!document.querySelector('[role="dialog"][aria-label="Search conversations"]')`,
        )) === "true",
      "Escape dismissed search",
    );
    const away = await checkpoint("form-away");
    record("notifications-form", notifications());
    record("attention-away", {
      unread: (away.tree.match(/"Unread conversation"/g) ?? []).length,
      waiting: (away.tree.match(/"Waiting for your input"/g) ?? []).length,
    });
    await qa("click", '[role="tab"][title="Chatting with fixture-forms"]');
    await qa("wait", input, "30000");
    assert.equal(await qa("js", `document.querySelector('[name="first"]').value`), "partial");
    await checkpoint("form-restored");
    await qa("fill", '[name="second"]', "finished");
    await qa("click", 'form button[type="submit"]');
    await qa("wait", card, "30000");
    await page.goto(origin + "/#/c/" + ctx.cases[0].id);
    for (const [id, label] of [
      ["allow", "Allow"],
      ["deny", "Deny"],
    ]) {
      const button = page.locator(card + ' [aria-label="' + label + '"]');
      await button.waitFor();
      const snap = await ctx.cliSnapshot(ctx.cases[0].id);
      assert.equal(snap.pendingInteractions.length, 1);
      requestNative(ctx, "observe", "attention-" + id);
      await nativeResult(ctx, "attention-" + id);
      record("notifications-" + id, notifications());
      await checkpoint("permission-" + id);
      await page.screenshot({ path: join(state, "phone-" + id + ".png") });
      await button.click();
      await qa("assertMessage", "Fixture received " + id + ".");
      if (id === "allow") {
        await page.locator(card).waitFor({ state: "detached" });
        await waitUntil(
          async () => (await qa("js", `document.querySelectorAll('${card}').length`)) === "0",
          "first card dismissed on desktop",
        );
        requestNative(ctx, "unfocus", "unfocused-permission");
        unfocused = (await nativeResult(ctx, "unfocused-permission")).focused;
        unlinkSync(hold);
      }
    }
    await waitUntil(
      async () => (await qa("isStreaming")) === "false",
      "completed second permission",
    );
    assert.equal(await page.locator(card).count(), 0);
    requestNative(ctx, "focus", "window-restored");
    await nativeResult(ctx, "window-restored");
    const final = await checkpoint("phone-settled");
    record("notifications-settled", notifications());
    assert.equal(final.view.pendingApprovals, 0);
    const audit = readFileSync(join(state, "forms.jsonl.scenario"), "utf8")
      .trim()
      .split("\n")
      .map(JSON.parse);
    assert.deepEqual(
      audit.map((row) => row.method),
      ["initialize", "session/load", "session/prompt"],
    );
    assert(audit.every((row) => !row.error));
    record("script-audit", audit);
    assert.deepEqual(errors, []);
    assert.equal(focused, true);
    assert.equal(unfocused, false);
  } finally {
    if (existsSync(hold)) unlinkSync(hold);
    await browser.close();
    if (enabled) await rpc("camber/remoteAccess/disable", {});
  }
}
