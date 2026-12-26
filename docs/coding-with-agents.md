# Working on Amber with coding agents

Amber is largely built _with_ coding agents such as Claude, Codex,
and pool. This guide walks through the tooling we rely on so your agents can
use the same workflow.

The headline tool is **amberqa**: a Playwright-driven CLI that lets an
agent drive a real Amber webview, click buttons, fill inputs, send
chat messages, snapshot the accessibility tree, take screenshots, and
verify behavior end-to-end. Combined with git worktrees, it lets you run
**multiple agents in parallel** against multiple instances of the
assistant on the same machine.

## Why amberqa

Coding agents have limited visibility into UI work unless they can run the app
and inspect the result. AmberQA gives agents that feedback loop:

- A snapshot of the accessibility tree, with stable `@e1`, `@e2`
  identifiers an agent can click on.
- A real screenshot in `/tmp/foo.png` an agent can inspect.
- One-shot Amber-specific commands like `sendMessage`,
  `waitForMessageCount`, `getLastResponse`, `approveAction`, so an
  agent can drive a full conversation.
- A process manager that lets the agent restart a crashed dev server
  without bothering you.

If your agent is working on a UI bug, **make screenshots mandatory evidence**:
a "before" screenshot before the fix and an "after" screenshot after the fix.
This catches plausible-looking fixes that code review alone can miss.

## Install amberqa

From your local clone:

```sh
ui/packages/amberqa/install.sh
```

The installer links `amberqa` into `~/.local/bin/` and installs the skill in
`~/.claude/skills/amberqa` and `~/.codex/skills/amberqa` for the agents you use.

If you previously installed `camberqa` from this checkout, rerun the installer.
It replaces the old skill links and keeps the old command as an alias for
existing worktree scripts. Use `amberqa` for new scripts.

Make sure `~/.local/bin` is on your `PATH`; the installer reminds you if it is
not:

```sh
export PATH="$HOME/.local/bin:$PATH"
```

Verify it worked:

```sh
amberqa --help
```

## Start a target

Start the desktop app in your current checkout. For multiple instances,
see [parallel worktrees](#parallel-worktrees-and-the-desktop-app).

```sh
amberqa desktop up
```

AmberQA automatically selects the running target for the current worktree.

Check what's alive:

```sh
amberqa status
amberqa manage list
```

When you're done, stop each target you started:

```sh

# Desktop app
amberqa desktop down
```

## Snapshots and screenshots

When a target is running:

```sh
# Accessibility tree of the webview, with @e1, @e2, ... refs
amberqa snapshot

# Visible UI subtree of the chat shell
amberqa snapshot --compact --depth 4

# Screenshot
amberqa screenshot -o /tmp/before.png

# Webview region
amberqa screenshot --webview -o /tmp/webview.png

# Screenshot a single element
amberqa screenshotElement @e3 -p 8 -o /tmp/button.png

# Diff a new snapshot against the previous one
amberqa snapshot --diff
```

The pattern an agent should follow when fixing a UI bug:

```sh
# 1. Reproduce.
amberqa sendMessage "trigger the bug" -- waitForMessageCount 1 30000
amberqa screenshot --webview -o /tmp/before.png

# 2. Fix it in the code, hot-reload picks it up.

# 3. Verify.
amberqa newConversation
amberqa sendMessage "trigger the bug" -- waitForMessageCount 1 30000
amberqa screenshot --webview -o /tmp/after.png
```

Upload both PNGs directly to the PR description. Use `--attach` once per file
when creating the PR, or edit the existing PR from its branch.

```sh
# New PR
gh pr create --attach /tmp/before.png --attach /tmp/after.png

# Existing PR
gh pr edit --attach /tmp/before.png --attach /tmp/after.png
```

Never commit QA screenshots or push `evidence/*` branches. If the upload
fails, keep the screenshots local and report the failure.

## Driving the chat

Most things you can do in the UI by hand have an `amberqa` command:

```sh
amberqa sendMessage "Hello world" -- waitForMessageCount 1 30000 -- getLastResponse
amberqa listConversations
amberqa selectConversation --index 2
amberqa newConversation
amberqa stopGeneration
amberqa approveAction once          # respond to a tool-approval dialog
amberqa waitForApproval 30          # wait for one to appear
amberqa restartHelper               # restart the desktop helper
amberqa helperLogs 500              # last 500 lines of helper logs
```

Generic webview commands work on any visible panel:

```sh
amberqa click @e3
amberqa fill @e2 "type something"
amberqa hover @e4
amberqa type "raw keyboard input"
amberqa press "Enter"
amberqa text @e7                    # extract text content
amberqa js "document.title"         # evaluate JS in the webview
amberqa component @e3               # find the Svelte component owning an element
```

Use `--` to chain commands so an agent can execute a small script in one shot:

```sh
amberqa sendMessage "/help" -- waitForMessageCount 1 30000 -- getLastResponse
```

For isolated conversation checks, see the
[helper process tests](thick-helper/README.md#process-tests).

## Parallel worktrees and the desktop app

Create worktrees from inside the desktop app, and Amber spawns a
dedicated instance of itself for each one. Each instance claims a slot, gets a
distinct title-bar color, and gets its own dev port and amberqa port. You do
not pick colors by hand, manage slots, or keep a terminal open for each
worktree.

That means you can run **N coding agents on N branches in N worktrees
against N desktop apps**. They all run on one machine, can all be driven from
one amberqa CLI, and remain visually distinguishable on your screen.

To make this work end-to-end, configure the worktree setup and teardown
scripts in the app to:

```sh
# Setup: runs when a worktree is created
pnpm install && amberqa desktop up
```

```sh
# Teardown: runs when a worktree is removed
amberqa desktop down
```

That's it. The app handles the rest: each new worktree comes up with its
own colored Amber window, ready for an agent to drive with
commands such as `amberqa snapshot` and `amberqa sendMessage`. When the
worktree is torn down, its desktop instance and amberqa server are cleaned up.

Use the same target namespace to show the current slot/ports:

```sh
amberqa desktop status
amberqa desktop env
```


## Managing background services

Long-running development services, such as Storybook, can run under amberqa's
process manager so an agent can restart them when they crash:

```sh
amberqa manage run pnpm storybook
amberqa manage list
amberqa manage logs storybook --tail 200
amberqa manage restart storybook
amberqa manage stop storybook
```

## When something goes wrong

If an `amberqa` command fails, the **first** thing to do is run:

```sh
amberqa status
```

Its output is precise about what's wrong and how to fix it. If the
extension UI is rendering garbled log output instead of chat, restart the
managed process:

```sh
amberqa manage list
amberqa manage restart desktop-s3  # Example for slot 3
```

## Pointers

- AmberQA skill spec: [`.amber/skills/amberqa/SKILL.md`](../.amber/skills/amberqa/SKILL.md)
- AmberQA package: [`ui/packages/amberqa/`](../ui/packages/amberqa/)
- The bigger picture for coding agents: [`AGENTS.md`](../AGENTS.md)
