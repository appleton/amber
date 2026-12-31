#!/usr/bin/env bash

# Accept the previous environment spelling for existing launch scripts.
if [ "${AMBER_RUNTIME_BUILD_DIR+x}" != x ] && [ "${CAMBER_RUNTIME_BUILD_DIR+x}" = x ]; then export AMBER_RUNTIME_BUILD_DIR="${CAMBER_RUNTIME_BUILD_DIR}"; fi
# Build the macOS assets for a development helper runtime from a clean source commit.
# Developer ID signing/notarization is performed separately for public distribution.
set -euo pipefail
version="${1:?usage: build-macos-helper-runtime.sh <M.m.p> <output-directory>}"
output="${2:?usage: build-macos-helper-runtime.sh <M.m.p> <output-directory>}"
[[ "$version" =~ ^[0-9]+\.[0-9]+\.[0-9]+$ ]] || { echo "Invalid version" >&2; exit 1; }
[[ "$(uname -s)/$(uname -m)" == Darwin/arm64 ]] || { echo "Build on Apple Silicon macOS" >&2; exit 1; }
root="$(git rev-parse --show-toplevel)"
cd "$root"
[[ -z "$(git status --porcelain)" ]] || { echo "Commit source changes before building a release" >&2; exit 1; }
source_sha="$(git rev-parse HEAD)"
mkdir -p "$output"
output="$(cd "$output" && pwd)"
[[ -z "$(ls -A "$output")" ]] || { echo "Use an empty output directory" >&2; exit 1; }
build_dir="${AMBER_RUNTIME_BUILD_DIR:-$(mktemp -d)}"
mkdir -p "$build_dir"
pnpm -F @amber/mobile-remote embed
for arch in arm64 amd64; do
  name="amber-helper-darwin-$arch"
  GOARCH="$arch" scripts/build-helper.sh "$build_dir/$name" "$version"
  codesign --force --sign - "$build_dir/$name"
  tar -C "$build_dir" -czf "$output/$name.tar.gz" "$name"

  name="amber-cli-darwin-$arch"
  CGO_ENABLED=0 GOOS=darwin GOARCH="$arch" go build -trimpath -ldflags '-s -w' \
    -o "$build_dir/$name" ./cmd/amber
  codesign --force --sign - "$build_dir/$name"
  tar -C "$build_dir" -czf "$output/$name.tar.gz" "$name"
done
whisper_revision=f049fff95a089aa9969deb009cdd4892b3e74916
if [[ ! -d "$build_dir/whisper.cpp/.git" ]]; then
  git clone https://github.com/ggml-org/whisper.cpp.git "$build_dir/whisper.cpp"
fi
git -C "$build_dir/whisper.cpp" checkout --detach "$whisper_revision"
git -C "$build_dir/whisper.cpp" diff --quiet HEAD
cmake -S "$build_dir/whisper.cpp" -B "$build_dir/whisper.cpp/build" \
  -DCMAKE_BUILD_TYPE=Release -DBUILD_SHARED_LIBS=OFF -DGGML_NATIVE=OFF \
  -DGGML_METAL_EMBED_LIBRARY=ON -DWHISPER_BUILD_TESTS=OFF -DWHISPER_BUILD_EXAMPLES=ON
cmake --build "$build_dir/whisper.cpp/build" --config Release -j 4 --target whisper-server
cp "$build_dir/whisper.cpp/build/bin/whisper-server" "$build_dir/amber-whisper-server-darwin-arm64"
codesign --force --sign - "$build_dir/amber-whisper-server-darwin-arm64"
tar -C "$build_dir" -czf "$output/amber-whisper-server-darwin-arm64.tar.gz" amber-whisper-server-darwin-arm64
for archive in "$output"/*.tar.gz; do
  (cd "$output" && shasum -a 256 "$(basename "$archive")") > "${archive%.tar.gz}.checksum"
done
bash scripts/verify-helper-runtime.sh "$output" macos
echo "Built macOS assets for helper/v$version from $source_sha (ad-hoc signed)"
