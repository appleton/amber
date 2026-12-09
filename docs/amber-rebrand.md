# Amber identity and compatibility

Amber is the macOS desktop app. Amber Remote is its mobile web companion.
The desktop bundle is `Amber.app` and includes the `amber` CLI alongside the
`camber` alias. The app opens its changelog and license notices through
`amber://` links and also accepts their existing `camber://` links.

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
- Existing config/state/cache/scratch locations, keychain service identifiers,
  model download markers, and `.poolside` file associations. They retain access
  to existing sessions, secrets, and downloaded data. This pass does not move
  user data. Skills also load from the new `.camber/skills` location.
- Historical performance measurements and test cases exercising those contracts.

Quit Camber before replacing it with Amber. The two builds use the same desktop
preferences, helper state, and user data.

## Configuration paths

The default agent configuration file is `~/.config/poolside/assistant.json`.
With `XDG_CONFIG_HOME` set, it is
`$XDG_CONFIG_HOME/poolside/assistant.json`. `CAMBER_ASSISTANT_CONFIG_PATH`
overrides the full path in both the desktop app and helper.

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
The [extracted platform icons](../design/amber/Amber-icon/) are ready to ship.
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
