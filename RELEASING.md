# Releasing Amber

Amber ships a macOS desktop application and a versioned helper runtime.
The mobile remote UI is embedded in the helper.

## Helper runtime

New `helper/vM.m.p` releases contain `amber-helper-<os>-<arch>` and
`amber-cli-<os>-<arch>` archives for
macOS and Linux on amd64 and arm64, plus the Apple Silicon Whisper
sidecar (`amber-whisper-server-darwin-arm64`). The helper and CLI archives each contain
one regular file named for the corresponding archive stem. Each `<binary>.tar.gz` has a `<binary>.checksum` file containing a
single `sha256sum` line for the archive. CI verifies the complete set and
attests each archive before publishing. Linux binaries require glibc 2.31 or
newer and CI tests that they start on Debian Bullseye and Ubuntu 24.04.

Use `scripts/verify-helper-runtime.sh <directory> release` to check a complete
release before publication. The default `published` mode also accepts the
older macOS-only and macOS/Linux `camber-*` layouts and verifies the
optional MLX sidecar included in earlier Camber and Amber releases.
If an unpublished helper release needs that sidecar, rerun its original
workflow so it builds the complete asset set for the reserved source.

The macOS release workflow and local desktop packaging both use
`scripts/build-helper.sh <output> [version]`. A version stamps the helper with
the checked-out commit and build time. The script enables SQLite FTS5 and
targets macOS 14.4 for both Intel and Apple Silicon. Embed the mobile UI before
building a release helper.

Build the macOS development assets from a clean committed tree on Apple Silicon.

```sh
scripts/build-macos-helper-runtime.sh 0.0.430 /tmp/amber-runtime
```

The script builds and ad-hoc signs both macOS architectures of the helper and
CLI, stamps the helper with the source commit, version and build time, embeds
the mobile UI, and builds the pinned Whisper sidecar. To verify those assets separately,
run `scripts/verify-helper-runtime.sh /tmp/amber-runtime macos`.

The initial personal-fork release is a development runtime. It is not Developer
ID signed or notarized; its release notes record that explicitly. Do not describe
it as a signed public desktop distribution. Apple signing credentials must be
configured before using the signed helper release workflow.

## Desktop application

Use **Release · Desktop** and choose `preview`, `stable-patch`,
`stable-minor`, or `stable-major`. The workflow compares the release commit
with the latest helper tag in its history using the runtime paths in
`ui/scripts/release-helper/projects.yml`. Changed inputs, including the
CLI, embedded mobile UI and Whisper sidecar, trigger a new helper patch release before
desktop packaging. Matching inputs reuse the existing helper version.
**Release · Helper** uses the same selection when run independently.

Desktop releases bump the latest desktop tag. With no tags, the workflow bumps
`1.0.0` and creates the lineage.

For a new release, wait for **Desktop source CI** to pass on the exact commit
being released from `main`. The release reuses its Rust test and desktop
typecheck results, then verifies the bundled runtime and the signed artifacts.
Dry runs and recovery of an existing release run the source checks directly.

To recover a reserved desktop version after `main` has advanced, rerun its
original release dispatch so the source commit matches the reservation.
The prepared frontend artifact is retained for 14 days. If it has expired,
choose **Re-run all jobs** to rebuild the web assets.

Desktop publication stays gated by `CAMBER_RELEASES_ENABLED`, signing secrets,
and the configured distribution destination. The desktop app runs on macOS.

For development, `CAMBER_DESKTOP_LOCAL_HELPER=1` builds the helper locally;
`CAMBER_HELPER_VERSION=helper/vM.m.p` pins a downloaded release.

## Helper-owned conversations

Publish the protocol-v2 helper with its matched embedded mobile UI first.
The desktop workflow packages the app and CLI against the selected helper. Run the
[headless release smoke](ui/packages/camberqa/README.md#headless-conversation-checks)
against the bundled helper. Verify desktop and paired mobile with the matched
runtime and rehearse upgrade on a copy of a populated navigation database.
See [Desktop upgrade and cleanup](docs/thick-helper/README.md#desktop-upgrade-and-cleanup)
for store paths and the procedure for retiring the original database.
