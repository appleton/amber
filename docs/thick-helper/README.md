# Helper-owned conversations

`amber-helper` is Amber's ACP client. It runs provider processes and owns
conversation state, prompt dispatch and settlement, queues, approvals and
session restore. The desktop webview, paired phone and `amber chat` send
commands and read the same conversation state. Closing a view does not stop
a turn. The private `amber-helper serve` profile used by `amber attach`
has a separate store and retains its v1 transport. Desktop and paired mobile
use conversation protocol v2.

## Storage and commands

Each conversation has an append-only SQLite event log with its own contiguous
sequence numbers starting at 1. A write allocates sequence numbers and commits
events with the corresponding receipt, binding or derived state before readers
are notified. The log includes messages, sanitized ACP updates, turn boundaries
and interaction state. Large referenced payloads live in the same database.
Archiving retains history and hard deletion removes it.

Mutating conversation commands carry a `commandId`. The helper records a
receipt keyed by conversation and command ID, with a digest of the request.
A retry with the same ID and request reuses the recorded result. Changing the
request under the same ID returns `ID_CONFLICT`. Provider delivery and the
SQLite commit are separate operations. After a crash, recovery marks interrupted
work and surfaces uncertain delivery without automatically sending it again.
Permission responses are bound to the pending request. CLI caller-token checks
still apply to operations that can use a permission-bypass configuration.

## Writer election and delivery

Desktop helper processes sharing a physical database elect one writer with a
file lock. The writer recovers the store before accepting commands, owns
provider execution and serializes mutations for each conversation. Other
sidecars read the store and forward commands through a private Unix socket
keyed by the database identity. The ingress sidecar supplies the authenticated
source identity. A follower can take over after the writer exits and recovers
before handling commands. A lost forwarded response can have an unknown outcome.

Desktop receives JSON-RPC over helper stdio through the native host. The
paired phone connects over an authenticated WebSocket. A paired client with
an incompatible conversation protocol receives HTTP 426. The desktop CLI
uses the local control socket.

For desktop and phone, `subscribeV2` takes a store ID, conversation ID,
subscription ID and exclusive `afterSeq` cursor. It returns a bounded first
page and the current head. After installing the page, the client activates the
subscription to receive later pages and appends. The client applies events in
sequence, drops duplicates and resumes from its last applied sequence after a
gap or reconnect. A cold view or changed store replays from zero. The CLI
exposes opaque cursors for poll and watch and bounds the size of returned
events. The overview supplies status and pending interactions for unopened
conversations.

## Legacy adoption

A copied navigation record keeps its conversation ID, title, archive state,
saved configuration and provider session binding. The helper adopts legacy
records when a conversation needs owned state. It imports frozen handoff legs
in order and loads the active leg through ACP when the provider supports
history replay. Sessionless drafts acquire a provider binding on first use.
After adoption, opening an already durable transcript can serve it from SQLite.
A later provider action restores the session and its saved configuration when
needed without appending a second copy of the transcript.

## Desktop upgrade and cleanup

The first desktop helper publishes a SQLite-consistent copy before applying
owned migrations or electing a writer. It reads the original database without
writing to it, including when the source has committed data in a live WAL.
The copy records its source path, copy time and navigation migration version
in `owned_upgrade_source`. Subsequent launches reuse the published store.

| Data | macOS location |
| --- | --- |
| Original navigation database | `~/Library/Caches/amber/acp-nav-v1.db` |
| Active database | `~/Library/Caches/amber/acp-nav-v1.db.owned-v2/nav.db` |

Default storage roots migrate from `poolside` with compatibility aliases. See
[storage migration](../amber-rebrand.md#state-and-caches) for active-writer
checks, structural path updates, and explicit overrides.

With `CAMBER_ACP_NAV_DB_PATH` set, the variable names the original database
and the active path is `<original>.owned-v2/nav.db`. Keep the entire
`.owned-v2` directory, including its SQLite sidecars and key material.
Conversation and project changes diverge after copying. Desktop settings,
pairing records and provider-owned session files are shared. Either build
can see newer provider history when it reopens the same provider session.

To remove the retired database, quit every build that still uses the original
path. Back up the original database and its SQLite sidecars together. Remove
the original file and only its exact `-wal`, `-shm` and `-journal` siblings if
present. If a pre-release owned helper used the original path directly, retire
it too and include the original path's `.owned-answer-key` and `.owned.lock`
siblings in the backup and cleanup. Cleanup is manual. The active store does
not synchronize changes back to the original.

## Limitations and differences from the old client

- A provider may report `startedNewTurn` after a steer without identifying
  which later terminal result belongs to that successor. The helper retains
  received output and fences further turn dispatch while settlement is
  unverified. The previous prompt's completion cannot settle the detached turn.
- Opening a saved transcript or reconnecting a view can replay SQLite without
  immediately loading the provider. Provider probes and replay calls can occur
  at different times or be skipped. CLI follow also continues from the same
  durable stream while desktop or phone views come and go.
- Debug export and reimport can restore the captured transcript on the owned
  path. Provider output, foreground state and animated controls varied in
  native comparisons, and full visual equivalence was never established.

## Process tests

Run from the repository root with the pinned Go and Node toolchain and
permission to bind loopback and Unix sockets. These tests start private helper
and fixture processes.

```sh
export GOCACHE=/tmp/camber-gocache
export GIT_CONFIG_COUNT=1 GIT_CONFIG_KEY_0=commit.gpgsign GIT_CONFIG_VALUE_0=false
camber_test_dir=$(mktemp -d /tmp/camber-process-tests.XXXXXX)
trap 'rm -rf "$camber_test_dir"' EXIT
export CAMBER_HELPER_BIN="$camber_test_dir/amber-helper"
go build -tags=fts5 -o "$CAMBER_HELPER_BIN" ./cmd/amber-helper
go test -tags=fts5,integration -count=1 ./pkg/camber-helper/internal/handler/... ./pkg/camber-cli \
  -run '^Test(Owned|DesktopUpgrade|InitializeAlwaysElectsConversationWriter|PairedRejectsIncompatibleConversationVersion|Standalone(V1Exchange|RejectsExplicitDesktopSource)|AttachEndToEnd)'
CAMBER_FIXTURE_HELPER_TEST=1 go test -tags=fts5 -count=1 -v ./pkg/camber-helper/internal/handler/ownedwriter ./pkg/camber-cli/testdata/owned-agent
```

The [CamberQA README](../../ui/packages/camberqa/README.md#headless-conversation-checks)
lists the fixture runner and release smoke for targeted checks.
