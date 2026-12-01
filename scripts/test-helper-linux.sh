#!/usr/bin/env bash
# Run from the checkout root on a Linux host with Go, GCC, Node, git and patch.
set -euo pipefail

test_dir=$(mktemp -d /tmp/camber-linux.XXXXXX)
trap 'rm -rf "$test_dir"' EXIT
# Keep the installed toolchain's module cache when isolating the helper's HOME.
GOMODCACHE=$(go env GOMODCACHE)
export GOMODCACHE
export HOME="$test_dir/home" XDG_STATE_HOME="$test_dir/state" XDG_CACHE_HOME="$test_dir/cache"
export XDG_CONFIG_HOME="$test_dir/config" XDG_DATA_HOME="$test_dir/data"
export CAMBER_ACP_NAV_DB_PATH="$test_dir/state/nav.db" CAMBER_CONTROL_DIR="$test_dir/control"
export CAMBER_ASSISTANT_CONFIG_PATH="$test_dir/config/assistant.json"
export CAMBER_REMOTE_ACCESS_STATE="$test_dir/state/remote.json" CAMBER_SECRET_STORE_DIR="$test_dir/state/secrets"
export CAMBER_HELPER_BIN="$test_dir/bin/camber-helper" CAMBER_CLI_BIN="$test_dir/bin/camber"
export CAMBER_OWNED_AGENT_BIN="$test_dir/bin/owned-agent"
export CGO_ENABLED=1 GOCACHE=/tmp/camber-gocache
export GIT_CONFIG_COUNT=1 GIT_CONFIG_KEY_0=commit.gpgsign GIT_CONFIG_VALUE_0=false
mkdir -m 700 "$HOME" "$XDG_STATE_HOME" "$XDG_CACHE_HOME" "$XDG_CONFIG_HOME" "$XDG_DATA_HOME" "$CAMBER_CONTROL_DIR" "$test_dir/bin"

go build -tags=fts5 -o "$test_dir/bin/" ./cmd/camber-helper ./cmd/camber ./pkg/camber-cli/testdata/owned-agent
go test -tags=fts5 -count=1 ./pkg/camber-helper/... ./pkg/camber-cli/... ./pkg/common/secrets
go test -tags=fts5,integration -count=1 ./pkg/camber-helper/internal/handler ./pkg/camber-cli
CAMBER_FIXTURE_HELPER_TEST=1 go test -tags=fts5 -count=1 ./pkg/camber-helper/internal/handler/ownedwriter ./pkg/camber-cli/testdata/owned-agent
