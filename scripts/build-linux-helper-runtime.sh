#!/usr/bin/env bash
# Run from the source checkout root with Docker. Embed the mobile UI first.
set -euo pipefail

usage='usage: build-linux-helper-runtime.sh <version> <amd64|arm64> <output-directory>'
version="${1:?$usage}"
arch="${2:?$usage}"
output="${3:?$usage}"
[[ "$version" =~ ^[a-zA-Z0-9][a-zA-Z0-9._/-]*$ ]] || { echo "Invalid version: $version" >&2; exit 1; }
[[ "$arch" == amd64 || "$arch" == arm64 ]] || { echo "Invalid architecture: $arch" >&2; exit 1; }

root=$(git rev-parse --show-toplevel)
source_sha=$(git -C "$root" rev-parse HEAD)
build_time=$(date -u +%Y-%m-%dT%H:%M:%SZ)
test -s "$root/pkg/camber-helper/internal/handler/remoteaccess/webui/dist/index.html.gz"
mkdir -p "$output"
output=$(cd "$output" && pwd)

docker run --rm -i --platform "linux/$arch" \
  --volume "$root:/src:ro" --volume "$output:/out" --workdir /src \
  debian:bullseye bash -s -- "$version" "$arch" "$source_sha" "$build_time" <<'CONTAINER'
set -euo pipefail
version=$1
arch=$2
source_sha=$3
build_time=$4

# Bullseye and its final security updates are served by the Debian archive.
cat >/etc/apt/sources.list <<'APT'
deb http://archive.debian.org/debian bullseye main
deb http://archive.debian.org/debian-security bullseye-security main
APT
apt-get -o APT::Update::Error-Mode=any update
apt-get install -y --no-install-recommends ca-certificates curl gcc git libc6-dev
go_version=$(awk '$1 == "golang" {print $2}' .tool-versions)
[[ "$go_version" =~ ^[0-9]+\.[0-9]+\.[0-9]+$ ]]
curl --fail --silent --show-error --location --retry 3 \
  "https://go.dev/dl/go${go_version}.linux-${arch}.tar.gz" | tar -xz -C /usr/local
export PATH="/usr/local/go/bin:$PATH" GOTOOLCHAIN=local
export CGO_ENABLED=1 GOOS=linux GOARCH="$arch"
go version

helper="camber-helper-linux-$arch"
cli="camber-cli-linux-$arch"
build_dir=$(mktemp -d)
version_package=github.com/appleton/camber/pkg/common/version
go build -buildvcs=false -tags=fts5 -trimpath \
  -ldflags "-s -w -X $version_package.Tag=$version -X $version_package.Commit=$source_sha -X $version_package.BuildTime=$build_time" \
  -o "$build_dir/$helper" ./cmd/camber-helper
# Match the desktop CLI's build flags and tags. Linux release binaries use
# external linking to depend on the same glibc baseline as the helper.
go build -buildvcs=false -trimpath -ldflags '-s -w -linkmode=external' -o "$build_dir/$cli" ./cmd/camber

cd /out
for binary in "$helper" "$cli"; do
  archive="$binary.tar.gz"
  tar -C "$build_dir" -czf "$archive" "$binary"
  sha256sum "$archive" > "$binary.checksum"
done
CONTAINER
