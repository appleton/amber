"""Render a saved Amber scene as one of its variants.

The tile, foreground, dark and tinted masters come from one scene: only the
settings in VARIANTS differ. build.py applies them between renders, and this
file applies them to a saved .blend:

    blender -b blender/Amber.blend -P blender/variants.py -- dark
    blender -b blender/Amber-empty.blend -P blender/variants.py -- all --out /tmp/empty --percent 25 --samples 64

With no --out, each variant overwrites its master next to the scene's render path.
"""
import sys
from pathlib import Path
from subprocess import run

import bpy

# What each variant changes. transparent: no film background, Backdrop hidden.
# glow: the light table's "Glow gain" node, the light coming up through the resin.
# backdrop: strength of the warm near-black plane seen past the block's corners.
# grey: converted to greyscale after rendering, with ImageMagick, not in Blender.
VARIANTS = {
    "tile": dict(transparent=False, glow=0.12, backdrop=1.0, exposure=-0.65, grey=False),
    "foreground": dict(transparent=True, glow=0.12, backdrop=1.0, exposure=-0.65, grey=False),
    "dark": dict(transparent=False, glow=0.08, backdrop=0.4, exposure=-2.1, grey=False),
    "tinted": dict(transparent=True, glow=0.12, backdrop=1.0, exposure=-0.65, grey=True),
}


def is_hero(scene):
    return "Floor" in scene.objects


def apply(scene, name):
    """Set the scene up to render variant `name`; the hero scene has only one."""
    v = VARIANTS["tile" if is_hero(scene) else name]
    scene.render.film_transparent = v["transparent"]
    scene.cycles.film_transparent_glass = False
    bpy.data.objects["Backdrop"].hide_render = v["transparent"] or is_hero(scene)
    bpy.data.materials["Light table"].node_tree.nodes["Glow gain"].inputs[1].default_value = v["glow"]
    bpy.data.materials["Backdrop"].node_tree.nodes["Emission"].inputs["Strength"].default_value = v["backdrop"]
    scene.view_settings.exposure = v["exposure"]


def render(scene, name, path):
    apply(scene, name)
    scene.render.filepath = str(path)
    bpy.ops.render.render(write_still=True)
    if VARIANTS[name]["grey"]:
        run(["magick", "mogrify", "-colorspace", "Gray", str(path)], check=True)


def main(argv):
    import argparse

    p = argparse.ArgumentParser(prog="variants.py")
    p.add_argument("variant", choices=[*VARIANTS, "all"])
    p.add_argument("--out", help="folder for the PNGs; default: beside the scene's render path")
    p.add_argument("--percent", type=int, help="render at this share of full size, for a quick look")
    p.add_argument("--samples", type=int, help="override the scene's samples, for a quick look")
    args = p.parse_args(argv)
    scene = bpy.context.scene
    if args.percent:
        scene.render.resolution_percentage = args.percent
    if args.samples:
        scene.cycles.samples = args.samples
    names = list(VARIANTS) if args.variant == "all" else [args.variant]
    if is_hero(scene):
        names = ["tile"]
    folder = Path(args.out) if args.out else Path(bpy.path.abspath(scene.render.filepath)).parent
    folder.mkdir(parents=True, exist_ok=True)
    for name in names:
        stem = "hero" if is_hero(scene) else name
        render(scene, name, folder / f"{stem}.png")


if __name__ == "__main__" and "--" in sys.argv:
    main(sys.argv[sys.argv.index("--") + 1:])
