# AGENTS.md: the Amber icon

`blender/build.py` is the source of truth for the scene: it builds each scene
from nothing and saves it over its `.blend`. The `.blend` files, the masters in
`renders/` and the packages from `export.py` are all outputs of it.
[README.md](README.md) has the commands; §The scenes and their variants says
what each scene and variant is.

## Making a change

1. **Change `build.py`.** An edit made only in a `.blend` is overwritten by the
   next build. When the user asks for a tweak in Blender, make it, then carry
   it into `build.py` so the build reproduces it.
2. **Preview cheaply** into a scratch folder, so the masters stay as they are:
   `build.py -- --variant tile --resolution 512 --samples 128 --out <scratch> --no-save`.
   Done when the preview shows the change and nothing else moved.
3. **Judge it at the sizes that matter.** Downscale the preview to 64, 32 and
   16 px with ImageMagick (`-filter Lanczos -resize`) and look at each. The
   inclusion reads at 32 px, or the change is not done.
4. **Render the masters** for every icon the change touches, each with its own
   `--out` and `--blend` (the README's Build commands). Each icon's four
   masters take about 35 minutes on an M3; run them in the background.
5. **Check each saved scene** renders its masters:
   `blender -b blender/<scene>.blend -P blender/variants.py -- all --out <scratch> --percent 25 --samples 96`,
   then compare each PNG with its master downscaled to the same size. Done
   when mean colours agree within a few levels and RMSE stays near 2%, the
   noise of a 96-sample render.
6. **Export** with `export.py`, the default icon and the alternate
   (`--renders renders/alt-none --set AppIcon-Empty --out exports-empty`).

## Reference

- **Variants** are settings, not scenes: `VARIANTS` in `blender/variants.py`
  holds them, and both `build.py` and `variants.py` apply them from there. A
  new variant is a new entry there; give it a master and an export use.
- **Tinted** turns grey in ImageMagick after the render. A tinted render seen
  inside Blender is the colour foreground.
- **The hero** is its own scene (`--hero`), with its own camera, floor and
  lights linked to the block. Variants do not apply to it.
- **Names `variants.py` relies on:** the `Backdrop` object and material, and
  the `Glow gain` node in the `Light table` material. Rename one in
  `build.py` and rename it in `variants.py` too.
- **Negative numbers** after an option need the `=` form: `--tilt=-13,16,8`.
  Blender's argument parser reads `-13,16,8` as a flag.
- **`export.py` needs Python 3.10 or newer**; macOS's own `python3` is 3.9.
- **Git** keeps the sources, masters, scenes and handoff images. `exports/`,
  `exports-empty/`, the contact sheet and the zip are rebuilt by `export.py`,
  and `.gitignore` keeps them out.
