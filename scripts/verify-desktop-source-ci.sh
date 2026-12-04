#!/usr/bin/env bash
# Require CI results recorded on main for the source that will be published.
set -euo pipefail

sha="${1:?usage: verify-desktop-source-ci.sh <release-sha>}"
repo="${GITHUB_REPOSITORY:?GITHUB_REPOSITORY must be set}"

# A pending or cancelled duplicate does not supersede a completed result.
runs=$(gh api --method GET "repos/${repo}/actions/workflows/desktop-rust-ci.yml/runs" \
  -f branch=main -f head_sha="$sha" -F per_page=100)
run=$(jq -c --arg sha "$sha" --arg repo "$repo" '
  .workflow_runs
  | map(select(.head_sha == $sha and .head_branch == "main" and
      .head_repository.full_name == $repo and
      (.event == "push" or .event == "workflow_dispatch") and
      .status == "completed" and .conclusion != "cancelled"))
  | max_by(.run_number) // empty
' <<<"$runs")
if [[ -z "$run" ]]; then
  echo "No completed, non-cancelled desktop source CI run on main for $sha. Wait for CI or dispatch Desktop source CI on main, then retry the release." >&2
  exit 1
fi

run_url=$(jq -r '.html_url' <<<"$run")
if ! jq -e '.conclusion == "success"' <<<"$run" >/dev/null; then
  echo "Desktop source CI must finish successfully for $sha before release: $run_url" >&2
  exit 1
fi

run_id=$(jq -r '.id' <<<"$run")
# Failed-job reruns can leave a passing job in an earlier attempt. Take the
# latest execution of each required job for this run.
jobs=$(gh api --paginate --slurp --method GET "repos/${repo}/actions/runs/${run_id}/jobs" \
  -f filter=all -F per_page=100)
if ! jq -e '
  [.[].jobs[]] as $jobs
  | all(["Cargo test (macOS)", "Desktop typecheck (Linux)"][];
      . as $name | $jobs | map(select(.name == $name))
      | max_by([.run_attempt, .id]) | .conclusion == "success")
' <<<"$jobs" >/dev/null; then
  echo "Desktop source CI lacks a passing Rust test or desktop typecheck for $sha: $run_url" >&2
  exit 1
fi

echo "Using passing desktop source CI for $sha: $run_url"
