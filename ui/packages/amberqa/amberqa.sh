#!/usr/bin/env bash
# 🧵 AmberQA CLI — delegates to tsx for Node.js + TypeScript execution
set -euo pipefail

SELF="$0"
if [ -L "$SELF" ]; then SELF="$(readlink "$SELF")"; fi
PACKAGE_DIR="$(cd "$(dirname "$SELF")" && pwd)"

find_repo_package_dir() {
  local dir="$1" package
  while [ "$dir" != "/" ]; do
    # Use the caller's version even in worktrees from before the rename.
    for package in amberqa camberqa; do
      if [ -f "$dir/ui/packages/$package/src/cli.ts" ]; then
        printf '%s\n' "$dir/ui/packages/$package"
        return 0
      fi
    done
    dir="$(dirname "$dir")"
  done
  return 1
}

CALLER_CWD="$(pwd)"
if REPO_PACKAGE_DIR="$(find_repo_package_dir "$CALLER_CWD")"; then
  PACKAGE_DIR="$REPO_PACKAGE_DIR"
fi

CAMBERQA_CALLER_CWD="$CALLER_CWD" exec pnpm --dir "$PACKAGE_DIR" exec tsx "$PACKAGE_DIR/src/cli.ts" "$@"
