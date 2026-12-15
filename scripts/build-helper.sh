#!/usr/bin/env bash
# Build from the source checkout root. Omit the version for a local helper.
set -euo pipefail
output=${1:?usage: build-helper.sh <output> [version]}
version=${2:-}
export CGO_ENABLED=1
if [[ ${GOOS:-$(go env GOOS)} == darwin ]]; then
  # Pin both compilation and linking, including cached SQLite objects.
  export MACOSX_DEPLOYMENT_TARGET=14.4
  min_flag="-mmacosx-version-min=$MACOSX_DEPLOYMENT_TARGET"
  export CGO_CFLAGS="${CGO_CFLAGS:--O2 -g} $min_flag"
  export CGO_LDFLAGS="${CGO_LDFLAGS:--O2 -g} $min_flag"
fi

ldflags="-s -w"
if [[ -n "$version" ]]; then
  [[ "$version" =~ ^[a-zA-Z0-9][a-zA-Z0-9._/-]*$ ]] || { echo "Invalid version: $version" >&2; exit 1; }
  pkg=github.com/appleton/camber/pkg/common/version
  commit=$(git rev-parse HEAD)
  build_time=$(date -u +%Y%m%d.%H%M%S)
  ldflags+=" -X $pkg.Tag=$version -X $pkg.Commit=$commit -X $pkg.BuildTime=$build_time"
fi

go build -mod=readonly -buildvcs=false -tags=fts5 -trimpath -ldflags "$ldflags" -o "$output" ./cmd/amber-helper
