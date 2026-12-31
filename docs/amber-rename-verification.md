# Host context and identity rename verification

The PR starts directly at main commit `bb556e05`. The earlier local native/iPhone
pairing and worktree-move commits are excluded. The host-context fix, identity
rename, wording correction, and review fixes remain separate commits. No external
registrations or real application data were changed during development.

## Passing checks on the main-based branch

| Check | Result |
| --- | --- |
| `go test -tags=fts5 ./...` | Passed: 66 tested packages; 31 packages without tests. Used an isolated Go cache. |
| `golangci-lint run ./...` | Passed: zero issues. |
| Native desktop `cargo test --lib` | Passed: 297 tests, one ignored. Used an isolated target directory with this worktree's QA app stopped. |
| `pnpm check:types` | Passed: 34 tasks. Existing shared-assistant Svelte warnings remain non-fatal; desktop and mobile report zero errors and warnings. |
| `pnpm test:unit` | Passed: all 29 tasks, including 4,018 Vitest tests and the Node test suites; one Vitest test skipped. |
| `pnpm fix:format` and Go formatting check | Passed: 21 formatting tasks; no unformatted Go files. |
| `SKIP_DESKTOP_TAURI_BUILD=1 pnpm build` | Passed: 18 tasks. Native release packaging excluded; native tests and the QA development app were built separately. |
| Desktop `build:web`, mobile `embed`, helper build, and CLI build | Passed. |
| Generated helper API and method enums | Regenerated from the main-based sources. No binding changes were needed after the transplant. Orval emits the existing schema-name validation warning and completes successfully. |
| Owned-conversation release smoke | Passed: protocol v2, stale raw ACP rejection, project icon persistence. |
| `git diff --check` and identity audit | Passed. See [complete remaining-name accounting](amber-rename-audit.md). |

Package builds and focused tests also passed between the package/path,
runtime-identifier, and compatibility stages of the rename.

## Review corrections

- Added the missing old-key reads for saved desktop layouts, panel and terminal
  sizes, recent conversations, opener choices, and the phone theme. New writes
  use current keys; resets clear both spellings. Regression tests cover restoring
  a legacy layout and phone theme without overwriting the old data.
- Stopped the ACP metadata writer from adding compatibility aliases inside raw
  tool input/output. The regression test reproduces the failure on the previous
  implementation and passes with the fix.
- Restored the legacy code-badge CSS alias, corrected the current remote-install
  repository URL, and named a provider-specific constant after its actual provider.
- Expanded the audit to cover both former names, including contents, binary
  contents, symlink targets, and paths. Every retained match has a category and
  file accounting in the generated report.

## Running-app check

Used an isolated `amberqa desktop up` target with temporary configuration,
navigation DB, control discovery, credentials, caches, and a fixture Claude child.
Created a temporary Git root project and worktree. No real Claude account was
used. The earlier disposable target was stopped before rebasing and native tests;
the main-based check uses a fresh profile rather than its incompatible DB.

The desktop exercise verifies host and root-project instructions in
`initialize.appendSystemPrompt` on creation and cold resume, without putting
the host or project instruction body in user content. The protocol-neutral description is also
checked. The separate CLI-origin context remains in prompt content, as it does
on main. The QA web-error buffer was empty. Evidence is outside the repository:
`/tmp/amber-pr-main-after.png` and `/tmp/amber-pr-main-evidence.json`. The
screenshot is attached to the PR; no physical-phone before screenshot exists.

## Checks not performed and limitations

The installed real Claude CLI's isolated profile was unauthenticated. No
model-backed Claude resume, physical iPhone UI test, or before screenshot of the
phone bug was captured. Stream-JSON fixture tests and the running desktop cover
creation and cold resume. Storybook/browser integration suites, native release
packaging/signing, external OAuth, installed-app upgrade, and mixed-version
physical-device tests were not run.

Old raw Claude transcripts still contain their previously injected context.
Per-turn CLI-origin blocks can also appear in provider transcripts. Main does
not have the separate first-party iPhone pairing or phone-sensitive suppression
feature, and this PR does not introduce it. Display stripping stays in place.
See [identity and compatibility](amber-rebrand.md) for external identities,
storage behavior, and upgrade aliases.

## Follow-up fixes and re-review (2026-12-31)

The follow-up review found two upgrade cases absent from the fresh-profile checks.
Both now have regression tests that fail on the previous implementation and pass
with the fixes:

- Existing stores detect a new paging-schema marker and install versioned
  message, boundary-state and suffix indexes before writer readiness. Previous
  indexes remain available to older readers. Import triggers are refreshed for
  both metadata identities. The test opens a database with frozen definitions
  from `bb556e05`, verifies history paging and subsequent imports, and confirms
  that stored transcript bytes and previous index definitions stay unchanged.
  A separate peer test covers a newer helper reading an older live writer's
  database: it omits unavailable index hints within that read snapshot and
  verifies that the follower does not migrate the active writer's schema.
- Followers invalidate cached readiness when the elected owner's credential
  changes, and negotiate its namespace before forwarding operations. Tests
  cover all four old/new owner transitions, cached readiness for an unchanged
  owner, cancellation while waiting for readiness, and exactly one operation
  when the dispatched operation itself returns method-not-found.

Re-ran the full Go suite (66 tested packages), the writer package and paging
upgrade/peer regressions with the race
detector, `golangci-lint run ./...` (zero issues, isolated cache), the helper build,
release protocol smoke, Go formatting, the identity audit, and `git diff --check`.
No UI or Rust source changed, so those
suites were not repeated for this follow-up.

Restarted only the disposable QA helper against its existing temporary database.
Confirmed the new and previous indexes coexist, the saved conversation opens,
and a subsequent fixture turn completes without captured web errors. The native
capture API could not find the window, and the webview screenshot renderer timed
out; the earlier PR screenshot remains the visual evidence. The follow-up
accessibility snapshot is `/tmp/amber-fixes-qa-after.txt`.
Re-review checked the schema upgrade path,
trigger refresh, election changes, cancellation, locking and absence of operation
retries; no further blocking findings were identified.
