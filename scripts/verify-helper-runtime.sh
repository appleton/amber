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
# Reuse accepts the exact legacy four pairs or the exact current ten pairs.
# Publication always selects release mode, including when resuming a draft.
if [[ "${mode}" == published ]]; then
  mode=legacy
  current_assets=(camber-helper-linux-* camber-cli-*)
  if (( ${#current_assets[@]} > 0 )); then
    mode=release
  fi
fi

expected=(
  camber-helper-darwin-amd64
  camber-helper-darwin-arm64
  camber-mlx-sidecar-darwin-arm64
  camber-whisper-server-darwin-arm64
)
case "${mode}" in
  legacy) ;;
  macos|release)
    expected+=(camber-cli-darwin-amd64 camber-cli-darwin-arm64)
    if [[ "${mode}" == release ]]; then
      expected+=(camber-helper-linux-amd64 camber-helper-linux-arm64 camber-cli-linux-amd64 camber-cli-linux-arm64)
    fi
    ;;
  *) echo "Invalid helper runtime verification mode: ${mode}" >&2; exit 1 ;;
esac

if command -v sha256sum >/dev/null 2>&1; then
  hash=(sha256sum)
else
  hash=(shasum -a 256)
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
  if [[ "${mode}" != legacy && ( "${asset}" == camber-helper-* || "${asset}" == camber-cli-* ) ]]; then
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
