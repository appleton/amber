---
name: amber
description: Drive the Amber desktop app from the shell with the `amber` CLI - create, prompt, watch and archive conversations, manage projects, worktrees and agents. Use when running inside Amber, when delegating work to other conversations or agents, or when asked to coordinate or parallelise a large task across several conversations.
---

# Amber CLI

`amber` controls a running Amber desktop (or a remote Amber helper). It is bundled inside the app at `Amber.app/Contents/MacOS/amber` and is usually on PATH.

Learn it from the tool, not from memory - commands change:

- `amber skill show` prints the installed app's own guide. Read it first.
- `amber --help`, then `amber <command> --help` (e.g. `amber chat --help`, `amber chat new --help`) for exact flags.
- `amber status --json` checks the connection; `amber instances list` lists running desktops.

## Where to start work

Treat “spawn a workspace to fix this” as a request to start the fix in a conversation under the new workspace. The user doesn't have to ask for a conversation separately.

- For a new workspace and task, use `amber chat new --project ROOT --new-worktree NAME --text TASK` in one call. Use the registered root project for `ROOT`.
- If the workspace already exists, continue its conversation for the task if there is one. Otherwise use `amber chat new --workspace PATH --text TASK`.
- Use `amber worktrees create` for setup alone. Changing directories leaves the conversation in its original workspace.
- Use `amber chat subagent` for a subtask in your own workspace. It nests under the current conversation and is archived with it.

Explain what “this” refers to in the task prompt. Include relevant decisions, constraints and how to verify the result. Leave implementation and testing to the workspace conversation. After `chat new`, check the returned `conversation.workspacePath` and `turnId` and tell the user where the task started. If the handoff fails, investigate it without taking over the work here.

## CLI rules

- Prefer Amber conversations (`amber chat subagent`, `amber chat new`) over your own built-in subagent or task tools. An Amber conversation can run any installed agent and model (Claude, Codex, others), so work can cross agents; it is visible in the user's sidebar and can be watched, steered and archived. Use native subagents only for quick lookups that don't need another agent.
- Your Amber host context gives an `instanceId`, your `conversationId` and a `callerToken`. Pass `--instance` and use explicit IDs; never infer the target from the focused window.
- Pass the caller token as `CAMBER_CALLER_TOKEN` in the environment of the individual command (`chat new`, `chat subagent`, `chat send`, `chat steer`, `chat config set`). Never write it to files, prompts or other conversations.
- Add `--json` when parsing output.
- Prefer `chat archive` (reversible) over `chat delete` (permanent).

To coordinate a large task across several conversations (planning packages, briefing workers, verifying and landing their work), read [orchestrate.md](orchestrate.md).
