import { execFileSync, spawnSync } from "node:child_process";
import { chmodSync, copyFileSync, mkdirSync, mkdtempSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { dirname, resolve } from "node:path";
import { fileURLToPath } from "node:url";

import { afterEach, beforeEach, describe, expect, it } from "vitest";

interface HelperPlan {
  action: "release" | "resume" | "reuse";
  version: string;
  tag: string;
  tagAnnotation: string;
  sourceSha: string;
  previousTag: string | null;
  published: boolean;
}

const script = resolve(dirname(fileURLToPath(import.meta.url)), "find-version.ts");
const tsx = resolve(dirname(fileURLToPath(import.meta.url)), "../node_modules/.bin/tsx");

function git(repo: string, ...args: string[]): string {
  return execFileSync("git", args, { cwd: repo, encoding: "utf8" }).trim();
}

function plan(repo: string, { ref = "HEAD", published = false } = {}): HelperPlan {
  const result = spawnSync(tsx, [script, "plan-helper", "--ref", ref, "--main-ref", "HEAD"], {
    cwd: repo,
    encoding: "utf8",
    env: {
      ...process.env,
      FORCE_COLOR: "0",
      HELPER_RELEASE_PUBLISHED: String(published),
      PATH: `${resolve(repo, "bin")}:${process.env.PATH ?? ""}`,
    },
  });
  if (result.status !== 0) {
    throw new Error(result.stderr || `helper release planner exited ${result.status}`);
  }
  return JSON.parse(result.stdout);
}

function commitFile(repo: string, file: string, content: string): string {
  const path = resolve(repo, file);
  mkdirSync(dirname(path), { recursive: true });
  writeFileSync(path, content);
  git(repo, "add", ".");
  git(repo, "commit", "-m", `Update ${file}`);
  return git(repo, "rev-parse", "HEAD");
}

describe("helper release planning", () => {
  let repo: string;

  beforeEach(() => {
    repo = mkdtempSync(resolve(tmpdir(), "helper-release-"));
    mkdirSync(resolve(repo, "bin"));
    writeFileSync(
      resolve(repo, "bin/gh"),
      `#!/bin/sh
test "\${HELPER_RELEASE_PUBLISHED:-}" = "true" && printf 'false\\n'
`,
    );
    chmodSync(resolve(repo, "bin/gh"), 0o755);
    git(repo, "init", "--initial-branch=main");
    git(repo, "config", "user.name", "Release Test");
    git(repo, "config", "user.email", "release-test@example.com");
    git(repo, "config", "commit.gpgsign", "false");
    copyFileSync(resolve(dirname(script), "../projects.yml"), resolve(repo, "projects.yml"));
    commitFile(repo, "pkg/camber-helper/icon.go", "first");
    git(repo, "tag", "helper/v0.0.9");
  });

  afterEach(() => {
    rmSync(repo, { recursive: true, force: true });
  });

  it("increments the independent helper patch lineage", () => {
    commitFile(repo, "pkg/camber-helper/icon.go", "new helper code");
    expect(plan(repo)).toMatchObject({
      action: "release",
      version: "0.0.10",
      tag: "helper/v0.0.10",
      previousTag: "helper/v0.0.9",
      published: false,
    });
  });

  it("resumes an unpublished tag for the same source", () => {
    commitFile(repo, "pkg/camber-helper/icon.go", "new helper code");
    const initial = plan(repo);
    git(repo, "tag", "--annotate", initial.tag, "--message", initial.tagAnnotation);
    commitFile(repo, "ui/apps/desktop-assistant/view.ts", "new desktop code");

    expect(plan(repo)).toMatchObject({
      action: "resume",
      version: "0.0.10",
      tag: "helper/v0.0.10",
      sourceSha: initial.sourceSha,
      published: false,
    });
  });

  it("reuses the published helper after desktop and documentation changes", () => {
    const sourceSha = git(repo, "rev-parse", "HEAD");
    commitFile(repo, "ui/apps/desktop-assistant/view.ts", "new desktop code");
    commitFile(repo, "README.md", "new documentation");

    expect(plan(repo, { published: true })).toMatchObject({
      action: "reuse",
      version: "0.0.9",
      tag: "helper/v0.0.9",
      sourceSha,
      published: true,
    });
  });

  it.each([
    "ui/apps/mobile-remote/main.ts",
    "ui/packages/features/src/acp/hostRpc.ts",
    "cmd/camber/main.go",
    "cmd/camber-mlx-sidecar/scripts/build.sh",
    "pkg/camber-cli/cli.go",
    "scripts/build-linux-helper-runtime.sh",
    ".github/workflows/helper-build.yml",
  ])("bumps the helper when %s changes", (path) => {
    const sourceSha = commitFile(repo, path, "changed");
    expect(plan(repo, { published: true })).toMatchObject({
      action: "release",
      version: "0.0.10",
      sourceSha,
    });
  });

  it("reuses a helper when the release trees have identical runtime inputs", () => {
    commitFile(repo, "pkg/camber-helper/icon.go", "new helper code");
    commitFile(repo, "pkg/camber-helper/icon.go", "first");
    expect(plan(repo, { published: true })).toMatchObject({
      action: "reuse",
      version: "0.0.9",
    });
  });

  it("keeps an older desktop retry on the helper from its source history", () => {
    const ref = commitFile(repo, "ui/apps/desktop-assistant/view.ts", "original desktop code");
    commitFile(repo, "pkg/camber-helper/icon.go", "new helper code");
    git(repo, "tag", "helper/v0.0.10");
    expect(plan(repo, { ref, published: true })).toMatchObject({
      action: "reuse",
      version: "0.0.9",
    });
  });
});
