"""Build the Amber icon scene from nothing and render its variants.

    Blender -b --factory-startup -P blender/build.py -- [options]

The whole icon is the piece of amber: a deep block of polished resin whose
outline is the icon shape, its edges rounded and its top gently wavy, with a dark inclusion suspended inside.
It glows because a warm light table sits under it, seen only through the
resin (as in the Jurassic Park prop). The camera looks straight down, so the
silhouette is exactly the icon shape and the dome refracts what's inside.

The inclusion is swappable: --inclusion chevron (default), text:<glyph>, or a
path to an .svg, .obj, .glb/.gltf. It is normalised to the same size, depth
and pose.

Renders (in --out): tile.png (opaque, corners filled, for full-bleed
platforms), foreground.png (the slab alone on transparency, its alpha the
squircle), dark.png, tinted.png (grayscale of the slab, for tinted/mono).
"""
import argparse
import math
import os
import random
import sys
from pathlib import Path

import bmesh
import bpy
from mathutils import Matrix, Vector

ROOT = Path(__file__).resolve().parents[1]
p = argparse.ArgumentParser()
p.add_argument("--inclusion", default="chevron")
p.add_argument("--resolution", type=int, default=1024)
p.add_argument("--samples", type=int, default=384)
p.add_argument("--variant", default="all", help="all, none (save the scene only), or a comma list of tile,foreground,dark,tinted")
p.add_argument("--out", default=str(ROOT / "renders"))
p.add_argument("--view", default="Standard")
p.add_argument("--font", help="font file for a text: inclusion")
p.add_argument("--hero", action="store_true",
               help="a three-quarter product shot of the block on a dark floor, for marketing: not an icon")
p.add_argument("--depth", type=float, default=0.24,
               help="an imported inclusion's greatest depth, as a share of its width; raise it for a solid object")
p.add_argument("--tilt", help="the inclusion's pose as X,Y,Z degrees, in place of its default")
p.add_argument("--palette", default="honey", help="honey (default) or orange, the earlier look")
p.add_argument("--optics", action="store_true", help="smoke and bloom off, to judge the refraction alone")
p.add_argument("--blend", default=str(ROOT / "blender" / "Amber.blend"), help="where to save the scene")
p.add_argument("--no-save", action="store_true", help="skip saving the scene")
args = p.parse_args(sys.argv[sys.argv.index("--") + 1:] if "--" in sys.argv else [])
default_icon = not args.hero and args.inclusion == "chevron"

bpy.ops.wm.read_factory_settings(use_empty=True)
scene = bpy.context.scene
rng = random.Random(218)

# --- render -----------------------------------------------------------------
scene.render.engine = "CYCLES"
cy = scene.cycles
cy.samples = args.samples
cy.use_denoising = True
cy.max_bounces = 32
cy.transmission_bounces = 32
cy.transparent_max_bounces = 32
cy.volume_bounces = 5
cy.caustics_refractive = True
cy.caustics_reflective = True
cy.blur_glossy = 0.3
prefs = bpy.context.preferences.addons["cycles"].preferences
try:
    prefs.compute_device_type = "METAL"
    prefs.refresh_devices()
    for dev in prefs.devices:
        dev.use = dev.type == "METAL"
    if any(d.use for d in prefs.devices):
        cy.device = "GPU"
except (TypeError, RuntimeError):
    pass
scene.render.resolution_x = scene.render.resolution_y = args.resolution
if args.hero:
    scene.render.resolution_y = round(args.resolution * 0.625)  # 16:10
scene.render.image_settings.file_format = "PNG"
scene.render.image_settings.color_mode = "RGBA"
scene.render.image_settings.color_depth = "16"
if args.view.startswith("AgX"):
    scene.view_settings.view_transform = "AgX"
    scene.view_settings.look = args.view
else:
    scene.view_settings.view_transform = args.view


def nodes_of(mat):
    mat.use_nodes = True
    return mat.node_tree.nodes, mat.node_tree.links


def principled(name, color, rough, metal=0.0, **extra):
    mat = bpy.data.materials.new(name)
    nodes, _ = nodes_of(mat)
    bs = nodes["Principled BSDF"]
    bs.inputs["Base Color"].default_value = (*color, 1)
    bs.inputs["Roughness"].default_value = rough
    bs.inputs["Metallic"].default_value = metal
    for key, val in extra.items():
        bs.inputs[key.replace("_", " ")].default_value = val
    return mat, bs


def emission(name, color, strength):
    mat = bpy.data.materials.new(name)
    nodes, links = nodes_of(mat)
    nodes.remove(nodes["Principled BSDF"])
    em = nodes.new("ShaderNodeEmission")
    em.inputs["Color"].default_value = (*color, 1)
    em.inputs["Strength"].default_value = strength
    links.new(em.outputs[0], nodes["Material Output"].inputs["Surface"])
    return mat, em


def link(obj):
    scene.collection.objects.link(obj)
    return obj


def seen_only_through_resin(obj):
    obj.visible_camera = False
    obj.visible_shadow = False
    obj.visible_diffuse = False
    obj.visible_glossy = False


if args.optics:
    pass  # applied where smoke and bloom are built

# --- the amber block ------------------------------------------------------------
# The outline is the macOS 26 icon shape: a smoothed rounded square whose corner
# radius is 214/824 of its width with corner smoothing 0.645 (fitted to a macOS
# 26.6 render; iOS masks with a near-identical shape). It is built the way
# Figma builds "smooth corners": a straight edge eases into a circular arc
# through two cubic Béziers on each side of every corner.
HALF = 1.0            # the block spans -1..1: the full frame
CORNER_R = 214 / 824  # as a fraction of the width
SMOOTHING = 0.645
HEIGHT_TOP = 0.56     # top face above the middle
HEIGHT_BOT = 0.44     # base below the middle
EDGE_R = 0.38         # radius of the rounded edges, top and bottom
DOME = 0.20           # how much the top swells in the middle
CAP_N = 3.6           # how flat the top stays before it rolls (higher: flatter)
CAP_ROLL = 2.6        # how the roll meets the wall (higher: tighter shoulder)
WAVE = 0.010          # amplitude of the hand-polished waviness on the top
WAVE_FINE = 0.0       # a finer second octave
RING_FROM, RING_TO, RING_GAIN = 0.74, 0.98, 0.0  # the rim-glow frame under the edge
SURROUND = 9.0        # brightness of the warm surround the edges see and reflect
GLOW_EDGE_FROM = 0.82  # where the inner glow starts, as a fraction of the half-width
GLOW_EDGE = 0.0       # strength of the glow just inside the walls
GLOW_WISP = 0.0       # strength of the glowing filaments through the body
SMOKE_MIN, SMOKE_MAX = 0.0, 3.5  # scattering density: clear resin to the dense ridges
WALL_LIGHT = 1.60      # scale on the wall and under lights
ABSORB = 5.2 if default_icon else 6.0  # mean absorption density
# Amber is a long-pass filter: it takes out blue below about 450 nm and lets
# green through gradually, so thin resin reads honey gold and only long paths
# go orange to cognac. "orange" is the earlier, more saturated look.
PALETTES = {
    "honey": dict(absorb=(0.98, 0.80, 0.30), scatter=(1.0, 0.78, 0.26), halo=(1.0, 0.55, 0.12),
                  table=(1.0, 0.50, 0.16), surround=(1.0, 0.72, 0.26), wall=(1.0, 0.84, 0.42),
                  under=(1.0, 0.74, 0.34)),
    "orange": dict(absorb=(0.97, 0.64, 0.08), scatter=(1.0, 0.62, 0.08), halo=(1.0, 0.36, 0.04),
                   table=(1.0, 0.35, 0.08), surround=(1.0, 0.56, 0.08), wall=(1.0, 0.74, 0.18),
                   under=(1.0, 0.6, 0.2)),
}
PAL = PALETTES[args.palette]
# the hero camera: a long lens from front-right and above, nearly isometric
HERO_VIEW = Vector((0.55, -1.0, 1.30)).normalized()
HERO_EYE = HERO_VIEW * 14.0
ABSORB_COLOR = PAL["absorb"]
SMOKE_WALL = 0.7       # smoke density near the walls
ABSORB_WALL = 0.6      # absorption near the walls
FLOW_ANGLE = 32       # direction the filaments run, degrees
FLOW_IOR = 1 / 1.54   # relative IOR of the ribbons: thin air gaps, so they TIR
SPANGLE_IOR = 1 / 1.54
SHOULDER = 0.0       # inset ripple of the shoulder, inside the outline
SHOULDER_LOBES = 7
FLANK_A, FLANK_B = 40.0, 22.0  # the flank strips' strengths
RIBBON_RIPPLE = 0.010  # how much the ribbons undulate along their length
WAVE_UNDER = 0.03     # waviness of the roll and the base


def smooth_corner_outline(per_corner=96):
    """The icon outline as points, counter-clockwise, for a 2x2 square."""
    w = 2 * HALF
    R = CORNER_R * w
    xi = SMOOTHING
    p = min((1 + xi) * R, w / 2)
    arc = 90 * (1 - xi)
    arc_len = math.sin(math.radians(arc / 2)) * R * math.sqrt(2)
    alpha = (90 - arc) / 2
    p3p4 = R * math.tan(math.radians(alpha / 2))
    beta = 45 * xi
    c = p3p4 * math.cos(math.radians(beta))
    d = c * math.tan(math.radians(beta))
    bb = (p - arc_len - c - d) / 3
    aa = 2 * bb

    def bez(p0, p1, p2, p3, n):
        out = []
        for k in range(n):
            t = k / n
            mt = 1 - t
            out.append(tuple(mt**3 * p0[i] + 3 * mt * mt * t * p1[i] + 3 * mt * t * t * p2[i] + t**3 * p3[i]
                             for i in range(2)))
        return out

    # One corner, in a frame where the corner is at (w, 0) of a square [0,w]x[0,w]
    # with y pointing down the right edge (top-right corner, top edge to right edge).
    s0 = (w - p, 0.0)
    e1 = (w - p + aa + bb + c, d)
    pts = bez(s0, (w - p + aa, 0.0), (w - p + aa + bb, 0.0), e1, per_corner // 3)
    centre = (w - R, R)
    a0 = math.atan2(e1[1] - centre[1], e1[0] - centre[0])
    steps = per_corner // 3
    for k in range(steps):
        ang = a0 + math.radians(arc) * k / steps
        pts.append((centre[0] + R * math.cos(ang), centre[1] + R * math.sin(ang)))
    e2 = (w - d, p - aa - bb - c)
    pts += bez(e2, (w, p - aa - bb), (w, p - aa), (w, p), per_corner // 3)
    # Map to centred coordinates, y up, top-right corner, then rotate to all four.
    corner = [(x - HALF, HALF - y) for x, y in pts]
    outline = []
    for q in range(4):
        ca, sa = math.cos(-q * math.pi / 2), math.sin(-q * math.pi / 2)
        seg = [(x * ca - y * sa, x * sa + y * ca) for x, y in corner]
        outline += seg
        # the straight edge to the next corner
        nxt = seg[-1]
        outline.append(nxt)
    outline = list(reversed(outline))  # counter-clockwise
    return outline


OUTLINE = smooth_corner_outline()


def wave(x, y):
    """Low, irregular undulation, about 0.9 across: polished by hand, not machined."""
    k = 2 * math.pi / 0.9
    return (0.6 * math.sin(k * (0.8 * x + 0.3 * y) + 0.7) * math.cos(k * (0.25 * x - 0.9 * y) - 0.4)
            + 0.4 * math.sin(k * (0.55 * x - 0.65 * y) + 1.9))


def ripple(x, y):
    """The finer octave, about 0.35 across."""
    k = 2 * math.pi / 0.35
    return math.sin(k * (0.7 * x + 0.5 * y) + 0.3) * math.cos(k * (0.45 * x - 0.8 * y) + 1.1)


def scoop(x, y):
    """The base dips deeper off-centre, so the resin is thicker there."""
    return 0.15 * math.exp(-((x + 0.25) ** 2 + (y - 0.2) ** 2) / 0.45)


def block_mesh():
    """A rounded block: the outline, scaled inward, swept through a profile of
    (inset, height) pairs that runs over the top, round the edge and under."""
    # One smooth curve over the top: a superellipse cap that is nearly flat in
    # the middle and rolls down to meet the wall vertically. No seams for the
    # light to catch. The base is the same, shallower.
    prof = []
    n_cap, n_side = 90, 10
    cap_top = EDGE_R + DOME
    for k in range(1, n_cap + 1):            # the top, centre outwards
        t = k / n_cap
        s_ = 1 - (1 - t) ** 1.8              # denser towards the edge
        h = (1 - s_ ** CAP_N) ** (1 / CAP_ROLL)
        prof.append((s_, HEIGHT_TOP - EDGE_R + cap_top * h - DOME * 0, True, h))
    for k in range(1, n_side):                # the wall
        z = (HEIGHT_TOP - EDGE_R) - (HEIGHT_TOP + HEIGHT_BOT - 2 * EDGE_R) * k / n_side
        prof.append((1.0, z, False, 0.0))
    for k in range(n_cap, 0, -1):             # the base, edge inwards
        t = k / n_cap
        s_ = 1 - (1 - t) ** 1.8
        h = (1 - s_ ** CAP_N) ** (1 / CAP_ROLL)
        prof.append((s_, -(HEIGHT_BOT - EDGE_R) - EDGE_R * h, False, -h))
    N = len(OUTLINE)
    verts = [(0.0, 0.0, HEIGHT_TOP + DOME + WAVE * wave(0, 0) + WAVE_FINE * ripple(0, 0))]
    for s, z, top, h in prof:
        for x, y in OUTLINE:
            # Ripple the shoulder: rings just inside the outline step in and
            # out along the perimeter (the outline ring itself stays pinned),
            # so neighbouring slopes see the flank lights differently.
            phi = math.atan2(y, x)
            w_ = math.sin(math.pi * min(1.0, max(0.0, (s - 0.84) / 0.16)))
            lobes = math.sin(SHOULDER_LOBES * phi + (0.0 if z >= 0 else math.pi / 2)) \
                + 0.5 * math.sin(2.7 * SHOULDER_LOBES * phi + 1.3)
            se = s - SHOULDER * w_ * lobes
            px, py = x * se, y * se
            if h > 0:      # the top: waviness fades out down the roll
                zz = z + h ** 3 * (WAVE * wave(px, py) + WAVE_FINE * ripple(px, py))
            elif h < 0:    # the base, scooped off-centre
                zz = z - (-h) ** 3 * (scoop(px, py) - WAVE_UNDER * wave(px + 3.1, py - 1.7))
            else:
                zz = z
            verts.append((px, py, zz))
    verts.append((0.0, 0.0, -HEIGHT_BOT - scoop(0, 0) + WAVE_UNDER * wave(3.1, -1.7)))
    faces = []
    for i in range(N):
        faces.append((0, 1 + i, 1 + (i + 1) % N))
    for j in range(len(prof) - 1):
        for i in range(N):
            a_, b_ = 1 + j * N, 1 + (j + 1) * N
            n = (i + 1) % N
            faces.append((a_ + i, b_ + i, b_ + n, a_ + n))
    last = 1 + (len(prof) - 1) * N
    for i in range(N):
        faces.append((last + i, len(verts) - 1, last + (i + 1) % N))
    return verts, faces


verts, faces = block_mesh()
me = bpy.data.meshes.new("Amber block")
me.from_pydata(verts, [], faces)
bm = bmesh.new()
bm.from_mesh(me)
bmesh.ops.remove_doubles(bm, verts=bm.verts, dist=1e-6)
bmesh.ops.recalc_face_normals(bm, faces=bm.faces)
bm.to_mesh(me)
bm.free()
for f in me.polygons:
    f.use_smooth = True
slab = link(bpy.data.objects.new("Amber block", me))
sub = slab.modifiers.new("Polish", "SUBSURF")
sub.levels = sub.render_levels = 1

# The resin. Its surface is polished glass to the camera but transparent to
# shadow rays, so lights reach the smoke inside directly (Cycles cannot send
# direct light through glass); absorption still tints those rays, which gives
# the gold-to-red falloff with depth.
resin = bpy.data.materials.new("Amber resin")
rn, rl = nodes_of(resin)
glass = rn["Principled BSDF"]
glass.inputs["Base Color"].default_value = (1, 1, 1, 1)
glass.inputs["Roughness"].default_value = 0.0
glass.inputs["Transmission Weight"].default_value = 1.0
glass.inputs["IOR"].default_value = 1.54
glass.inputs["Coat Weight"].default_value = 0.25
glass.inputs["Coat Roughness"].default_value = 0.0
clear = rn.new("ShaderNodeBsdfTransparent")
lp = rn.new("ShaderNodeLightPath")
mix = rn.new("ShaderNodeMixShader")
rl.new(lp.outputs["Is Shadow Ray"], mix.inputs["Fac"])
rl.new(glass.outputs[0], mix.inputs[1])
rl.new(clear.outputs[0], mix.inputs[2])
rl.new(mix.outputs[0], rn["Material Output"].inputs["Surface"])

tc_ = rn.new("ShaderNodeTexCoord")


def _m(op, a=None, b=None, v1=None, v0=None):
    n = rn.new("ShaderNodeMath")
    n.operation = op
    if a is not None:
        rl.new(a, n.inputs[0])
    elif v0 is not None:
        n.inputs[0].default_value = v0
    if b is not None:
        rl.new(b, n.inputs[1])
    elif v1 is not None:
        n.inputs[1].default_value = v1
    return n


# Filaments: ridged noise on domain-warped coordinates stretched along one
# flow direction. The default icon keeps broader folds with fewer fine curls.
flow = rn.new("ShaderNodeMapping")
flow.inputs["Rotation"].default_value = (0.0, 0.0, math.radians(FLOW_ANGLE))
flow.inputs["Scale"].default_value = (1.0, 1.3, 1.0)
rl.new(tc_.outputs["Object"], flow.inputs["Vector"])
warp = rn.new("ShaderNodeTexNoise")
warp.inputs["Scale"].default_value = 0.9
warp.inputs["Detail"].default_value = 2.0
rl.new(flow.outputs[0], warp.inputs["Vector"])
warped = rn.new("ShaderNodeMix")
warped.data_type = "VECTOR"
warped.inputs["Factor"].default_value = 0.9
rl.new(flow.outputs[0], warped.inputs[4])
rl.new(warp.outputs["Color"], warped.inputs[5])
ridge_n = rn.new("ShaderNodeTexNoise")
ridge_n.inputs["Scale"].default_value = 2.4
ridge_n.inputs["Detail"].default_value = 3.0 if default_icon else 5.0
ridge_n.inputs["Roughness"].default_value = 0.55
rl.new(warped.outputs[1], ridge_n.inputs["Vector"])
r1 = _m("MULTIPLY_ADD", ridge_n.outputs["Fac"])
r1.inputs[1].default_value, r1.inputs[2].default_value = 2.0, -1.0
ridge_a = _m("POWER", _m("SUBTRACT", None, _m("ABSOLUTE", r1.outputs[0]).outputs[0], v0=1.0).outputs[0], v1=24.0)
# A finer octave: small curls riding on the big folds.
ridge_f = rn.new("ShaderNodeTexNoise")
ridge_f.inputs["Scale"].default_value = 2.2 * ridge_n.inputs["Scale"].default_value
ridge_f.inputs["Detail"].default_value = 4.0
ridge_f.inputs["Roughness"].default_value = 0.55
rl.new(warped.outputs[1], ridge_f.inputs["Vector"])
r2 = _m("MULTIPLY_ADD", ridge_f.outputs["Fac"])
r2.inputs[1].default_value, r2.inputs[2].default_value = 2.0, -1.0
ridge_b = _m("POWER", _m("SUBTRACT", None, _m("ABSOLUTE", r2.outputs[0]).outputs[0], v0=1.0).outputs[0], v1=16.0)
fine_ridge_weight = 0.18 if default_icon else 0.5
ridge = _m("ADD", ridge_a.outputs[0], _m("MULTIPLY", ridge_b.outputs[0], v1=fine_ridge_weight).outputs[0])

# Scatter: near-neutral albedo, forward-leaning, dense only in the ridges.
scat = rn.new("ShaderNodeVolumeScatter")
scat.inputs["Color"].default_value = (*PAL["scatter"], 1)
scat.inputs["Anisotropy"].default_value = 0.65
sd = rn.new("ShaderNodeMapRange")
sd.inputs["To Min"].default_value, sd.inputs["To Max"].default_value = (0, 0) if args.optics else (SMOKE_MIN, SMOKE_MAX)
rl.new(ridge.outputs[0], sd.inputs["Value"])
# Keep the smoke out of the resin above the inclusion: it lives near the
# walls and down in the depths, so the inclusion reads clear.
sep_ = rn.new("ShaderNodeSeparateXYZ")
rl.new(tc_.outputs["Object"], sep_.inputs[0])
ex = _m("POWER", _m("ABSOLUTE", sep_.outputs["X"]).outputs[0], v1=5.0)
ey = _m("POWER", _m("ABSOLUTE", sep_.outputs["Y"]).outputs[0], v1=5.0)
edist = _m("POWER", _m("ADD", ex.outputs[0], ey.outputs[0]).outputs[0], v1=0.2)
emask = rn.new("ShaderNodeMapRange")
emask.interpolation_type = "SMOOTHSTEP"
emask.inputs["From Min"].default_value, emask.inputs["From Max"].default_value = 0.68, 0.97
rl.new(edist.outputs[0], emask.inputs["Value"])
zmask = rn.new("ShaderNodeMapRange")
zmask.interpolation_type = "SMOOTHSTEP"
zmask.inputs["From Min"].default_value, zmask.inputs["From Max"].default_value = -0.26, -0.44
rl.new(sep_.outputs["Z"], zmask.inputs["Value"])
smask = _m("MAXIMUM", emask.outputs["Result"], zmask.outputs["Result"])
wall_smoke = _m("ADD", _m("MULTIPLY", emask.outputs["Result"], v1=SMOKE_WALL / SMOKE_MAX - 1).outputs[0], v1=1.0)
# A clear skin at the very edge: the glow sits behind polished glass.
skin = rn.new("ShaderNodeMapRange")
skin.interpolation_type = "SMOOTHSTEP"
skin.inputs["From Min"].default_value, skin.inputs["From Max"].default_value = 0.90, 0.99
skin.inputs["To Min"].default_value, skin.inputs["To Max"].default_value = 1.0, 0.0
rl.new(edist.outputs[0], skin.inputs["Value"])
_dens = _m("MULTIPLY", _m("MULTIPLY", sd.outputs["Result"], smask.outputs[0]).outputs[0], wall_smoke.outputs[0])
rl.new(_m("MULTIPLY", _dens.outputs[0], skin.outputs["Result"]).outputs[0], scat.inputs["Density"])

# Absorption varies through the body and thins where the smoke is, so the
# ridges read lit against deeper resin.
absn = rn.new("ShaderNodeVolumeAbsorption")
absn.inputs["Color"].default_value = (*ABSORB_COLOR, 1)
cloud = rn.new("ShaderNodeTexNoise")
cloud.inputs["Scale"].default_value = 1.1
cloud.inputs["Detail"].default_value = 3.0
rl.new(tc_.outputs["Object"], cloud.inputs["Vector"])
cm = rn.new("ShaderNodeMapRange")
cm.inputs["From Min"].default_value, cm.inputs["From Max"].default_value = 0.38, 0.62
absorption_min, absorption_max = (0.62, 1.22) if default_icon else (0.35, 1.5)
cm.inputs["To Min"].default_value = absorption_min * ABSORB
cm.inputs["To Max"].default_value = absorption_max * ABSORB
rl.new(cloud.outputs["Fac"], cm.inputs["Value"])
anti = _m("MULTIPLY", cm.outputs["Result"], _m("SUBTRACT", None, _m("MULTIPLY", ridge.outputs[0], v1=0.5).outputs[0], v0=1.0).outputs[0])
# Thinner near the walls (gold), deeper in the core (red-brown).
wall_thin = _m("SUBTRACT", None, _m("MULTIPLY", emask.outputs["Result"], v1=1 - ABSORB_WALL / ABSORB).outputs[0], v0=1.0)
rl.new(_m("MULTIPLY", anti.outputs[0], wall_thin.outputs[0]).outputs[0], absn.inputs["Density"])
vol = rn.new("ShaderNodeAddShader")
rl.new(absn.outputs[0], vol.inputs[0])
rl.new(scat.outputs[0], vol.inputs[1])
rl.new(vol.outputs[0], rn["Material Output"].inputs["Volume"])
resin.cycles.volume_step_rate = 0.75 if default_icon else 0.25
slab.data.materials.append(resin)

# --- the inclusion -------------------------------------------------------------
ink, ib = principled("Carbonised inclusion", (0.002, 0.0008, 0.0004), 0.6, 0.0,
                     Coat_Weight=0.0, Coat_Roughness=0.08)
ib.inputs["Specular IOR Level"].default_value = 0.0
if args.hero or args.inclusion.startswith("text:"):
    # a faint sheen, so the faces of a turned object part from each other
    ib.inputs["Specular IOR Level"].default_value = 0.35
    ib.inputs["Roughness"].default_value = 0.3


def join(parts, name):
    bpy.ops.object.select_all(action="DESELECT")
    for o in parts:
        o.select_set(True)
    bpy.context.view_layer.objects.active = parts[0]
    bpy.ops.object.join()
    obj = bpy.context.object
    obj.name = name
    bpy.ops.object.transform_apply(location=True, rotation=True, scale=True)
    return obj


def capsule(p0, p1, r):
    """A rounded bar from p0 to p1: a cylinder with hemispherical ends."""
    p0, p1 = Vector(p0), Vector(p1)
    d = p1 - p0
    bpy.ops.mesh.primitive_cylinder_add(vertices=64, radius=r, depth=d.length, location=(p0 + p1) / 2)
    cyl = bpy.context.object
    cyl.rotation_euler = d.to_track_quat("Z", "Y").to_euler()
    parts = [cyl]
    for end in (p0, p1):
        bpy.ops.mesh.primitive_uv_sphere_add(segments=64, ring_count=32, radius=r, location=end)
        parts.append(bpy.context.object)
    return parts


def fuse(obj, voxel):
    rem = obj.modifiers.new("Fuse", "REMESH")
    rem.mode = "VOXEL"
    rem.voxel_size = voxel
    bpy.ops.object.modifier_apply(modifier="Fuse")
    sm = obj.modifiers.new("Soften", "CORRECTIVE_SMOOTH")
    sm.factor, sm.iterations = 0.5, 4
    bpy.ops.object.shade_smooth()


def chevron():
    """A > made of two round bars meeting in a rounded elbow: an object, not a decal."""
    r = 0.15
    tip = (0.37, 0.0, 0.0)
    obj = join(capsule((-0.32, 0.47, 0.0), tip, r) + capsule((-0.32, -0.47, 0.0), tip, r), "Chevron")
    fuse(obj, 0.007)
    # Flatten the bars to a lozenge: a broad dark face to the camera, steep
    # sides where the film catches light, so the glow sits round the outline.
    for v in obj.data.vertices:
        v.co.z *= 0.5
    return obj


def flatten(obj, k=0.5):
    """Flatten bars to lozenges: a broad dark face to the camera, steep sides."""
    for v in obj.data.vertices:
        v.co.z *= k


def prompt():
    """>_ : a smaller chevron and a cursor bar, from the same round bars."""
    r = 0.115
    tip = (-0.06, 0.06, 0.0)
    parts = capsule((-0.50, 0.44, 0.0), tip, r) + capsule((-0.50, -0.32, 0.0), tip, r)
    parts += capsule((0.12, -0.34, 0.0), (0.54, -0.34, 0.0), r)
    obj = join(parts, "Prompt")
    fuse(obj, 0.007)
    flatten(obj)
    return obj


def blob(center, radii):
    bpy.ops.mesh.primitive_uv_sphere_add(segments=48, ring_count=24, location=center)
    o = bpy.context.object
    o.scale = radii
    bpy.ops.object.transform_apply(scale=True)
    return [o]


def bug():
    """A bug seen from above, chunky enough to read at 32 px: the one in amber."""
    parts = blob((0.0, -0.10, 0.0), (0.27, 0.37, 0.14)) + blob((0.0, 0.36, 0.0), (0.16, 0.14, 0.11))
    leg = 0.056
    for sx in (-1, 1):
        # each leg bends at a knee; the antennae curve outward
        for path, w in [([(0.18, 0.10), (0.40, 0.22), (0.50, 0.42)], leg),
                        ([(0.24, -0.08), (0.50, -0.04), (0.60, -0.16)], leg),
                        ([(0.18, -0.30), (0.38, -0.44), (0.46, -0.64)], leg),
                        ([(0.07, 0.46), (0.15, 0.60), (0.28, 0.68)], 0.04)]:
            for (ax, ay), (bx, by) in zip(path, path[1:]):
                parts += capsule((sx * ax, ay, 0.0), (sx * bx, by, 0.0), w)
    obj = join(parts, "Bug")
    fuse(obj, 0.007)
    flatten(obj, 0.7)
    return obj


BUILTIN = {"chevron": None, "prompt": prompt, "bug": bug}


def imported(spec):
    if spec.startswith("text:"):
        bpy.ops.object.text_add()
        obj = bpy.context.object
        obj.data.body = spec[5:]
        if args.font:
            obj.data.font = bpy.data.fonts.load(args.font)
        obj.data.align_x, obj.data.align_y = "CENTER", "CENTER"
        obj.data.extrude = 0.14
        obj.data.bevel_depth = 0.035
        obj.data.bevel_resolution = 6
        parts = [obj]
    else:
        path = Path(spec).expanduser().resolve()
        before = set(bpy.data.objects)
        ext = path.suffix.lower()
        if ext == ".svg":
            bpy.ops.import_curve.svg(filepath=str(path))
        elif ext == ".obj":
            bpy.ops.wm.obj_import(filepath=str(path))
        elif ext in (".glb", ".gltf"):
            bpy.ops.import_scene.gltf(filepath=str(path))
        else:
            raise SystemExit(f"unknown inclusion type: {path}")
        parts = [o for o in set(bpy.data.objects) - before if o.type in {"CURVE", "MESH"}]
        if not parts:
            raise SystemExit(f"nothing to include in {path}")
        for o in parts:
            if o.type == "CURVE":  # flat SVG outlines get thickness and a bevel
                dim = max(o.dimensions)
                o.data.extrude = 0.05 * dim
                o.data.bevel_depth = 0.02 * dim
                o.data.bevel_resolution = 6
    bpy.ops.object.select_all(action="DESELECT")
    for o in parts:
        o.select_set(True)
    bpy.context.view_layer.objects.active = parts[0]
    bpy.ops.object.convert(target="MESH")
    obj = join(list(bpy.context.selected_objects), "Inclusion")
    bpy.ops.object.parent_clear(type="CLEAR_KEEP_TRANSFORM")
    # Lay it flat facing the camera (+Z) if it came in Y-up.
    if obj.dimensions.z > obj.dimensions.y and obj.dimensions.z > 0.5 * obj.dimensions.x:
        obj.rotation_euler = (math.radians(90), 0, 0)
        bpy.ops.object.transform_apply(rotation=True)
    lo = Vector([min(v.co[i] for v in obj.data.vertices) for i in range(3)])
    hi = Vector([max(v.co[i] for v in obj.data.vertices) for i in range(3)])
    s = 1.0 / max((hi - lo).x, (hi - lo).y)
    for v in obj.data.vertices:
        v.co = (v.co - (hi + lo) / 2) * s
        v.co.z *= min(1.0, args.depth / max(1e-3, (hi - lo).z * s))
    bpy.ops.object.shade_smooth()
    return obj


EMPTY = args.inclusion == "none"
if EMPTY:  # the bare block: a stand-in that never renders, so the rest needs no branches
    bpy.ops.mesh.primitive_cube_add(size=0.02)
    inc = bpy.context.object
elif args.inclusion == "chevron":
    inc = chevron()
else:
    inc = BUILTIN[args.inclusion]() if args.inclusion in BUILTIN else imported(args.inclusion)
inc.data.materials.clear()
inc.data.materials.append(ink)
# Suspended in the middle of the resin, tilted so one arm rises into the dome
# and the dome above bends and magnifies it.
inc.location = (0.03, 0.0, 0.0)
# Tilt about Y only: it leans both arms alike, so the caps stay level.
inc.rotation_euler = (0.0, math.radians(-18), 0.0)
if args.inclusion.startswith("text:"):
    # a letter is turned further, about two axes, so it reads as a cast object
    inc.rotation_euler = (math.radians(14), math.radians(-24), math.radians(-4))
if args.tilt:
    inc.rotation_euler = [math.radians(float(a)) for a in args.tilt.split(",")]
if args.hero:
    # Face the camera, like a specimen set in a display block; the
    # counter-warp then undoes the shear the top would give it.
    inc.rotation_euler = HERO_VIEW.to_track_quat("Z", "Y").to_euler()
    inc.scale = (0.64, 0.64, 0.64)  # small enough to sit under the top, clear of the rolled edges
    inc.location = (0.06, 0.10, 0.12)
inc.hide_render = EMPTY
inc.visible_glossy = False  # no mirrored copy of it in the walls


def counter_warp(obj, surface, ior=1.54, eye=None):
    """Pre-distort obj so the camera sees its ideal shape through the resin.

    For each vertex, follow the straight-down camera ray at its x, y: it enters
    the resin's top surface, refracts, and reaches the vertex's depth somewhere
    else. Moving the vertex there puts its image back where it started, so the
    shape reads true while everything round it still bends. With an eye, the
    rays fan out from that point instead, for a perspective camera.
    """
    from mathutils.bvhtree import BVHTree
    bpy.context.view_layer.update()
    dg = bpy.context.evaluated_depsgraph_get()
    baked = bpy.data.meshes.new_from_object(obj.evaluated_get(dg))
    obj.modifiers.clear()
    obj.data = baked
    baked.transform(obj.matrix_world)
    obj.matrix_world = Matrix.Identity(4)
    bvh = BVHTree.FromObject(surface, dg)
    eta = 1.0 / ior
    for v in baked.vertices:
        if eye is None:
            d = Vector((0, 0, -1))
            hit, n, _, _ = bvh.ray_cast(Vector((v.co.x, v.co.y, 5.0)), d)
        else:
            d = (v.co - eye).normalized()
            hit, n, _, _ = bvh.ray_cast(eye, d)
        if hit is None:
            continue
        if n.dot(d) > 0:
            n = -n
        cosi = -d.dot(n)
        k = 1 - eta * eta * (1 - cosi * cosi)
        t = eta * d + (eta * cosi - math.sqrt(max(k, 0.0))) * n
        if t.z > -0.2:  # entered through a wall at a graze: no stable depth to land at
            continue
        s_ = (v.co.z - hit.z) / t.z
        p = hit + s_ * t
        v.co.x, v.co.y = p.x, p.y
    baked.update()


counter_warp(inc, slab, eye=HERO_EYE if args.hero else None)

# --- what makes it real amber: a few bubbles and faint dust ----------------------
air, _ = principled("Trapped air", (1, 1, 1), 0.0, Transmission_Weight=1.0, IOR=1 / 1.54)
dust, _ = principled("Resin dust", (0.25, 0.10, 0.02), 0.5)
# Sized to read in the Dock (a 0.04 bubble is ~2.5 px at 128), kept clear of
# the inclusion, its glow and the rim; one big one with two small companions.
for x, y, z, r in [(0.56, 0.56, 0.14, 0.054), (0.63, 0.47, 0.10, 0.014), (0.50, 0.66, 0.08, 0.010),
                   (0.62, -0.52, 0.05, 0.034), (-0.62, -0.64, 0.08, 0.022), (-0.06, 0.74, 0.02, 0.016),
                   (0.16, -0.72, -0.04, 0.012)]:
    bpy.ops.mesh.primitive_uv_sphere_add(segments=32, ring_count=16, radius=r, location=(x, y, z))
    bpy.context.object.data.materials.append(air)
    bpy.ops.object.shade_smooth()
n = 0
while n < 18:
    x, y = rng.uniform(-0.85, 0.85), rng.uniform(-0.85, 0.85)
    if max(abs(x), abs(y)) > 0.72:
        continue
    bpy.ops.mesh.primitive_ico_sphere_add(subdivisions=1, radius=rng.uniform(0.003, 0.007),
                                          location=(x, y, rng.uniform(-0.30, 0.40)))
    bpy.context.object.data.materials.append(dust)
    n += 1

# --- internal structure: flow layers and sun spangles ------------------------------
# Real amber is poured resin: flow layers meet at wavy internal interfaces,
# and stress leaves disc-shaped fractures ("sun spangles") that glint gold.
# Both are thin sheets with a low relative IOR, so they reflect and totally
# internally reflect the wall light into bright folds and streaks. They are
# transparent to shadow rays, like the resin, and stay off the inclusion.
def crack_material(name, ior):
    mat = bpy.data.materials.new(name)
    cn, cl = nodes_of(mat)
    g = cn["Principled BSDF"]
    g.inputs["Base Color"].default_value = (1, 1, 1, 1)
    g.inputs["Roughness"].default_value = 0.01
    g.inputs["Transmission Weight"].default_value = 1.0
    g.inputs["IOR"].default_value = ior
    t = cn.new("ShaderNodeBsdfTransparent")
    t.inputs["Color"].default_value = (0.8, 0.65, 0.4, 1)  # carves soft shafts in the smoke
    lp_ = cn.new("ShaderNodeLightPath")
    mx = cn.new("ShaderNodeMixShader")
    cl.new(lp_.outputs["Is Shadow Ray"], mx.inputs["Fac"])
    cl.new(g.outputs[0], mx.inputs[1])
    cl.new(t.outputs[0], mx.inputs[2])
    cl.new(mx.outputs[0], cn["Material Output"].inputs["Surface"])
    return mat


layer_mat = crack_material("Flow interface", FLOW_IOR)
spangle_mat = crack_material("Sun spangle", SPANGLE_IOR)

# A glow hugging the inclusion: the resin just outside its outline (as the
# camera sees it) glows and clears, so the dark shape sits in its own halo,
# as in the reference, and stays legible at small sizes. The outline comes
# from a distance map of the inclusion's footprint, so any inclusion gets it.
HALO_GLOW = 1.6       # emission per unit depth at the outline
HALO_REACH = 0.09      # how far out the glow fades, in scene units
HALO_RES = 256


def footprint_distance(obj, res=HALO_RES):
    """Distance (scene units) from each pixel of the -1..1 frame to obj's top-down footprint."""
    import numpy as np
    bpy.context.view_layer.update()
    dg = bpy.context.evaluated_depsgraph_get()
    me = obj.evaluated_get(dg).to_mesh()
    mw = obj.matrix_world
    pts = np.array([(mw @ v.co).xy for v in me.vertices])
    obj.evaluated_get(dg).to_mesh_clear()
    inside = np.zeros((res, res), bool)
    ij = np.clip(((pts + 1) * 0.5 * res).astype(int), 0, res - 1)
    inside[ij[:, 1], ij[:, 0]] = True
    for _ in range(2):  # close pinholes between projected vertices
        g = inside.copy()
        g[1:] |= inside[:-1]; g[:-1] |= inside[1:]; g[:, 1:] |= inside[:, :-1]; g[:, :-1] |= inside[:, 1:]
        inside = g
    for _ in range(2):
        g = inside.copy()
        g[1:] &= inside[:-1]; g[:-1] &= inside[1:]; g[:, 1:] &= inside[:, :-1]; g[:, :-1] &= inside[:, 1:]
        inside = g
    big = 1e9
    d = np.where(inside, 0.0, big)
    # two-pass chamfer (3-4) distance
    for y in range(res):
        row = d[y]
        if y:
            up = d[y - 1]
            row = np.minimum(row, up + 3)
            row[1:] = np.minimum(row[1:], up[:-1] + 4)
            row[:-1] = np.minimum(row[:-1], up[1:] + 4)
        for x in range(1, res):
            if row[x - 1] + 3 < row[x]:
                row[x] = row[x - 1] + 3
        d[y] = row
    for y in range(res - 1, -1, -1):
        row = d[y]
        if y < res - 1:
            dn = d[y + 1]
            row = np.minimum(row, dn + 3)
            row[1:] = np.minimum(row[1:], dn[:-1] + 4)
            row[:-1] = np.minimum(row[:-1], dn[1:] + 4)
        for x in range(res - 2, -1, -1):
            if row[x + 1] + 3 < row[x]:
                row[x] = row[x + 1] + 3
        d[y] = row
    return (d / 3.0) * (2.0 / res)


_dist = footprint_distance(inc)
import numpy as _np
_ring = _np.clip(_dist / 0.004, 0, 1) * _np.clip(1 - _dist / HALO_REACH, 0, 1) ** 2
halo_img = bpy.data.images.new("Inclusion halo", HALO_RES, HALO_RES, float_buffer=True)
halo_img.colorspace_settings.name = "Non-Color"
_px = _np.repeat(_ring.astype(_np.float32).reshape(-1, 1), 4, axis=1)
_px[:, 3] = 1.0
halo_img.pixels.foreach_set(_px.ravel())
halo_img.pack()
_hm = rn.new("ShaderNodeMapping")
_hm.inputs["Location"].default_value = (0.5, 0.5, 0.0)
_hm.inputs["Scale"].default_value = (0.5, 0.5, 1.0)
rl.new(tc_.outputs["Object"], _hm.inputs["Vector"])
_ht = rn.new("ShaderNodeTexImage")
_ht.image = halo_img
_ht.extension = "EXTEND"
_ht.interpolation = "Cubic"
rl.new(_hm.outputs[0], _ht.inputs["Vector"])
_he = rn.new("ShaderNodeEmission")
_he.inputs["Color"].default_value = (*PAL["halo"], 1)
# Only below the inclusion's face: glow over its edge would come through dim
# and untinted, a khaki fringe, and it should sit in the depth anyway.
_hz = rn.new("ShaderNodeMapRange")
_hz.interpolation_type = "SMOOTHSTEP"
_hz.inputs["From Min"].default_value, _hz.inputs["From Max"].default_value = 0.0, -0.10
rl.new(sep_.outputs["Z"], _hz.inputs["Value"])
rl.new(_m("MULTIPLY", _m("MULTIPLY", _ht.outputs["Color"], _hz.outputs["Result"]).outputs[0],
          v1=0.0 if args.optics or EMPTY or args.hero else HALO_GLOW).outputs[0], _he.inputs["Strength"])
_hv = rn.new("ShaderNodeAddShader")
rl.new(vol.outputs[0], _hv.inputs[0])
rl.new(_he.outputs[0], _hv.inputs[1])
rl.new(_hv.outputs[0], rn["Material Output"].inputs["Volume"])


def wavy_sheet(name, loc, rot, size, amp, freq, seed, mat, disc=False):
    bpy.ops.mesh.primitive_grid_add(x_subdivisions=64, y_subdivisions=64, size=1.0, location=(0, 0, 0))
    o = bpy.context.object
    o.name = name
    r = random.Random(seed)
    ph = [r.uniform(0, 6.28) for _ in range(4)]
    keep = []
    for v in o.data.vertices:
        x, y = v.co.x * size[0], v.co.y * size[1]
        v.co.x, v.co.y = x, y
        v.co.z = amp * (math.sin(freq * x + ph[0]) * math.cos(0.8 * freq * y + ph[1])
                        + 0.4 * math.sin(2.3 * freq * (x + y) + ph[2]))
    if disc:  # trim to a ragged disc
        bm_ = bmesh.new()
        bm_.from_mesh(o.data)
        kill = [v for v in bm_.verts
                if (v.co.x / size[0]) ** 2 + (v.co.y / size[1]) ** 2 > 0.25 * (0.8 + 0.2 * math.sin(7 * math.atan2(v.co.y, v.co.x) + ph[3]))]
        bmesh.ops.delete(bm_, geom=kill, context="VERTS")
        bm_.to_mesh(o.data)
        bm_.free()
    sol = o.modifiers.new("Thickness", "SOLIDIFY")
    sol.thickness = 0.004
    sol.offset = 0
    o.location = loc
    o.rotation_euler = [math.radians(a) for a in rot]
    o.data.materials.append(mat)
    bpy.ops.object.shade_smooth()
    return o


def ribbon(name, centre, along, inward, length, width, z0, seed):
    """A curved shell whose tilt sweeps 25 to 65 degrees across its width, so a
    line along it passes the critical angle and folds the light into a crisp
    bright crease."""
    r = random.Random(seed)
    ph = r.uniform(0, 6.28)
    along, inward = Vector(along).normalized(), Vector(inward).normalized()
    up = Vector((0, 0, 1))
    nu, nv = 48, 16
    verts_, faces_ = [], []
    for side in (0, 1):
        off = (0.003 if side == 0 else -0.003)
        for j in range(nv + 1):
            v = j / nv
            # integrate the tilt to get the cross-section
            px_, pz_ = 0.0, 0.0
            for k in range(j):
                th = math.radians(25 + 40 * (k + 0.5) / nv)
                px_ += math.cos(th) * width / nv
                pz_ += math.sin(th) * width / nv
            th = math.radians(25 + 40 * v)
            normal = (-math.sin(th)) * inward + math.cos(th) * up
            for i in range(nu + 1):
                u = (i / nu - 0.5) * length
                taper = math.sin(math.pi * (i / nu)) ** 0.6
                d = RIBBON_RIPPLE * math.sin(2 * math.pi * u / 0.65 + ph) * taper
                p_ = Vector(centre) + along * u + inward * px_ + up * (z0 + pz_) + normal * (d + off * taper)
                verts_.append(tuple(p_))
    row = nu + 1
    layer = row * (nv + 1)
    for j in range(nv):
        for i in range(nu):
            a_ = j * row + i
            faces_.append((a_, a_ + 1, a_ + row + 1, a_ + row))
            b_ = layer + a_
            faces_.append((b_, b_ + row, b_ + row + 1, b_ + 1))
    for j in range(nv):   # close the long edges
        for i in (0, nu):
            a_ = j * row + i
            faces_.append((a_, a_ + row, layer + a_ + row, layer + a_))
    for i in range(nu):   # close the short edges
        for j in (0, nv):
            a_ = j * row + i
            faces_.append((a_, layer + a_, layer + a_ + 1, a_ + 1))
    me_ = bpy.data.meshes.new(name)
    me_.from_pydata(verts_, [], faces_)
    bm_ = bmesh.new()
    bm_.from_mesh(me_)
    bmesh.ops.recalc_face_normals(bm_, faces=bm_.faces)
    bm_.to_mesh(me_)
    bm_.free()
    for f in me_.polygons:
        f.use_smooth = True
    o = link(bpy.data.objects.new(name, me_))
    o.data.materials.append(layer_mat)
    return o


# Four ribbons following the walls, long enough that their ends tuck into the
# rounded corners, so they read as folds in the resin, not as objects.
for i, (centre, along, inward, length, width, z0) in enumerate([
        ((-0.90, 0.05, 0), (0, 1, 0), (1, 0, 0), 1.45, 0.30, -0.32),
        ((0.90, -0.05, 0), (0, 1, 0), (-1, 0, 0), 1.35, 0.26, -0.24),
        ((0.05, 0.90, 0), (1, 0, 0), (0, -1, 0), 1.35, 0.24, -0.28),
        ((-0.05, -0.90, 0), (1, 0, 0), (0, 1, 0), 1.45, 0.28, -0.34)]):
    ribbon("TIR ribbon", centre, along, inward, length, width, z0, 30 + i)

# Sun spangles: small discs tilted 35-60 degrees, in two clusters near flanks.
for i in range(2):
    r = random.Random(90 + i)
    cx_, cy_ = (-0.66, 0.55) if i < 2 else (0.58, 0.62)
    loc = (cx_ + r.uniform(-0.12, 0.12), cy_ + r.uniform(-0.15, 0.15), r.uniform(-0.25, 0.10))
    rot = (r.uniform(35, 60) * r.choice((-1, 1)), r.uniform(-20, 20), r.uniform(0, 180))
    rad = r.uniform(0.06, 0.10)
    wavy_sheet("Sun spangle", loc, rot, (2 * rad, 2 * rad), 0.0012, 18.0, 60 + i, spangle_mat, disc=True)

# --- the light under the resin --------------------------------------------------
# A flat, even light table: the resin's own thickness makes the gradient.
table_color = (1.0, 0.77, 0.32) if default_icon and args.palette == "honey" else PAL["table"]
table_mat, table_em = emission("Light table", table_color, 1.25)
bpy.ops.mesh.primitive_plane_add(size=4.0, location=(0, 0, -0.62))
table = bpy.context.object
table.name = "Light table"
table.data.materials.append(table_mat)
seen_only_through_resin(table)
# Soft glows under two rims, as in the reference: light caught at the edges.
tn, tl = nodes_of(table_mat)
glow_sum = None
for gx, gy, gr, gain in [(0.02, 0.02, 1.0, 0.6), (-0.55, 0.55, 0.5, 0.25)]:
    tc = tn.new("ShaderNodeTexCoord")
    mp = tn.new("ShaderNodeMapping")
    mp.inputs["Location"].default_value = (-gx / gr, -gy / gr, 0)
    mp.inputs["Scale"].default_value = (1 / gr, 1 / gr, 1)
    grad = tn.new("ShaderNodeTexGradient")
    grad.gradient_type = "SPHERICAL"
    sq = tn.new("ShaderNodeMath")
    sq.operation = "POWER"
    sq.inputs[1].default_value = 2.0
    mul = tn.new("ShaderNodeMath")
    mul.operation = "MULTIPLY"
    mul.inputs[1].default_value = gain
    tl.new(tc.outputs["Object"], mp.inputs["Vector"])
    tl.new(mp.outputs[0], grad.inputs["Vector"])
    tl.new(grad.outputs["Fac"], sq.inputs[0])
    tl.new(sq.outputs[0], mul.inputs[0])
    if glow_sum is None:
        glow_sum = mul
    else:
        add = tn.new("ShaderNodeMath")
        add.operation = "ADD"
        tl.new(glow_sum.outputs[0], add.inputs[0])
        tl.new(mul.outputs[0], add.inputs[1])
        glow_sum = add
base = tn.new("ShaderNodeMath")
base.operation = "ADD"
base.name = base.label = "Backlight floor"
base.inputs[1].default_value = 7.6 if default_icon else 0.45
tl.new(glow_sum.outputs[0], base.inputs[0])
table_gain = tn.new("ShaderNodeMath")
table_gain.name = table_gain.label = "Glow gain"  # variants.py sets it by this name
table_gain.operation = "MULTIPLY"
table_gain.inputs[1].default_value = 0.12
# Low-contrast noise in the light, so the waves have something to warp.
tnoise = tn.new("ShaderNodeTexNoise")
tnoise.inputs["Scale"].default_value = 1.5
tnmap = tn.new("ShaderNodeMapRange")
tnmap.inputs["To Min"].default_value, tnmap.inputs["To Max"].default_value = 0.75, 1.25
tl.new(tnoise.outputs["Fac"], tnmap.inputs["Value"])
tmul = tn.new("ShaderNodeMath")
tmul.operation = "MULTIPLY"
tl.new(table_gain.outputs[0], tmul.inputs[0])
tl.new(tnmap.outputs["Result"], tmul.inputs[1])
# A bright frame just outside the outline: the rolled edge images this band
# of the table, so the whole rim flares gold, the way light pools in the
# walls of real amber.
rtc = tn.new("ShaderNodeTexCoord")
rsep = tn.new("ShaderNodeSeparateXYZ")
tl.new(rtc.outputs["Object"], rsep.inputs[0])
rax = tn.new("ShaderNodeMath"); rax.operation = "ABSOLUTE"
ray = tn.new("ShaderNodeMath"); ray.operation = "ABSOLUTE"
tl.new(rsep.outputs["X"], rax.inputs[0])
tl.new(rsep.outputs["Y"], ray.inputs[0])
# a soft squircle distance: (|x|^5 + |y|^5)^(1/5)
p5x = tn.new("ShaderNodeMath"); p5x.operation = "POWER"; p5x.inputs[1].default_value = 5
p5y = tn.new("ShaderNodeMath"); p5y.operation = "POWER"; p5y.inputs[1].default_value = 5
tl.new(rax.outputs[0], p5x.inputs[0])
tl.new(ray.outputs[0], p5y.inputs[0])
psum = tn.new("ShaderNodeMath"); psum.operation = "ADD"
tl.new(p5x.outputs[0], psum.inputs[0])
tl.new(p5y.outputs[0], psum.inputs[1])
proot = tn.new("ShaderNodeMath"); proot.operation = "POWER"; proot.inputs[1].default_value = 0.2
tl.new(psum.outputs[0], proot.inputs[0])
ring = tn.new("ShaderNodeMapRange")
ring.interpolation_type = "SMOOTHSTEP"
ring.inputs["From Min"].default_value, ring.inputs["From Max"].default_value = RING_FROM, RING_TO
ring.inputs["To Min"].default_value, ring.inputs["To Max"].default_value = 0.0, RING_GAIN
tl.new(proot.outputs[0], ring.inputs["Value"])
ring_noise = tn.new("ShaderNodeTexNoise")       # uneven, like real flares
ring_noise.inputs["Scale"].default_value = 2.2
ring_noise.inputs["Detail"].default_value = 1.0
rn_map = tn.new("ShaderNodeMapRange")
rn_map.inputs["From Min"].default_value, rn_map.inputs["From Max"].default_value = 0.35, 0.65
rn_map.inputs["To Min"].default_value, rn_map.inputs["To Max"].default_value = 0.35, 1.4
tl.new(ring_noise.outputs["Fac"], rn_map.inputs["Value"])
ring_mul = tn.new("ShaderNodeMath"); ring_mul.operation = "MULTIPLY"
tl.new(ring.outputs["Result"], ring_mul.inputs[0])
tl.new(rn_map.outputs["Result"], ring_mul.inputs[1])
ring_add = tn.new("ShaderNodeMath"); ring_add.operation = "ADD"
tl.new(tmul.outputs[0], ring_add.inputs[0])
tl.new(ring_mul.outputs[0], ring_add.inputs[1])
tl.new(ring_add.outputs[0], table_em.inputs["Strength"])
tl.new(base.outputs[0], table_gain.inputs[0])

# A dim warm surround, seen only through the resin: rays bent hard by the
# rolled edge leave through the wall and find it, so the edges glow instead
# of going black. Hot strips in it become flares down the flanks.
surround_mat, surround_em = emission("Surround", PAL["surround"], SURROUND)
# vertical gold streaks with black gaps: the rolled edge draws them as ripples
_sn, _sl = nodes_of(surround_mat)
_wave = _sn.new("ShaderNodeTexWave")
_wave.wave_type = "BANDS"
_wave.bands_direction = "X"
_wave.inputs["Scale"].default_value = 1.6
_wave.inputs["Distortion"].default_value = 3.0
_wave.inputs["Detail"].default_value = 6.0
_stc = _sn.new("ShaderNodeTexCoord")
_sl.new(_stc.outputs["Generated"], _wave.inputs["Vector"])
_sr = _sn.new("ShaderNodeMapRange")
_sr.interpolation_type = "LINEAR"
_sr.inputs["From Min"].default_value, _sr.inputs["From Max"].default_value = 0.0, 1.6
_sr.inputs["To Min"].default_value, _sr.inputs["To Max"].default_value = 0.0, 24.0
# Flares round the perimeter: noise on the angle around the block, a few hot
# arcs with dark gaps, two long dark stretches, the left wall hottest.
_oc = _sn.new("ShaderNodeTexCoord")
_ang = _sn.new("ShaderNodeTexGradient")
_ang.gradient_type = "RADIAL"
_sl.new(_oc.outputs["Object"], _ang.inputs["Vector"])
def _noise1d(scale, seed):
    cx = _sn.new("ShaderNodeCombineXYZ")
    m = _sn.new("ShaderNodeMath"); m.operation = "MULTIPLY"; m.inputs[1].default_value = scale
    _sl.new(_ang.outputs["Fac"], m.inputs[0]); _sl.new(m.outputs[0], cx.inputs["X"])
    cx.inputs["Y"].default_value = seed
    nz = _sn.new("ShaderNodeTexNoise"); nz.inputs["Scale"].default_value = 1.0; nz.inputs["Detail"].default_value = 1.0
    _sl.new(cx.outputs[0], nz.inputs["Vector"])
    return nz
_fl = _noise1d(9.0, 3.7)
_flr = _sn.new("ShaderNodeMapRange"); _flr.interpolation_type = "SMOOTHSTEP"
_flr.inputs["From Min"].default_value, _flr.inputs["From Max"].default_value = 0.42, 0.60
_sl.new(_fl.outputs["Fac"], _flr.inputs["Value"])
_lg = _noise1d(3.0, 11.2)
_lgr = _sn.new("ShaderNodeMapRange"); _lgr.interpolation_type = "SMOOTHSTEP"
_lgr.inputs["From Min"].default_value, _lgr.inputs["From Max"].default_value = 0.30, 0.45
_sl.new(_lg.outputs["Fac"], _lgr.inputs["Value"])
_osep = _sn.new("ShaderNodeSeparateXYZ"); _sl.new(_oc.outputs["Object"], _osep.inputs[0])
_lb = _sn.new("ShaderNodeMapRange")
_lb.inputs["From Min"].default_value, _lb.inputs["From Max"].default_value = 2.6, -2.6
_lb.inputs["To Min"].default_value, _lb.inputs["To Max"].default_value = 0.6, 1.6
_sl.new(_osep.outputs["X"], _lb.inputs["Value"])
_f1 = _sn.new("ShaderNodeMath"); _f1.operation = "MULTIPLY"
_sl.new(_flr.outputs["Result"], _f1.inputs[0]); _sl.new(_lgr.outputs["Result"], _f1.inputs[1])
_f2 = _sn.new("ShaderNodeMath"); _f2.operation = "MULTIPLY"
_sl.new(_f1.outputs[0], _f2.inputs[0]); _sl.new(_lb.outputs["Result"], _f2.inputs[1])
_sl.new(_f2.outputs[0], _sr.inputs["Value"])
# Fade toward the top, so the mirrored rim has no hard inner edge, and dim
# what reflections see, so the rim reads gold, not white.
_sep = _sn.new("ShaderNodeSeparateXYZ")
_sl.new(_stc.outputs["Generated"], _sep.inputs[0])
_fade = _sn.new("ShaderNodeMapRange")
_fade.interpolation_type = "SMOOTHSTEP"
_fade.inputs["From Min"].default_value, _fade.inputs["From Max"].default_value = 0.50, 0.58
_fade.inputs["To Min"].default_value, _fade.inputs["To Max"].default_value = 1.0, 0.0
_sl.new(_sep.outputs["Z"], _fade.inputs["Value"])
_lp = _sn.new("ShaderNodeLightPath")
_gl = _sn.new("ShaderNodeMapRange")
_gl.inputs["To Min"].default_value, _gl.inputs["To Max"].default_value = 1.0, 0.8
_sl.new(_lp.outputs["Is Glossy Ray"], _gl.inputs["Value"])
_s1 = _sn.new("ShaderNodeMath"); _s1.operation = "MULTIPLY"
_sl.new(_sr.outputs["Result"], _s1.inputs[0]); _sl.new(_fade.outputs["Result"], _s1.inputs[1])
_s2 = _sn.new("ShaderNodeMath"); _s2.operation = "MULTIPLY"
_sl.new(_s1.outputs[0], _s2.inputs[0]); _sl.new(_gl.outputs["Result"], _s2.inputs[1])
_sl.new(_s2.outputs[0], surround_em.inputs["Strength"])
bpy.ops.mesh.primitive_cylinder_add(vertices=128, radius=2.6, depth=4.0, location=(0, 0, 0), end_fill_type="NOTHING")
surround = bpy.context.object
surround.name = "Surround"
surround.data.materials.append(surround_mat)
seen_only_through_resin(surround)
surround.visible_glossy = True  # the rolled edges mirror it at grazing angles: a gold rim

# Two narrow bright strips just outside opposite walls, at different heights:
# the curved walls image them several times into gold lines that travel and
# split along the shoulder, as on the flanks of the reference.
for x, z, energy in [(-1.25, -0.2, FLANK_A), (1.25, 0.1, FLANK_B)]:
    fm, _ = emission("Flank strip", (1.0, 0.86, 0.6), energy)
    bpy.ops.mesh.primitive_plane_add(size=1, location=(x, 0.1 if x < 0 else -0.15, z))
    o = bpy.context.object
    o.name = "Flank strip"
    o.scale = (0.06, 1.4, 1)
    o.rotation_euler = (0, math.radians(90 if x < 0 else -90), 0)
    o.data.materials.append(fm)
    o.visible_camera = False
    o.visible_shadow = False
    o.visible_diffuse = False

# What the camera sees past the slab's corners: warm near-black.
bg_mat, bg_em = emission("Backdrop", (0.035, 0.014, 0.006), 1.0)
bpy.ops.mesh.primitive_plane_add(size=8, location=(0, 0, -0.9))
backdrop = bpy.context.object
backdrop.name = "Backdrop"
backdrop.data.materials.append(bg_mat)
backdrop.visible_shadow = False
backdrop.visible_transmission = False
backdrop.visible_glossy = False
backdrop.visible_diffuse = False


# --- key and rim ------------------------------------------------------------------
def softbox(name, loc, size, strength, color):
    """An emitter feathered on all four sides: a soft window in the polish."""
    mat = bpy.data.materials.new(name)
    kn, kl = nodes_of(mat)
    kn.remove(kn["Principled BSDF"])
    em = kn.new("ShaderNodeEmission")
    em.inputs["Color"].default_value = (*color, 1)
    tc = kn.new("ShaderNodeTexCoord")
    sep = kn.new("ShaderNodeSeparateXYZ")
    kl.new(tc.outputs["Generated"], sep.inputs[0])
    fall = []
    for axis in ("X", "Y"):
        lo = kn.new("ShaderNodeMapRange")
        lo.interpolation_type = "SMOOTHSTEP"
        lo.inputs["From Min"].default_value, lo.inputs["From Max"].default_value = 0.0, 0.3
        hi = kn.new("ShaderNodeMapRange")
        hi.interpolation_type = "SMOOTHSTEP"
        hi.inputs["From Min"].default_value, hi.inputs["From Max"].default_value = 1.0, 0.7
        kl.new(sep.outputs[axis], lo.inputs["Value"])
        kl.new(sep.outputs[axis], hi.inputs["Value"])
        m = kn.new("ShaderNodeMath")
        m.operation = "MULTIPLY"
        kl.new(lo.outputs[0], m.inputs[0])
        kl.new(hi.outputs[0], m.inputs[1])
        fall.append(m)
    both = kn.new("ShaderNodeMath")
    both.operation = "MULTIPLY"
    kl.new(fall[0].outputs[0], both.inputs[0])
    kl.new(fall[1].outputs[0], both.inputs[1])
    gain = kn.new("ShaderNodeMath")
    gain.operation = "MULTIPLY"
    gain.inputs[1].default_value = strength
    kl.new(both.outputs[0], gain.inputs[0])
    kl.new(gain.outputs[0], em.inputs["Strength"])
    kl.new(em.outputs[0], kn["Material Output"].inputs["Surface"])
    bpy.ops.mesh.primitive_plane_add(size=1, location=loc)
    o = bpy.context.object
    o.name = name
    o.scale = (*size, 1)
    o.rotation_euler = (Vector((0, 0, 0)) - Vector(loc)).to_track_quat("-Z", "Y").to_euler()
    o.data.materials.append(mat)
    o.visible_camera = False
    o.visible_transmission = False
    o.visible_shadow = False
    return o


def area(name, pos, energy, color, size, size_y, glossy=True):
    bpy.ops.object.light_add(type="AREA", location=pos)
    o = bpy.context.object
    o.name = name
    o.rotation_euler = (-Vector(pos)).to_track_quat("-Z", "Y").to_euler()
    o.data.shape = "RECTANGLE"
    o.data.size, o.data.size_y = size, size_y
    o.data.energy = energy
    o.data.color = color
    o.visible_glossy = glossy
    o.visible_transmission = glossy
    return o


# One broad window on the upper-left shoulder of the dome.
softbox("Corner window", (-1.8, 1.8, 3.2), (3.2, 1.3), 9.0, (1.0, 0.86, 0.55))
softbox("Key softbox", (-2.8, 2.8, 2.2), (3.0, 1.4), 16.0, (1.0, 0.98, 0.94))
softbox("Second window", (2.0, 1.4, 4.4), (1.6, 1.2), 0.5, (1.0, 0.94, 0.86))
# A thin, warm rim catching the right and lower rolled edge.
softbox("Rim", (3.6, -2.6, 0.9), (0.25, 5.0), 14.0, (1.0, 0.78, 0.45))
# Hairline strips along the top and right: a thin specular line round the shoulder.
softbox("Edge strip top", (0.0, 3.6, 0.9), (5.0, 0.35), 8.0, (1.0, 0.80, 0.45))
softbox("Edge strip right", (3.6, 0.0, 0.9), (5.0, 0.35), 8.0, (1.0, 0.80, 0.45))
# Warm lights just off each wall illuminate the smoke. Fill from three sides
# lifts the darker resin while the left wall stays the key.
left, right, bottom, top = (1150, 520, 260, 300) if default_icon else (1700, 75, 15, 55)
for x, y, energy, along_x in [(-1.6, 0.0, left, False), (1.6, 0.0, right, False),
                              (0.0, -1.6, bottom, True), (0.0, 1.6, top, True)]:
    energy *= WALL_LIGHT
    lo = area("Wall light", (x, y, 0.0), energy, PAL["wall"], 0.9 if not along_x else 2.2,
              2.2 if not along_x else 0.9, glossy=False)
    lo.rotation_euler = (Vector((0, 0, 0)) - lo.location).to_track_quat("-Z", "Y").to_euler()
lo = area("Under light", (0.0, 0.0, -1.6), 200 * WALL_LIGHT, PAL["under"], 2.0, 2.0, glossy=False)
lo.rotation_euler = (0, 0, 0)
# Light for the inclusion's faint sheen, not seen in the polish.
area("Fill", (-1.0, 2.0, 4.0), 140, (1.0, 0.9, 0.75), 3.0, 2.0, glossy=False)

scene.world = bpy.data.worlds.new("Dark studio")
scene.world.use_nodes = True
scene.world.node_tree.nodes["Background"].inputs["Color"].default_value = (0.003, 0.0015, 0.001, 1)

# --- camera: straight down, so the silhouette is the icon shape -------------------
cam_data = bpy.data.cameras.new("Camera")
cam_data.type = "ORTHO"
cam_data.ortho_scale = 2 * HALF
cam = link(bpy.data.objects.new("Camera", cam_data))
cam.location = (0, 0, 10)
scene.camera = cam
if args.hero:
    # Nearly isometric: a long lens from front-right and above, the key wall
    # light on the far left, the block standing on a dark polished floor.
    cam_data.type = "PERSP"
    cam_data.lens = 105
    cam.location = HERO_EYE
    cam.rotation_euler = (Vector((0, 0, -0.05)) - cam.location).to_track_quat("-Z", "Y").to_euler()
    cam_data.dof.use_dof = True
    cam_data.dof.focus_distance = (cam.location - Vector((0, 0, 0.2))).length
    cam_data.dof.aperture_fstop = 5.6
    floor_mat, fb = principled("Floor", (0.010, 0.008, 0.007), 0.14, 0.0)
    bpy.ops.mesh.primitive_plane_add(size=40, location=(0, 0, -HEIGHT_BOT - 0.012))
    floor = bpy.context.object
    floor.name = "Floor"
    floor.data.materials.append(floor_mat)
    floor.visible_shadow = False        # the lights under the block still reach it
    floor.visible_transmission = False  # and the resin still sees its light table
    backdrop.hide_render = True
    table.hide_render = True  # it would show as a plate under the block
    surround.hide_render = True  # the floor would mirror it as a ring
    # The studio lights are tuned to light the resin from inside; linked to
    # the block alone, they leave the floor dark but for its reflections.
    lit = bpy.data.collections.new("Lit by the studio")
    for o in scene.objects:
        if o.type == "MESH" and o not in (floor, backdrop, table):
            lit.objects.link(o)
    for o in scene.objects:
        if o.type == "LIGHT":
            o.visible_camera = False
            o.light_linking.receiver_collection = lit

# --- bloom ------------------------------------------------------------------------
try:
    tree = scene.compositing_node_group or bpy.data.node_groups.new("Compositor", "CompositorNodeTree")
    scene.compositing_node_group = tree
    nt = tree.nodes
    rlay = nt.new("CompositorNodeRLayers")
    gl = nt.new("CompositorNodeGlare")
    for name, val in (("Type", "Fog Glow"), ("Quality", "High"), ("Threshold", 1.5),
                      ("Strength", 0.0 if args.optics else 0.15), ("Size", 0.6)):
        if name in gl.inputs:
            gl.inputs[name].default_value = val
    out_node = nt.new("NodeGroupOutput")
    tree.interface.new_socket("Image", in_out="OUTPUT", socket_type="NodeSocketColor")
    tree.links.new(rlay.outputs["Image"], gl.inputs[0])
    tree.links.new(gl.outputs[0], out_node.inputs[0])
except (AttributeError, TypeError, KeyError) as err:  # older compositor API
    print("bloom skipped:", err)

# --- render variants --------------------------------------------------------------
out = Path(args.out)
out.mkdir(parents=True, exist_ok=True)
sys.path.insert(0, str(ROOT / "blender"))
import variants as V  # noqa: E402  the settings each variant changes

variants = list(V.VARIANTS) if args.variant == "all" else args.variant.split(",")
if args.hero:
    variants = ["hero"]
if args.variant == "none":
    variants = []
if not args.no_save:
    # saved as the default tile (or the hero) renders, so opening it and
    # pressing F12 gives the master
    V.apply(scene, "tile")
    scene.render.filepath = str(out / ("hero.png" if args.hero else "tile.png"))
    blend = Path(args.blend).resolve()
    # relative to the .blend, so the output path holds in any checkout
    scene.render.filepath = "//" + os.path.relpath(scene.render.filepath, blend.parent)
    bpy.context.preferences.filepaths.save_version = 0
    bpy.ops.wm.save_as_mainfile(filepath=str(blend), relative_remap=True)
for v in variants:
    V.render(scene, v if v in V.VARIANTS else "tile", out / f"{v}.png")
