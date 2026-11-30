import assert from "node:assert/strict";
import { once } from "node:events";
import { existsSync, readFileSync, unlinkSync, writeFileSync } from "node:fs";
import { createServer } from "node:net";
import { join } from "node:path";
import { chromium } from "playwright";

const approval = '[data-testid="acp-permission-request"]';
const prompt = "fixture approval";
const finalReply = "Fixture first. Permission allow. Fixture final.";
const beforeOutput = "parity-before";
const missedOutput = "parity-missed";
const afterOutput = "parity-after";
const conversation = "camber/conversation/";
const terminal = "camber/remoteTerminal/";

export const inventory = {
  "mobile-unopened": ["37", "51"],
  "mobile-approval": ["21", "51"],
  "cli-mobile-approval": ["21", "49", "50", "51"],
  "mobile-terminal-reattached": ["51", "53"],
  "mobile-settled": ["02", "55"],
  "mobile-reconnect": ["51"],
};

export async function run(ctx) {
  const { qa, rpc, waitUntil, workspace, slot, state, record, label, counter } = ctx;
  const owned = label === "branch-on";
  const settings = await rpc("camber/remoteAccess/status", {});
  assert.equal(settings.enabled, false, "Expected a fresh, private remote access state");
  const port = await freePort();
  const origin = `http://127.0.0.1:${port}`;
  const mobilePort = slot.ports.mobileVite;
  assert(
    Number.isInteger(mobilePort) && mobilePort > 0,
    "Expected the isolated slot's mobile port",
  );
  const browser = await chromium.launch();

  const pageErrors = [];
  const offlineMarker = ".mobile-pty-wrote-offline";
  const offlineMarkerPath = join(workspace, offlineMarker);
  let terminalId;
  let enabled = false;
  let resumeTickets = () => {};
  try {
    const phone = await browser.newContext({
      viewport: { width: 390, height: 844 },
      isMobile: true,
      hasTouch: true,
      colorScheme: "light",
      timezoneId: "UTC",
      reducedMotion: "reduce",
    });
    phone.setDefaultTimeout(30_000);
    // Keep a reference only to this page's product socket. All frames still
    // go directly through the browser's WebSocket to the normal helper.
    await phone.addInitScript(() => {
      window.WebSocket = class extends WebSocket {
        constructor(url, protocols) {
          super(url, protocols);
          if (new URL(url, location.href).pathname === "/api/ws") {
            window.__paritySocket = this;
          }
        }
      };
    });
    const status = await rpc("camber/remoteAccess/enable", {
      bind: "loopback",
      port,
      devServerUrl: `http://localhost:${mobilePort}`,
    });
    enabled = true;
    assert.equal(status.port, port);
    assert.equal(status.bind, "loopback");
    assert.equal(status.enabled, true);

    const primary = await phone.newPage();
    const primaryWire = observeSockets(primary, origin);
    primary.on("pageerror", (error) => pageErrors.push(error.message));
    const { code } = await rpc("camber/remoteAccess/createPairingCode", {});
    const pairResponse = primary.waitForResponse(
      (r) => r.url() === `${origin}/api/pair` && r.request().method() === "POST",
    );
    await primary.goto(origin);
    await primary.evaluate((pairingCode) => {
      location.hash = new URLSearchParams({ pair: pairingCode }).toString();
    }, code);
    const pairing = await pairResponse;
    assert.equal(pairing.status(), 200, "Phone pairing request");
    const { pairingId, confirmationCode } = await pairing.json();
    const displayedCode = primary.locator(".confirmation-code");
    await displayedCode.waitFor();
    assert(
      (await displayedCode.textContent()) === confirmationCode,
      "Phone displayed its confirmation code",
    );
    await rpc("camber/remoteAccess/confirmPairing", { pairingId, code: confirmationCode });

    const list = primary.getByLabel("Projects and conversations");
    await list.waitFor();
    const deviceId = await pairedDevice(primary.request, origin);
    await waitUntil(() => connectionCount(rpc, 1), "one authenticated phone endpoint");
    assert.equal((await rpc("camber/remoteAccess/status", {})).devices.length, 1);

    const initialNav = await rpc("camber/acpNav/list", {});
    const existingIds = new Set((initialNav.conversations ?? []).map(({ id }) => id));
    await qa(
      "js",
      `document.querySelector('[aria-label="Collapse fixture-workspace"]').focus(); true`,
    );
    await qa("click", '[aria-label="New conversation in fixture-workspace"]');
    await qa("wait", "#prompt-editor", "30000");
    await qa("sendMessage", prompt);
    await qa("wait", approval, "30000");

    const row = primary.getByTestId("acp-conversation-row").filter({ hasText: prompt });
    await row.waitFor();
    await row.locator("..").getByRole("img", { name: "Waiting for your input" }).waitFor();
    assert.equal(await primary.locator(approval).count(), 0);
    const nav = await rpc("camber/acpNav/list", {});
    const target = nav.conversations.find(
      (entry) => !existingIds.has(entry.id) && entry.cwd === workspace && entry.sessionId,
    );
    assert(target, "Expected the new conversation in the private project");
    assert.equal(
      subscriptions(primaryWire, target.id).length,
      0,
      "Phone has never opened this chat",
    );
    await capture(ctx, primary, list, "unopened");

    await row.click();
    await primary.locator(approval).waitFor();
    // The shell highlighter resolves after the permission controls mount.
    // Require its rendered command token in addition to the card itself.
    await primary
      .locator(approval)
      .locator("pre span")
      .filter({ hasText: "Fixture" })
      .first()
      .waitFor();
    await capture(ctx, primary, primary.locator(approval), "approval");
    assert.equal(await primary.locator(".user-bubble").count(), 1);
    const {
      status: cliStatus,
      text,
      terminal: settled,
      pendingInteractions,
    } = await ctx.cliSnapshot(target.id);
    record("cli-mobile-approval", {
      status: cliStatus,
      text,
      terminal: settled,
      pending: pendingInteractions?.length ?? 0,
    });
    const firstStream = primaryWire.at(-1);
    assert(firstStream, "Expected the original authenticated socket");
    assert.equal(firstStream.protocol, owned ? "2" : null);

    const peer = await phone.newPage();
    const peerWire = observeSockets(peer, origin);
    peer.on("pageerror", (error) => pageErrors.push(error.message));
    await peer.goto(`${origin}/#/c/${target.id}`);
    await peer.locator(approval).waitFor();
    assert.equal(await pairedDevice(peer.request, origin), deviceId);
    await waitUntil(() => connectionCount(rpc, 2), "two endpoints on the same paired device");

    await primary.getByRole("button", { name: "Show terminal" }).click();
    await primary.locator(".terminal-xterm .xterm").waitFor();
    await waitUntil(() => {
      terminalId = firstStream.calls
        .filter((call) => call.method === terminal + "create")
        .find((call) => call.result?.tab?.worktreePath === workspace)?.result.tab.id;
      return Boolean(terminalId);
    }, "the phone-created PTY");
    await writeTerminal(rpc, terminalId, beforeOutput);
    await waitUntil(
      () => Boolean(terminalWrite(firstStream, terminalId, beforeOutput)),
      "first live terminal output",
    );

    // Hold only this page's next ticket until the peer and desktop settle
    // their turn and the PTY has produced output during the outage.
    const ticketGate = new Promise((resolve) => {
      resumeTickets = resolve;
    });
    await primary.route(`${origin}/api/ws-ticket`, async (route) => {
      await ticketGate;
      await route.continue();
    });
    await phone.clearCookies({ name: "camber_remote_session" });
    assert.equal((await primary.request.get(`${origin}/api/me`)).status(), 401);
    await primary.evaluate(() => window.__paritySocket.close());
    await waitUntil(
      () => firstStream.closed && connectionCount(rpc, 1),
      "only the peer stays online",
    );

    const keeper = peerWire.at(-1);
    await peer.locator(`${approval} [aria-label="Allow"]`).click();
    await peer.getByText(finalReply, { exact: true }).waitFor();
    await qa("waitForMessageCount", "1", "30000");
    await qa("assertMessage", finalReply);
    assert(!keeper.closed && peerWire.length === 1, "Other endpoint survived the drop");
    assert.equal(await peer.locator(approval).count(), 0);

    await writeTerminal(rpc, terminalId, missedOutput, offlineMarker);
    await waitUntil(
      () => existsSync(offlineMarkerPath),
      "PTY produced bytes during the socket outage",
    );

    const rejected = waitForHttp(primary, origin, "/api/ws-ticket", 401);
    const renewed = waitForHttp(primary, origin, "/api/session", 200);
    const accepted = waitForHttp(primary, origin, "/api/ws-ticket", 200);
    // The window and its in-memory cursor must survive cookie renewal.
    await primary.evaluate(() => {
      window.__parityDocument = true;
    });
    resumeTickets();
    await Promise.all([rejected, renewed, accepted]);
    assert.equal(await pairedDevice(primary.request, origin), deviceId);
    await waitUntil(() => connectionCount(rpc, 2), "renewed phone endpoint connected");

    const recovered = primaryWire.at(-1);
    assert.notEqual(recovered, firstStream);
    assert.equal(primaryWire.length, 2);
    assert.equal(recovered.protocol, firstStream.protocol);
    let reattach;
    await waitUntil(() => {
      reattach = recovered.calls.find(
        (call) =>
          call.method === terminal + "attach" &&
          call.params.sessions.some((session) => session.terminalId === terminalId) &&
          call.result,
      );
      return Boolean(reattach);
    }, "phone reattaches to the same PTY after auth recovery");
    const [{ sinceSeq }] = reattach.params.sessions.filter(
      (session) => session.terminalId === terminalId,
    );
    const backfill = reattach.result.sessions.find((session) => session.terminalId === terminalId);
    assert.equal(sinceSeq, lastTerminalSeq(firstStream, terminalId));
    assert.equal(backfill.alive, true);
    assert(backfill.seq > sinceSeq);
    assert.equal(Boolean(backfill.truncated), false);
    assert.equal(occurrences(backfill.data, missedOutput), 1);
    assert.equal(occurrences(backfill.data, beforeOutput), 0);
    await writeTerminal(rpc, terminalId, afterOutput);
    let liveOutput;
    await waitUntil(
      () => Boolean((liveOutput = terminalWrite(recovered, terminalId, afterOutput))),
      "terminal live output after reattach",
    );
    assert(liveOutput.seq > backfill.seq);
    await capture(ctx, primary, primary.locator(".mobile-terminal-bar"), "terminal-reattached");
    await primary.getByRole("button", { name: "Hide terminal" }).click();
    const answer = primary.getByText(finalReply, { exact: true });
    await answer.waitFor();
    await primary.locator('[data-testid="prompt-submit-button"]').waitFor();
    assert.equal(await answer.count(), 1);
    assert.deepEqual(await primary.locator(".user-bubble").allInnerTexts(), [prompt]);
    assert.equal(await primary.locator(approval).count(), 0);
    assert.equal(await primary.evaluate(() => window.__parityDocument), true);
    await capture(ctx, primary, primary.locator(".mobile-chat"), "settled");

    if (!owned) {
      assert.deepEqual(
        subscriptions([...primaryWire, ...peerWire], target.id),
        [],
        "Legacy phone uses the existing ACP path",
      );
    }
    const wireEvidence = {
      terminal: { before: sinceSeq, backfill: backfill.seq, after: liveOutput.seq },
      ...(owned && { conversation: verifyCursors(firstStream, recovered, keeper, target.id) }),
    };
    writeFileSync(join(state, "mobile-transport.json"), JSON.stringify(wireEvidence, null, 2), {
      mode: 0o600,
    });

    await primary.close();
    await waitUntil(() => connectionCount(rpc, 1), "closing the recovered page leaves its peer");
    assert(!keeper.closed, "Closing the recovered page left the peer socket open");
    await peer.getByText(finalReply, { exact: true }).waitFor();
    await peer.close();
    await waitUntil(() => connectionCount(rpc, 0), "both phone endpoints torn down");
    const providerPrompts = readFileSync(counter, "utf8")
      .trim()
      .split("\n")
      .filter(Boolean)
      .map((line) => JSON.parse(line))
      .filter((call) => call.method === "session/prompt").length;
    assert.equal(providerPrompts, 1);
    assert.deepEqual(pageErrors, []);
    record("mobile-reconnect", {
      providerPrompts,
      pairedDevices: 1,
      auth: [401, 200, 200],
      terminal: [beforeOutput, missedOutput, afterOutput],
      endpoints: [1, 2, 1, 2, 1, 0],
    });
  } finally {
    resumeTickets();
    try {
      await browser.close();
    } finally {
      try {
        if (terminalId) await rpc(terminal + "delete", { terminalId });
      } finally {
        try {
          if (enabled) await rpc("camber/remoteAccess/disable", {});
        } finally {
          if (existsSync(offlineMarkerPath)) unlinkSync(offlineMarkerPath);
        }
      }
    }
  }
}

function observeSockets(page, origin) {
  const streams = [];
  page.on("websocket", (socket) => {
    const url = new URL(socket.url());
    if (url.host !== new URL(origin).host || url.pathname !== "/api/ws") return;
    const stream = {
      protocol: url.searchParams.get("conversationProtocol"),
      calls: [],
      appends: [],
      writes: [],
      closed: false,
    };
    const pending = new Map();
    streams.push(stream);
    socket.on("framesent", ({ payload }) => {
      const { method, id, params } = JSON.parse(payload.toString());
      if (id == null || typeof method !== "string") return;
      const call = { method, params };
      pending.set(id, call);
      stream.calls.push(call);
    });
    socket.on("framereceived", ({ payload }) => {
      const frame = JSON.parse(payload.toString());
      if (frame.method === conversation + "didAppend") {
        stream.appends.push(frame.params);
      } else if (frame.method === terminal + "didWrite") {
        stream.writes.push(frame.params);
      } else if (!frame.method && pending.has(frame.id)) {
        const call = pending.get(frame.id);
        call.result = frame.result;
        call.error = frame.error;
        pending.delete(frame.id);
      }
    });
    socket.on("close", () => {
      stream.closed = true;
    });
  });
  return streams;
}

function subscriptions(streams, id) {
  return streams.flatMap((stream) =>
    stream.calls.filter(
      (call) => call.method === conversation + "subscribeV2" && call.params.conversationId === id,
    ),
  );
}

function verifyCursors(first, recovered, keeper, id) {
  const [cold] = subscriptions([first], id);
  const [warm] = subscriptions([recovered], id);
  const [peer] = subscriptions([keeper], id);
  assert(
    cold?.result && warm?.result && peer?.result,
    "All three subscriptions received their pages",
  );
  assert.equal(cold.params.afterSeq, 0);
  assert.equal(peer.params.afterSeq, 0);
  assert.equal(cold.result.storeId, warm.result.storeId);
  assert.equal(cold.result.storeId, peer.result.storeId);
  const ids = [cold, warm, peer].map((call) => call.params.subscriptionId);
  assert.equal(new Set(ids).size, 3, "Socket generations and peer each have an independent ID");

  const firstEvents = contiguousEvents(first, cold, id);
  const recoveredEvents = contiguousEvents(recovered, warm, id);
  const peerEvents = contiguousEvents(keeper, peer, id);
  assert.equal(warm.params.afterSeq, firstEvents.at(-1)?.seq);
  assert(warm.params.afterSeq > 0, "Reconnect resumes the warm view");
  assert(warm.result.headSeq > warm.params.afterSeq, "Missed history advances the snapshot");
  assert(peerEvents.at(-1).seq >= warm.result.headSeq, "Peer received the captured head");
  assert(
    peerEvents.some((event) => event.seq <= warm.result.headSeq && event.kind === "turnEnded"),
  );
  assert.deepEqual(
    [...firstEvents, ...recoveredEvents].filter(({ seq }) => seq <= warm.result.headSeq),
    peerEvents.filter(({ seq }) => seq <= warm.result.headSeq),
  );
  assert.equal(peerEvents.filter((event) => event.kind === "userMessage").length, 1);
  assert.equal(peerEvents.filter((event) => event.kind === "turnEnded").length, 1);
  return {
    firstHead: cold.result.headSeq,
    lastBeforeDrop: warm.params.afterSeq,
    recoveredHead: warm.result.headSeq,
    events: peerEvents.map(({ seq, kind }) => ({ seq, kind })),
  };
}

function contiguousEvents(stream, call, id) {
  const { subscriptionId, afterSeq } = call.params;
  assert.equal(call.result.subscriptionId, subscriptionId);
  const events = [
    ...call.result.events,
    ...stream.appends.map((delivery) => {
      assert.equal(delivery.subscriptionId, subscriptionId);
      return delivery.event;
    }),
  ];
  assert(events.length > 0);
  for (const [index, event] of events.entries()) {
    assert.equal(event.conversationId, id);
    assert.equal(event.seq, afterSeq + index + 1);
  }
  assert(events.at(-1).seq >= call.result.headSeq);
  return events;
}

async function capture({ state, record }, page, locator, name) {
  assert(await locator.isVisible(), `Visible mobile ${name} checkpoint`);
  const rawTree = await locator.ariaSnapshot();
  const tree =
    name === "unopened"
      ? rawTree.replace(/^(\s*- text: )"?\d+\s*[smhd]"?$/gm, "$1<relative-time>")
      : rawTree;
  await page.screenshot({ path: join(state, `mobile-${name}.png`), animations: "disabled" });
  record(`mobile-${name}`, tree);
}

async function freePort() {
  const server = createServer().listen(0, "127.0.0.1");
  await once(server, "listening");
  const { port } = server.address();
  await new Promise((resolve, reject) =>
    server.close((error) => (error ? reject(error) : resolve())),
  );
  return port;
}

async function pairedDevice(request, origin) {
  const response = await request.get(`${origin}/api/me`);
  assert.equal(response.status(), 200, "Paired browser identity");
  const { deviceId } = await response.json();
  assert(deviceId, "Expected a paired device ID");
  return deviceId;
}

async function connectionCount(rpc, expected) {
  return (await rpc("camber/remoteAccess/status", {})).connectedClients === expected;
}

function waitForHttp(page, origin, path, status) {
  return page.waitForResponse(
    (response) => response.url() === origin + path && response.status() === status,
  );
}

function terminalWrite(stream, terminalId, marker) {
  const matching = stream.writes.filter((write) => write.terminalId === terminalId);
  const index = matching
    .map(({ data }) => data)
    .join("")
    .indexOf(marker);
  if (index < 0) return undefined;
  let consumed = 0;
  return matching.find(({ data }) => (consumed += data.length) >= index + marker.length);
}

function lastTerminalSeq(stream, terminalId) {
  return stream.writes.filter((write) => write.terminalId === terminalId).at(-1)?.seq;
}

function writeTerminal(rpc, terminalId, marker, markerPath) {
  // Split the word so shell input echo cannot satisfy the output assertion.
  const afterWrite = markerPath ? `; : > '${markerPath}'` : "";
  const data = `printf '%s%s\\n' parity- ${marker.slice(7)}${afterWrite}\n`;
  return rpc(terminal + "write", { terminalId, data });
}

function occurrences(text, marker) {
  return text.split(marker).length - 1;
}
