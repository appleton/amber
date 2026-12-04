---
name: camber
description: Drive the Camber desktop app from the shell with the `camber` CLI - create, prompt, watch and archive conversations, manage projects, worktrees and agents. Use when running inside Camber, when delegating work to other conversations or agents, or when asked to coordinate or parallelise a large task across several conversations.
---

# Camber CLI

`camber` controls a running Camber desktop (or a remote Camber helper). It is bundled inside the app at `Camber.app/Contents/MacOS/camber` and is usually on PATH.

Learn it from the tool, not from memory - commands change:

- `camber skill show` prints the installed app's own guide. Read it first.
- `camber --help`, then `camber <command> --help` (e.g. `camber chat --help`, `camber chat new --help`) for exact flags.
- `camber status --json` checks the connection; `camber instances list` lists running desktops.

Rules:

- Prefer Camber conversations (`camber chat subagent`, `camber chat new`) over your own built-in subagent or task tools. A Camber conversation can run any installed agent and model (Claude, Codex, others), so work can cross agents; it is visible in the user's sidebar and can be watched, steered and archived. Use native subagents only for quick lookups that don't need another agent.
- Your Camber host context gives an `instanceId`, your `conversationId` and a `callerToken`. Pass `--instance` and use explicit IDs; never infer the target from the focused window.
- Pass the caller token as `CAMBER_CALLER_TOKEN` in the environment of the individual command (`chat new`, `chat subagent`, `chat send`, `chat steer`, `chat config set`). Never write it to files, prompts or other conversations.
- Add `--json` when parsing output.
- Prefer `chat archive` (reversible) over `chat delete` (permanent).

To coordinate a large task across several conversations (planning packages, briefing workers, verifying and landing their work), read [orchestrate.md](orchestrate.md).
