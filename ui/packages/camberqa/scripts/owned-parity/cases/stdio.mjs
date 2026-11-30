import { spawn } from "node:child_process";
import { closeSync, openSync } from "node:fs";

export function launch(binary, env, log) {
  const stderr = openSync(log, "wx", 0o600);
  let child;
  try {
    child = spawn(binary, [], { cwd: env.HOME, env, stdio: ["pipe", "pipe", stderr] });
  } finally {
    closeSync(stderr);
  }
  const closed = new Promise((resolve) => child.once("close", (code) => resolve(code)));
  const pending = new Map();
  const notifications = [];
  let bytes = Buffer.alloc(0);
  let sequence = 0;
  let failure;

  function fail(error) {
    failure ??= error;
    for (const { reject } of pending.values()) reject(failure);
    pending.clear();
  }
  function send(frame) {
    const body = Buffer.from(JSON.stringify({ jsonrpc: "2.0", ...frame }));
    child.stdin.write(Buffer.concat([Buffer.from(`Content-Length: ${body.length}\r\n\r\n`), body]));
  }
  child.on("error", fail);
  child.stdin.on("error", fail);
  child.on("close", (code, signal) => fail(Error(`Helper exited (${code ?? signal})`)));
  child.stdout.on("data", (buffer) => {
    bytes = Buffer.concat([bytes, buffer]);
    try {
      for (;;) {
        const end = bytes.indexOf("\r\n\r\n");
        if (end < 0) return;
        const length = Number(/Content-Length: (\d+)/i.exec(bytes.toString("ascii", 0, end))[1]);
        const next = end + 4 + length;
        if (bytes.length < next) return;
        const frame = JSON.parse(bytes.subarray(end + 4, next));
        bytes = bytes.subarray(next);
        if (frame.method) {
          const delivered = frame.method === "camber/primary/deliver" ? frame.params : frame;
          if (frame.id == null || frame.method === "camber/primary/deliver")
            notifications.push(delivered);
          if (frame.id != null) {
            if (frame.method === "camber/primary/deliver") send({ id: frame.id, result: {} });
            else
              send({
                id: frame.id,
                error: { code: -32601, message: "No headless host method: " + frame.method },
              });
          }
        } else {
          const waiter = pending.get(frame.id);
          if (frame.error) waiter?.reject(Error(JSON.stringify(frame.error)));
          else waiter?.resolve(frame.result);
        }
      }
    } catch (error) {
      fail(error);
    }
  });
  return {
    notifications,
    async call(method, params) {
      if (failure) throw failure;
      const id = ++sequence;
      let timeout;
      try {
        return await new Promise((resolve, reject) => {
          pending.set(id, { resolve, reject });
          timeout = setTimeout(() => reject(Error("Timed out: " + method)), 10000);
          send({ id, method, params });
        });
      } finally {
        pending.delete(id);
        clearTimeout(timeout);
      }
    },
    async close(graceful = false) {
      if (graceful && !failure) send({ method: "exit" });
      child.stdin.end();
      const kill = setTimeout(() => child.kill("SIGKILL"), 1500);
      try {
        return await closed;
      } finally {
        clearTimeout(kill);
      }
    },
  };
}
