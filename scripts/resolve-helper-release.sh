#!/usr/bin/env bash

# Accept the previous environment spelling for existing launch scripts.
if [ "${AMBER_HELPER_REPOSITORY+x}" != x ] && [ "${CAMBER_HELPER_REPOSITORY+x}" = x ]; then export AMBER_HELPER_REPOSITORY="${CAMBER_HELPER_REPOSITORY}"; fi
if [ "${AMBER_HELPER_VERSION+x}" != x ] && [ "${CAMBER_HELPER_VERSION+x}" = x ]; then export AMBER_HELPER_VERSION="${CAMBER_HELPER_VERSION}"; fi

# Resolve the highest published version in the independent helper/v* lineage.
# Set AMBER_HELPER_VERSION to pin an exact release for a reproducible local
# build or to test a specific helper. Legacy and Amber asset names share this lineage.

set -euo pipefail

helper_version="${AMBER_HELPER_VERSION:-}"
repository="${AMBER_HELPER_REPOSITORY:-appleton/amber}"

if [[ -n "${helper_version}" ]]; then
  [[ "${helper_version}" =~ ^helper/v[0-9]+\.[0-9]+\.[0-9]+$ ]] || {
    echo "AMBER_HELPER_VERSION must look like helper/v1.2.3" >&2
    exit 1
  }
  printf '%s\n' "${helper_version}"
  exit 0
fi

helper_version=$(gh release list \
  --repo "${repository}" \
  --limit 1000 \
  --json tagName,isDraft \
  --jq '
    [
      .[]
      | select(
          .isDraft == false and
          (.tagName | test("^helper/v[0-9]+\\.[0-9]+\\.[0-9]+$"))
        )
    ]
    | max_by(
        .tagName
        | ltrimstr("helper/v")
        | split(".")
        | map(tonumber)
      )
    | .tagName // ""
  ')

[[ -n "${helper_version}" ]] || {
  echo "No published helper/v* release exists in ${repository}" >&2
  exit 1
}
printf '%s\n' "${helper_version}"
