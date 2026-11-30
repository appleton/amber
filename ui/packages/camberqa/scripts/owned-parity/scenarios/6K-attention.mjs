import assert from "node:assert/strict";
import { execFile, execFileSync } from "node:child_process";
import { existsSync, readFileSync, readdirSync, unlinkSync, writeFileSync } from "node:fs";
import { createServer } from "node:net";
import { join } from "node:path";
import { setTimeout as delay } from "node:timers/promises";
import { promisify } from "node:util";
import { chromium } from "playwright";
import { prompt, scriptedChat, selectScriptedChat } from "./6I-script.mjs";
import {
  appKit,
  installAppKit6K,
  installNotificationLog,
  normalizeNotifications,
  notificationLog,
} from "./6K-appkit.mjs";

// Completion attention for a desktop-sent turn: unread rows, Dock badge and
// native notifications, for a visible and a background conversation, with the
// window focused and unfocused, and once while a paired phone views the chat.
export const priorHistory = true;
export const inventory = {
  "visible-unfocused-done": ["37", "38"],
  "visible-focused-read": ["37", "38"],
  "background-focused-done": ["37", "38"],
  "reopened-unfocused": ["37"],
  "background-unfocused-done": ["37", "38"],
  "reopened-focused": ["37", "38"],
  "phone-viewed-done": ["37", "38", "51"],
  "cli-background-done": ["37", "38", "49"],
};
const turns = [
  "Attention visible unfocused",
  "Attention background focused",
  "Attention background unfocused",
  "Attention phone hidden",
  "Attention CLI background",
];

export function prepare(ctx) {
  installAppKit6K(ctx.state);
  installNotificationLog(ctx.state);
  return scriptedChat(
    ctx,
    "attn",
    turns.map((text, i) =>
      cliPrompt(i === 4, text, [
        {
          update: {
            sessionUpdate: "agent_message_chunk",
            messageId: `start-${i + 1}`,
            content: { type: "text", text: `Started ${i + 1}.` },
          },
        },
        { gate: `attn-${i + 1}` },
        {
          update: {
            sessionUpdate: "agent_message_chunk",
            messageId: `done-${i + 1}`,
            content: { type: "text", text: `Fixture done ${i + 1}.` },
          },
        },
      ]),
    ),
  );
}

// The control CLI adds the caller's host context ahead of the text. Match
// that turn by session only; its order in the script still identifies it.
function cliPrompt(cli, text, actions) {
  const step = prompt(text, actions);
  if (cli) step.params = { sessionId: "session-99" };
  return step;
}

export async function run(ctx) {
  const { qa, rpc, checkpoint, record, state, gateDir, waitUntil, slot } = ctx;
  const holds = turns.map((_, i) => join(gateDir, `attn-${i + 1}.hold`));
  for (const hold of holds) writeFileSync(hold, "", { flag: "wx" });
  const audit = () =>
    existsSync(join(state, "attn.jsonl.scenario"))
      ? readFileSync(join(state, "attn.jsonl.scenario"), "utf8").trim().split("\n").filter(Boolean)
      : [];
  const timeline = [];
  let seen = 0;
  const phase = (name) => {
    const all = notificationLog(state);
    const entries = all.slice(seen);
    seen = all.length;
    timeline.push({ phase: name, entries });
    return normalizeNotifications(all).slice(all.length - entries.length);
  };
  // Settled: the provider replied, then no native notification command for 4 s.
  const settle = async (turn) => {
    await waitUntil(() => audit().length >= 2 + turn, `provider reply ${turn}`);
    let count = -1;
    let quietSince = Date.now();
    while (Date.now() - quietSince < 4000) {
      const now = notificationLog(state).length;
      if (now !== count) [count, quietSince] = [now, Date.now()];
      await delay(250);
    }
  };
  const counts = (tree) => ({
    unread: (tree.match(/"Unread conversation"/g) ?? []).length,
    waiting: (tree.match(/"Waiting for your input"/g) ?? []).length,
  });
  const awayToDraft = async () => {
    await qa(
      "js",
      `document.querySelector('[aria-label="Collapse fixture-workspace"]').focus(); true`,
    );
    await qa("click", '[aria-label="New conversation in fixture-workspace"]');
    await qa(
      "wait",
      '[aria-label="Change chat, project, or worktree — current: fixture-workspace"]',
    );
  };
  // appActive and keyWindow follow the console lock, not the build. Compare
  // the Dock badge and visibility; keep the full AppKit states as evidence.
  const appKitLog = [];
  const kit = async (action) => {
    const result = await appKit(ctx, action);
    appKitLog.push(result);
    return { action, dock: result.dock, appHidden: result.appHidden };
  };
  const diagnostics = [];
  const diagnose = async (name) => {
    // Evidence only. The overview method exists only on the owned helper.
    let overview = null;
    if (ctx.label === "branch-on")
      overview = await rpc("camber/conversation/overview", {}).catch((e) => String(e));
    diagnostics.push({ name, at: Date.now(), overview });
  };
  const browser = await chromium.launch();
  let enabled = false;
  try {
    let locked = null;
    try {
      locked = /"CGSSessionScreenIsLocked"\s*=\s*Yes/.test(
        execFileSync("ioreg", ["-n", "Root", "-d1"], { encoding: "utf8" }),
      );
    } catch {}
    writeFileSync(join(state, "6K-screen.json"), JSON.stringify({ locked }));
    await selectScriptedChat(qa);
    await qa("assertMessage", "Prior fixture answer.");
    // The first snapshot loads the private AppKit bundle.
    await checkpoint("attn-ready");
    // Never activate: someone may be using the machine. Record the starting
    // AppKit state as evidence only, since an unlocked console can already
    // have made the new window key. Then start every build unfocused through
    // the window's own resign callback.
    const initial = await appKit(ctx, "observe");
    writeFileSync(join(state, "6K-activation.json"), JSON.stringify({ locked, initial }));
    const start = await appKit(ctx, "resign");
    // appActive and keyWindow follow the console lock, not the build.
    record("start-unfocused", { dock: start.dock, appHidden: start.appHidden });
    appKitLog.push(start);
    record("notifications-start", phase("start"));

    // 1. Visible conversation, app hidden and unfocused.
    await qa("sendMessage", turns[0]);
    await qa("assertMessage", "Started 1.");
    record("visible-hidden", await kit("hide"));
    unlinkSync(holds[0]);
    await settle(1);
    await diagnose("visible-unfocused");
    record("visible-unfocused-dock", await kit("observe"));
    record("notifications-visible-unfocused", phase("visible-unfocused"));
    record("visible-unhidden", await kit("unhide"));
    await qa("assertMessage", "Fixture done 1.");
    const visible = await checkpoint("visible-unfocused-done");
    record("attention-visible-unfocused", counts(visible.tree));

    // 2. The same visible pane gains window focus.
    record("visible-key", await kit("key"));
    await delay(3000);
    await diagnose("visible-focused");
    record("notifications-visible-focused", phase("visible-focused"));
    const read = await checkpoint("visible-focused-read");
    record("attention-visible-focused", counts(read.tree));
    record("visible-focused-dock", await kit("observe"));

    // 3. Focused window, the conversation finishes in the background.
    await qa("sendMessage", turns[1]);
    await qa("assertMessage", "Started 2.");
    await awayToDraft();
    unlinkSync(holds[1]);
    await settle(2);
    await diagnose("background-focused");
    record("notifications-background-focused", phase("background-focused"));
    const backgroundFocused = await checkpoint("background-focused-done");
    record("attention-background-focused", counts(backgroundFocused.tree));
    record("background-focused-dock", await kit("observe"));

    // 4. Reopen while unfocused, then finish in the background unfocused.
    record("reopen-resign", await kit("resign"));
    await qa("selectConversation", "Prior fixture chat");
    await qa("assertMessage", "Fixture done 2.");
    await delay(2000);
    const reopened = await checkpoint("reopened-unfocused");
    record("attention-reopened-unfocused", counts(reopened.tree));
    record("notifications-reopened-unfocused", phase("reopened-unfocused"));
    await qa("sendMessage", turns[2]);
    await qa("assertMessage", "Started 3.");
    await awayToDraft();
    unlinkSync(holds[2]);
    await settle(3);
    await diagnose("background-unfocused");
    record("notifications-background-unfocused", phase("background-unfocused"));
    record("background-unfocused-dock", await kit("observe"));
    const backgroundUnfocused = await checkpoint("background-unfocused-done");
    record("attention-background-unfocused", counts(backgroundUnfocused.tree));

    // 5. Focus, then open the unread conversation.
    record("reopen-key", await kit("key"));
    await qa("selectConversation", "Prior fixture chat");
    await qa("assertMessage", "Fixture done 3.");
    await delay(3000);
    record("notifications-reopened-focused", phase("reopened-focused"));
    const reopenedFocused = await checkpoint("reopened-focused");
    record("attention-reopened-focused", counts(reopenedFocused.tree));
    record("reopened-focused-dock", await kit("observe"));

    // 6. A paired phone views the chat while the desktop that sent the turn
    // is hidden and unfocused (the 6I forms-5 ending).
    const temp = createServer();
    await new Promise((ok, fail) => temp.once("error", fail).listen(0, "127.0.0.1", ok));
    const port = temp.address().port;
    await new Promise((ok) => temp.close(ok));
    const origin = "http://127.0.0.1:" + port;
    await rpc("camber/remoteAccess/enable", {
      bind: "loopback",
      port,
      devServerUrl: "http://localhost:" + slot.ports.mobileVite,
    });
    enabled = true;
    const page = await browser.newPage({
      viewport: { width: 390, height: 844 },
      isMobile: true,
      hasTouch: true,
      colorScheme: "light",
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
    await rpc("camber/remoteAccess/confirmPairing", { pairingId, code: confirmationCode });
    await page.getByLabel("Projects and conversations").waitFor();
    // Legacy loads an idle chat again when the phone opens it. Open it
    // during the running turn, which both drivers attach to without a load.
    record("phone-resign", await kit("resign"));
    await qa("sendMessage", turns[3]);
    await qa("assertMessage", "Started 4.");
    await page.goto(origin + "/#/c/" + ctx.cases[0].id);
    await page.getByText("Started 4.").waitFor();
    record("phone-desktop-hidden", await kit("hide"));
    unlinkSync(holds[3]);
    await settle(4);
    await page.getByText("Fixture done 4.").waitFor();
    await diagnose("phone-hidden");
    record("phone-hidden-dock", await kit("observe"));
    record("notifications-phone-hidden", phase("phone-hidden"));
    record("phone-unhidden", await kit("unhide"));
    await qa("assertMessage", "Fixture done 4.");
    const phoneDone = await checkpoint("phone-viewed-done");
    record("attention-phone-viewed", counts(phoneDone.tree));
    await page.screenshot({ path: join(state, "phone-viewed.png") });

    // 7. The CLI sends to the conversation while the desktop shows another
    // one and is unfocused, and the phone is back on its conversation list.
    await page.goto(origin);
    await page.getByLabel("Projects and conversations").waitFor();
    await awayToDraft();
    record("cli-resign", await kit("resign"));
    const files = readdirSync(ctx.control).filter((f) => f.endsWith(".json"));
    assert.equal(files.length, 1);
    const { instanceId } = JSON.parse(readFileSync(join(ctx.control, files[0])));
    const sent = await promisify(execFile)(
      join(ctx.worktree, "ui/apps/desktop-assistant/src-tauri/binaries/camber"),
      ["--instance", instanceId, "--json", "chat", "send", ctx.cases[0].id, "--text", turns[4]],
      { cwd: ctx.worktree, env: ctx.env, timeout: 30000 },
    );
    record("cli-send", { turn: Boolean(JSON.parse(sent.stdout).turnId) });
    await waitUntil(() => existsSync(join(gateDir, "attn-5.reached")), "CLI turn at its gate");
    unlinkSync(holds[4]);
    await settle(5);
    await diagnose("cli-background");
    record("notifications-cli-background", phase("cli-background"));
    record("cli-background-dock", await kit("observe"));
    const cliDone = await checkpoint("cli-background-done");
    record("attention-cli-background", counts(cliDone.tree));
    assert.deepEqual(errors, []);
    const calls = audit().map((line) => JSON.parse(line));
    record("script-audit", calls);
    assert.deepEqual(
      calls.map((row) => row.method),
      ["initialize", "session/load", ...turns.map(() => "session/prompt")],
    );
    assert(calls.every((row) => !row.error));
  } finally {
    writeFileSync(join(state, "6K-timeline.json"), JSON.stringify(timeline, null, 2));
    writeFileSync(join(state, "6K-diagnostics.json"), JSON.stringify(diagnostics, null, 2));
    writeFileSync(join(state, "6K-appkit-states.json"), JSON.stringify(appKitLog, null, 2));
    for (const hold of holds) if (existsSync(hold)) unlinkSync(hold);
    await browser.close();
    if (enabled) await rpc("camber/remoteAccess/disable", {});
  }
}
