# Phase 1 desktop parity

From the repository root, use the pinned Go, Node and pnpm toolchain. This
runner uses CamberQA's macOS desktop target and requires the local Tauri
toolchain, `mbx`, and a warmed pnpm store. On Apple Silicon, it uses the
cached MLX and Whisper bundles from the current checkout's desktop
`src-tauri/binaries`. Set `--runtime-binaries DIR` to supply another copy.

```sh
node ui/packages/camberqa/scripts/owned-parity/run.mjs baseline
node ui/packages/camberqa/scripts/owned-parity/run.mjs compare
```

`baseline` records main at `4f201bd`, which is also the spike parent.
`compare` runs the same flag-off flow against that revision and the current
branch's committed `HEAD`. Use `--main-ref` and `--candidate-ref` to choose
other committed revisions. The runner uses only isolated linked worktrees in
its temporary clone and never consumes edits in the active worktree. If a
tool manager selects tools by checkout, put the pinned tools directly on
`PATH` before running. Use `--store-dir DIR` to override pnpm's store or
`--online` to let pnpm fill a cold store.

Each revision gets a matching prebuilt helper, private navigation database,
assistant config, discovery directory, synthetic workspace and fixture
history. The runner sets the flag to 0 and confirms that the prebuilt helper
opened the private DB and exposes the fixture configuration before creating
a conversation. Startup and cleanup use CamberQA's worktree slot commands.
The runner stops each slot before starting the next one.

The scenario captures the draft, the pending permission card and the
settled conversation. The printed evidence directory contains desktop-window
PNGs, raw accessibility snapshots, semantic trace JSON and a manifest of
revisions and binary digests. Comparison fails on different semantic traces
and separately lists the PNGs with different bytes. The semantic trace
normalizes accessibility reference numbers, generated UUIDs and the private
fixture workspace path. It retains the transcript, focus, control states,
approval state, browser errors and the fixture's request counter. Review
PNG differences using the corresponding checkpoint images. The native
window's foreground state can change the traffic lights, caret and unread
badge during capture. The runner preserves those differences in the evidence.
