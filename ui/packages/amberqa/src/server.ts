import { amberCommand, legacyStateFile } from "./compat.js";
/**
 * AmberQA server — persistent VS Code + Playwright daemon.
 *
 * Started by the user via `pnpm start`. Launches its own Vite dev server,
 * then launches VS Code with the Amber extension. Exposes commands over HTTP.
 *
 * MUST run under Node.js (not Bun) — Playwright's Electron IPC requires it.
 */

import * as crypto from "node:crypto";
import * as fs from "node:fs";
import * as http from "node:http";
import { AMBER_COMMANDS, handleAmberCommand } from "./commands/amber.js";
import { handleDiagnosticsCommand } from "./commands/diagnostics.js";
import { handleGenericCommand } from "./commands/generic.js";
import { handlePanelCommand } from "./commands/panels.js";
import { handleReadCommand } from "./commands/read.js";
import { DesktopTarget } from "./targets/desktop.js";
import type { AmberQATarget, WindowBounds } from "./targets/types.js";
import { AMBER_DEV_PORT, stripQuotes } from "./utils.js";

const AUTH_TOKEN = crypto.randomUUID();
const AMBERQA_PORT = parseInt((process.env.AMBERQA_PORT ?? process.env.CAMBERQA_PORT) || "0", 10);
const INSTANCE_SUFFIX = AMBERQA_PORT ? `-${AMBERQA_PORT}` : "";
const STATE_FILE =
  (process.env.AMBERQA_STATE_FILE ?? process.env.CAMBERQA_STATE_FILE) ||
  `/tmp/amberqa-server${INSTANCE_SUFFIX}.json`;
const IDLE_TIMEOUT_MS = parseInt(
  (process.env.AMBERQA_IDLE_TIMEOUT ?? process.env.CAMBERQA_IDLE_TIMEOUT) || "0",
  10,
);

function validateAuth(req: http.IncomingMessage): boolean {
  const header = req.headers["authorization"];
  return header === `Bearer ${AUTH_TOKEN}`;
}

function writeBridgeCors(res: http.ServerResponse): void {
  res.setHeader("Access-Control-Allow-Origin", "*");
  res.setHeader("Access-Control-Allow-Headers", "Authorization, Content-Type");
  res.setHeader("Access-Control-Allow-Methods", "GET, POST, OPTIONS");
}

let lastActivity = Date.now();
function resetIdleTimer() {
  lastActivity = Date.now();
}

const idleCheckInterval =
  IDLE_TIMEOUT_MS > 0
    ? setInterval(() => {
        if (Date.now() - lastActivity > IDLE_TIMEOUT_MS) {
          console.log(`[amberqa] Idle for ${IDLE_TIMEOUT_MS / 1000}s, shutting down`);
          shutdown();
        }
      }, 60_000)
    : null;

const GENERIC_COMMANDS = new Set([
  "click",
  "fill",
  "type",
  "press",
  "scroll",
  "wait",
  "snapshot",
  "screenshot",
  "hover",
  "screenshotElement",
]);

const READ_COMMANDS = new Set(["text", "html", "js", "component", "webErrors"]);
const PANEL_COMMANDS = new Set(["listPanels", "selectPanel", "getCurrentPanel"]);
const INTERNAL_COMMANDS = new Set(["windowInfo", "setWindowBounds"]);
const DIAGNOSTIC_COMMANDS = new Set(["debug", "profile"]);
const DESKTOP_BRIDGE_COMMANDS = new Set([
  "snapshot",
  "click",
  "fill",
  "type",
  "press",
  "scroll",
  "wait",
  "hover",
  "text",
  "html",
  "js",
  "webErrors",
  "screenshot",
  "screenshotElement",
  "component",
  "sendMessage",
  "openCommandMenu",
  "assertMessage",
  "waitForMessageCount",
  "getLastResponse",
  "newConversation",
  "archiveConversation",
  "isStreaming",
  "stopGeneration",
  "getMessageCount",
  "helperLogs",
  "restartHelper",
  "restartACPServer",
  "getACPDump",
  "loadACPDump",
  "getConfigs",
  "setConfig",
  "openHistory",
  "closeHistory",
  "deleteConversation",
  "restoreConversation",
  "listConversations",
  "selectConversation",
  "getCurrentConversation",
  "listProjects",
  "listWorktrees",
  "openProject",
  "closeProject",
  "removeProject",
  "createWorktree",
  "removeWorktree",
  "openWorktree",
  "amberqaDebugGo",
  "amberqaProfileRustCpu",
]);

let target: AmberQATarget = new DesktopTarget();
let isShuttingDown = false;

function isDesktopBridgeTarget(candidate: AmberQATarget): candidate is AmberQATarget & {
  runBridgeCommand(command: string, args: string[]): Promise<string>;
  nextBridgeCommand(): Promise<{ id: string; command: string; args: string[] } | null>;
  completeBridgeCommand(id: string, result: { ok: boolean; body?: string; error?: string }): void;
} {
  return (
    candidate.kind === "desktop" &&
    "runBridgeCommand" in candidate &&
    "nextBridgeCommand" in candidate &&
    "completeBridgeCommand" in candidate
  );
}

function isDesktopRuntimeInfoTarget(candidate: AmberQATarget): candidate is AmberQATarget & {
  getDesktopRuntimeInfo(): Promise<unknown>;
} {
  return candidate.kind === "desktop" && "getDesktopRuntimeInfo" in candidate;
}

function wrapError(err: any): string {
  const msg = err.message || String(err);
  if (msg.startsWith("Usage:")) {
    return msg;
  }
  if (err.name === "TimeoutError" || msg.includes("Timeout") || msg.includes("timeout")) {
    if (
      msg.includes("locator.click") ||
      msg.includes("locator.fill") ||
      msg.includes("locator.hover")
    ) {
      return `Element not found or not interactable within timeout. Run 'snapshot' for fresh refs.`;
    }
    return `Operation timed out: ${msg.split("\n")[0]}`;
  }
  if (msg.includes("resolved to") && msg.includes("elements")) {
    return `Selector matched multiple elements. Use @refs from 'snapshot'.`;
  }
  return msg;
}

function readACPDumpInput(args: string[]): string {
  const input = stripQuotes(args);
  const trimmed = input.trim();
  if (trimmed.startsWith("[") || trimmed.startsWith("{")) {
    return input;
  }
  return fs.readFileSync(input, "utf-8");
}

async function handleCommand(
  body: any,
): Promise<{ status: number; contentType: string; body: string }> {
  const { args = [] } = body;
  const command = typeof body.command === "string" ? amberCommand(body.command) : body.command;

  if (!command) {
    return {
      status: 400,
      contentType: "application/json",
      body: JSON.stringify({ error: 'Missing "command" field' }),
    };
  }

  try {
    if (command === "amberqaRuntimeInfo" && isDesktopRuntimeInfoTarget(target)) {
      return {
        status: 200,
        contentType: "application/json",
        body: JSON.stringify(await target.getDesktopRuntimeInfo()),
      };
    }

    if (isDesktopBridgeTarget(target)) {
      if (DESKTOP_BRIDGE_COMMANDS.has(command)) {
        const bridgeArgs =
          command === "loadACPDump" && args.length > 0 ? [readACPDumpInput(args)] : args;
        const result = await target.runBridgeCommand(command, bridgeArgs);
        if (command === "getACPDump" && args.length > 0) {
          const output = stripQuotes(args);
          fs.writeFileSync(output, result, "utf-8");
          return {
            status: 200,
            contentType: "text/plain",
            body: `ACP dump written to ${output}`,
          };
        }
        return { status: 200, contentType: "text/plain", body: result };
      }
    }

    // Guard: ensure webview is visible before dispatching commands that need it.
    if (
      command !== "status" &&
      command !== "focusAmber" &&
      command !== "quit" &&
      command !== "screenshot" &&
      command !== "webErrors" &&
      !INTERNAL_COMMANDS.has(command) &&
      !DIAGNOSTIC_COMMANDS.has(command)
    ) {
      if (!(await target.ensureReady())) {
        await target.focusWebview();
        if (!(await target.ensureReady())) {
          return {
            status: 400,
            contentType: "application/json",
            body: JSON.stringify({
              error:
                "VS Code not ready. The webview may still be loading — try again in a few seconds.",
            }),
          };
        }
      }
    }

    let result: string;

    if (command === "status") {
      const alive = await target.checkAlive();
      let devStatus: string;
      try {
        const resp = await fetch(`http://localhost:${AMBER_DEV_PORT}/`, {
          signal: AbortSignal.timeout(1000),
        });
        devStatus = resp.ok || resp.status === 404 ? "running" : "not running";
      } catch {
        devStatus = "not running";
      }
      const webviewReady = alive && (await target.ensureReady());
      const webviewStatus = alive ? (webviewReady ? "open" : "not open") : "not available";
      const lines = [
        `${target.kind === "desktop" ? "Desktop" : "VS Code"}: ${alive ? "running" : "not running"}`,
        `Webview: ${webviewStatus}`,
        `Dev server: ${devStatus} (port ${AMBER_DEV_PORT})`,
      ];

      // Add actionable guidance when something is wrong
      const fixes: string[] = [];
      if (devStatus === "not running") {
        fixes.push(
          "Dev server is not running. Start it in a separate terminal:\n  amberqa desktop up",
        );
      }
      if (!alive) {
        fixes.push(
          `${target.kind === "desktop" ? "Desktop" : "VS Code"} is not running. Restart amberqa in a separate terminal:\n  amberqa ${target.kind} up`,
        );
      } else if (!webviewReady) {
        fixes.push("Webview is not open. Try running: amberqa focusAmber");
      }
      if (fixes.length > 0) {
        lines.push("", "To fix:");
        fixes.forEach((fix, i) => lines.push(`${i + 1}. ${fix}`));
      }

      result = lines.join("\n");
    } else if (command === "focusAmber") {
      await target.focusWebview();
      result = "Amber sidebar opened.";
    } else if (command === "quit") {
      result = "Shutting down...";
      setTimeout(() => shutdown(), 100);
    } else if (command === "windowInfo") {
      result = JSON.stringify(await target.getWindowInfo(), null, 2);
    } else if (command === "setWindowBounds") {
      const usage = "Usage: setWindowBounds <x> <y> <width> <height>";
      if (args.length !== 4) {
        throw new Error(usage);
      }
      const [x, y, width, height] = args.map((arg: string) => Number.parseInt(arg, 10));
      if (![x, y, width, height].every(Number.isFinite) || width <= 0 || height <= 0) {
        throw new Error(usage);
      }
      const bounds: WindowBounds = { x, y, width, height };
      await target.setWindowBounds(bounds);
      result = `Window bounds updated to ${x},${y},${width},${height}`;
    } else if (DIAGNOSTIC_COMMANDS.has(command)) {
      result = await handleDiagnosticsCommand(command, args, target);
    } else if (PANEL_COMMANDS.has(command)) {
      result = await handlePanelCommand(command, args, target);
    } else if (GENERIC_COMMANDS.has(command)) {
      result = await handleGenericCommand(command, args, target);
    } else if (READ_COMMANDS.has(command)) {
      result = await handleReadCommand(command, args, target);
    } else if (AMBER_COMMANDS.has(command)) {
      result = await handleAmberCommand(command, args, target);
    } else {
      const all = [
        "status",
        "focusAmber",
        "quit",
        ...INTERNAL_COMMANDS,
        ...DIAGNOSTIC_COMMANDS,
        ...GENERIC_COMMANDS,
        ...READ_COMMANDS,
        ...PANEL_COMMANDS,
        ...AMBER_COMMANDS,
      ];
      return {
        status: 400,
        contentType: "application/json",
        body: JSON.stringify({
          error: `Unknown command: ${command}`,
          hint: `Available: ${[...all].sort().join(", ")}`,
        }),
      };
    }

    return { status: 200, contentType: "text/plain", body: result };
  } catch (err: any) {
    return {
      status: 500,
      contentType: "application/json",
      body: JSON.stringify({ error: wrapError(err) }),
    };
  }
}

async function shutdown() {
  if (isShuttingDown) return;
  isShuttingDown = true;

  console.log("[amberqa] Shutting down...");
  if (idleCheckInterval) clearInterval(idleCheckInterval);

  await target.close();

  try {
    fs.unlinkSync(STATE_FILE);
  } catch {}

  process.exit(0);
}

process.on("SIGTERM", shutdown);
process.on("SIGINT", shutdown);

function readBody(req: http.IncomingMessage): Promise<string> {
  return new Promise((resolve, reject) => {
    const chunks: Buffer[] = [];
    req.on("data", (chunk) => chunks.push(chunk));
    req.on("end", () => resolve(Buffer.concat(chunks).toString()));
    req.on("error", reject);
  });
}

async function findPort(): Promise<number> {
  const tryPort = (port: number): Promise<boolean> =>
    new Promise((resolve) => {
      const srv = http.createServer();
      srv.once("error", () => resolve(false));
      srv.listen(port, "127.0.0.1", () => {
        srv.close(() => resolve(true));
      });
    });

  if (AMBERQA_PORT) {
    if (await tryPort(AMBERQA_PORT)) return AMBERQA_PORT;
    throw new Error(`[amberqa] Port ${AMBERQA_PORT} is in use`);
  }

  const start = parseInt(
    (process.env.AMBERQA_PORT_START ?? process.env.CAMBERQA_PORT_START) || "9500",
    10,
  );
  for (let port = start; port < start + 10; port++) {
    if (await tryPort(port)) return port;
  }
  throw new Error(`[amberqa] No available port in range ${start}-${start + 9}`);
}

async function launchTarget() {
  const args = process.argv.slice(2);

  const opts: {
    worktreeSlot?: number;
    worktreeId?: string;
    desktopDevPort?: number;
    desktopColor?: string;
  } = {};

  for (let i = 0; i < args.length; i++) {
    switch (args[i]) {
      case "--target": {
        const nextTarget = args[++i];
        if (nextTarget !== "desktop") {
          throw new Error(`Invalid --target value: ${nextTarget}`);
        }
        break;
      }
      case "--desktop-dev-port":
        opts.desktopDevPort = Number.parseInt(args[++i], 10);
        break;
      case "--desktop-color":
        opts.desktopColor = args[++i];
        break;
    }
  }

  const worktreeSlot = process.env.AMBER_WORKTREE_SLOT ?? process.env.CAMBER_WORKTREE_SLOT;
  if (worktreeSlot) {
    opts.worktreeSlot = parseInt(worktreeSlot, 10);
    opts.worktreeId = process.env.AMBER_WORKTREE_ID ?? process.env.CAMBER_WORKTREE_ID;
  }

  target = new DesktopTarget();

  if (target.kind === "desktop") {
    await target.launch({
      devPort: opts.desktopDevPort,
      worktreeSlot: opts.worktreeSlot,
      worktreeId: opts.worktreeId,
      color: opts.desktopColor,
      bridgeUrl: `http://127.0.0.1:${AMBERQA_PORT || (process.env.AMBERQA_PORT ?? process.env.CAMBERQA_PORT) || "9500"}/desktop-bridge`,
      bridgeToken: AUTH_TOKEN,
    });
  }
}

async function start() {
  const port = await findPort();
  const startTime = Date.now();

  const server = http.createServer(async (req, res) => {
    resetIdleTimer();
    const url = new URL(req.url!, `http://127.0.0.1:${port}`);

    if (url.pathname.startsWith("/desktop-bridge/")) {
      writeBridgeCors(res);
      if (req.method === "OPTIONS") {
        res.writeHead(204);
        res.end();
        return;
      }
    }

    if (url.pathname === "/health") {
      const alive = await target.checkAlive();
      res.writeHead(200, { "Content-Type": "application/json" });
      res.end(
        JSON.stringify({
          status: "healthy",
          uptime: Math.floor((Date.now() - startTime) / 1000),
          target: target.kind,
          targetRunning: alive,
        }),
      );
      return;
    }

    if (url.pathname === "/desktop-bridge/next" && req.method === "GET") {
      if (!validateAuth(req)) {
        res.writeHead(401, { "Content-Type": "application/json" });
        res.end(JSON.stringify({ error: "Unauthorized" }));
        return;
      }
      if (!isDesktopBridgeTarget(target)) {
        res.writeHead(404);
        res.end("Not found");
        return;
      }
      const item = await target.nextBridgeCommand();
      if (!item) {
        res.writeHead(204);
        res.end();
        return;
      }
      res.writeHead(200, { "Content-Type": "application/json" });
      res.end(JSON.stringify(item));
      return;
    }

    if (url.pathname === "/desktop-bridge/result" && req.method === "POST") {
      if (!validateAuth(req)) {
        res.writeHead(401, { "Content-Type": "application/json" });
        res.end(JSON.stringify({ error: "Unauthorized" }));
        return;
      }
      if (!isDesktopBridgeTarget(target)) {
        res.writeHead(404);
        res.end("Not found");
        return;
      }
      const rawBody = await readBody(req);
      const body = JSON.parse(rawBody) as {
        id: string;
        ok: boolean;
        body?: string;
        error?: string;
      };
      target.completeBridgeCommand(body.id, body);
      res.writeHead(204);
      res.end();
      return;
    }

    if (!validateAuth(req)) {
      res.writeHead(401, { "Content-Type": "application/json" });
      res.end(JSON.stringify({ error: "Unauthorized" }));
      return;
    }

    if (url.pathname === "/command" && req.method === "POST") {
      try {
        const rawBody = await readBody(req);
        const body = JSON.parse(rawBody);
        const result = await handleCommand(body);
        res.writeHead(result.status, { "Content-Type": result.contentType });
        res.end(result.body);
      } catch (err: any) {
        res.writeHead(500, { "Content-Type": "application/json" });
        res.end(JSON.stringify({ error: err.message }));
      }
      return;
    }

    res.writeHead(404);
    res.end("Not found");
  });

  await new Promise<void>((resolve, reject) => {
    server.on("error", reject);
    server.listen(port, "127.0.0.1", () => {
      const state = {
        pid: process.pid,
        port,
        token: AUTH_TOKEN,
        startedAt: new Date().toISOString(),
      };
      fs.writeFileSync(STATE_FILE, JSON.stringify(state, null, 2), {
        mode: 0o600,
      });

      console.log(`[amberqa] Server running on http://127.0.0.1:${port} (PID: ${process.pid})`);
      const legacyFile = legacyStateFile(STATE_FILE);
      if (legacyFile !== STATE_FILE) {
        try {
          fs.symlinkSync(STATE_FILE, legacyFile);
        } catch (error) {
          if ((error as NodeJS.ErrnoException).code !== "EEXIST") throw error;
        }
      }
      console.log(`[amberqa] State file: ${STATE_FILE}`);
      if (IDLE_TIMEOUT_MS > 0) {
        console.log(`[amberqa] Idle timeout: ${IDLE_TIMEOUT_MS / 1000}s`);
      } else {
        console.log(`[amberqa] Idle timeout: disabled`);
      }
      resolve();
    });
  });
}

start()
  .then(async () => {
    console.log("[amberqa] Launching target...");
    await launchTarget();
    console.log("[amberqa] Target launched and webview ready.");
  })
  .catch((err) => {
    console.error(`[amberqa] Failed to start: ${err.message}`);
    process.exit(1);
  });
