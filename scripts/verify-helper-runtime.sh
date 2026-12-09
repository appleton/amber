#!/usr/bin/env bash

# Verify the complete, immutable helper runtime asset set downloaded from or
# about to be uploaded to a helper/v* GitHub release.

set -euo pipefail

runtime_dir="${1:?usage: verify-helper-runtime.sh <runtime-directory> [published|release|macos]}"
mode="${2:-published}"
[[ -d "${runtime_dir}" ]] || {
  echo "Helper runtime directory does not exist: ${runtime_dir}" >&2
  exit 1
}
cd "${runtime_dir}"

shopt -s nullglob dotglob
all_files=(*)
prefix=amber
layout=full
case "$mode" in
  published|legacy)
    amber_assets=(amber-*)
    if [[ "$mode" == legacy || "${#amber_assets[@]}" -eq 0 ]]; then
      prefix=camber
      linux_or_cli=(camber-helper-linux-* camber-cli-*)
      if [[ "${#linux_or_cli[@]}" -eq 0 ]]; then
        layout=legacy
      fi
    fi
    ;;
  release) ;;
  macos) layout=macos ;;
  *) echo "Invalid helper runtime verification mode: ${mode}" >&2; exit 1 ;;
esac

expected=(
  "$prefix-helper-darwin-amd64"
  "$prefix-helper-darwin-arm64"
  "$prefix-whisper-server-darwin-arm64"
)
if [[ "$layout" != legacy ]]; then
  expected+=("$prefix-cli-darwin-amd64" "$prefix-cli-darwin-arm64")
fi
if [[ "$layout" == full ]]; then
  expected+=("$prefix-helper-linux-amd64" "$prefix-helper-linux-arm64"
             "$prefix-cli-linux-amd64" "$prefix-cli-linux-arm64")
fi

if command -v sha256sum >/dev/null 2>&1; then
  hash=(sha256sum)
else
  hash=(shasum -a 256)
fi

# Helper releases published before local inference was removed also carry the
# MLX sidecar. Desktop releases may still pin those immutable tags, so accept
# that pair when both files are present and verify it like the others.
legacy_mlx="$prefix-mlx-sidecar-darwin-arm64"
if [[ "$mode" == published || "$mode" == legacy ]]; then
  if [[ -e "$legacy_mlx.tar.gz" || -e "$legacy_mlx.checksum" ]]; then
    expected+=("$legacy_mlx")
  fi
fi

for asset in "${expected[@]}"; do
  archive="${asset}.tar.gz"
  checksum="${asset}.checksum"
  for path in "${archive}" "${checksum}"; do
    [[ -f "${path}" && ! -L "${path}" && -s "${path}" ]] || {
      echo "Missing or invalid helper runtime asset: ${path}" >&2
      exit 1
    }
  done
  if ! "${hash[@]}" "${archive}" | cmp -s "${checksum}" -; then
    echo "Invalid checksum for ${archive}: ${checksum}" >&2
    exit 1
  fi
  if [[ "$layout" != legacy && ( "$asset" == "$prefix-helper-"* || "$asset" == "$prefix-cli-"* ) ]]; then
    members=$(tar -tzf "${archive}")
    listing=$(tar -tvzf "${archive}")
    [[ "${members}" == "${asset}" && "${listing}" == -* ]] || {
      echo "Expected exactly one regular file named ${asset} in ${archive}" >&2
      exit 1
    }
  fi
  echo "${archive}: OK"
done

[[ "${#all_files[@]}" == "$((2 * ${#expected[@]}))" ]] || {
  echo "Unexpected helper runtime asset set." >&2
  for file in "${all_files[@]}"; do
    printf '%s\n' "${file}" >&2
  done
  exit 1
}
