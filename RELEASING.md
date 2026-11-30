# Releasing Camber

Camber ships a macOS desktop application and a versioned helper runtime.
The mobile remote UI is embedded in the helper.

## Helper runtime

A `helper/vM.m.p` release contains macOS arm64 and amd64 helper archives,
the Apple Silicon MLX and whisper sidecars, and a SHA-256 checksum for each.
Run `scripts/verify-helper-runtime.sh <directory>` before publication.
The helper must embed the mobile UI (`pnpm -F @camber/mobile-remote embed`).
Build from a clean committed tree on Apple Silicon with:

```sh
scripts/build-macos-helper-runtime.sh 0.0.430 /tmp/camber-runtime
```

The script stamps the source commit, version and build time, builds both Mac
helper architectures, embeds the mobile UI, and builds pinned sidecars.

The initial personal-fork release is a development runtime. It is not Developer
ID signed or notarized; its release notes record that explicitly. Do not describe
it as a signed public desktop distribution. Apple signing credentials must be
configured before using the signed helper release workflow.

## Desktop application

After publishing a helper release, use **Release · Desktop** with its immutable
helper tag. The first desktop release needs an exact version and explicit
lineage creation. The workflow verifies all runtime assets before packaging.

Desktop publication stays gated by `CAMBER_RELEASES_ENABLED`, signing secrets,
and the configured distribution destination. This project currently supports
macOS only.

For development, `CAMBER_DESKTOP_LOCAL_HELPER=1` builds the helper locally;
`CAMBER_HELPER_VERSION=helper/vM.m.p` pins a downloaded release.

## Helper-owned conversations

Publish the protocol-v2 helper with its matched embedded mobile UI first.
Package the desktop and bundled CLI against that exact helper tag. Run the release smoke and compare the desktop and paired mobile UI against the main oracle. Verify the upgrade on a copy of a populated navigation database before publication.

On first desktop launch, the helper copies the main navigation database into
a private sibling directory. On macOS the original is
`~/Library/Caches/poolside/acp-nav-v1.db` and the new database is
`~/Library/Caches/poolside/acp-nav-v1.db.owned-v2/nav.db`. A custom
`CAMBER_ACP_NAV_DB_PATH` names the original and uses the same
`.owned-v2/nav.db` suffix. Camber's conversation and project databases
diverge after the copy. Main continues to open its original database.
Desktop settings and paired-device records remain shared and compatible.
A provider can return newer history to either build when it reopens the
same provider session. To retire the original database later, quit
every main-build instance, back up the original database with its SQLite
sidecars, and remove only the original file and its exact `-wal`, `-shm` and
`-journal` siblings if present. Keep the entire `.owned-v2` directory.
If a pre-release owned helper also used the original path, retire that
helper before backing up and removing its original
`<legacy database>.owned-answer-key` and `<legacy database>.owned.lock`.
There is no automatic removal or reverse synchronization.
