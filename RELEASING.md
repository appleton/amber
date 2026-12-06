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

Use **Release · Desktop** and choose `preview`, `stable-patch`,
`stable-minor`, or `stable-major`. The workflow compares the release commit
with the latest helper tag in its history using the runtime paths in
`ui/scripts/release-helper/projects.yml`. Changed inputs, including the
embedded mobile UI and sidecars, trigger a new helper patch release before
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
choose **Re-run all jobs** so the planning job recreates it.

Desktop publication stays gated by `CAMBER_RELEASES_ENABLED`, signing secrets,
and the configured distribution destination. This project currently supports
macOS only.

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
