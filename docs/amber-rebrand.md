# Amber identity and compatibility

Amber is the macOS desktop app. Amber Remote is its mobile web companion.
The desktop bundle is `Amber.app` and includes the `amber` CLI. The app opens
its changelog and license notices through `amber://` links.

## Current names

The Go module is `github.com/appleton/amber`; helper and CLI packages live in
`pkg/amber-helper` and `pkg/amber-cli`. Private UI packages use `@amber`.
New helper RPC methods and metadata keys use `amber/*`, environment variables
use `AMBER_*` and `AMBERQA_*`, and context resources use
`amber://host-context.md`, `<amber-system-instructions>`, and
`amber://handoff/*` / `<amber-handoff>`.

Claude host and project instructions travel through `appendSystemPrompt` on
creation and every cold resume, including control CLI sessions. Worktrees use
their parent project's instructions. Other agents retain their embedded context.
Amber still hides old injected blocks when displaying existing transcripts.
The provider's raw transcripts are not rewritten: old context and caller-origin
blocks can remain visible in the Claude phone app. Per-turn caller tokens stay
in prompt context only for conversations that have never been phone-connected;
`phoneSensitive` continues to suppress them after disconnect as well.

## External identities that require a separate decision

| Identity | Current treatment | Recommendation and required work |
| --- | --- | --- |
| macOS bundle ID `io.github.appleton.camber` | Kept, including its URL registration name, to retain preferences and OS identity. | Keep it unless there is a distribution reason to change it. A replacement requires preference and window-state migration, signed-bundle/entitlement review and an upgrade test with an installed app. |
| Registered OAuth redirect `camber://oauth/callback` | Kept; the desktop registers both URL schemes. | Register `amber://oauth/callback` with each OAuth provider first, then introduce and test dual callbacks before retiring old registrations. Changing code alone breaks sign-in. |
| GitHub repository | No repository settings or remotes changed. This checkout's origin already names `appleton/amber`; old `appleton/camber` links and CI gates remain valid compatibility references. | If a repository still uses the old name, its owner must rename it in GitHub settings, preserve redirects, update clones and review release/CI destinations. |

Release scripts default to `appleton/amber`. An installation fetching releases
from the old destination can use `AMBER_HELPER_REPOSITORY=appleton/camber`.
The old environment spelling is still accepted. No external registrations or
repository settings are changed by this source rename.

## Compatibility boundaries

- Initialization, WebSocket tickets, and authenticated writer readiness select
  the RPC namespace before operations. Only the read-only CLI handshake may
  retry a legacy method name; operation errors are never retried. Servers accept
  `camber/*` before authorization and dispatch, retaining the same deny lists,
  authenticated writer source and caller identity. Each connection receives one
  notification in its negotiated spelling, including phone subscriptions.
- Reserved old metadata keys, native authentication IDs and saved event methods
  remain readable. SQL projections include legacy message and compaction keys.
  External ACP adapters receive legacy aliases for Amber metadata. User text and
  historical transcripts are not renamed.
- Amber environment values take precedence, including explicitly empty values;
  `CAMBER_*`, `CAMBERQA_*` and corresponding Vite variables remain input aliases.
  Desktop launches also supply old names when an older helper needs them.
  The CI release gate accepts `AMBER_RELEASES_ENABLED` and its old spelling.
- Browser preferences, pairing tokens, recovery cookies/headers, handoff
  fragments and viewport caches read their former names. New preferences use
  Amber keys; sign-out/reset removes both spellings. Existing browser databases
  are copied without overwriting newer Amber entries or deleting the old DB.
- Desktop control discovery reads both directories and publishes an alias for
  its own new endpoint. Writer locks keep the same inode; socket aliases allow
  mixed versions to find the same authenticated owner. The older unauthenticated
  writer protocol still receives an explicit restart response.
- `amberqa` uses `AMBERQA_*`, Amber bridge names and `/tmp/amber*` paths. Shared
  QA directories are linked without moving active leases. Separate existing
  directories are never silently merged. Old state files, port keys, bridge
  commands, branch prefixes and installed `camberqa` links remain readable.
- Fresh daemon profiles use Amber paths. Existing `Camber Helper Daemon` and
  `camber-helper-daemon` profiles stay in place and are selected when the new
  profile is absent, including SSH setup. Encrypted credentials read the old
  `camber-secrets-v1` format and write the Amber format on the next mutation.
  Native remote-device Keychain writes use the Amber service, with a read
  fallback to `io.github.appleton.camber.remote-device`; removal clears both.
- `.camber/skills`, `.poolside/skills` and `.camberignore` remain read aliases.
  `.amber/skills` and `.amberignore` have higher priority. Installed-skill
  ownership markers and old helper archive names remain recognized.
- Poolside registry entries, executable/model IDs, `_poolside/*` extensions,
  third-party module paths, copyright, licences and origin attribution retain
  their meaning. Historical performance records retain their measured names.

The following sections describe the earlier Poolside storage migration, which
is unchanged by this rename. Real user data is never moved by development QA;
tests use temporary profiles.

## Configuration paths

The default agent configuration file is `~/.config/amber/assistant.json`.
With a nonempty `XDG_CONFIG_HOME`, it is
`$XDG_CONFIG_HOME/amber/assistant.json`. A nonempty
`AMBER_ASSISTANT_CONFIG_PATH` overrides (with `CAMBER_ASSISTANT_CONFIG_PATH` as an input alias) the full path in both the desktop
app and helper. Overrides outside the default config tree are not moved;
overrides through the legacy path continue to work through its compatibility link.
Other explicit overrides, including model directories, keep their existing meaning.

On first use, Amber moves the entire sibling `poolside` config directory to
`amber` if `amber` does not already exist. It preserves file contents (including
unknown or malformed settings), permissions, nested files, and symlinks. This
includes `assistant.json`, registry install metadata, `connectors.json`,
`settings.yaml`, voice settings, skills, and any other files stored inside the
config directory, including data left by older releases. It leaves `poolside`
as a relative symlink to `amber`, so older helpers and saved absolute config/model paths still reach the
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

## Keychain compatibility

Keychain service names stay `ai.poolside.secrets` and `ai.poolside.agent.mcp`.
These are persistent storage identifiers shared with older clients. Keeping one
credential per account makes updates and deletions visible across upgrades and
downgrades without mirrored copies that can become stale. The `ps-secret:` key
prefix and explicit encrypted-file credential format also remain unchanged.

## Internal identifiers and skills

The in-app viewer uses the ID `amber`; incoming `poolside` IDs and saved
preferences are normalized on read. Shared helper values and opener caches
encode the legacy alias so older desktops can still use them after downgrade.
The agent-menu option ID is `__amber-agent-server__`; colorized Markdown badges
use `amber-colorized` and still accept the legacy CSS class.

This repository keeps its workspace skills in `.amber/skills`. Amber also reads
`.poolside/skills` and `.camber/skills` for compatibility. Skills in `.amber/skills`
take precedence when names overlap. The app leaves source-controlled project
directories in place. User config skills move with the config root, while shared
`~/.agents/skills` keeps its existing location.

The control skill is named `amber`, both in this repository and in new
`amber skill setup` installations. Existing user-managed skill directories and
symlinks are not overwritten or renamed; a link to a separate skills checkout
continues to expose that checkout's name and contents until updated separately.
The skill body is not injected with host context. Agents discover installed
skills normally, and the per-turn CLI caller context points to `amber skill show`
when the conversation's phone-sensitive protection permits that context.
Host context itself contains the app identity, version, and project instructions
without assuming a provider transport.

## Publishing

The old desktop update endpoint and signing public key are removed. Update checks
return no update while no endpoint is configured. Updater artifact creation is
disabled until a new signing key and feed are configured. Release jobs are gated
on the repository variable `AMBER_RELEASES_ENABLED=true`; this should remain
unset until personal publishing credentials and destinations are configured.

Helper downloads target this fork, which publishes `helper/v*` runtime releases.
Use `AMBER_DESKTOP_LOCAL_HELPER=1` to build from source instead. Old upstream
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
