# `@camber/camberqa`

CamberQA is Playwright-based UI automation for Camber Assistant development.
It connects to the desktop app so tests and agents can inspect, click, type,
and screenshot application flows.

## Start

From the repository root:

```sh
pnpm -F @camber/camberqa start
```

Then run:

```sh
camberqa --help
```

Use CamberQA for desktop assistant UI QA, especially when reproducing and
verifying ACP interaction bugs.

Use `camberqa webErrors` to inspect recent browser console errors and uncaught
page errors from the active target. Add `--all` to include non-error console
entries, `--limit N` to cap output, and `--clear` to reset the buffer.

## Debug And Profile

CamberQA exposes language-focused diagnostics for the helper and desktop shell:

```sh
camberqa debug go [--port PORT]
camberqa profile go <cpu|heap|goroutine|trace> [--seconds N] [-o PATH]
camberqa --desktop debug rust
camberqa --desktop profile rust cpu [--seconds N] [-o PATH] [--format pprof|svg]
```

- Go commands target `camber-helper`. `debug go` restarts the desktop helper
  under headless Delve and prints a `dlv connect` command. `profile go` reads
  the helper pprof address from helper logs and writes profiles under
  `/tmp/camberqa-profiles` by default.
- Rust commands target the desktop Tauri shell. `debug rust` prints the shell
  PID and LLDB attach commands. `profile rust cpu` is wired to the dev-only
  `camberqa-profiling` Cargo feature, but currently fails fast as unavailable
  while the Tauri profiling bridge is being stabilized.

## Headless conversation checks

Run these from the repository root with the pinned Node and Go toolchain.
Use an environment that permits private Unix sockets. The scripts launch
their own helper with synthetic state.

```sh
export GOCACHE=/tmp/camber-gocache
node ui/packages/camberqa/scripts/owned-parity/cases/headless.mjs
node --test ui/packages/camberqa/scripts/owned-parity/cases/suite.test.mjs
node ui/packages/camberqa/scripts/owned-parity/releaseSmoke.mjs
```

The fixture suite drives v2 commands and subscriptions over stdio and
checks the full provider request sequence and completion log. Append case
IDs such as `08-content` to run selected cases. Failed runs print the
directory containing their helper logs. See the [fixture README](../../../pkg/camber-cli/testdata/owned-agent/README.md)
for the ACP case format.

Release smoke checks v2 negotiation, rejection of a stale client's raw ACP
prompt, and listing and saving project icons. Set `CAMBER_HELPER_BIN` to use a
prebuilt helper, such as the one inside a release bundle. The fixture suite also
accepts `CAMBER_OWNED_AGENT_BIN`.
By default both commands build their required binaries from the worktree.
