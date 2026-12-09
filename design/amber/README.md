# Amber icon

A code chevron caught in a block of amber. The block's outline is the macOS 26
icon shape, so the whole icon is the resin. The 1024 px masters live in
[renders](renders/), with the empty block, the alternate icon, in
[renders/alt-none](renders/alt-none/). The platform packages are rebuilt from
them, not kept in git: `export.py` writes `exports/` and `contact-sheet.png`,
which shows every size at actual pixels for the 16, 32 and 64 px checks.
[handoff](handoff/) is what goes to the developer.
[reference/astra-1.png](reference/astra-1.png) is the concept the render follows.

## Build

From this directory, with ImageMagick on PATH and Python 3.10 or newer for the
exporter:

```sh
blender_bin=/Applications/Blender.app/Contents/MacOS/Blender
"$blender_bin" -b --factory-startup -P blender/build.py -- --resolution 1024 --samples 300 --variant all
python3 export.py
```

The empty block is the alternate icon. Render its masters into their own
folder and export them under their own asset set name:

```sh
"$blender_bin" -b --factory-startup -P blender/build.py -- --inclusion none --resolution 1024 --samples 300 --variant all --out renders/alt-none --blend blender/Amber-empty.blend
python3 export.py --renders renders/alt-none --set AppIcon-Empty --out exports-empty
```

`--set` names the asset catalog sets and suffixes the Android resources
(`ic_launcher_empty`), so both icons fit in one app.

The builder makes the scene from nothing and renders on Metal when it is
available. All four masters at 1024 take about 35 minutes on an M3.

`--variant none` saves a scene without rendering.

## The scenes and their variants

`blender/` keeps three scenes, each saved with the settings its master renders
with, so opening one and pressing F12 renders that master to its place in
`renders/`:

| Scene               | Master it renders            | Variants it also renders  |
|---------------------|------------------------------|---------------------------|
| `Amber.blend`       | `renders/tile.png`           | foreground, dark, tinted  |
| `Amber-empty.blend` | `renders/alt-none/tile.png`  | foreground, dark, tinted  |
| `Amber-hero.blend`  | `renders/hero/hero.png`      | none                      |

Each icon's four masters come from one scene. The geometry, camera and lights
stay the same; four settings change, and
[`blender/variants.py`](blender/variants.py) holds their values in `VARIANTS`:

- **tile** is the full-bleed square the platform files are cut from: the block
  over a warm near-black backdrop.
- **foreground** is the block alone on transparency, for Icon Composer, the
  macOS grid and visionOS. The film goes transparent and the `Backdrop` plane
  stops rendering.
- **dark** is the iOS dark appearance: exposure, the `Backdrop` emission and
  the light table's `Glow gain` node all go down, so the block glows from a
  darker room.
- **tinted** is the iOS tinted appearance: the foreground render, made
  greyscale with ImageMagick after Blender writes it. Blender never shows it
  grey.

The hero is a different scene, not a variant: `--hero` builds its own camera,
floor and studio lights.

To render variants from a saved scene, run `variants.py` against it. It applies
a variant's settings and renders, without rebuilding anything:

```sh
"$blender_bin" -b blender/Amber.blend -P blender/variants.py -- dark
"$blender_bin" -b blender/Amber-empty.blend -P blender/variants.py -- all
"$blender_bin" -b blender/Amber.blend -P blender/variants.py -- all --out /tmp/amber --percent 25 --samples 64
```

With no `--out` it overwrites the masters, which is right after a change and
wrong for a quick look. `--percent` and `--samples` make a quick look cheap.
In Blender's interface the same settings are Render Properties > Film >
Transparent, Color Management > Exposure, the `Backdrop` object's visibility
and material, and the `Glow gain` node in the `Light table` material.

A change to the scene belongs in `build.py`: the builder makes each scene from
nothing and saves over the `.blend`, so an edit made only in Blender lasts until
the next build. Try it in Blender, then carry it into `build.py`.

For a lighting check, render one variant small and leave the saved scene as it
is:

```sh
"$blender_bin" -b --factory-startup -P blender/build.py -- --variant tile --resolution 512 --samples 192 --out /tmp/amber --no-save
```

`--optics` turns the smoke and bloom off, to judge the refraction alone.
`--palette orange` brings back the earlier, more saturated colour; the
default is `honey`.

## Small icons

The default icon’s macOS, Windows and web exports soften the bright glass
rim at 16 and 32 physical pixels. The shape and chevron use the same
artwork across sizes. See the [native-size comparison](handoff/Amber-small-rim-comparison.png).

## Swap the inclusion

Pass a text glyph, a filled SVG path, or a front-facing OBJ or GLB. Model
coordinates use X right, Y up and Z toward the camera. The builder centres and
sizes it, and gives it the inclusion's material and pose.

```sh
"$blender_bin" -b --factory-startup -P blender/build.py -- --inclusion 'text:λ' --variant all
"$blender_bin" -b --factory-startup -P blender/build.py -- --inclusion 'text:A' --font /path/to/Serif-Bold.ttf --variant tile
```

Two shapes are built in, `prompt` (`>_`) and `bug`, and `none` leaves the block
empty. A letter is turned about two axes, further than the chevron, so it
reads as a cast object. Use a font you may ship.

`--tilt X,Y,Z` sets the inclusion's pose in degrees, in place of its default;
write it as `--tilt=-13,16,8` when it starts with a minus. An imported model is
flattened to a quarter of its width deep, which suits an extruded outline;
`--depth 0.6` keeps a solid object's thickness.

Two steps follow the inclusion, so a new one needs no tuning:

- **Counter-warp.** The builder traces the straight-down camera ray at each of
  the inclusion's vertices, refracts it at the resin's top surface (IOR 1.54),
  and moves the vertex to where the ray reaches its depth. The inclusion then
  reads in its true shape, while the smoke and walls around it still bend.
- **Halo.** A distance map of the inclusion's footprint drives a glow in the
  resin just outside its outline, below its face, so the shape stands out at
  small sizes.

## Marketing shot

`--hero` renders the block at 16:10 from front-right and above, standing on a
dark polished floor: a product shot, not an icon.

```sh
"$blender_bin" -b --factory-startup -P blender/build.py -- --hero --resolution 1600 --samples 400 --out renders/hero --blend blender/Amber-hero.blend
```

The inclusion turns to face the camera, and the counter-warp traces rays from
the camera's position, so the shape still reads true through the tilted top.
The studio lights are linked to the block alone, which leaves the floor dark
but for its reflections.

## How the amber is lit

- Amber is a long-pass filter: it absorbs blue below about 450 nm and lets
  green through gradually, so thin resin reads honey gold and long paths go
  orange to cognac. The resin absorbs that way and scatters gold in thin
  ridges of smoke. The walls carry less absorption, so they stay gold.
- The left wall is the key. Fill from the other walls and a warm light under
  the resin give the main icon a more even honey-gold face. Its broader swirls
  and soft changes in absorption give the light depth. See the
  [comparison with the New Conversation hero](handoff/Amber-resin-comparison.png).
- A warm surround, seen only through the resin and in its reflections, gives
  the rolled edge a polished rim. Noise around the perimeter breaks the rim
  into a few flares with dark gaps.
- Softboxes put a window on the top-left corner and thin lines on the shoulders.
- The bubbles are sized to show at Dock sizes (128 and 256 px). At 32 px they
  disappear, by design.
