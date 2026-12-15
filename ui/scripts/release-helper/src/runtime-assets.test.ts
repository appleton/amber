import { execFileSync, spawnSync } from "node:child_process";
import { createHash } from "node:crypto";
import { mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { fileURLToPath } from "node:url";

import { afterEach, beforeEach, describe, expect, it } from "vitest";

const verifier = fileURLToPath(
  new URL("../../../../scripts/verify-helper-runtime.sh", import.meta.url),
);
const legacy = ["helper-darwin-amd64", "helper-darwin-arm64", "whisper-server-darwin-arm64"];
const macos = [...legacy, "cli-darwin-amd64", "cli-darwin-arm64"];
const full = [
  ...macos,
  "helper-linux-amd64",
  "helper-linux-arm64",
  "cli-linux-amd64",
  "cli-linux-arm64",
];

describe("helper runtime assets", () => {
  let directory: string;
  let assets: string;

  beforeEach(() => {
    directory = mkdtempSync(join(tmpdir(), "helper-runtime-"));
    assets = join(directory, "assets");
    mkdirSync(assets);
  });

  afterEach(() => rmSync(directory, { recursive: true, force: true }));

  function addAssets(prefix: string, targets: string[]) {
    for (const target of targets) {
      const binary = `${prefix}-${target}`;
      const archive = `${binary}.tar.gz`;
      const archivePath = join(assets, archive);
      writeFileSync(join(directory, binary), "fixture");
      execFileSync("tar", ["-czf", archivePath, "-C", directory, binary]);
      const checksum = createHash("sha256").update(readFileSync(archivePath)).digest("hex");
      writeFileSync(join(assets, `${binary}.checksum`), `${checksum}  ${archive}\n`);
    }
  }

  function verify(mode: string) {
    return spawnSync("bash", [verifier, assets, mode], { encoding: "utf8" });
  }

  it.each([legacy, full].map((targets) => ({ targets, count: targets.length + 1 })))(
    "accepts $count Camber pairs only for published reuse",
    ({ targets }) => {
      addAssets("camber", [...targets, "mlx-sidecar-darwin-arm64"]);
      const published = verify("published");
      expect(published.status, published.stderr).toBe(0);
      expect(verify("release").status).toBe(1);
    },
  );

  it("accepts the complete Amber release in both modes", () => {
    addAssets("amber", full);
    for (const mode of ["published", "release"]) {
      const result = verify(mode);
      expect(result.status, result.stderr).toBe(0);
    }
  });

  it("verifies the old Amber MLX pair for published reuse", () => {
    addAssets("amber", full);
    addAssets("amber", ["mlx-sidecar-darwin-arm64"]);
    const published = verify("published");
    expect(published.status, published.stderr).toBe(0);
    expect(verify("release").status).toBe(1);
    rmSync(join(assets, "amber-mlx-sidecar-darwin-arm64.checksum"));
    expect(verify("published").status).toBe(1);
  });

  it("accepts the macOS-only Amber development build only in macos mode", () => {
    addAssets("amber", macos);
    const result = verify("macos");
    expect(result.status, result.stderr).toBe(0);
    expect(verify("published").status).toBe(1);
    expect(verify("release").status).toBe(1);
  });

  it("rejects incomplete or mixed release sets", () => {
    addAssets("amber", full.slice(0, -1));
    for (const mode of ["published", "release"]) expect(verify(mode).status).toBe(1);
    addAssets("camber", full.slice(-1));
    for (const mode of ["published", "release"]) expect(verify(mode).status).toBe(1);
    addAssets("amber", full.slice(-1));
    for (const mode of ["published", "release"]) expect(verify(mode).status).toBe(1);
  });
});
