# Owned conversation parity

Run from the repository root with the pinned Go, Node and pnpm tools. The
macOS runner needs a GUI session, mbx, the Tauri toolchain, Chromium for
Playwright and the desktop runtime assets in the checkout. Use
`--runtime-binaries DIR` for a different asset directory, `--store-dir DIR`
for the pnpm store and `--online` for a cold store.

```sh
P=ui/packages/camberqa/scripts/owned-parity
node "$P/run.mjs" compare
node "$P/run.mjs" compare --scenario "$P/fixtures/cases.mjs"
node "$P/run.mjs" mobile
node "$P/run.mjs" rollback
node "$P/cases/headless.mjs" both
node "$P/coverage.mjs"
```

The native modes run oracle 312003d with explicit 0, candidate HEAD with the
flag absent and the same candidate with explicit 1. Use `--working-tree` to
include local changes on top of HEAD, or `--candidate-ref REF` for a commit.
`baseline` runs only the oracle. Each launch uses a claimed QA slot, its own
database, helper, config and fixture. The runner compiles the same WebKit
snapshot command into each disposable desktop build. The command takes a
snapshot of the invoking webview. The mobile runner captures the paired page
directly in Chromium.

The default scenario exercises old history, drafts, permission, queue,
capture, archive, dump import and restart. The scripted case scenario runs
each fixture with this build's helper and opens the resulting provider history
in the shell. Its interactive permission, quota, settings and auth checks run
through helper transports. The phone scenario holds a pending desktop card
while querying the CLI and tests socket, auth and PTY recovery.

Inspect comparison.json, pixels.json, each mode's build.json, trace.json,
checkpoint snapshots and PNGs. A partial trace or a differing image fails the
comparison. Keep the temporary state directory private. It also contains
pairing data, debug logs, binary build trees and control endpoint credentials.
