# Orchestrating work with Camber

You are the coordinator. Workers do the edits; you plan, brief, verify and commit. Use `--help` for exact flags.

## Plan

- Split the work into packages with disjoint file ownership. Name an integrator package last that owns shared files (registrations, generated code, build files).
- Run every package as a Camber conversation, not as your own native subagent, so each can use a different agent and model.
- Pick the cheapest capable agent per package (`camber agents list`, `camber agents config options AGENT --workspace PATH`): a strong model for hard or cross-cutting work, cheaper ones for docs and mechanical changes. Check usage before launching and keep allowance for yourself.
- Work in a worktree off a branch, not the user's checkout.

## Brief each worker

Each brief is the worker's whole context. Include:
- goal, exclusive files, and what is already decided;
- rules: touch only your files, no commits, re-read before editing, no repo-wide formatters, nobody can answer questions so decide and record;
- exact verification commands (tests, lint, type check) and expected results;
- an output file for the hand-over (e.g. `/tmp/<task>/<id>.md`): what changed, results, open items. Long chat output gets truncated; files don't.

Write briefs to a file and pass `--text @file`. Give each conversation a clear name (`chat rename`) and a stable `--request-id`.

## Run

- Launch independent packages in parallel; start dependants only once the contract they need is written.
- Wait with a background loop polling `chat inspect --json` (status, `liveStatus.working`, `waitingForUser`), not by sleeping in the foreground. Background waits can be cut off; re-check status rather than assuming.
- To redirect a running worker use `chat steer`; to continue a finished one, `chat send`.
- A worker that needs an approval nobody can give is stuck: answer by steer or re-brief it.

## Verify and land

- Read every hand-over. Treat worker claims as unverified.
- Re-run the real checks yourself (the ones CI runs, including lint) before committing.
- One commit per package or phase, then archive finished conversations (`chat archive`).
- Report to the user: what landed, what you verified yourself versus what a worker reported, and what is still open.
