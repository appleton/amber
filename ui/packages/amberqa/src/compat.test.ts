import { mkdirSync, mkdtempSync, readFileSync, realpathSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { expect, it } from "vitest";
import { sharedDirectory } from "./compat.js";

it("keeps an active legacy slot's files reachable under both names", () => {
  const root = mkdtempSync(join(tmpdir(), "amber-identity-"));
  try {
    const old = join(root, "camber");
    const current = join(root, "amber");
    mkdirSync(old);
    writeFileSync(join(old, "lease"), "existing instance");
    expect(sharedDirectory(current, old)).toBe(current);
    expect(realpathSync(current)).toBe(realpathSync(old));
    expect(readFileSync(join(current, "lease"), "utf8")).toBe("existing instance");
    writeFileSync(join(current, "new-lease"), "new instance");
    expect(readFileSync(join(old, "new-lease"), "utf8")).toBe("new instance");
  } finally {
    rmSync(root, { recursive: true, force: true });
  }
});
