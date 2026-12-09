"""Export the relightable, transmission-ready GLB from Glenn's hero scene.

    blender -b --disable-autoexec --python-exit-code 1 -P design/amber/blender/export_web_hero.py
"""
import json
import math
import struct
from pathlib import Path

import bpy
from mathutils import Matrix, Vector, noise
from mathutils.bvhtree import BVHTree

ART = Path(__file__).resolve().parents[1]
OUTPUT = ART.parents[1] / "ui/packages/components/src/lib/components/interactive-logo/amber-hero.glb"


def reduce_mesh(obj, ratio):
    bpy.context.view_layer.objects.active = obj
    obj.modifiers.clear()
    mod = obj.modifiers.new("Web silhouette", "DECIMATE")
    mod.ratio = ratio
    bpy.ops.object.modifier_apply(modifier=mod.name)


def uniform_shell(obj):
    """Sweep the hero's equatorial outline around matching front and back faces."""
    source = BVHTree.FromObject(obj, bpy.context.evaluated_depsgraph_get())
    outline = []
    sides = 96
    for index in range(sides):
        angle = math.tau * index / sides
        direction = Vector((math.cos(angle), math.sin(angle), 0))
        hit, _, _, _ = source.ray_cast(Vector((0, 0, 0)), direction)
        outline.append((hit.x, hit.y))

    # A quarter ellipse joins each level face to the straight sidewall.
    # Reflect the very same rings so both shoulders have identical curvature.
    half_depth, shoulder = 0.64, 0.36
    steps = 12
    front = []
    for index in range(steps + 1):
        angle = math.pi / 2 * index / steps
        scale = 1 - shoulder * (1 - math.sin(angle))
        height = half_depth - shoulder * (1 - math.cos(angle))
        front.append((scale, height))
    profile = front + [(scale, -height) for scale, height in reversed(front)]
    vertices = [(x * scale, y * scale, z) for scale, z in profile for x, y in outline]
    faces = [tuple(range(sides))]
    for ring in range(len(profile) - 1):
        upper = ring * sides
        lower = upper + sides
        for i in range(sides):
            j = (i + 1) % sides
            faces.append((upper + i, lower + i, lower + j, upper + j))
    base = (len(profile) - 1) * sides
    faces.append(tuple(base + i for i in reversed(range(sides))))
    mesh = bpy.data.meshes.new("Uniform amber shell")
    mesh.from_pydata(vertices, [], faces)
    mesh.update()
    for face in mesh.polygons:
        face.use_smooth = True
    obj.modifiers.clear()
    obj.data = mesh


def web_chevron(source, camera):
    """Use build.py's two rounded bars before its print-camera counter-warp."""
    material = source.active_material
    bpy.data.objects.remove(source, do_unlink=True)
    elbow = Vector((0.37, 0, 0))
    ends = [Vector((-0.32, y, 0)) for y in (-0.47, 0.47)]
    parts = []
    radius = 0.15
    for end in ends:
        axis = elbow - end
        bpy.ops.mesh.primitive_cylinder_add(vertices=32, radius=radius, depth=axis.length,
                                            location=(elbow + end) / 2)
        part = bpy.context.object
        part.rotation_euler = axis.to_track_quat("Z", "Y").to_euler()
        parts.append(part)
    for point in [*ends, elbow]:
        bpy.ops.mesh.primitive_uv_sphere_add(segments=32, ring_count=16, radius=radius, location=point)
        parts.append(bpy.context.object)
    for part in parts:
        part.select_set(True)
    bpy.ops.object.join()
    obj = bpy.context.object
    bpy.ops.object.transform_apply(location=True, rotation=True, scale=True)
    obj.data.remesh_voxel_size = 0.022
    bpy.ops.object.voxel_remesh()
    bpy.ops.object.shade_smooth()
    # Fit both caps beneath the dome in the web camera's starting pose.
    pose = Matrix.Translation(Vector((0.02, 0.12, 0.15))) @ camera.matrix_world.to_quaternion().to_matrix().to_4x4()
    obj.data.transform(pose @ Matrix.Diagonal(Vector((0.63, 0.63, 0.32, 1))))
    obj.name = "Chevron"
    obj.data.materials.clear()
    obj.data.materials.append(material)
    reduce_mesh(obj, 0.14)
    return obj


def resin_material():
    material = bpy.data.materials.new("Honey amber")
    material.use_nodes = True
    material.use_backface_culling = True
    nodes = material.node_tree.nodes
    surface = nodes["Principled BSDF"]
    surface.inputs["Base Color"].default_value = (1.0, 0.87, 0.55, 1)
    surface.inputs["Transmission Weight"].default_value = 0.96
    surface.inputs["IOR"].default_value = 1.54
    surface.inputs["Roughness"].default_value = 0.12
    absorption = nodes.new("ShaderNodeVolumeAbsorption")
    absorption.inputs["Color"].default_value = (0.98, 0.42, 0.035, 1)
    absorption.inputs["Density"].default_value = 1.6
    material.node_tree.links.new(absorption.outputs[0], nodes["Material Output"].inputs["Volume"])
    settings = bpy.data.node_groups.new("glTF Material Output", "ShaderNodeTree")
    settings.interface.new_socket(name="Thickness", in_out="INPUT", socket_type="NodeSocketFloat")
    group = nodes.new("ShaderNodeGroup")
    group.node_tree = settings
    group.inputs["Thickness"].default_value = 0.72
    return material


def distance_field(obj, size, with_density=False):
    """Sample geometry in glTF (Y-up) space, with one voxel of exterior padding."""
    mesh = obj.data
    points = [Vector((v.co.x, v.co.z, -v.co.y)) for v in mesh.vertices]
    tree = BVHTree.FromPolygons(points, [list(f.vertices) for f in mesh.polygons])
    lo = Vector([min(p[i] for p in points) for i in range(3)])
    hi = Vector([max(p[i] for p in points) for i in range(3)])
    voxel = max(hi - lo) / (size - 2)
    origin = (lo + hi) / 2 - Vector((1, 1, 1)) * size * voxel / 2
    distance_range = voxel * 12
    sign_ray = Vector((0.31, 0.49, 0.81)).normalized()
    data = bytearray()
    for z in range(size):
        for y in range(size):
            for x in range(size):
                p = origin + Vector((x + 0.5, y + 0.5, z + 0.5)) * voxel
                hit, normal, _, distance = tree.find_nearest(p)
                if with_density:
                    inside = (p - hit).dot(normal) < 0
                else:
                    # A nearest face normal is ambiguous beyond the hard caps
                    # of the two bars. Classify using the first ray crossing.
                    crossing, face, _, _ = tree.ray_cast(p, sign_ray)
                    inside = crossing is not None and face.dot(sign_ray) > 0
                signed = -distance if inside else distance
                data.append(round(255 * max(0, min(1, 0.5 + signed / distance_range))))
                if with_density:
                    # Domain-warped ridges describe the material, independent of lighting.
                    q = Vector((3.4*p.x + 1.3*p.z, 2.7*p.y, 2.4*p.z))
                    warp = noise.noise_vector(1.4*p, noise_basis="PERLIN_NEW")
                    ridge = abs(noise.fractal(q + 1.6*warp, 1, 2, 3, noise_basis="PERLIN_NEW"))
                    data.append(round(255 * min(1, ridge * 1.7)))
    return dict(origin=list(origin), size=size, voxel=voxel, range=distance_range), data


def embed_fields(fields):
    # Standard viewers use the physical materials and meshes. Our renderer can
    # also read these optional distance fields to trace rays inside this asset.
    glb = OUTPUT.read_bytes()
    json_len = struct.unpack_from("<I", glb, 12)[0]
    doc = json.loads(glb[20:20 + json_len])
    binary = bytearray(glb[28 + json_len:])
    for name, (field, data) in fields.items():
        field["bufferView"] = len(doc["bufferViews"])
        doc["bufferViews"].append(dict(buffer=0, byteOffset=len(binary), byteLength=len(data)))
        binary.extend(data)
        binary.extend(bytes(-len(binary) % 4))
        node = next(n for n in doc["nodes"] if n["name"] == name)
        node.setdefault("extras", {})["distanceField"] = field
    doc["buffers"][0]["byteLength"] = len(binary)
    header = json.dumps(doc, separators=(",", ":")).encode()
    header += b" " * (-len(header) % 4)
    OUTPUT.write_bytes(struct.pack("<4sIII4s", b"glTF", 2, 28 + len(header) + len(binary),
                                   len(header), b"JSON") + header
                       + struct.pack("<I4s", len(binary), b"BIN\0") + binary)


def export_hero():
    bpy.ops.wm.open_mainfile(filepath=str(ART / "blender/Amber-hero.blend"))
    scene = bpy.context.scene
    shell = scene.objects["Amber block"]
    chevron = web_chevron(scene.objects["Chevron"], scene.camera)
    uniform_shell(shell)
    shell.data.materials.clear()
    shell.data.materials.append(resin_material())

    # Merge the seven visible air pockets into one interior draw. A polished
    # surface lets them catch the studio lights through the outer resin.
    bubbles = [obj for obj in scene.objects if obj.type == "MESH"
               and obj.active_material and obj.active_material.name == "Trapped air"]
    spheres = [[obj.location.x, obj.location.z, -obj.location.y, obj.dimensions.x / 2] for obj in bubbles]
    bpy.ops.object.select_all(action="DESELECT")
    for obj in bubbles:
        obj.select_set(True)
    bpy.context.view_layer.objects.active = bubbles[0]
    bpy.ops.object.join()
    pockets = bpy.context.object
    pockets.name = "Air pockets"
    pockets["airSpheres"] = [n for sphere in spheres for n in sphere]
    reduce_mesh(pockets, 0.11)
    air = pockets.active_material.node_tree.nodes["Principled BSDF"]
    air.inputs["Transmission Weight"].default_value = 0
    air.inputs["Metallic"].default_value = 0.8
    air.inputs["Roughness"].default_value = 0.16
    air.inputs["Base Color"].default_value = (0.8, 0.53, 0.20, 1)

    camera = scene.camera
    camera.location = 8 * camera.matrix_world.col[2].xyz.normalized()
    camera.data.type = "ORTHO"
    camera.data.ortho_scale = 2.85
    scene.render.resolution_x = scene.render.resolution_y = 512
    for obj in [camera, shell, chevron, pockets]:
        obj.select_set(True)
    bpy.ops.export_scene.gltf(
        filepath=str(OUTPUT), export_format="GLB", use_selection=True,
        export_cameras=True, export_animations=False, export_texcoords=False, export_extras=True,
    )
    embed_fields({shell.name: distance_field(shell, 36, True), chevron.name: distance_field(chevron, 44)})


if __name__ == "__main__":
    export_hero()
