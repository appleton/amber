// On the first launch exercise the scripted login and intentional exit. After
// that exit, the normal history-backed fixture accepts real reconnect traffic.
import { spawn } from "node:child_process";
import { existsSync, writeFileSync } from "node:fs";
import { join } from "node:path";
import { fileURLToPath } from "node:url";

const [fixture, gates, ...args] = process.argv.slice(2);
const exited = join(gates, "fixture-exited");
const script = fileURLToPath(new URL("./6J-login.json", import.meta.url));
const scripted = !existsSync(exited);
const child = spawn(fixture, [...args, ...(scripted ? ["--scenario", script] : [])], {
  stdio: "inherit",
});
for (const signal of ["SIGTERM", "SIGINT"]) process.on(signal, () => child.kill(signal));
child.on("exit", (code) => {
  if (scripted && code === 17) writeFileSync(exited, "", { flag: "wx" });
  process.exitCode = code ?? 1;
});
