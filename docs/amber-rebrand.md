# Amber identity and compatibility

Amber is the macOS desktop app. Amber Remote is its mobile web companion.
The desktop bundle is `Amber.app` and includes the `amber` CLI. The app opens
its changelog and license notices through `amber://` links.

## Rename the GitHub repository

In [repository settings](https://github.com/appleton/camber/settings), change
the repository name to `amber` and click **Rename**. GitHub redirects existing
clone, fetch, and push URLs. Leave the old repository name unused to keep that
redirect. [GitHub's repository rename guide](https://docs.github.com/en/repositories/creating-and-managing-repositories/renaming-a-repository)

Update each clone's origin after the rename:

```sh
git remote set-url origin git@github.com:appleton/amber.git
git remote -v
```

Release scripts use `appleton/amber` by default. To download helper releases
while the repository is still named `camber`, set
`CAMBER_HELPER_REPOSITORY=appleton/camber` for the build command.

## Compatibility

- The macOS bundle identifier `io.github.appleton.camber` preserves desktop
  preferences. OAuth clients with a registered `camber://oauth/callback` and
  existing `camber://` context resources keep those addresses.
- The Go module path `github.com/appleton/camber`, private package scope
  `@camber`, `pkg/camber-helper`, `camberqa`, and `CAMBER_*` environment variables
  are stable developer and runtime interfaces.
- Original Poolside copyright notices, LICENSE, NOTICE, and origin attribution.
- The upstream `poolside` ACP registry entry, `pool` executable, upstream model
  IDs (`poolside/Laguna-*`), download URLs, provider account descriptions, and the `POOLSIDE_STANDALONE_*` /
  `POOLSIDE_API_KEY` environment variables passed to that external agent.
  Poolside is available through the ACP registry. Amber Local uses its installed
  binary for on-device conversations. The legacy `default` ID still identifies
  Poolside in saved conversations.
- `_poolside/*` ACP extension methods understood by the upstream agent. Amber's
  own helper methods use `camber/*`; embedded upstream extension names stay intact.
- External `github.com/poolsideai/acp-go-sdk` and `github.com/poolsideai/glsp`
  dependencies and their checksums/licenses. These require a separate dependency
  replacement or fork if upstream distribution becomes unavailable.
- Legacy storage paths, keychain services, model metadata filenames, viewer IDs,
  and skill roots remain readable through the migrations below. Historical
  transcripts and user metadata keep their original text. Project checkouts
  outside Amber-managed storage are never moved.
- Historical performance measurements and test cases exercising those contracts.

Quit Camber before replacing it with Amber. The two builds use the same desktop
preferences, helper state, and user data.

## Configuration paths

The default agent configuration file is `~/.config/amber/assistant.json`.
With a nonempty `XDG_CONFIG_HOME`, it is
`$XDG_CONFIG_HOME/amber/assistant.json`. A nonempty
`CAMBER_ASSISTANT_CONFIG_PATH` still overrides the full path in both the desktop
app and helper. Overrides outside the default config tree are not moved;
overrides through the legacy path continue to work through its compatibility link.
Other explicit overrides, including model directories, keep their existing meaning.

On first use, Amber moves the entire sibling `poolside` config directory to
`amber` if `amber` does not already exist. It preserves file contents (including
unknown or malformed settings), permissions, nested files, and symlinks. This
includes `assistant.json`, registry install metadata, `connectors.json`,
`settings.yaml`, voice and local inference settings, skills, and models stored
inside the config directory. It leaves `poolside` as a relative symlink to
`amber`, so older helpers and saved absolute config/model paths still reach the
same files. Fresh installs start in `amber` and receive the same compatibility
link.

If both directories already exist, `amber` wins. Amber never merges the two
or overwrites either tree, even when the destination is empty. Review and
reconcile any separate legacy settings with the app stopped, or use an explicit
file override. Do not remove the compatibility link while older clients or
saved paths still use it.

The helper completes storage preparation before config readers, remote-access
pairing state, database agent import, or default seeding. The native desktop config opener uses the same
cross-process lock and migration protocol, including when paired with an older
helper. The directory exchange keeps the legacy path usable during the move.
Interrupted migrations resume on the next attempt. Invalid paths, lock failures,
or filesystems without atomic directory exchange stop initialization rather
than silently creating replacement settings.

## State and caches

Amber also moves its default state and cache roots from the sibling `poolside`
name to `amber`, using the same non-overwriting directory exchange and legacy
symlink. Quit older app/helper instances before upgrading. Existing writer
leases prevent moving a live owned store; retry after those instances exit.
Configuration migration may already have completed when a later storage step
is blocked, and each step can safely be retried.

| Storage | macOS default | Linux default |
| --- | --- | --- |
| Config | `~/.config/amber` | `~/.config/amber` |
| State | `~/Library/Application Support/amber` | `~/.local/state/amber` |
| Cache | `~/Library/Caches/amber` | `~/.cache/amber` |
| New worktrees | `~/.amber/worktrees` | `~/.amber/worktrees` |

`XDG_CONFIG_HOME` and `XDG_STATE_HOME` select the corresponding parent.
On Linux, `XDG_CACHE_HOME` selects the cache parent; macOS keeps Go's existing
platform cache resolution. Explicit database, agent-install, npm-cache,
model-directory, daemon-profile, and credential-store overrides keep their
paths. The default cache is prepared only when a consumer actually uses it.
Existing Amber roots take precedence without merging separate legacy trees.

New worktrees are allocated under `~/.amber/worktrees/<repo>/<name>` on the
host running the helper, independently of `XDG_STATE_HOME`. Repository folders
use readable names; a checkout ownership marker and a stable hash fallback
separate checkouts with the same basename. Unmarked or symlinked project
folders are left untouched. This allocator never relocates existing worktrees.

Legacy state-root worktrees and project-less chat directories are carried with
the state-root rename. Their old absolute paths and Git worktree metadata
remain usable through the alias.
The navigation store transactionally updates structural project/conversation
paths under verified migrated roots so canonical-path lookups keep working.
Conflicting project keys abort that transaction without overwriting records.
Conversation events, user metadata, and arbitrary project checkouts stay intact.
The navigation DB, pairing credentials, registry installs, and npm caches move
with the cache root; they are not reconstructed from defaults.

## Secrets and local model metadata

New secret writes use `io.github.appleton.amber.secrets` and
`io.github.appleton.amber.agent.mcp`. Reads prefer those services and fall back
to `ai.poolside.secrets` and `ai.poolside.agent.mcp`. Existing legacy-only
credentials move into the Amber namespace on their next update; reads never
copy over a concurrently created Amber credential. Saves mirror the value to
the legacy service for downgrade compatibility, and deletion clears both
namespaces so old credentials cannot reappear. The explicit encrypted-file
backend applies alias updates in one transaction. OS keychain service updates
are separate operations; a failure is returned to the caller for retry.

Local models now use `.amber-local-model.json` and
`.amber-download-in-progress`. The helper migrates existing metadata on discovery
or download, preserving bytes and legacy filename aliases. Both the helper and
Swift sidecar read old manifests and check both marker names, including when an
older runtime is paired with a newer one. An existing Amber manifest wins.
External model IDs such as `poolside/Laguna-*` do not change.

## Internal identifiers and skills

The in-app viewer uses the ID `amber`; incoming `poolside` IDs and saved
preferences are normalized on read. Shared helper values and opener caches
encode the legacy alias so older desktops can still use them after downgrade.
The agent-menu option ID is `__amber-agent-server__`; colorized Markdown badges
use `amber-colorized` and still accept the legacy CSS class.

Workspace skills also load from `.amber/skills`, with precedence over
`.poolside/skills` and `.camber/skills`. Source-controlled project directories
are not renamed. User config skills move with the config root, while shared
`~/.agents/skills` keeps its existing location.

## Publishing

The old desktop update endpoint and signing public key are removed. Update checks
return no update while no endpoint is configured. Updater artifact creation is
disabled until a new signing key and feed are configured. Release jobs are gated
on the repository variable `CAMBER_RELEASES_ENABLED=true`; this should remain
unset until personal publishing credentials and destinations are configured.

Helper downloads target this fork, which publishes `helper/v*` runtime releases.
Use `CAMBER_DESKTOP_LOCAL_HELPER=1` to build from source instead. Old upstream
binaries speak the previous helper protocol and are not compatible.

## App artwork

The [design handoff](../design/amber/README.md) includes the Blender builder,
scenes, render masters, references and delivery ZIP. Follow the
[artwork instructions](../design/amber/AGENTS.md) when revising the icon.
The [original rebrand exports](../design/amber/Amber-icon/) record the launch
artwork. The design handoff has the export commands for the current masters.
The [web hero exporter](../design/amber/blender/export_web_hero.py) builds
the interactive GLB from `Amber-hero.blend`. The portable model contains the
resin, rounded chevron, air pockets, studio camera, and glTF transmission, IOR,
and volume materials. Light it with an environment when using a stock glTF viewer.
For the empty state's exact appearance, use `InteractiveLogo`. Its Three.js
shader uses the shape and density fields embedded in the GLB to trace refraction
and one internal bounce under fixed studio lights. The first press loads Three.js and the model. The scene then draws
on resize, drag, coast and theme changes. Each studio lighting setup has a matching
transparent resting image, `amber.webp` or `amber-dark.webp`.

Amber uses the chevron artwork for the macOS app icon, desktop webview favicons,
the mobile remote browser and Home Screen icons, and the new-conversation empty
state. The desktop in-app viewer icon uses the same artwork. The App icon setting
in Appearance also offers the plain Amber block for the Dock, app switcher, and
notifications.
A monochrome chevron appears in desktop startup and recovery, agent controls and
conversation metadata, session plans, and the mobile host indicator.
