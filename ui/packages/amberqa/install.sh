#!/usr/bin/env bash
# Install amberqa skill for Claude Code and Codex, plus the `amberqa` CLI command
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "$0")" && pwd)"
REPO_ROOT="$(cd "$SCRIPT_DIR/../../../" && pwd)"
SKILL_SRC="$REPO_ROOT/.amber/skills/amberqa"
CLI_BIN="$SCRIPT_DIR/amberqa.sh"

if [ ! -f "$SKILL_SRC/SKILL.md" ]; then
  echo "Error: SKILL.md not found at $SKILL_SRC"
  exit 1
fi

install_link() {
  local source="$1" dest="$2"
  if [[ -e "$dest" && ! -L "$dest" ]]; then
    echo "Refusing to replace existing file or directory: $dest" >&2
    exit 1
  fi
  mkdir -p "$(dirname "$dest")"
  ln -sfn "$source" "$dest"
  echo "Installed: $dest"
}

install_link "$CLI_BIN" "$HOME/.local/bin/amberqa"

# Keep existing worktree scripts usable when upgrading this checkout.
legacy_cli="$HOME/.local/bin/camberqa"
if [[ -L "$legacy_cli" ]] && { [[ "$(readlink "$legacy_cli")" == "$REPO_ROOT/ui/packages/amberqa/amberqa.sh" ]] || [[ "$(readlink "$legacy_cli")" == "$REPO_ROOT/ui/packages/camberqa/camberqa.sh" ]]; }; then
  install_link "$CLI_BIN" "$legacy_cli"
fi

for agent in "$HOME/.claude" "$HOME/.codex"; do
  [[ -d "$agent" ]] || continue
  install_link "$SKILL_SRC" "$agent/skills/amberqa"

  # Only retire skill links installed by this checkout.
  legacy_skill="$agent/skills/camberqa"
  if [[ -L "$legacy_skill" ]]; then
    case "$(readlink "$legacy_skill")" in
      "$REPO_ROOT/.camber/skills/camberqa"|"$REPO_ROOT/.amber/skills/camberqa")
        unlink "$legacy_skill"
        ;;
    esac
  fi
done

# Remind user to add ~/.local/bin to PATH if not already there
if ! echo "$PATH" | tr ':' '\n' | grep -qx "$HOME/.local/bin"; then
  echo ""
  echo "Add ~/.local/bin to your PATH (if not already):"
  echo "  export PATH=\"\$HOME/.local/bin:\$PATH\""
fi
