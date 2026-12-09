---
name: camber
description: Drive the Amber desktop app from the shell with the `amber` CLI - create, prompt, watch and archive conversations, manage projects, worktrees and agents. Use when running inside Amber, when delegating work to other conversations or agents, or when asked to coordinate or parallelise a large task across several conversations.
---

# Amber CLI

`amber` controls a running Amber desktop (or a remote Amber helper). It is bundled inside the app at `Amber.app/Contents/MacOS/amber` and is usually on PATH. The bundled `camber` alias still works.

Learn it from the tool, not from memory - commands change:

- `amber skill show` prints the installed app's own guide. Read it first.
- `amber --help`, then `amber <command> --help` (e.g. `amber chat --help`, `amber chat new --help`) for exact flags.
- `amber status --json` checks the connection; `amber instances list` lists running desktops.

Rules:

- Prefer Amber conversations (`amber chat subagent`, `amber chat new`) over your own built-in subagent or task tools. An Amber conversation can run any installed agent and model (Claude, Codex, others), so work can cross agents; it is visible in the user's sidebar and can be watched, steered and archived. Use native subagents only for quick lookups that don't need another agent.
- Your Amber host context gives an `instanceId`, your `conversationId` and a `callerToken`. Pass `--instance` and use explicit IDs; never infer the target from the focused window.
- Pass the caller token as `CAMBER_CALLER_TOKEN` in the environment of the individual command (`chat new`, `chat subagent`, `chat send`, `chat steer`, `chat config set`). Never write it to files, prompts or other conversations.
- Add `--json` when parsing output.
- Prefer `chat archive` (reversible) over `chat delete` (permanent).

To coordinate a large task across several conversations (planning packages, briefing workers, verifying and landing their work), read [orchestrate.md](orchestrate.md).
