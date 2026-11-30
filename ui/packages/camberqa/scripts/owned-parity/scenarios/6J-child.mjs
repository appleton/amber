import assert from "node:assert/strict";
import { execFile, spawn } from "node:child_process";
import { once } from "node:events";
import { readFileSync, readdirSync } from "node:fs";
import { createServer } from "node:net";
import { join } from "node:path";
import { createInterface } from "node:readline";
import { promisify } from "node:util";
import { chromium } from "playwright";

export const priorHistory = true;
export const inventory = {
  "child-in-sidebar": ["34", "47"],
  "child-watcher": ["48", "49"],
  "reloaded-child": ["50", "51"],
  "child-settled": ["49", "55"],
};

export async function run(ctx) {
  const { rpc, qa, checkpoint, waitUntil, record, agent, control, worktree, env, state } = ctx;
  await qa("selectConversation", "Prior fixture chat");
  await qa("assertMessage", "Prior fixture answer.");
  const files = readdirSync(control).filter((f) => f.endsWith(".json"));
  assert.equal(files.length, 1);
  const { instanceId } = JSON.parse(readFileSync(join(control, files[0])));
  assert.equal(files[0], instanceId + ".json");
  assert.equal(env.CAMBER_CONTROL_DIR, control);
  const bin = join(worktree, "ui/apps/desktop-assistant/src-tauri/binaries/camber");
  const cliArgs = ["--instance", instanceId, "--json", "chat"];
  const opts = { cwd: worktree, env };
  const browser = await chromium.launch();
  let watcher;
  let enabled = false;
  try {
    assert.equal((await rpc("camber/remoteAccess/status", {})).enabled, false);
    const probe = createServer();
    probe.listen(0, "127.0.0.1");
    await once(probe, "listening");
    const { port } = probe.address();
    await new Promise((resolve) => probe.close(resolve));
    const origin = "http://127.0.0.1:" + port;
    const status = await rpc("camber/remoteAccess/enable", {
      bind: "loopback",
      port,
      devServerUrl: "http://localhost:" + ctx.slot.ports.mobileVite,
    });
    enabled = true;
    assert.equal(status.bind, "loopback");
    assert.equal(status.port, port);
    const page = await browser.newPage({
      viewport: { width: 390, height: 844 },
      isMobile: true,
      hasTouch: true,
      colorScheme: "light",
      reducedMotion: "reduce",
    });
    const errors = [];
    page.on("pageerror", (error) => errors.push(error.message));
    const { code } = await rpc("camber/remoteAccess/createPairingCode", {});
    const pairing = page.waitForResponse(
      (r) => r.url() === origin + "/api/pair" && r.request().method() === "POST",
    );
    await page.goto(origin);
    await page.evaluate((code) => {
      location.hash = new URLSearchParams({ pair: code }).toString();
    }, code);
    const response = await pairing;
    assert.equal(response.status(), 200);
    const { pairingId, confirmationCode } = await response.json();
    await page.locator(".confirmation-code").waitFor();
    assert.equal(await page.locator(".confirmation-code").textContent(), confirmationCode);
    await rpc("camber/remoteAccess/confirmPairing", { pairingId, code: confirmationCode });
    await page.getByLabel("Projects and conversations").waitFor();
    await waitUntil(
      async () => (await rpc("camber/remoteAccess/status", {})).connectedClients === 1,
      "authenticated browser socket",
    );
    await waitUntil(
      async () => (await qa("snapshot", "--compact")).includes('[button] "1 device connected"'),
      "connected device in desktop sidebar",
    );

    const result = await promisify(execFile)(
      bin,
      [
        ...cliArgs,
        "subagent",
        "previous-chat",
        "--agent",
        agent,
        "--text",
        "fixture approval",
        "--request-id",
        "6J-child",
      ],
      { ...opts, timeout: 30000 },
    );
    const {
      conversation: { id: conversationId },
      turnId,
      cursor,
    } = JSON.parse(result.stdout);
    assert(conversationId && turnId && cursor != null);
    const nav = await rpc("camber/acpNav/list", {});
    assert.equal(nav.conversations.find((c) => c.id === conversationId)?.parentId, "previous-chat");
    const toggle = '[aria-expanded][aria-label*="1 sub-agent"]';
    await qa("wait", toggle, "30000");
    if (
      (await qa("js", `document.querySelector('${toggle}').getAttribute('aria-label')`)).includes(
        "Expand",
      )
    )
      await qa("click", toggle);
    const childRow = `[aria-label="fixture approval - ${agent}"]`;
    await qa("wait", childRow, "30000");
    await checkpoint("child-in-sidebar");
    await qa("click", childRow);

    const card = '[data-testid="acp-permission-request"]';
    await qa("wait", card, "30000");
    watcher = spawn(
      bin,
      [...cliArgs, "watch", conversationId, "--turn", turnId, "--cursor", String(cursor)],
      opts,
    );
    const lines = createInterface({ input: watcher.stdout });
    const [line] = await once(lines, "line", { signal: AbortSignal.timeout(30000) });
    const first = JSON.parse(line);
    assert(first.nextCursor);
    const exit = once(watcher, "exit");
    watcher.kill("SIGKILL");
    const [, signal] = await exit;
    assert.equal(signal, "SIGKILL");
    record("child-watcher", { signal, status: first.status });
    await page.goto(origin + "/#/c/" + conversationId);
    await page.locator(card).waitFor();
    await page.reload();
    await page.locator(card).waitFor();
    assert.equal(await page.locator(card).count(), 1);
    assert.equal(await page.locator(".user-bubble").count(), 1);
    await page.locator(card).locator("pre span").filter({ hasText: "Fixture" }).first().waitFor();
    await page.screenshot({ path: join(state, "reloaded-child.png"), animations: "disabled" });
    record("reloaded-child", { text: await page.locator(card).innerText() });
    await qa("click", card + ' [aria-label="Allow"]');
    const final = "Fixture first. Permission allow. Fixture final.";
    await waitUntil(
      async () => (await ctx.cliSnapshot(conversationId)).text === final,
      "child CLI final response",
    );
    await page.getByText(final, { exact: true }).waitFor();
    await qa("assertMessage", "Fixture final.");
    const settled = await checkpoint("child-settled");
    assert.deepEqual(settled.view.userMessages, ["fixture approval"]);
    assert.deepEqual(errors, []);
    const calls = readFileSync(ctx.counter, "utf8")
      .trim()
      .split("\n")
      .map((s) => JSON.parse(s));
    assert.equal(calls.filter((c) => c.method === "session/prompt").length, 1);
  } finally {
    if (watcher && watcher.exitCode === null && watcher.signalCode === null)
      watcher.kill("SIGKILL");
    try {
      await browser.close();
    } finally {
      if (enabled) await rpc("camber/remoteAccess/disable", {});
    }
  }
}
