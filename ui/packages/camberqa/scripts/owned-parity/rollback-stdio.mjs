// The desktop-side LSP framing, on pipes belonging only to this child.
import { spawn } from "node:child_process";
import { once } from "node:events";
import { closeSync, openSync } from "node:fs";

export function launch(binary, env, log) {
  const fd = openSync(log, "wx", 0o600);
  let child;
  try {
    child = spawn(binary, [], { cwd: env.HOME, env, stdio: ["pipe", "pipe", fd] });
  } finally {
    closeSync(fd);
  }
  const exited = once(child, "close");
  const pending = new Map();
  const updates = [];
  let bytes = Buffer.alloc(0);
  let sequence = 0;
  function write(frame) {
    const raw = Buffer.from(JSON.stringify({ jsonrpc: "2.0", ...frame }));
    child.stdin.write(Buffer.concat([Buffer.from(`Content-Length: ${raw.length}\r\n\r\n`), raw]));
  }
  function fail(error) {
    for (const entry of pending.values()) entry.reject(error);
    pending.clear();
  }
  child.stdin.on("error", fail);
  child.on("error", fail);
  child.on("close", (code, signal) => fail(Error(`Helper exited (${code ?? signal})`)));
  child.stdout.on("data", (chunk) => {
    bytes = Buffer.concat([bytes, chunk]);
    while (true) {
      const end = bytes.indexOf("\r\n\r\n");
      if (end < 0) return;
      const size = Number(/Content-Length:\s*(\d+)/i.exec(bytes.toString("ascii", 0, end))[1]);
      const next = end + 4 + size;
      if (bytes.length < next) return;
      const msg = JSON.parse(bytes.subarray(end + 4, next));
      bytes = bytes.subarray(next);
      if (msg.method) {
        if (msg.id != null) write({ id: msg.id, result: {} });
        const notification = msg.method === "camber/primary/deliver" ? msg.params : msg;
        if (notification.method === "camber/jsonrpc/notify") {
          const { agentServer, message } = notification.params;
          if (message.method === "session/update") updates.push({ agentServer, ...message.params });
        }
      } else if (pending.has(msg.id)) {
        const entry = pending.get(msg.id);
        pending.delete(msg.id);
        if (msg.error) entry.reject(Error(`${entry.method}: ${JSON.stringify(msg.error)}`));
        else entry.resolve(msg.result);
      }
    }
  });
  return {
    updates,
    async call(method, params) {
      const id = ++sequence;
      let timer;
      try {
        return await new Promise((resolve, reject) => {
          pending.set(id, { method, resolve, reject });
          timer = setTimeout(() => reject(Error(`Timed out: ${method}`)), 20000);
          write({ id, method, params });
        });
      } finally {
        clearTimeout(timer);
        pending.delete(id);
      }
    },
    async close() {
      // On a failed assertion, EOF/kill only the child this pipe launched.
      child.stdin.end();
      const timer = setTimeout(() => child.kill("SIGKILL"), 1500);
      try {
        await exited;
      } finally {
        clearTimeout(timer);
      }
    },
  };
}
