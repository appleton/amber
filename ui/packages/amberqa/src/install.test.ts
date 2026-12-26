import { execFileSync } from "node:child_process";
import { existsSync, mkdirSync, mkdtempSync, readlinkSync, rmSync, symlinkSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { fileURLToPath } from "node:url";
import { afterEach, beforeEach, expect, test } from "vitest";

const root = fileURLToPath(new URL("../../../../", import.meta.url));
const cli = join(root, "ui/packages/amberqa/amberqa.sh");
const skill = join(root, ".amber/skills/amberqa");
let home: string;

beforeEach(() => {
  home = mkdtempSync(join(tmpdir(), "amberqa-install-"));
  for (const dir of [".local/bin", ".claude/skills", ".codex/skills"]) {
    mkdirSync(join(home, dir), { recursive: true });
  }
});

afterEach(() => rmSync(home, { recursive: true, force: true }));

function install() {
  execFileSync(join(root, "ui/packages/amberqa/install.sh"), {
    env: { ...process.env, HOME: home },
  });
  expect(readlinkSync(join(home, ".local/bin/amberqa"))).toBe(cli);
  for (const agent of [".claude", ".codex"]) {
    expect(readlinkSync(join(home, agent, "skills/amberqa"))).toBe(skill);
  }
}

test("fresh installs only add amberqa and leave unrelated links alone", () => {
  const other = join(home, ".codex/skills/camberqa");
  symlinkSync("/other/checkout", other);
  install();
  expect(existsSync(join(home, ".local/bin/camberqa"))).toBe(false);
  expect(readlinkSync(other)).toBe("/other/checkout");
});

test("upgrades keep the old command working and retire this checkout's old skills", () => {
  const legacy = join(home, ".local/bin/camberqa");
  symlinkSync(join(root, "ui/packages/camberqa/camberqa.sh"), legacy);
  for (const [agent, previous] of [
    [".claude", ".camber"],
    [".codex", ".amber"],
  ] as const) {
    symlinkSync(join(root, previous, "skills/camberqa"), join(home, agent, "skills/camberqa"));
  }
  install();
  install();
  expect(readlinkSync(legacy)).toBe(cli);
  for (const agent of [".claude", ".codex"]) {
    expect(() => readlinkSync(join(home, agent, "skills/camberqa"))).toThrow(/ENOENT/);
  }
});
