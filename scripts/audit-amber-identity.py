#!/usr/bin/env python3
"""Account for every retained Camber or Poolside name in source and paths."""

import argparse
import collections
import os
from pathlib import Path
import re
import subprocess

LEGACY = re.compile("camber|poolside", re.IGNORECASE)
ROOT = Path(__file__).resolve().parents[1]
SELF = Path(__file__).resolve().relative_to(ROOT).as_posix()
REPORT = "docs/amber-rename-audit.md"


def poolside_category(file, line, number, test_start):
    if file in {SELF, REPORT}:
        return "Audit contract"
    if file in {"LICENSE", "NOTICE.md", "README.md", "THIRD-PARTY-DEPENDENCIES.md", "go.mod", "go.sum"}:
        return "Third-party dependencies and original attribution"
    if file.startswith("docs/performance-audit"):
        return "Historical measurements"
    if file.endswith(("_test.go", ".test.ts", ".test.svelte", ".test.mjs", ".stories.svelte", ".fixture.svelte")) or (test_start and number >= test_start):
        return "Provider and compatibility fixtures"
    if file.startswith("ui/packages/amberqa/scripts/owned-parity/cases/") or file.endswith("acp/components/fixtures.ts"):
        return "Provider and compatibility fixtures"
    if file in {
        "docs/amber-rebrand.md", "docs/acp-agent-configuration.md",
        "docs/thick-helper/README.md", "pkg/amber-helper/README.md",
    }:
        return "Compatibility and historical documentation"
    if "_poolside" in line or file.endswith("acpproxy/session_management.go"):
        return "Poolside protocol extensions"
    if file in {
        ".gitignore", "pkg/common/userconfig/migrate.go", "pkg/common/userconfig/path.go",
        "ui/apps/desktop-assistant/src-tauri/src/config_directory.rs",
        "ui/apps/desktop-assistant/src-tauri/src/desktop_openers.rs",
        "ui/apps/desktop-assistant/src/rpc/compositeHost.ts",
        "ui/packages/features/src/acp/components/sidebar/desktopConversationSearchFileOpen.ts",
    }:
        return "Persisted storage and file-opener aliases"
    if file.endswith("list_skills.go"):
        return "Workspace skill and ignore aliases"
    if file.endswith(("internal/mcp/mcp.go", "secrets/amber_secret_store.go")):
        return "Persisted profiles and credentials"
    if file.endswith(("hostContext.ts", "claude_history.go")):
        return "Saved transcript markers"
    if "colorized" in line:
        return "Persisted browser state and markup"
    if file in {
        ".amber/skills/amberqa/SKILL.md",
        "pkg/amber-helper/internal/handler/acpnav/assistant_config.go",
        "pkg/amber-helper/internal/handler/acpnav/store.go",
        "pkg/amber-helper/internal/handler/acpproxy/process.go",
        "pkg/amber-helper/internal/handler/acpproxy/handler.go",
        "ui/packages/assistant/src/acp/MobileShell.svelte",
        "ui/packages/assistant/src/acp/runtime/ChatOnlyRuntime.svelte.ts",
        "ui/packages/features/src/acp/agentRequirements.ts",
        "ui/packages/features/src/acp/agentServers.ts",
        "ui/packages/features/src/acp/components/MobileConversationActions.svelte",
        "ui/packages/features/src/acp/components/UserMCPServersSection.svelte",
        "ui/packages/features/src/acp/features/MCPSettingsRepository.svelte.ts",
        "ui/packages/features/src/acp/owned/sessionProjection.svelte.ts",
    }:
        return "Poolside provider identity and behavior"
    return None


def category(file, line, number, test_start, match):
    if match[0].lower() == "poolside":
        return poolside_category(file, line, number, test_start)
    if file in {SELF, REPORT}:
        return "Audit contract"
    if file.startswith("docs/performance-audit") and file.endswith((".json", ".md")):
        return "Historical measurements"
    if file.endswith(("_test.go", ".test.ts", ".test.mjs")) or (test_start and number >= test_start):
        return "Compatibility regression fixtures"
    if file.endswith(".md"):
        if file in {
            "docs/amber-rebrand.md", "docs/coding-with-agents.md",
            "docs/remote-helper/SERVER.md", "docs/amber-cli-plan.md",
            "RELEASING.md", "ui/apps/desktop-assistant/README.md",
        }:
            return "Compatibility and historical documentation"
        return None
    if file.endswith("lib/src/storage/index.ts"):
        return "Persisted browser state and markup"
    if file.endswith("remoteaccess/amberqa.go"):
        return "Running QA and phone state aliases"
    if "legacySkillMarker" in line:
        return "Workspace skill and ignore aliases"
    if "ClientInfo.Name" in line:
        return "RPC and reserved metadata aliases"
    if file.endswith("Info.plist"):
        return "External bundle and OAuth registrations"
    left, right = line[:match.start()], line[match.end():]
    if re.search(r"(?:io\.github\.appleton\.)$", left) and not right.startswith(".remote-device"):
        return "External bundle and OAuth registrations"
    if left.endswith("github.com/appleton/") or left.endswith("github.com:appleton/") or left.endswith("appleton/"):
        return "Existing GitHub destinations and release gates"
    if right.startswith("://oauth/callback"):
        return "External bundle and OAuth registrations"
    if re.match(r"(?:QA)?_[A-Z0-9_]", right) and match[0] == "CAMBER":
        return "Environment input aliases"
    if file.endswith("identity.go") and ("LookupEnv" in line or '"CAMBER"' in line):
        return "Environment input aliases"
    if file.endswith("identity.rs") and 'format!("CAMBER' in line:
        return "Environment input aliases"
    if file.endswith("retire-legacy-daemon.sh") or ("ssh_setup/" in file and file.endswith(("inspect.sh", "inspect.rs", "steps.rs"))):
        return "Legacy daemon profiles and service retirement"
    if file in {"cmd/amber-helper/daemon.go", "ui/apps/desktop-assistant/src-tauri/src/remote/profiles.rs", "pkg/common/secrets/file_backend.go"}:
        return "Persisted profiles and credentials"
    if "hostContext" in file or "handoffContext" in file or file.endswith("claude_history.go"):
        return "Saved transcript markers"
    if file.endswith("viewportPreview.ts") or "colorized" in line:
        return "Persisted browser state and markup"
    if ".camber" in line or ('"camber"' in line and '"skills"' in line):
        return "Workspace skill and ignore aliases"
    if "amberqa/" in file or "amberqaBridge" in file or file.endswith("/src/main.ts") or "camberqa" in line.lower():
        return "Running QA and phone state aliases"
    if right.startswith("-writer-") or file in {"pkg/amber-cli/client.go", "ui/apps/desktop-assistant/src-tauri/src/control.rs"}:
        return "Live writer and control discovery aliases"
    if right.startswith("/") or right.startswith("-") and file.endswith(("identity.go", "identity.ts", "index.ts")):
        return "RPC and reserved metadata aliases"
    if file.endswith(("identity.go", "identity.rs")) or file.endswith("lib/src/identity/index.ts"):
        return "RPC and reserved metadata aliases"
    if file.endswith("deviceSession.ts") or file.endswith("remoteaccess/server.go") or file.endswith("remote/client.rs") or file.endswith("workspacegit/registry.go"):
        return "Phone recovery cookies, headers and fragments"
    if file.endswith("verify-helper-runtime.sh") or "copy-helper" in file or "remote-helper-manifest" in file or "ssh_setup/manifest.rs" in file or file.startswith(".github/workflows/"):
        return "Published legacy artifacts and source revisions"
    return None


def scan():
    files = subprocess.check_output(
        ["git", "ls-files", "--cached", "--others", "--exclude-standard", "-z"], cwd=ROOT
    ).decode().split("\0")
    rows, errors, paths, binaries = [], [], [], []
    for file in sorted(set(files) - {""}):
        path = ROOT / file
        if not path.is_file() and not path.is_symlink():
            continue
        if LEGACY.search(file):
            paths.append(file)
        data = os.readlink(path).encode() if path.is_symlink() else path.read_bytes()
        if not re.search(b"camber|poolside", data, re.IGNORECASE):
            continue
        try:
            lines = data.decode().splitlines()
        except UnicodeError:
            binaries.append(file)
            continue
        test_start = next((i for i, line in enumerate(lines, 1) if "#[cfg(test)]" in line), None)
        for number, line in enumerate(lines, 1):
            for match in LEGACY.finditer(line):
                kind = category(file, line, number, test_start, match)
                if kind is None:
                    errors.append(f"{file}:{number}: {line.strip()}")
                else:
                    rows.append((kind, file, number, match[0].lower()))
    return rows, errors, paths, binaries


def report(rows, paths, binaries):
    counts = collections.Counter(kind for kind, _, _, _ in rows)
    brands = collections.Counter(brand for _, _, _, brand in rows)
    files = collections.defaultdict(collections.Counter)
    for kind, file, _, _ in rows:
        files[file][kind] += 1
    lines = [
        "# Amber identity audit", "",
        "Generated with `python3 scripts/audit-amber-identity.py --write-report`.",
        "The scan checks case-insensitive Camber and Poolside matches in tracked contents,",
        "symlink targets and paths, including binary contents. Deleted paths are excluded.", "",
        f"- Matching paths: {len(paths)}.",
        f"- Binary files with matches: {len(binaries)}.",
        f"- Retained text matches: {len(rows)} across {len(files)} files.",
        f"- Camber occurrences: {brands['camber']}; Poolside occurrences: {brands['poolside']}.",
        "- Unaccounted matches: 0.", "",
        "These are compatibility aliases, external identities, actual Poolside provider",
        "or protocol names, and historical records. Host names use Amber.",
        "See [identity and compatibility](amber-rebrand.md)",
        "for the three external decisions and the storage/transport behavior.", "",
        "| Category | Occurrences |", "| --- | ---: |",
    ]
    lines += [f"| {kind} | {count} |" for kind, count in sorted(counts.items())]
    lines += ["", "## File accounting", "", "| File | Occurrences | Categories |", "| --- | ---: | --- |"]
    lines += [f"| `{file}` | {sum(kinds.values())} | {', '.join(sorted(kinds))} |" for file, kinds in sorted(files.items())]
    return "\n".join(lines) + "\n"


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--write-report", action="store_true")
    args = parser.parse_args()
    # Include the report's own fixed audit wording in its counts.
    if args.write_report and not (ROOT / REPORT).exists():
        (ROOT / REPORT).write_text("# Amber identity audit\n\nCase-insensitive Camber and Poolside audit.\n")
    for _ in range(2 if args.write_report else 1):
        rows, errors, paths, binaries = scan()
        if errors or paths or binaries:
            print("\n".join(errors + [f"Unrenamed path: {p}" for p in paths] + [f"Binary match: {p}" for p in binaries]))
            return 1
        if args.write_report:
            (ROOT / REPORT).write_text(report(rows, paths, binaries))
    print(f"Accounted for {len(rows)} matches; {len(paths)} matching paths; {len(binaries)} binary matches; no unaccounted matches.")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
