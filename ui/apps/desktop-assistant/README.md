# Desktop assistant

Tauri v2 shell for Amber. The native host starts
the helper and bridges commands and subscription events between helper
stdio and the webview. See [Helper-owned conversations](../../../docs/thick-helper/README.md).

To install the prebuilt desktop app, see
[Install the desktop app on macOS Apple Silicon](../../../INSTALL.md#desktop-app-on-macos-apple-silicon).

The app uses Tauri's isolation IPC pattern. The main webview is built from
`src/`, while the isolation application is intentionally tiny and built from
`isolation/` into `dist-isolation/`.

Native navigation callbacks only allow app documents and `about:blank`/`about:srcdoc`;
they never launch external applications, and new windows are denied. The main,
changelog, and licenses documents use `installExternalLinkHandler` to open clicked
HTTP(S) and mailto links through the explicit `open_external_url` command. Keep this
handler installed when adding another document window.

```sh
pnpm -F @camber/desktop-assistant dev
pnpm -F @camber/desktop-assistant build:web
pnpm -F @camber/desktop-assistant check:types
pnpm -F @camber/desktop-assistant test:unit
```

## Rust build cache

`tauri.conf.json` sets [mr boxington](https://mr-boxington.jdx.dev) (`mbx`) as
the cargo runner, so `tauri dev` and `tauri build` share compiled artifacts
across every checkout and worktree on the machine (`make setup` installs it;
see [INSTALL.md](../../../INSTALL.md#build-from-source)). On a checkout without
an existing `src-tauri/target/`, mbx also replaces `target/` with a symlink
into its managed store, so abandoned worktrees stop stranding gigabytes. A
checkout that already has a real `target/` keeps it; delete that directory once
to move the worktree onto the managed store.

To build without it, pass the runner explicitly:

```sh
pnpm -F @camber/desktop-assistant tauri build --runner cargo
```

Signed CI builds use Cargo directly. They can restore compiled dependencies
from a successful mainline desktop release with a matching Cargo manifest,
lockfile, toolchain and runner image. Each release rebuilds the desktop crate
with its stamped version and web assets before signing. A cache miss builds
from source.

`download:binaries` installs the highest published `helper/v*` runtime on a
fresh checkout and then reuses its local `.version` stamps to select the same
release. Run `pnpm -F @camber/desktop-assistant download:binaries:refresh` to
check for a newer runtime, or set
`CAMBER_HELPER_VERSION=helper/vM.m.p` to install an exact release. Older
helper releases use Camber asset names and are installed under the Amber
sidecar names.
The script also writes `src-tauri/binaries/remote-helper-runtime.json`, which
Tauri bundles as a resource. It records the selected release's helper and CLI
archive hashes from GitHub or `CAMBER_RUNTIME_ARTIFACT_DIR`. Local helper builds
write an empty asset list.

When a debug build has no pinned helper release, **Set up over SSH** builds
`amber-helper` and `amber` on the Mac from the desktop's current checkout,
including uncommitted changes. Both targets use Go and support amd64 and arm64.
Linux builds require `zig` on the Mac’s PATH for static cross-compilation.
macOS builds use Clang.
The first build can take several minutes. Setup compares SHA-256 checksums
before uploading the binaries over SSH and verifies each file before replacing it.

The desktop bundle uses the Amber macOS `icon.icns` in `src-tauri/icons`.
Regenerate the platform assets with the [Amber icon exporter](../../../design/amber/README.md#build),
then use the following files from `design/amber/exports`. The exporter grades
the rim at 16 and 32 physical pixels before building the macOS icon.

| Export                                         | Desktop path                      |
| ---------------------------------------------- | --------------------------------- |
| `macOS/Amber.icns`                             | `src-tauri/icons/icon.icns`       |
| `macOS/AppIcon.appiconset/icon_32x32.png`      | `src-tauri/icons/32x32.png`       |
| `macOS/AppIcon.appiconset/icon_32x32@2x.png`   | `src-tauri/icons/64x64.png`       |
| `macOS/AppIcon.appiconset/icon_128x128.png`    | `src-tauri/icons/128x128.png`     |
| `macOS/AppIcon.appiconset/icon_128x128@2x.png` | `src-tauri/icons/128x128@2x.png`  |
| `macOS/AppIcon.appiconset/icon_512x512.png`    | `src-tauri/icons/icon.png`        |
| `macOS/AppIcon.appiconset/icon_512x512@2x.png` | `src-tauri/icons/icon-source.png` |
| `Web/favicon-32.png`                           | `public/icon.png`                 |

The desktop bundles the `amber` CLI beside its app executable. For standalone
installation, source builds, agent skill setup, and orchestration examples, see
the [Amber CLI guide](../../../docs/amber-cli.md).
The internal desktop executable is named `amber-desktop` so it can coexist
with `amber` on case-insensitive macOS filesystems.

Keep native icon sources under `src-tauri/icons`, outside `public`. Vite copies
the webview favicon and terminal Nerd Font faces from `public`. Terminal fonts
are requested when the chosen terminal font is used; retain
their private-use glyphs. Shared Vite configuration keeps KaTeX's original WOFF2
faces and removes its redundant WOFF/TTF fallbacks for the supported modern hosts.

Bootstrap reads share one pre-mount snapshot in `src/desktopBootstrap.ts`.
Settings, version, home directory and accent reconciliation overlap. Theme and
font application must finish before mount; focus/fullscreen probes run together
after that phase so slow settings cannot age the initial window state. The
Node-based unit tests in `src/desktopBootstrap.test.ts` cover this ordering and
startup failure propagation. Keep the Node runner scoped to that suite; CI runs
the external-link DOM tests separately with Vitest.
