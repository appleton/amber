# Host context and identity rename verification

The changes start at `372f648a`. The host-context fix and identity rename are
separate local commits. No repository settings, external registrations, or real
application data were changed.

## Passing checks

| Check | Result |
| --- | --- |
| Focused host-context, native Claude, control, phone-sensitive proxy, and UI session-host tests | Passed before the rename. |
| `go test -tags=fts5 ./...` | Passed: 66 tested packages; 31 packages without tests. Used an isolated Go cache. |
| Native desktop `cargo test --lib` | Passed: 297 tests, one ignored. Used an isolated target directory, before starting the QA app. |
| `pnpm check:types` | Passed: 34 tasks. |
| `pnpm test:unit` | Passed: all 29 tasks, including 4,032 Vitest tests and the Node test suites; one Vitest test skipped. |
| `pnpm fix:format` and Go formatting check | Passed: 21 formatting tasks; no unformatted Go files. |
| `SKIP_DESKTOP_TAURI_BUILD=1 pnpm build` | Passed: 18 tasks. Native release packaging deliberately excluded; native tests and the QA development app were built separately. |
| Desktop `build:web`, mobile `embed`, helper build, and CLI build | Passed. |
| Generated helper API and method enums | Regenerated from their sources; type checks, unit tests, and builds passed. |
| Owned-conversation release smoke | Passed: protocol v2, stale raw ACP rejection, project icon persistence. |
| `git diff --check` and identity audit | Passed. See [complete remaining-name accounting](amber-rename-audit.md). |

Package/type builds and focused tests also passed between the package/path,
runtime-identifier, and compatibility stages of the rename.

## Running-app check

Started an isolated `amberqa desktop up` target as authorized, using temporary
configuration, navigation DB, control discovery, credentials, agent caches, and
a fixture Claude child. Created a temporary Git root project and worktree.
No real Claude account was used. No Cargo commands ran after the app became live.

In the real desktop UI, sent a conversation from the worktree with fixture phone
access enabled. The Claude child received Amber host instructions and the root
project's `settings.userPrompt` in `initialize.appendSystemPrompt`. Its raw user
message contained exactly the typed text. Approved the fixture tool interaction
and observed the completed response.

Restarted only that isolated helper, sent another turn, and verified a new child
was launched with `--resume` and the same session ID. The second initialize request
again contained both instruction sets; the resumed raw user message again
contained only typed text. The QA web-error buffer was empty.

Evidence is outside the repository: `/tmp/amber-rename-after.png`,
`/tmp/amber-rename-after-snapshot.txt`, and `/tmp/amber-rename-qa-evidence.json`.
The webview-only screenshot renderer timed out; the native window screenshot
succeeded. The desktop's generic approval command does not expose a Playwright
frame; clicking its visible permission button succeeded.

## Findings and checks not performed

`golangci-lint run ./...` completed with seven pre-existing staticcheck findings
from the base: one QF1001 in `control/owned_open.go:155` and six ST1005 findings in
`native/claude_phone.go:27,30,33,61,74,91`. Their expressions and user-facing
messages were left unchanged.

An initial sandboxed process-tree test could not signal its child; the Go suite
passed with the required process permissions. The native shared build cache also
had a missing Tauri permission artifact; using the isolated target directory
resolved it. Initial UI test failures exposed a legacy archive fixture and a
synchronous helper-API mock assumption; both were corrected before the passing
full run.

The installed real Claude CLI was inspected, but its isolated profile was not
authenticated. No model-backed Claude resume or physical iPhone UI check was
performed, and no before screenshot of the phone bug was captured. Stream-JSON
fixture tests and the running desktop exercise creation and cold resume.
Storybook/browser integration suites, native release packaging/signing, and
external OAuth, installed-app upgrade, and mixed-version physical-device tests
were not run.

Old raw Claude transcripts still contain their previously injected context.
Caller-origin blocks from turns before a conversation became phone-sensitive
can also remain in its raw transcript. Display stripping remains in place, and
new phone-sensitive turns continue to omit caller tokens. See the
[identity and compatibility notes](amber-rebrand.md) for the external bundle,
OAuth, and GitHub decisions.
