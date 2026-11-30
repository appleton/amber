// CamberQA's allocator can reclaim an old lock. The parity runner only uses a
// previously empty slot and fails if another launch claimed it between builds.
import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";
import { createHash } from "node:crypto";
import {
  existsSync,
  mkdirSync,
  readFileSync,
  readdirSync,
  realpathSync,
  unlinkSync,
  writeFileSync,
} from "node:fs";
import { basename, join } from "node:path";

// WKWebView's default data store can survive the disposable app process.
// Keep each build's layout/history independent, including across a reload.
export function privateWebviewStore(profilePath) {
  return Array.from(createHash("sha256").update(profilePath).digest().subarray(0, 16));
}

function managedFiles(dir, slot) {
  if (!existsSync(dir)) return [];
  return readdirSync(dir).filter((name) => name.endsWith(`-s${slot}.json`));
}

export function claimSlot(worktree, preferred, base = "/tmp") {
  const locks = join(base, "camber-worktree-slots");
  const managed = join(base, "camberqa-managed");
  const id = basename(worktree);
  mkdirSync(locks, { recursive: true });
  for (const slot of preferred ? [preferred] : [1, 2, 3, 4, 5, 6, 7, 8]) {
    assert(Number.isInteger(slot) && slot > 0 && slot <= 8);
    const lock = join(locks, `slot-${slot}.lock`);
    if (
      managedFiles(managed, slot).length ||
      existsSync(join(base, `camberqa-server-${9505 + 10 * slot}.json`))
    )
      continue;
    try {
      writeFileSync(
        lock,
        JSON.stringify({ id, pid: process.pid, claimedAt: new Date().toISOString() }),
        { flag: "wx", mode: 0o600 },
      );
    } catch (error) {
      if (error.code === "EEXIST") continue;
      throw error;
    }
    function verify() {
      assert.equal(JSON.parse(readFileSync(lock)).id, id, "Slot ownership changed");
      for (const file of managedFiles(managed, slot)) {
        const cwd = realpathSync(JSON.parse(readFileSync(join(managed, file))).cwd);
        assert(
          cwd === worktree || cwd.startsWith(worktree + "/"),
          `Foreign service in slot ${slot}`,
        );
      }
    }
    function running() {
      verify();
      const info = JSON.parse(readFileSync(join(worktree, ".worktree-env.json")));
      assert.equal(info.slot, slot);
      assert.equal(info.id, id);
      assert.equal(info.ports.desktopCamberQA, 9505 + 10 * slot);
      assert.equal(
        realpathSync(JSON.parse(readFileSync(join(managed, `desktop-s${slot}.json`))).cwd),
        worktree,
      );
      return info;
    }
    function release() {
      verify();
      assert.equal(managedFiles(managed, slot).length, 0, "Slot still has managed services");
      unlinkSync(lock);
    }
    return { slot, verify, running, release, lock };
  }
  throw new Error(`No empty CamberQA slot available${preferred ? " at " + preferred : ""}`);
}

// CamberQA also cleans up unmanaged macOS Tauri process groups on up/down.
// Check the same config marker before allowing that cleanup to run.
export function verifyDesktopProcesses(slot, worktree) {
  if (process.platform !== "darwin") return;
  const rows = execFileSync("ps", ["axo", "pid=,command="], {
    encoding: "utf8",
    maxBuffer: 16 * 1024 * 1024,
  });
  for (const row of rows.split("\n")) {
    const config = row.match(/\/[^ ]*camberqa-tauri-[^ ]+\.json/)?.[0];
    if (!config || !existsSync(config)) continue;
    let productName;
    try {
      ({ productName } = JSON.parse(readFileSync(config)));
    } catch {
      // CamberQA also ignores configs that cannot be parsed.
      continue;
    }
    if (!productName?.includes(`s${slot} `)) continue;
    const pid = row.trim().split(/\s+/, 1)[0];
    const paths = execFileSync("lsof", ["-a", "-p", pid, "-d", "cwd", "-Fn"], {
      encoding: "utf8",
    }).split("\n");
    assert(
      paths.some((path) => path === `n${worktree}` || path.startsWith(`n${worktree}/`)),
      `Foreign unmanaged desktop in slot ${slot}`,
    );
  }
}
