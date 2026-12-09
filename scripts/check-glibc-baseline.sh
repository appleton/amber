#!/usr/bin/env bash
# Requires GNU objdump and sort from a Linux host.
set -euo pipefail

binary="${1:?usage: check-glibc-baseline.sh <binary> [maximum-version]}"
baseline="${2:-2.31}"
[[ "$baseline" =~ ^[0-9]+\.[0-9]+(\.[0-9]+)?$ ]] || {
  echo "Invalid glibc baseline: $baseline" >&2
  exit 1
}

symbols=$(LC_ALL=C objdump -T -- "$binary")
highest=$(awk '/[[:space:]]\*UND\*[[:space:]]/ && match($0, /GLIBC_[0-9]+(\.[0-9]+)+/) {
  print substr($0, RSTART + 6, RLENGTH - 6)
}' <<< "$symbols" | LC_ALL=C sort -V | tail -n 1)
[[ -n "$highest" ]] || {
  echo "$binary has no versioned glibc imports" >&2
  exit 1
}

maximum=$(printf '%s\n' "$highest" "$baseline" | LC_ALL=C sort -V | tail -n 1)
[[ "$maximum" == "$baseline" ]] || {
  echo "$binary requires GLIBC_$highest, above the GLIBC_$baseline baseline" >&2
  exit 1
}
echo "$binary requires GLIBC_$highest (baseline GLIBC_$baseline)"
