#!/usr/bin/env bash
# Run from src-tauri. The release workflow treats cache failures as misses.
set -euo pipefail

target=aarch64-apple-darwin
archive="$RUNNER_TEMP/rust-dependencies.tar.zst"

case "$1" in
  name)
    # Cargo build scripts can depend on native tools and absolute paths.
    inputs="$RUNNER_TEMP/rust-dependency-inputs"
    {
      cat Cargo.lock Cargo.toml
      rustc -vV
      cargo -V
      xcodebuild -version
      xcrun --sdk macosx --show-sdk-build-version
      echo "${ImageVersion:?} $PWD $target"
    } > "$inputs"
    key=$(shasum -a 256 "$inputs" | cut -d ' ' -f 1)
    echo "name=desktop-release-rust-v1-$key" >> "$GITHUB_OUTPUT"
    ;;
  restore)
    # An artifact name is public. Authenticate its producer using GitHub's
    # run metadata before downloading anything into the release job.
    api="repos/$GITHUB_REPOSITORY/actions"
    runs=$(gh api "$api/workflows/release-desktop-manual.yml/runs?branch=main&event=workflow_dispatch&status=success&per_page=100" \
      --jq '[.workflow_runs[] | {id, head_sha, repo: .head_repository.full_name}]')
    artifacts=$(gh api "$api/artifacts?name=$CACHE_NAME&per_page=100")
    producer=$(jq -r --argjson runs "$runs" --arg repo "$GITHUB_REPOSITORY" '
      [.artifacts[] | select(.expired == false) | .workflow_run.id] as $ids
      | first($runs[]
          | select(.repo == $repo and (.id | IN($ids[])))
          | [.id, .head_sha] | @tsv) // empty
    ' <<< "$artifacts")
    if [[ -z "$producer" ]]; then
      echo "No matching dependency archive from a successful desktop release."
      exit 0
    fi
    read -r run_id sha <<< "$producer"
    git merge-base --is-ancestor "$sha" origin/main
    [[ ! -e target ]]
    stage=$(mktemp -d "$PWD/.desktop-rust-restore.XXXXXX")
    trap 'rm -rf "$stage"' EXIT
    gh run download "$run_id" --repo "$GITHUB_REPOSITORY" --name "$CACHE_NAME" --dir "$stage"
    mkdir "$stage/target"
    zstd -dc "$stage/rust-dependencies.tar.zst" | tar -xf - -C "$stage/target"
    # Install only after extraction succeeds. A failed download/extraction
    # leaves Cargo a clean target directory for the normal build.
    mv "$stage/target" target
    echo "Restored release dependencies from run $run_id."
    echo "hit=true" >> "$GITHUB_OUTPUT"
    ;;
  pack)
    # The release bundles have already been uploaded. Let Cargo identify all
    # outputs of local packages, including build scripts and their OUT_DIR.
    packages=$(cargo metadata --locked --filter-platform "$target" --format-version 1 |
      jq -er '[.packages[] | select(.source == null) | .name] | unique | join("\n") | select(length > 0)')
    args=()
    while IFS= read -r package; do args+=(--package "$package"); done <<< "$packages"
    cargo clean --offline --release --target "$target" "${args[@]}"

    cd target
    # Cargo versions differ in how they lay out dependency intermediates.
    # Select only those directories, excluding bundles and top-level binaries.
    dirs=()
    for dir in {release,aarch64-apple-darwin/release}/{build,deps,.fingerprint}; do
      if [[ -d "$dir" ]]; then dirs+=("$dir"); fi
    done
    [[ ${#dirs[@]} -gt 0 ]]
    tar --format pax -cf - "${dirs[@]}" | zstd -T0 -1 -o "$archive"
    ;;
  *) exit 2 ;;
esac
