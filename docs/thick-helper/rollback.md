# Helper-owned conversation cutover and rollback

Use this procedure for the desktop release and its bundled helper, CLI and
paired mobile UI. The navigation database and provider-managed session history
both matter. The database carries bindings, frozen handoff legs, owned events,
receipts and attachment payloads. The legacy reader also needs the active
agent's saved history.

## Release order and rehearsal

1. Save the previous released desktop installer and runtime archives. Record
   their tags, source commits, architectures and SHA-256 checksums. Publish the
   candidate helper runtime under a new immutable `helper/vM.m.p` tag with its
   matched PWA embedded. Verify each runtime using
   `scripts/verify-helper-runtime.sh <runtime-dir>`. Use **Release · Desktop**
   with the exact candidate helper tag. Record the desktop version and the
   hashes of the app's actual `Contents/MacOS/camber-helper` and
   `Contents/MacOS/camber`. Inspect the helper version from the sidecar startup
   log. Use the packaged artifacts for the release gate.
2. Keep the candidate default off. On separate copies of a populated profile,
   exercise previous desktop with previous helper, previous desktop with new
   helper off, and new desktop with previous helper off. Use isolated QA
   packages for the cross-version combinations and verify the launched
   sidecar in each. Check that off omits the owned initialize options and
   capability. An explicit-on desktop with an incompatible helper must fail
   startup without sending conversational commands. With a matched owned
   bundle, verify a stale cached phone needs to reload before driving a session.
3. On a fresh populated copy, run the previous release first and capture the
   expected navigation and provider history. Seed or select an active chat with
   changed model or effort, an archived chat and a committed multi-leg
   handoff. Keep their original IDs, bindings, titles, nicknames, selected
   config, archived state and visible content for comparison. Use disposable
   workspace and agent history paths. Confirm the copied configs and bindings
   resolve inside the rehearsal environment. A separate macOS account or VM
   keeps desktop state, keychain, device pairing and provider state isolated.
4. Quiesce the previous release, make a pre-cutover backup, then launch the
   matched candidate explicitly on. Confirm initialize negotiates mode
   `owned`, `protocolVersion: 2` and a valid `storeId`. Open the old chats,
   send new turns, change a selection or title, and commit a handoff and
   archive. Capture the post-write expected state and the owned heads. Follow
   the rollback steps below. On independent restores of the post-seal
   backup, check both the same release explicitly off and the exact previous
   release off. On the candidate-off copy, send one new turn and follow the
   re-enable steps. Once the default flip is staged, also run that packaged
   candidate with the flag absent and verify it negotiates v2.
5. Record the exact binary versions and hashes, the backup and restore
   checks, the mode negotiation, and any mismatch in the observed UX or
   state. Attach the packaged smoke and the parity and manual evidence
   required by [Phase 7](PLAN.md#phase-7--flip-the-default-keep-a-tested-rollback).
   Keep the default off until these checks and the packaged rollback pass.

The source-level witness is
`node ui/packages/camberqa/scripts/owned-parity/run.mjs rollback`.
It builds the checkout and pinned main helper, creates synthetic history and
launches private stdio children. It checks follower refusal, sealing, legacy
replay in both binaries, an extra off-mode turn, successful rebase, cursor
continuity and SQLite integrity. Retain its private evidence directory. See
[6D](handover/6D.md), [6F](handover/6F.md) and [6E](handover/6E.md) for the
seal contract and prior results. The packaged rehearsal requires the actual
release artifacts and a populated copy.

## Quiesce the database cohort

1. Identify the physical nav DB each desktop/helper pair opens, including
   worktree instances. The macOS default is
   `~/Library/Caches/poolside/acp-nav-v1.db`. It can be overridden with
   `CAMBER_ACP_NAV_DB_PATH`. Check the resolved absolute path and file
   identity (device and inode) while the helper is running. Record each writer
   and which owned helper holds the election lock. Review running processes
   and open files, including the DB, its `-wal` and `-shm`, and the
   `.owned.lock` file. Check launchers and QA instances that can start another
   sidecar. A lock file can remain after exit. Older helpers can ignore the
   owned lock.
2. Pause new actions from the desktop, paired clients, the CLI and automation
   across that cohort. Let turns and queued work settle or have the user stop
   them explicitly. Resolve or cancel pending approvals and forms and settle
   imports, handoffs and receipt outcomes. Capture the final expected binding
   and history for each touched conversation, including archives. On an
   already-off cohort, quit and wait for all its helpers and provider
   processes to exit before proceeding.
3. On an owned cohort, stop the other sidecars first. On the remaining elected
   helper's existing desktop stdio connection, the release maintenance caller
   must send this LSP-framed JSON-RPC request and wait for its successful
   response before issuing the `exit` notification and waiting for shutdown:

   ```json
   {"jsonrpc":"2.0","id":1,"method":"shutdown","params":{"sealOwnedConversations":true}}
   ```

   The helper fences dispatch, checks live turns, drains agent workers and
   records the bound conversations' seals atomically under the election lock.
   A follower, timeout or error cannot authorize explicit off. The request
   shuts the helper down even when the seal fails. If the owner died or the
   seal failed, keep the cohort in owned mode. Restart a single owned instance
   for exclusive recovery, inspect any interrupted or uncertain delivery,
   settle the obstruction and retry sealing. Leave uncertain sends for user
   review.

   **Packaging gate.** At the Phase 6 baseline, normal desktop Quit sends
   `shutdown` with null params. The release needs a supported local action
   that issues the sealed shutdown on the elected sidecar, reports the result
   and leaves the helper stopped. The headless drill can invoke the helper
   protocol directly. Until the packaged path is wired and rehearsed, keep
   production cohorts on the current working mode.
4. Confirm all helpers and provider writers for the physical DB have exited
   and there will be no automatic respawn. Keep clients paused through backup,
   validation and restart. Other instances with private DBs can keep running.

## Back up and verify a restore

Make a backup before first enable, another after the sealed shutdown, and
another before re-enable after legacy activity. Stop provider writers too, so
the database and the external histories represent the same point in time.
Use a private, durable backup directory outside the caches, with enough free
space for the database and payloads. The shell example takes the resolved
source as `NAV_DB` and an existing private backup parent as `BACKUP_PARENT`.
It creates a SQLite snapshot including committed WAL contents. SQLite may
open or checkpoint the source's sidecar files during the backup. The
snapshot is converted to rollback-journal mode so it can travel as a single
database file.

```sh
(
  set -eu
  umask 077
  test -f "$NAV_DB"
  cd "$BACKUP_PARENT"
  backup_dir="$(mktemp -d ./camber-backup.XXXXXXXX)"
  cd "$backup_dir"
  sqlite3 -batch -bail "$NAV_DB" '.backup nav.db'
  journal_mode="$(sqlite3 -batch -bail nav.db 'PRAGMA journal_mode=DELETE;')"
  test "$journal_mode" = delete
  if test -f "${NAV_DB}.owned-answer-key"; then
    install -m 600 "${NAV_DB}.owned-answer-key" nav.db.owned-answer-key
  fi
  integrity="$(sqlite3 -batch -bail -readonly nav.db 'PRAGMA integrity_check;')"
  foreign_keys="$(sqlite3 -batch -bail -readonly nav.db 'PRAGMA foreign_key_check;')"
  test "$integrity" = ok
  test -z "$foreign_keys"
  pwd
)
```

An owned backup needs the original `<db>.owned-answer-key` next to the
snapshot to preserve keyed receipt validation. If the owned profile's key is
missing, keep the copy for diagnosis and recover the original key before
using the restore. Treat the key and DB as private. Record the resolved nav,
assistant config, worktree and provider history paths, versions and ownership.
Back up the assistant config,
provider histories, workspace/worktree contents and other profile state
needed by the readers. Include any provider-specific backup or export
required to reproduce the committed prefix. Test that replay on the copy.
Keep credentials and pairing material out of shared evidence.
Archive the original binary assets with the backup. Preserve the cache-hosted
source while owned history is in use and exclude it from cache cleanup.

For the restore check, set `BACKUP_DIR` to the absolute snapshot directory
printed above and `RESTORE_PARENT` to an existing private test directory.
Use a fresh path to keep SQLite sidecar files from a different database out of
the restore.

```sh
(
  set -eu
  umask 077
  cd "$RESTORE_PARENT"
  restore_dir="$(mktemp -d ./camber-restore.XXXXXXXX)"
  cd "$restore_dir"
  install -m 600 "$BACKUP_DIR/nav.db" nav.db
  if test -f "$BACKUP_DIR/nav.db.owned-answer-key"; then
    install -m 600 "$BACKUP_DIR/nav.db.owned-answer-key" nav.db.owned-answer-key
    cmp "$BACKUP_DIR/nav.db.owned-answer-key" nav.db.owned-answer-key
  fi
  integrity="$(sqlite3 -batch -bail -readonly nav.db 'PRAGMA integrity_check;')"
  foreign_keys="$(sqlite3 -batch -bail -readonly nav.db 'PRAGMA foreign_key_check;')"
  test "$integrity" = ok
  test -z "$foreign_keys"
  pwd
)
```

Restore matching external state to the disposable profile. Point the test
launch at the restored absolute `CAMBER_ACP_NAV_DB_PATH` and the corresponding
copied config and history. Compare the nav rows and frozen legs, read
referenced payloads if present, and load the current provider history with the
supported reader. On a sealed copy, verify a seal for every bound owned
conversation. The following read-only query should return no rows. Run it
against the restored database before launching a reader.

```sql
SELECT bound.conversation_id
FROM (SELECT DISTINCT conversation_id FROM owned_legs) AS bound
LEFT JOIN metadata AS seal
  ON seal.key = 'control/ownedSeal/' || bound.conversation_id
WHERE json_extract(seal.value, '$.Head') IS NOT (
  SELECT COALESCE(MAX(seq), 0)
  FROM conversation_events
  WHERE conversation_id = bound.conversation_id
);
```

Keep the verified backup and current state until the transition is accepted.
For recovery of a damaged live profile, verify the restored profile at a
separate path first. Preserve the newer DB, WAL, key and external histories
before switching the quiesced cohort to a verified restore. Restoring an
older snapshot can discard newer turns and requires an explicit recovery
decision.

## Launch explicit off

After sealing and backup, validate the legacy reader on the copy first. Then
restart the quiesced cohort on the working supported desktop release with
the runtime value `0`. Launch the bundle executable directly so it receives
the environment and starts a new process. Adjust the bundle path for the
tested installation and retain that profile's existing path overrides.

```sh
CAMBER_APP="/Applications/Camber.app"
VITE_CAMBER_SERVER_OWNED=0 "$CAMBER_APP/Contents/MacOS/camber-desktop"
```

Apply explicit `0` to each launch in the cohort while off is required,
including subsequent launches. A Finder relaunch can use the compiled
default. A running desktop resolves the mode once and retains it across
helper restarts. The CLI follows the selected desktop instance. Reconnect
paired devices to that instance and reload the embedded mobile UI as needed.
Confirm off initialization, then verify the same conversation IDs, agent
bindings, old and new messages, config, titles, archives and handoff legs.
Keep the owned schema and rows in place. If a reader fails to reproduce the
history, keep the profile paused, preserve the newest data and recover on the
last working owned build before admitting new work.

Turning ownership off and downgrading the binary are separate operations.
Prefer the same supported binary explicitly off. Move to the exact previous
released bundle only after it reads the sealed populated copy successfully,
and after quiescing the cohort again. Run no down migration.

## Re-enable after an off interval

Quiesce every legacy writer and back up the current profile, including any
off-mode turns. Launch only the matched owned cohort. Use the same bundle
command with `VITE_CAMBER_SERVER_OWNED=1` to opt in at a clean launch.
Confirm v2 and the expected store ID. Open or inspect the touched active and
archived conversations. Verify that each sealed prefix and the committed
handoff history validate, `historyRebased` publishes a replacement revision,
and each extra off-mode turn appears once. Check original rows and receipts
are preserved, sequences advance monotonically, and resumed cursors honor the
new revision. Verify current bindings, archive state and config before
reopening admission. If replay diverges, keep the cohort quiesced and retain
both backups for explicit recovery.
