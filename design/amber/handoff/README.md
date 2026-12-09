_(written with the help of an AI agent)_

# Amber app icon: files

`Amber-icon-sheet.png` shows the icon in a Dock beside other apps, then each
version at 256, 128, 64, 32 and 16 px: default, dark and tinted, then the
alternate icon in the same three, then one more alternative. `Amber-hero.png` is a product shot of the block for marketing,
not an icon. `Amber-dock-mock.png` is the Dock on its own. The icon is a code
chevron caught in a block of amber. The block's outline is the macOS 26 icon
shape, so the artwork already fills the system's mask.

## Where each file goes

| Platform      | Files                                     | Use                                                                                   |
|---------------|-------------------------------------------|---------------------------------------------------------------------------------------|
| macOS         | `macOS/AppIcon.appiconset`                | Drop into the app's asset catalog. Sized 16 to 1024 px on Apple's 824 px grid, shadow baked in |
| macOS         | `macOS/Amber.icns`                        | The same icon as one file, for builds without an asset catalog                         |
| macOS 26, iOS 26 | `IconComposer/foreground.png`, `background.png` | Layers for Icon Composer, if you build the icon there instead                  |
| iOS, iPadOS   | `iOS/AppIcon.appiconset`                  | Single 1024 px icon with default, dark and tinted appearances                          |
| watchOS       | `watchOS/AppIcon.appiconset`              | Single 1024 px icon                                                                    |
| visionOS      | `visionOS/AppIcon.solidimagestack`        | Front (amber) and back layers                                                          |
| Android       | `Android/res`                             | Copy into `app/src/main/res`. Adaptive icon `ic_launcher` with a monochrome layer      |
| Android       | `Android/play-store.png`                  | Play Store listing icon, 512 px                                                        |
| Windows       | `Windows/Amber.ico`                       | 16 to 256 px in one file                                                               |
| Web           | `Web/`                                    | Favicons, apple-touch-icon, PWA icons, and `site.webmanifest` that names them          |

Android puts the whole amber tile in the background layer, full bleed, and
leaves the foreground layer empty, so the launcher's mask cuts the amber itself.

`masters/` holds the four 1024 px renders the files were made from: `tile`
(default), `dark`, `foreground` (transparent outside the block) and `tinted`
(greyscale). Use them if you need a size or format that isn't here.

## The alternate icon

`Alternate-empty/` holds a second icon, the amber block with nothing inside,
in the same layout as the platform folders above, with its own `masters/`.
Its sets are named `AppIcon-Empty`, so it sits beside the default:

- **iOS, iPadOS:** add `AppIcon-Empty.appiconset` to the same asset catalog,
  list it under Alternate App Icon Sets in the target's build settings, and
  switch to it with `setAlternateIconName("AppIcon-Empty")`.
- **macOS:** ship it as the app's icon in place of the default, or set it at
  run time with `NSApplication.shared.applicationIconImage`; `Amber.icns` in
  `macOS/` is the same icon as one file.
- **Android:** its resources end in `_empty` (`ic_launcher_empty` and its
  drawables), so they merge into the same `res`. Point an `activity-alias` at
  `@mipmap/ic_launcher_empty` to offer it.
- **Windows, Web:** whole replacements, used instead of the default files.

`masters/alternatives/prompt.png` is one more version, a `>_` prompt, as a
1024 px master only. If you choose it, the platform files can be rebuilt from it.
