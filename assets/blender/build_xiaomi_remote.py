import json
import math
import os
import bpy
import bmesh
from mathutils import Vector, Matrix, Euler

BASE_DIR = "/Users/huanan/Developer/xiaomi-remote-control-vide/assets/blender"
MEAS_PATH = os.path.join(BASE_DIR, "measurements.json")
TEX_DIR = os.path.join(BASE_DIR, "textures")
RENDER_DIR = os.path.join(BASE_DIR, "renders")
BLEND_PATH = os.path.join(BASE_DIR, "xiaomi_remote_rc003.blend")
GLB_PATH = os.path.join(BASE_DIR, "xiaomi_remote_rc003.glb")
UI_ANCHORS_PATH = os.path.join(BASE_DIR, "ui_anchors.json")

os.makedirs(RENDER_DIR, exist_ok=True)


# ---------------------------------------------------------------------------
# Coordinate conversion helpers
# ---------------------------------------------------------------------------

class RemoteSpec:
    def __init__(self, meas):
        self.meas = meas
        body = meas["body"]
        self.W_px = float(body["width_px"])      # 145.0
        self.H_px = float(body["height_px"])     # 572.0
        self.bx0 = float(body["x0"])             # 328.0
        self.by0 = float(body["y0"])             # 114.0
        self.bx1 = float(body["x1"])             # 472.0
        self.by1 = float(body["y1"])             # 685.0
        # Continuous center of pixel range [bx0, bx1+1] and [by0, by1+1]
        self.bcx_px = 0.5 * (self.bx0 + self.bx1)  # 400.0 (index space)
        self.bcy_px = 0.5 * (self.by0 + self.by1)  # 399.5 (index space)
        self.img_w = float(meas["image_size"]["width"])   # 800.0
        self.img_h = float(meas["image_size"]["height"])  # 800.0

        # Real-world dimensions in meters (Xiaomi Bluetooth Remote 2 Pro RC003)
        self.W = 0.0380                           # 38.0 mm width
        self.s = self.W / self.W_px               # 0.0002620689655 m / ref_px
        self.L = self.H_px * self.s               # 0.14990345 m (~149.9 mm length)
        self.T = 0.0098                           # 9.8 mm thickness (matches 3/4 end-cap T/W ~0.258)
        self.half_W = 0.5 * self.W
        self.half_L = 0.5 * self.L
        self.half_T = 0.5 * self.T
        # Elliptical side rail semi-axes: horizontal curve width 3.05 mm leaves 31.9 mm flat top
        # so D-pad (31.2 mm) sits cleanly on the flat top face with ~0.35 mm margin each side,
        # matching the exact 10% highlight & 95% shadow positions in the front reference!
        self.rail_rx = 0.00305
        self.rail_rz = self.half_T                # 0.0049 m
        self.flat_half_x = self.half_W - self.rail_rx  # 0.01595 m

    def px_to_xy(self, px, py):
        """Convert 800x800 reference pixel coordinates (index space) to Blender (x, y) meters."""
        x = (px - self.bcx_px) * self.s
        y = -(py - self.bcy_px) * self.s
        return x, y

    def px_to_m(self, dpx):
        return dpx * self.s


# ---------------------------------------------------------------------------
# Scene & Collection helpers
# ---------------------------------------------------------------------------

def clear_scene():
    bpy.ops.wm.read_factory_settings(use_empty=True)


def get_or_create_collection(name, parent=None):
    if name in bpy.data.collections:
        return bpy.data.collections[name]
    col = bpy.data.collections.new(name)
    if parent is None:
        bpy.context.scene.collection.children.link(col)
    else:
        parent.children.link(col)
    return col


def link_to_collection(obj, col):
    for c in list(obj.users_collection):
        c.objects.unlink(obj)
    col.objects.link(obj)


def set_smooth_and_weighted_normals(obj, sharp_angle_deg=35.0):
    mesh = obj.data
    mesh.polygons.foreach_set("use_smooth", [True] * len(mesh.polygons))
    # Mark edges sharper than sharp_angle_deg as sharp so WeightedNormal keeps flat faces razor flat
    bm = bmesh.new()
    bm.from_mesh(mesh)
    thresh = math.radians(sharp_angle_deg)
    for e in bm.edges:
        if len(e.link_faces) == 2:
            ang = e.calc_face_angle(0.0)
            e.smooth = (ang < thresh)
        else:
            e.smooth = False
    bm.to_mesh(mesh)
    bm.free()
    mesh.update()

    mod = obj.modifiers.new(name="WeightedNormal", type='WEIGHTED_NORMAL')
    mod.keep_sharp = True
    mod.weight = 50


def apply_all_modifiers(obj):
    bpy.context.view_layer.objects.active = obj
    obj.select_set(True)
    for m in list(obj.modifiers):
        bpy.ops.object.modifier_apply(modifier=m.name)
    obj.select_set(False)


# ---------------------------------------------------------------------------
# Profile & Mesh Builders
# ---------------------------------------------------------------------------

def stadium_ellipse_profile_2d(half_x_flat, rx, rz, n_arc=48):
    """Return CCW list of (x, z) points for flat top/bottom + smooth half-ellipse left/right rails."""
    pts = []
    # Right arc: angle from -pi/2 to +pi/2
    for i in range(n_arc + 1):
        a = -0.5 * math.pi + math.pi * (i / n_arc)
        x = half_x_flat + rx * math.cos(a)
        z = rz * math.sin(a)
        pts.append((x, z))
    # Left arc: angle from +pi/2 to +3*pi/2
    for i in range(n_arc + 1):
        a = 0.5 * math.pi + math.pi * (i / n_arc)
        x = -half_x_flat + rx * math.cos(a)
        z = rz * math.sin(a)
        pts.append((x, z))
    return pts


def create_extruded_profile(name, profile_xz, y0, y1, wall_inset=0.0, recess_depth=0.0, end_chamfer=0.00028):
    """Build unibody aluminum shell along Y in [y0, y1] with crisp chamfered end rims
    and recessed open end pockets at both y0 (bottom) and y1 (top)."""
    bm = bmesh.new()
    n = len(profile_xz)

    def make_ring(y_pos, scale_inset=0.0):
        ring = []
        # Compute inward normal for each point on the closed CCW loop
        for i in range(n):
            px, pz = profile_xz[i]
            nx, nz = profile_xz[(i + 1) % n]
            px_prev, pz_prev = profile_xz[(i - 1) % n]
            # Tangent
            tx = nx - px_prev
            tz = nz - pz_prev
            tlen = math.hypot(tx, tz) + 1e-12
            # Inward normal for CCW loop in (x, z): (-tz, tx)
            ix = -tz / tlen
            iz = tx / tlen
            ring.append(bm.verts.new((px + ix * scale_inset, y_pos, pz + iz * scale_inset)))
        return ring

    # Rings along Y from bottom (y0) to top (y1):
    # Inner bottom pocket back -> inner bottom lip -> chamfered outer bottom rim -> main body -> chamfered outer top rim -> inner top lip -> inner top pocket back
    c = end_chamfer
    w = wall_inset
    d = recess_depth

    rings = [
        make_ring(y0 + d, w),          # 0: bottom recessed pocket floor rim
        make_ring(y0 + 0.00005, w),    # 1: bottom inner rim edge
        make_ring(y0, w * 0.45),       # 2: bottom flat/chamfered silver rim face
        make_ring(y0 + c, 0.0),        # 3: bottom outer chamfer transition
        make_ring(y0 + 0.004, 0.0),    # 4: supporting loop near bottom
        make_ring(y1 - 0.004, 0.0),    # 5: supporting loop near top
        make_ring(y1 - c, 0.0),        # 6: top outer chamfer transition
        make_ring(y1, w * 0.45),       # 7: top flat/chamfered silver rim face
        make_ring(y1 - 0.00005, w),    # 8: top inner rim edge
        make_ring(y1 - d, w),          # 9: top recessed pocket floor rim
    ]

    for r_idx in range(len(rings) - 1):
        rA = rings[r_idx]
        rB = rings[r_idx + 1]
        for i in range(n):
            j = (i + 1) % n
            bm.faces.new((rA[i], rA[j], rB[j], rB[i]))

    # Cap inner pocket ends so mesh is 100% closed manifold for EXACT Boolean!
    bm.faces.new(list(reversed(rings[0])))
    bm.faces.new(rings[-1])

    bmesh.ops.recalc_face_normals(bm, faces=bm.faces)
    mesh = bpy.data.meshes.new(name)
    bm.to_mesh(mesh)
    bm.free()

    obj = bpy.data.objects.new(name, mesh)
    return obj


def create_stadium_endcap(name, half_x_flat, rx, rz, y_face, thickness, flip_normal=False, n_arc=48):
    """Create solid stadium end-cap plate sitting at y_face extending inward by thickness."""
    profile = stadium_ellipse_profile_2d(half_x_flat, rx, rz, n_arc=n_arc)
    bm = bmesh.new()
    n = len(profile)
    # Tiny edge bevel on the visible face
    bev = 0.00018
    y_dir = 1.0 if not flip_normal else -1.0  # +1 for bottom end-cap (inward = +Y), -1 for top (inward = -Y)

    def make_ring(y_pos, inset):
        ring = []
        for i in range(n):
            px, pz = profile[i]
            nx, nz = profile[(i + 1) % n]
            px_p, pz_p = profile[(i - 1) % n]
            tx, tz = nx - px_p, nz - pz_p
            tlen = math.hypot(tx, tz) + 1e-12
            ix, iz = -tz / tlen, tx / tlen
            ring.append(bm.verts.new((px + ix * inset, y_pos, pz + iz * inset)))
        return ring

    r0 = make_ring(y_face, bev)
    r1 = make_ring(y_face + y_dir * bev, 0.0)
    r2 = make_ring(y_face + y_dir * thickness, 0.0)

    for rA, rB in ((r0, r1), (r1, r2)):
        for i in range(n):
            j = (i + 1) % n
            bm.faces.new((rA[i], rA[j], rB[j], rB[i]))
    bm.faces.new(list(reversed(r0)))
    bm.faces.new(r2)

    bmesh.ops.recalc_face_normals(bm, faces=bm.faces)
    mesh = bpy.data.meshes.new(name)
    bm.to_mesh(mesh)
    bm.free()
    return bpy.data.objects.new(name, mesh)


def create_capsule_solid_xy(name, cx, cy_bot, cy_top, radius, z0, z1, n_arc=48, top_bevel=0.0, top_bevel_segs=5, waist_dip=0.0):
    """Create a vertical stadium/capsule button (or cutter) in XY extruded along Z in [z0, z1].
    If cy_bot == cy_top, creates an exact cylinder/circle!
    Supports smooth rounded top bevel and optional gentle middle waist saddle dip (for volume rocker).
    """
    bm = bmesh.new()
    is_circle = abs(cy_top - cy_bot) < 1e-7
    pts_2d = []
    if is_circle:
        n_tot = n_arc * 2
        for i in range(n_tot):
            a = 2.0 * math.pi * i / n_tot
            pts_2d.append((cx + radius * math.cos(a), cy_top + radius * math.sin(a)))
    else:
        # Top semicircle: 0 to pi
        for i in range(n_arc + 1):
            a = math.pi * (i / n_arc)
            pts_2d.append((cx + radius * math.cos(a), cy_top + radius * math.sin(a)))
        # Bottom semicircle: pi to 2*pi
        for i in range(n_arc + 1):
            a = math.pi + math.pi * (i / n_arc)
            pts_2d.append((cx + radius * math.cos(a), cy_bot + radius * math.sin(a)))

    n = len(pts_2d)
    cy_mid = 0.5 * (cy_bot + cy_top)
    half_span = max(0.5 * (cy_top - cy_bot) + radius, 1e-6)

    def waist_offset(py):
        if waist_dip <= 0.0:
            return 0.0
        # Smooth cosine bell centered at cy_mid
        t = abs(py - cy_mid) / (0.65 * half_span)
        if t >= 1.0:
            return 0.0
        return -waist_dip * 0.5 * (1.0 + math.cos(math.pi * t))

    def make_ring(z_pos, inset):
        ring = []
        for i in range(n):
            px, py = pts_2d[i]
            nx, ny = pts_2d[(i + 1) % n]
            px_p, py_p = pts_2d[(i - 1) % n]
            tx, ty = nx - px_p, ny - py_p
            tlen = math.hypot(tx, ty) + 1e-12
            ix, iy = -ty / tlen, tx / tlen
            x_v = px + ix * inset
            y_v = py + iy * inset
            z_v = z_pos + (waist_offset(y_v) if z_pos > z0 + 0.5 * (z1 - z0) else 0.0)
            ring.append(bm.verts.new((x_v, y_v, z_v)))
        return ring

    rings = [make_ring(z0, 0.0)]
    if top_bevel > 0.0 and top_bevel_segs > 0:
        # Smooth quarter-circle bevel from (inset=0, z=z1-top_bevel) to (inset=top_bevel, z=z1)
        for s_i in range(top_bevel_segs + 1):
            ang = 0.5 * math.pi * (s_i / top_bevel_segs)
            inset = top_bevel * (1.0 - math.cos(ang))
            z_v = (z1 - top_bevel) + top_bevel * math.sin(ang)
            rings.append(make_ring(z_v, inset))
    else:
        rings.append(make_ring(z1, 0.0))

    for r_idx in range(len(rings) - 1):
        rA, rB = rings[r_idx], rings[r_idx + 1]
        for i in range(n):
            j = (i + 1) % n
            bm.faces.new((rA[i], rA[j], rB[j], rB[i]))

    bm.faces.new(list(reversed(rings[0])))

    # Cap top cleanly: if waist_dip > 0, subdivide top slightly by adding center spine vertices
    if waist_dip > 0.0 and not is_circle:
        top_ring = rings[-1]
        # Fan to 5 spine points along Y so waist dip shades smoothly
        # Actually bmesh.ops.contextual_create or fan to center works great for small waist_dip;
        # even cleaner: grid-fill / center ring!
        inner_r = make_ring(z1, radius * 0.55)
        for i in range(n):
            j = (i + 1) % n
            bm.faces.new((top_ring[i], top_ring[j], inner_r[j], inner_r[i]))
        bm.faces.new(inner_r)
    else:
        bm.faces.new(rings[-1])

    bmesh.ops.recalc_face_normals(bm, faces=bm.faces)
    mesh = bpy.data.meshes.new(name)
    bm.to_mesh(mesh)
    bm.free()
    return bpy.data.objects.new(name, mesh)


def create_dpad_ring(name, cx, cy, r_inner, r_outer, z0, z1, n_seg=128, bev_out=0.00042, bev_in=0.00018, segs=6):
    """Create crisp circular D-Pad outer ring with smooth outer & inner top bevels."""
    bm = bmesh.new()

    # Cross-section profile in (r, z) CCW around the ring wall
    prof = []
    # Bottom inner -> Bottom outer
    prof.append((r_inner, z0))
    prof.append((r_outer, z0))
    # Outer vertical wall up to bevel start + smooth outer bevel
    for i in range(segs + 1):
        a = 0.5 * math.pi * (i / segs)
        r = (r_outer - bev_out) + bev_out * math.cos(a)
        z = (z1 - bev_out) + bev_out * math.sin(a)
        prof.append((r, z))
    # Inner top bevel down to inner vertical wall
    for i in range(segs + 1):
        a = 0.5 * math.pi * (i / segs)
        r = (r_inner + bev_in) - bev_in * math.sin(a)
        z = (z1 - bev_in) + bev_in * math.cos(a)
        prof.append((r, z))

    m = len(prof)
    rings = []
    for k in range(n_seg):
        theta = 2.0 * math.pi * k / n_seg
        ct, st = math.cos(theta), math.sin(theta)
        ring = [bm.verts.new((cx + r * ct, cy + r * st, z)) for (r, z) in prof]
        rings.append(ring)

    for k in range(n_seg):
        rA = rings[k]
        rB = rings[(k + 1) % n_seg]
        for j in range(m):
            jn = (j + 1) % m
            bm.faces.new((rA[j], rA[jn], rB[jn], rB[j]))

    bmesh.ops.recalc_face_normals(bm, faces=bm.faces)
    mesh = bpy.data.meshes.new(name)
    bm.to_mesh(mesh)
    bm.free()
    return bpy.data.objects.new(name, mesh)


def create_usbc_cutter(name, y_end, width=0.0084, height=0.0026, depth=0.0046, n_arc=24):
    """Create horizontal stadium cutter along Y for USB-C port cavity at bottom end-cap."""
    r = 0.5 * height
    hx = 0.5 * width - r
    pts = []
    for i in range(n_arc + 1):
        a = -0.5 * math.pi + math.pi * (i / n_arc)
        pts.append((hx + r * math.cos(a), r * math.sin(a)))
    for i in range(n_arc + 1):
        a = 0.5 * math.pi + math.pi * (i / n_arc)
        pts.append((-hx + r * math.cos(a), r * math.sin(a)))
    bm = bmesh.new()
    n = len(pts)
    r0 = [bm.verts.new((x, y_end - 0.001, z)) for (x, z) in pts]
    r1 = [bm.verts.new((x, y_end + depth, z)) for (x, z) in pts]
    for i in range(n):
        j = (i + 1) % n
        bm.faces.new((r0[i], r0[j], r1[j], r1[i]))
    bm.faces.new(list(reversed(r0)))
    bm.faces.new(r1)
    bmesh.ops.recalc_face_normals(bm, faces=bm.faces)
    mesh = bpy.data.meshes.new(name)
    bm.to_mesh(mesh)
    bm.free()
    return bpy.data.objects.new(name, mesh)


def assign_planar_top_uv(obj, x_min, x_max, y_min, y_max, only_top_normals=False):
    """Assign exact planar top-down UVs in [0,1]x[0,1] mapping X->U, Y->V."""
    mesh = obj.data
    if not mesh.uv_layers:
        mesh.uv_layers.new(name="UVMap")
    uv_layer = mesh.uv_layers.active.data
    dx = max(x_max - x_min, 1e-8)
    dy = max(y_max - y_min, 1e-8)
    for poly in mesh.polygons:
        is_top = (not only_top_normals) or (poly.normal.z > 0.85)
        for loop_idx in poly.loop_indices:
            v = mesh.vertices[mesh.loops[loop_idx].vertex_index].co
            if is_top:
                u = (v.x - x_min) / dx
                vv = (v.y - y_min) / dy
            else:
                # Park non-top faces at clean transparent corner (0.001, 0.001)
                u, vv = 0.001, 0.001
            uv_layer[loop_idx].uv = (u, vv)


def assign_single_material(obj, mat):
    """Clear any empty slots (e.g. inserted by EXACT Boolean) and assign mat to slot 0."""
    obj.data.materials.clear()
    obj.data.materials.append(mat)
    for p in obj.data.polygons:
        p.material_index = 0


def do_boolean_difference(target_obj, cutter_obj):
    mod = target_obj.modifiers.new(name="BoolCut", type='BOOLEAN')
    mod.operation = 'DIFFERENCE'
    mod.solver = 'EXACT'
    mod.object = cutter_obj
    bpy.context.view_layer.objects.active = target_obj
    target_obj.select_set(True)
    bpy.ops.object.modifier_apply(modifier=mod.name)
    target_obj.select_set(False)


# ---------------------------------------------------------------------------
# Materials (Studio PBR + Packed High-Res SDF Textures)
# ---------------------------------------------------------------------------

def load_tex(filename):
    path = os.path.join(TEX_DIR, filename)
    img = bpy.data.images.load(path, check_existing=True)
    img.colorspace_settings.name = 'sRGB'
    return img


def make_anodized_aluminum_material(name, tex_filename=None, base_col=(0.66, 0.665, 0.675, 1.0), metallic=0.86, roughness=0.27):
    mat = bpy.data.materials.new(name=name)
    mat.use_nodes = True
    nt = mat.node_tree
    nt.nodes.clear()

    out = nt.nodes.new("ShaderNodeOutputMaterial")
    bsdf = nt.nodes.new("ShaderNodeBsdfPrincipled")
    bsdf.inputs["Metallic"].default_value = metallic
    bsdf.inputs["Roughness"].default_value = roughness
    bsdf.inputs["IOR"].default_value = 1.5
    if "Specular IOR Level" in bsdf.inputs:
        bsdf.inputs["Specular IOR Level"].default_value = 0.55

    # Ultra-fine bead-blasted micro-grain bump (anodized aluminum sheen)
    tex_coord = nt.nodes.new("ShaderNodeTexCoord")
    noise = nt.nodes.new("ShaderNodeTexNoise")
    noise.inputs["Scale"].default_value = 1400.0
    noise.inputs["Detail"].default_value = 6.0
    noise.inputs["Roughness"].default_value = 0.6
    bump = nt.nodes.new("ShaderNodeBump")
    bump.inputs["Strength"].default_value = 0.018
    bump.inputs["Distance"].default_value = 0.00015
    nt.links.new(tex_coord.outputs["Object"], noise.inputs["Vector"])
    nt.links.new(noise.outputs["Fac"], bump.inputs["Height"])
    nt.links.new(bump.outputs["Normal"], bsdf.inputs["Normal"])

    if tex_filename:
        tex_img = nt.nodes.new("ShaderNodeTexImage")
        tex_img.image = load_tex(tex_filename)
        tex_img.extension = 'CLIP'

        # Mix Base Color: aluminum base -> dark laser-etched ink where alpha > 0
        mix_col = nt.nodes.new("ShaderNodeMix")
        mix_col.data_type = 'RGBA'
        mix_col.inputs["A"].default_value = base_col
        nt.links.new(tex_img.outputs["Alpha"], mix_col.inputs["Factor"])
        nt.links.new(tex_img.outputs["Color"], mix_col.inputs["B"])
        nt.links.new(mix_col.outputs["Result"], bsdf.inputs["Base Color"])

        # Drop metallic & slightly raise roughness on laser-etched glyphs so they stay crisp & dark under any angle!
        mix_met = nt.nodes.new("ShaderNodeMix")
        mix_met.data_type = 'FLOAT'
        mix_met.inputs["A"].default_value = metallic
        mix_met.inputs["B"].default_value = 0.05
        nt.links.new(tex_img.outputs["Alpha"], mix_met.inputs["Factor"])
        nt.links.new(mix_met.outputs["Result"], bsdf.inputs["Metallic"])

        mix_rgh = nt.nodes.new("ShaderNodeMix")
        mix_rgh.data_type = 'FLOAT'
        mix_rgh.inputs["A"].default_value = roughness
        mix_rgh.inputs["B"].default_value = 0.55
        nt.links.new(tex_img.outputs["Alpha"], mix_rgh.inputs["Factor"])
        nt.links.new(mix_rgh.outputs["Result"], bsdf.inputs["Roughness"])
    else:
        bsdf.inputs["Base Color"].default_value = base_col

    nt.links.new(bsdf.outputs["BSDF"], out.inputs["Surface"])
    return mat


def make_matte_black_button_material(name, tex_filename=None, base_col=(0.036, 0.037, 0.039, 1.0), roughness=0.40):
    mat = bpy.data.materials.new(name=name)
    mat.use_nodes = True
    nt = mat.node_tree
    nt.nodes.clear()

    out = nt.nodes.new("ShaderNodeOutputMaterial")
    bsdf = nt.nodes.new("ShaderNodeBsdfPrincipled")
    bsdf.inputs["Metallic"].default_value = 0.0
    bsdf.inputs["Roughness"].default_value = roughness
    bsdf.inputs["IOR"].default_value = 1.48
    if "Specular IOR Level" in bsdf.inputs:
        bsdf.inputs["Specular IOR Level"].default_value = 0.42

    # Subtle soft-touch fine matte texture
    tex_coord = nt.nodes.new("ShaderNodeTexCoord")
    noise = nt.nodes.new("ShaderNodeTexNoise")
    noise.inputs["Scale"].default_value = 1800.0
    noise.inputs["Detail"].default_value = 5.0
    bump = nt.nodes.new("ShaderNodeBump")
    bump.inputs["Strength"].default_value = 0.012
    bump.inputs["Distance"].default_value = 0.0001
    nt.links.new(tex_coord.outputs["Object"], noise.inputs["Vector"])
    nt.links.new(noise.outputs["Fac"], bump.inputs["Height"])
    nt.links.new(bump.outputs["Normal"], bsdf.inputs["Normal"])

    if tex_filename:
        tex_img = nt.nodes.new("ShaderNodeTexImage")
        tex_img.image = load_tex(tex_filename)
        tex_img.extension = 'CLIP'

        mix_col = nt.nodes.new("ShaderNodeMix")
        mix_col.data_type = 'RGBA'
        mix_col.inputs["A"].default_value = base_col
        nt.links.new(tex_img.outputs["Alpha"], mix_col.inputs["Factor"])
        nt.links.new(tex_img.outputs["Color"], mix_col.inputs["B"])
        nt.links.new(mix_col.outputs["Result"], bsdf.inputs["Base Color"])

        mix_rgh = nt.nodes.new("ShaderNodeMix")
        mix_rgh.data_type = 'FLOAT'
        mix_rgh.inputs["A"].default_value = roughness
        mix_rgh.inputs["B"].default_value = 0.35
        nt.links.new(tex_img.outputs["Alpha"], mix_rgh.inputs["Factor"])
        nt.links.new(mix_rgh.outputs["Result"], bsdf.inputs["Roughness"])
    else:
        bsdf.inputs["Base Color"].default_value = base_col

    nt.links.new(bsdf.outputs["BSDF"], out.inputs["Surface"])
    return mat


def make_simple_material(name, base_col, metallic=0.0, roughness=0.5):
    mat = bpy.data.materials.new(name=name)
    mat.use_nodes = True
    bsdf = mat.node_tree.nodes["Principled BSDF"]
    bsdf.inputs["Base Color"].default_value = base_col
    bsdf.inputs["Metallic"].default_value = metallic
    bsdf.inputs["Roughness"].default_value = roughness
    return mat


# ---------------------------------------------------------------------------
# Studio Lighting & Cameras
# ---------------------------------------------------------------------------

def add_area_light(name, loc, rot_deg, energy, size_x, size_y, color=(1.0, 1.0, 1.0), col=None, spread_deg=140.0):
    ld = bpy.data.lights.new(name=name, type='AREA')
    ld.shape = 'RECTANGLE'
    ld.size = size_x
    ld.size_y = size_y
    ld.energy = energy
    ld.color = color
    ld.spread = math.radians(spread_deg)
    obj = bpy.data.objects.new(name=name, object_data=ld)
    obj.location = loc
    obj.rotation_euler = Euler([math.radians(a) for a in rot_deg], 'XYZ')
    if col:
        col.objects.link(obj)
    else:
        bpy.context.scene.collection.objects.link(obj)
    return obj


def add_dark_blocker_card(name, loc, rot_deg, sx, sy, col):
    """Studio negative-fill black card (only visible to glossy/diffuse reflections, invisible to camera!)
    Creates the authentic dark metallic vertical shading band along the right curved rail."""
    bm = bmesh.new()
    bmesh.ops.create_grid(bm, x_segments=1, y_segments=1, size=0.5)
    mesh = bpy.data.meshes.new(name)
    bm.to_mesh(mesh)
    bm.free()
    obj = bpy.data.objects.new(name, mesh)
    obj.location = loc
    obj.rotation_euler = Euler([math.radians(a) for a in rot_deg], 'XYZ')
    obj.scale = (sx, sy, 1.0)
    mat = make_simple_material("Mat_Studio_NegFill", (0.015, 0.015, 0.018, 1.0), metallic=0.0, roughness=0.95)
    obj.data.materials.append(mat)
    # Hide from camera rays so background stays 100% pure white / transparent!
    obj.visible_camera = False
    obj.visible_shadow = False
    col.objects.link(obj)
    return obj


def setup_studio_world_and_lighting(col_studio):
    scene = bpy.context.scene
    world = bpy.data.worlds.new("StudioWorld")
    scene.world = world
    world.use_nodes = True
    nt = world.node_tree
    nt.nodes.clear()

    # Use Light Path Is Camera Ray so camera sees PURE WHITE (1.0, 1.0, 1.0) background
    # while glossy/diffuse reflection rays see a subtle neutral studio ambient environment!
    lp = nt.nodes.new("ShaderNodeLightPath")
    bg_cam = nt.nodes.new("ShaderNodeBackground")
    bg_cam.inputs["Color"].default_value = (1.0, 1.0, 1.0, 1.0)
    bg_cam.inputs["Strength"].default_value = 1.15

    bg_env = nt.nodes.new("ShaderNodeBackground")
    bg_env.inputs["Color"].default_value = (0.12, 0.125, 0.135, 1.0)
    bg_env.inputs["Strength"].default_value = 0.38

    mix_sh = nt.nodes.new("ShaderNodeMixShader")
    out = nt.nodes.new("ShaderNodeOutputWorld")
    nt.links.new(lp.outputs["Is Camera Ray"], mix_sh.inputs["Fac"])
    nt.links.new(bg_env.outputs["Background"], mix_sh.inputs[1])
    nt.links.new(bg_cam.outputs["Background"], mix_sh.inputs[2])
    nt.links.new(mix_sh.outputs["Shader"], out.inputs["Surface"])

    # Studio softboxes calibrated for rich bead-blasted anodized silver aluminum + deep matte-black buttons:

    # 1. Main Upper-Left Broad Softbox (smooth left-to-right silver rolloff, angled to avoid hotspot glare in 3/4 view)
    add_area_light(
        "Light_Overhead_Soft",
        loc=(-0.22, 0.06, 0.46),
        rot_deg=(-8.0, -27.0, 0.0),
        energy=0.46,
        size_x=0.34,
        size_y=0.58,
        color=(0.99, 0.995, 1.0),
        col=col_studio,
        spread_deg=110.0,
    )

    # 2. Left Key Strip Softbox (lights left shoulder & casts crisp crescent highlights on button bevels)
    add_area_light(
        "Light_Key_LeftStrip",
        loc=(-0.27, 0.04, 0.24),
        rot_deg=(-6.0, -47.0, 0.0),
        energy=0.42,
        size_x=0.13,
        size_y=0.50,
        color=(1.0, 0.998, 0.995),
        col=col_studio,
        spread_deg=95.0,
    )

    # 3. Tight Left Grazing Highlight Strip (signature bright vertical highlight at ~10% width!)
    add_area_light(
        "Light_Left_EdgeSpec",
        loc=(-0.28, 0.0, 0.092),
        rot_deg=(0.0, -70.0, 0.0),
        energy=0.34,
        size_x=0.045,
        size_y=0.46,
        color=(1.0, 1.0, 1.0),
        col=col_studio,
        spread_deg=75.0,
    )

    # 4. Gentle Bottom-End Key Light (illuminates bottom end-cap, USB-C port, silver rim chamfer in 3/4 view)
    add_area_light(
        "Light_Bottom_Fill",
        loc=(-0.05, -0.36, 0.13),
        rot_deg=(69.0, -8.0, 0.0),
        energy=0.28,
        size_x=0.24,
        size_y=0.18,
        color=(0.98, 0.99, 1.0),
        col=col_studio,
        spread_deg=110.0,
    )

    # 5. Gentle Top-End Key Light (illuminates top end-cap cleanly in top 3/4 view)
    add_area_light(
        "Light_Top_Fill",
        loc=(0.04, 0.35, 0.13),
        rot_deg=(-69.0, 8.0, 0.0),
        energy=0.22,
        size_x=0.22,
        size_y=0.16,
        color=(0.98, 0.99, 1.0),
        col=col_studio,
        spread_deg=110.0,
    )

    # 6. Subtle Right-Side Rim Fill (keeps extreme right edge crisp while preserving dark right shoulder)
    add_area_light(
        "Light_Right_Rim",
        loc=(0.34, -0.02, 0.048),
        rot_deg=(0.0, 82.0, 0.0),
        energy=0.11,
        size_x=0.06,
        size_y=0.44,
        color=(0.96, 0.97, 1.0),
        col=col_studio,
        spread_deg=80.0,
    )

    # 7. Negative-Fill Studio Flag on upper-right for authentic dark glossy reflection along right rail!
    add_dark_blocker_card(
        "Studio_NegFill_Right",
        loc=(0.115, 0.0, 0.135),
        rot_deg=(0.0, 44.0, 0.0),
        sx=0.20,
        sy=0.55,
        col=col_studio,
    )

    # 8. Soft Studio Shadow-Catcher Floor (toggled visible ONLY for 3/4 perspective hero shots!)
    bm_fl = bmesh.new()
    bmesh.ops.create_grid(bm_fl, x_segments=1, y_segments=1, size=0.6)
    m_fl = bpy.data.meshes.new("Studio_ShadowFloor")
    bm_fl.to_mesh(m_fl)
    bm_fl.free()
    fl_obj = bpy.data.objects.new("Studio_ShadowFloor", m_fl)
    fl_obj.location = (0.0, 0.0, -0.00492)
    fl_obj.is_shadow_catcher = True
    fl_obj.hide_render = True
    fl_obj.data.materials.append(make_simple_material("Mat_Studio_Floor", (0.92, 0.92, 0.92, 1.0), 0.0, 0.85))
    col_studio.objects.link(fl_obj)

    # Make area lights invisible to camera rays so they never appear in 3/4 renders
    for obj in col_studio.objects:
        if obj.type == 'LIGHT':
            obj.visible_camera = False


def look_at_camera(cam_obj, target_pt):
    direction = Vector(target_pt) - cam_obj.location
    rot_quat = direction.to_track_quat('-Z', 'Y')
    cam_obj.rotation_euler = rot_quat.to_euler()


def setup_cameras(spec, col_studio):
    cams = {}

    # 1. Cam_Front_Ortho: EXACT 800x800 match to D5AEE02AB01C470A83B30E0A5F48F73A.png!
    cd1 = bpy.data.cameras.new("Cam_Front_Ortho")
    cd1.type = 'ORTHO'
    cd1.ortho_scale = spec.img_w * spec.s
    cam1 = bpy.data.objects.new("Cam_Front_Ortho", cd1)
    cam1.location = (0.0, 0.0, 0.40)
    cam1.rotation_euler = (0.0, 0.0, 0.0)
    col_studio.objects.link(cam1)
    cams["front_ortho"] = cam1

    # 2. Cam_UI_Transparent: EXACT 4x retina crop (body = 580 x 2288 px + 24 px margin all sides = 628 x 2336 px)
    ui_scale_factor = 4
    ui_body_w = int(round(spec.W_px)) * ui_scale_factor   # 580
    ui_body_h = int(round(spec.H_px)) * ui_scale_factor   # 2288
    ui_pad = 24
    ui_w = ui_body_w + 2 * ui_pad                         # 628
    ui_h = ui_body_h + 2 * ui_pad                         # 2336
    cd2 = bpy.data.cameras.new("Cam_UI_Transparent")
    cd2.type = 'ORTHO'
    cd2.sensor_fit = 'AUTO'
    # When height > width, ortho_scale corresponds to vertical height!
    cd2.ortho_scale = ui_h * (spec.W / ui_body_w)
    cam2 = bpy.data.objects.new("Cam_UI_Transparent", cd2)
    cam2.location = (0.0, 0.0, 0.40)
    cam2.rotation_euler = (0.0, 0.0, 0.0)
    col_studio.objects.link(cam2)
    cams["ui_transparent"] = (cam2, ui_w, ui_h, ui_pad, ui_body_w, ui_body_h)

    # 3. Cam_Persp_Bottom34: 3/4 perspective matching 202604011821_2f639b5b169fc0afc6fd1dc8af458359.jpg
    # Showing bottom end-cap (USB-C + LED pinhole + silver chamfered rim) at bottom-left, top end going toward upper-right!
    cd3 = bpy.data.cameras.new("Cam_Persp_Bottom34")
    cd3.type = 'PERSP'
    cd3.lens = 68.0
    cam3 = bpy.data.objects.new("Cam_Persp_Bottom34", cd3)
    cam3.location = (0.185, -0.235, 0.108)
    look_at_camera(cam3, (-0.002, -0.008, -0.001))
    col_studio.objects.link(cam3)
    cams["persp_bottom_34"] = cam3

    # 4. Cam_Persp_Top34: 3/4 hero view from top/D-pad side showing Power/Voice, D-pad bevels & top end-cap
    cd4 = bpy.data.cameras.new("Cam_Persp_Top34")
    cd4.type = 'PERSP'
    cd4.lens = 70.0
    cam4 = bpy.data.objects.new("Cam_Persp_Top34", cd4)
    cam4.location = (-0.170, 0.215, 0.115)
    look_at_camera(cam4, (0.002, 0.006, 0.0))
    col_studio.objects.link(cam4)
    cams["persp_top_34"] = cam4

    return cams


def configure_cycles_render(samples=64):
    scene = bpy.context.scene
    scene.render.engine = 'CYCLES'
    prefs = bpy.context.preferences.addons['cycles'].preferences
    prefs.compute_device_type = 'METAL'
    prefs.refresh_devices()
    has_metal = False
    for d in prefs.devices:
        if d.type == 'METAL':
            d.use = True
            has_metal = True
        else:
            d.use = False
    scene.cycles.device = 'GPU' if has_metal else 'CPU'
    scene.cycles.samples = samples
    scene.cycles.use_adaptive_sampling = True
    scene.cycles.adaptive_threshold = 0.015
    scene.cycles.use_denoising = True
    scene.cycles.max_bounces = 8
    scene.cycles.diffuse_bounces = 4
    scene.cycles.glossy_bounces = 4
    scene.cycles.transmission_bounces = 4
    scene.cycles.transparent_max_bounces = 4

    # Color management: Standard or AgX — let's use AgX with Punchy/None or Standard?
    # Note: with pure white background (1.0, 1.0, 1.0), AgX compresses 1.0 to ~0.82 gray unless background is >4.0!
    # Standard view transform keeps white=1.0 exact, clean studio product whites, and exact sRGB material matching!
    scene.view_settings.view_transform = 'Standard'
    scene.view_settings.look = 'None'
    scene.view_settings.exposure = 0.0
    scene.view_settings.gamma = 1.0
    scene.render.image_settings.file_format = 'PNG'
    scene.render.image_settings.color_mode = 'RGBA'
    scene.render.image_settings.color_depth = '8'


# ---------------------------------------------------------------------------
# Build Complete Xiaomi RC003 Remote
# ---------------------------------------------------------------------------

def build_remote(spec):
    col_body = get_or_create_collection("Body")
    col_btns = get_or_create_collection("Buttons")
    col_studio = get_or_create_collection("Studio")

    btns = spec.meas["buttons"]
    z_top = spec.half_T
    socket_depth = 0.00065  # 0.65 mm deep real 3D recessed sockets on flat top face

    # 1. Main Anodized Aluminum Unibody Shell
    profile = stadium_ellipse_profile_2d(spec.flat_half_x, spec.rail_rx, spec.rail_rz, n_arc=48)
    wall_t = 0.00070      # 0.70 mm visible silver rim thickness around end-caps
    recess_d = 0.00045    # 0.45 mm end-cap recess depth
    body_obj = create_extruded_profile(
        "Remote_Body_Shell",
        profile,
        y0=-spec.half_L,
        y1=+spec.half_L,
        wall_inset=wall_t,
        recess_depth=recess_d,
        end_chamfer=0.00032,
    )
    link_to_collection(body_obj, col_body)

    # 2. Carve REAL 3D recessed button sockets into the flat top face!
    # Collect socket cutters
    cutters = []

    def add_circle_cutter(cname, b_info, extra_r_px=0.35):
        cx, cy = spec.px_to_xy(b_info["cx_px"], b_info["cy_px"])
        r = spec.px_to_m(b_info["r_px"] + extra_r_px)
        c_obj = create_capsule_solid_xy(cname, cx, cy, cy, r, z_top - socket_depth, z_top + 0.001, n_arc=48)
        col_body.objects.link(c_obj)
        cutters.append(c_obj)

    # Power & Voice sockets (crisp thin dark gap ring)
    add_circle_cutter("_cut_power", btns["power"], extra_r_px=0.45)
    add_circle_cutter("_cut_voice", btns["voice"], extra_r_px=0.45)

    # D-Pad socket
    dpad = btns["dpad"]
    dcx, dcy = spec.px_to_xy(dpad["cx_px"], dpad["cy_px"])
    dr_sock = spec.px_to_m(dpad["r_outer_px"] + 0.25)
    c_dpad = create_capsule_solid_xy("_cut_dpad", dcx, dcy, dcy, dr_sock, z_top - socket_depth, z_top + 0.001, n_arc=64)
    col_body.objects.link(c_dpad)
    cutters.append(c_dpad)

    # Back, Home, Menu, TV sockets
    for bkey in ("back", "home", "menu", "tv"):
        add_circle_cutter(f"_cut_{bkey}", btns[bkey], extra_r_px=0.25)

    # Volume capsule socket
    vol = btns["volume"]
    vcx, vy_top = spec.px_to_xy(vol["cx_px"], vol["y_top_center_px"])
    _, vy_bot = spec.px_to_xy(vol["cx_px"], vol["y_bot_center_px"])
    vr_sock = spec.px_to_m(vol["r_px"] + 0.25)
    c_vol = create_capsule_solid_xy("_cut_vol", vcx, vy_bot, vy_top, vr_sock, z_top - socket_depth, z_top + 0.001, n_arc=48)
    col_body.objects.link(c_vol)
    cutters.append(c_vol)

    # Join all cutters into one clean manifold cutter object and run a single EXACT Boolean!
    for c in cutters:
        c.select_set(True)
    bpy.context.view_layer.objects.active = cutters[0]
    bpy.ops.object.join()
    merged_cutter = bpy.context.view_layer.objects.active
    merged_cutter.select_set(False)

    do_boolean_difference(body_obj, merged_cutter)
    bpy.data.objects.remove(merged_cutter, do_unlink=True)

    # Assign planar UV to body top face for crisp NFC & xiaomi markings!
    assign_planar_top_uv(body_obj, -spec.half_W, +spec.half_W, -spec.half_L, +spec.half_L, only_top_normals=True)
    mat_body = make_anodized_aluminum_material(
        "Mat_Aluminum_Body",
        tex_filename="tex_body_markings.png",
        base_col=(0.56, 0.565, 0.575, 1.0),
        metallic=0.88,
        roughness=0.30,
    )
    mat_well = make_simple_material("Mat_Socket_Well_Dark", (0.006, 0.006, 0.007, 1.0), metallic=0.0, roughness=0.88)
    assign_single_material(body_obj, mat_body)
    # Assign dark socket liner material to recessed socket interior walls & floor faces so button gap rings are razor crisp!
    body_obj.data.materials.append(mat_well)
    for poly in body_obj.data.polygons:
        c = poly.center
        # Inside flat top face region, below top plane and above mid-body -> recessed button socket wall/floor!
        if abs(c.x) < spec.flat_half_x - 0.0002 and abs(c.y) < spec.half_L - 0.003 and (z_top - socket_depth - 0.0002) <= c.z <= (z_top - 0.00004):
            poly.material_index = 1
    set_smooth_and_weighted_normals(body_obj, sharp_angle_deg=32.0)

    # 3. Dark Inner Socket Floor Plate (sits right inside the recessed sockets so gaps are crisp & deep dark!)
    bm_in = bmesh.new()
    bmesh.ops.create_cube(bm_in, size=1.0)
    mesh_in = bpy.data.meshes.new("Inner_Socket_Backing")
    bm_in.to_mesh(mesh_in)
    bm_in.free()
    inner_obj = bpy.data.objects.new("Inner_Socket_Backing", mesh_in)
    inner_obj.scale = (spec.flat_half_x * 1.98, spec.L * 0.65, 0.0005)
    inner_obj.location = (0.0, 0.015, z_top - socket_depth + 0.00005)
    link_to_collection(inner_obj, col_body)
    inner_obj.data.materials.append(mat_well)

    # 4. Bottom & Top Recessed End-Caps + USB-C Port + LED Pinhole
    ec_rx = max(spec.rail_rx - wall_t * 0.92, 0.0015)
    ec_rz = max(spec.rail_rz - wall_t * 0.92, 0.0025)
    ec_hx = spec.flat_half_x - wall_t * 0.08
    mat_endcap = make_simple_material("Mat_EndCap_MatteDark", (0.035, 0.036, 0.039, 1.0), metallic=0.0, roughness=0.48)

    # Bottom end-cap at y = -half_L + recess_d * 0.68
    y_bot_ec = -spec.half_L + recess_d * 0.68
    bot_ec = create_stadium_endcap("Bottom_EndCap", ec_hx, ec_rx, ec_rz, y_bot_ec, thickness=0.0040, flip_normal=False)
    link_to_collection(bot_ec, col_body)

    # Carve USB-C opening into BOTH Bottom_EndCap and Remote_Body_Shell's inner pocket wall so the slot is truly hollow!
    usbc_cut = create_usbc_cutter("_cut_usbc", y_bot_ec, width=0.0084, height=0.00265, depth=0.0055)
    col_body.objects.link(usbc_cut)
    do_boolean_difference(bot_ec, usbc_cut)
    do_boolean_difference(body_obj, usbc_cut)
    bpy.data.objects.remove(usbc_cut, do_unlink=True)
    # Ensure body_obj keeps its material slots clean after the USB-C wall punch
    for poly in body_obj.data.polygons:
        c = poly.center
        if c.y < -spec.half_L + 0.006 and abs(c.x) < 0.005 and abs(c.z) < 0.002:
            poly.material_index = 1

    # LED pinhole cutout on -X side (same side as Power/Back/Home/Menu, matching 3/4 reference photo!)
    led_x = -0.0102  # -10.2 mm from center (-26.8% of width)
    led_r = 0.00046  # 0.92 mm diameter
    bm_lc = bmesh.new()
    bmesh.ops.create_cone(
        bm_lc, cap_ends=True, cap_tris=False, segments=24,
        radius1=led_r, radius2=led_r, depth=0.0025,
        matrix=Matrix.Translation((led_x, y_bot_ec + 0.0005, 0.0)) @ Matrix.Rotation(math.pi * 0.5, 4, 'X')
    )
    m_lc = bpy.data.meshes.new("_cut_led")
    bm_lc.to_mesh(m_lc)
    bm_lc.free()
    led_cut = bpy.data.objects.new("_cut_led", m_lc)
    col_body.objects.link(led_cut)
    do_boolean_difference(bot_ec, led_cut)
    bpy.data.objects.remove(led_cut, do_unlink=True)

    assign_single_material(bot_ec, mat_endcap)
    set_smooth_and_weighted_normals(bot_ec, sharp_angle_deg=35.0)

    # USB-C metallic inner sleeve cavity + center contact tongue (properly OPEN at front mouth!)
    usbc_outer = create_usbc_cutter("USBC_Cavity", y_bot_ec + 0.0012, width=0.00835, height=0.00260, depth=0.0044)
    # Start inner cutter 2.5mm in FRONT of y_bot_ec so it cleanly punches open the front mouth of the USB-C slot!
    usbc_inner_cut = create_usbc_cutter("_cut_usbc_in", y_bot_ec - 0.0025, width=0.00765, height=0.00192, depth=0.0076)
    link_to_collection(usbc_outer, col_body)
    col_body.objects.link(usbc_inner_cut)
    do_boolean_difference(usbc_outer, usbc_inner_cut)
    bpy.data.objects.remove(usbc_inner_cut, do_unlink=True)
    mat_usbc_metal = make_simple_material("Mat_USBC_DarkMetal", (0.012, 0.013, 0.015, 1.0), metallic=0.65, roughness=0.40)
    assign_single_material(usbc_outer, mat_usbc_metal)
    set_smooth_and_weighted_normals(usbc_outer, sharp_angle_deg=35.0)

    # USB-C central contact tongue (inset inside the hollow cavity)
    bm_t = bmesh.new()
    bmesh.ops.create_cube(bm_t, size=1.0)
    m_t = bpy.data.meshes.new("USBC_Tongue")
    bm_t.to_mesh(m_t)
    bm_t.free()
    tongue = bpy.data.objects.new("USBC_Tongue", m_t)
    tongue.scale = (0.0064, 0.0032, 0.00056)
    tongue.location = (0.0, y_bot_ec + 0.0025, 0.0)
    link_to_collection(tongue, col_body)
    mat_tongue = make_simple_material("Mat_USBC_Tongue", (0.032, 0.030, 0.028, 1.0), metallic=0.45, roughness=0.38)
    tongue.data.materials.append(mat_tongue)

    # Bottom LED frosted white/silver diffuser dot
    bm_led = bmesh.new()
    bmesh.ops.create_cone(
        bm_led, cap_ends=True, cap_tris=False, segments=24,
        radius1=led_r * 0.94, radius2=led_r * 0.94, depth=0.0004,
        matrix=Matrix.Translation((led_x, y_bot_ec + 0.00032, 0.0)) @ Matrix.Rotation(math.pi * 0.5, 4, 'X')
    )
    m_led = bpy.data.meshes.new("Bottom_LED")
    bm_led.to_mesh(m_led)
    bm_led.free()
    led_obj = bpy.data.objects.new("Bottom_LED", m_led)
    link_to_collection(led_obj, col_body)
    mat_led = make_simple_material("Mat_LED_Diffuser", (0.78, 0.80, 0.82, 1.0), metallic=0.05, roughness=0.35)
    led_obj.data.materials.append(mat_led)

    # Top End-Cap (clean matching dark matte stadium plate inset inside top silver chamfer)
    y_top_ec = +spec.half_L - recess_d * 0.68
    top_ec = create_stadium_endcap("Top_EndCap", ec_hx, ec_rx, ec_rz, y_top_ec, thickness=0.0025, flip_normal=True)
    link_to_collection(top_ec, col_body)
    top_ec.data.materials.append(mat_endcap)
    set_smooth_and_weighted_normals(top_ec, sharp_angle_deg=35.0)

    # 5. Buttons (all cleanly named separate objects in `Buttons` collection!)

    # 5a. Power & Voice: metallic silver circular buttons, nearly flush (+0.26 mm), crisp dark ring gap & dark icon
    for obj_name, bkey, tex_name in [
        ("Btn_Power", "power", "tex_btn_power.png"),
        ("Btn_Voice", "voice", "tex_btn_voice.png"),
    ]:
        bi = btns[bkey]
        cx, cy = spec.px_to_xy(bi["cx_px"], bi["cy_px"])
        r_cap = spec.px_to_m(bi["r_px"] - 0.55)  # Leaves crisp ~1.0 px dark gap ring
        btn = create_capsule_solid_xy(
            obj_name, cx, cy, cy, r_cap,
            z0=z_top - socket_depth + 0.0001,
            z1=z_top + 0.00026,
            n_arc=48, top_bevel=0.00014, top_bevel_segs=4,
        )
        link_to_collection(btn, col_btns)
        assign_planar_top_uv(btn, cx - r_cap, cx + r_cap, cy - r_cap, cy + r_cap, only_top_normals=True)
        mat = make_anodized_aluminum_material(
            f"Mat_{obj_name}", tex_filename=tex_name,
            base_col=(0.60, 0.605, 0.615, 1.0), metallic=0.86, roughness=0.285,
        )
        btn.data.materials.append(mat)
        set_smooth_and_weighted_normals(btn, sharp_angle_deg=32.0)

    # 5b. D-Pad Outer Ring + 4 Directional Micro-Dots + Concentric OK Button
    dr_out = spec.px_to_m(dpad["r_outer_px"] - 0.40)     # outer cap radius (leaves crisp dark socket rim)
    dr_in_ring = spec.px_to_m(dpad["r_inner_groove_px"] + 0.55)  # outer side of parting groove
    dr_ok = spec.px_to_m(dpad["r_inner_groove_px"] - 0.55)       # inner OK cap radius (clean 1.1px seam!)

    dpad_ring = create_dpad_ring(
        "Btn_DPad_Ring", dcx, dcy, dr_in_ring, dr_out,
        z0=z_top - socket_depth + 0.0001,
        z1=z_top + 0.00076,
        n_seg=128, bev_out=0.00044, bev_in=0.00018, segs=6,
    )
    link_to_collection(dpad_ring, col_btns)

    # Carve 4 subtle tiny tactile micro-dot dimples at N, S, E, W (measured r_microdot = 53.75 px)
    r_dot_pos = spec.px_to_m(dpad["r_microdot_px"])
    dot_r = 0.00024  # 0.48 mm diameter tactile dimple (~1.8 px)
    dot_cutters = []
    for d_idx, (dx_d, dy_d) in enumerate([(0, 1), (0, -1), (-1, 0), (1, 0)]):
        bm_d = bmesh.new()
        bmesh.ops.create_uvsphere(
            bm_d, u_segments=16, v_segments=10, radius=dot_r,
            matrix=Matrix.Translation((dcx + dx_d * r_dot_pos, dcy + dy_d * r_dot_pos, z_top + 0.00076 + dot_r * 0.35))
        )
        md = bpy.data.meshes.new(f"_cut_dot_{d_idx}")
        bm_d.to_mesh(md)
        bm_d.free()
        do = bpy.data.objects.new(f"_cut_dot_{d_idx}", md)
        col_btns.objects.link(do)
        dot_cutters.append(do)
    for dc in dot_cutters:
        dc.select_set(True)
    bpy.context.view_layer.objects.active = dot_cutters[0]
    bpy.ops.object.join()
    merged_dots = bpy.context.view_layer.objects.active
    merged_dots.select_set(False)
    do_boolean_difference(dpad_ring, merged_dots)
    bpy.data.objects.remove(merged_dots, do_unlink=True)

    mat_dpad = make_matte_black_button_material("Mat_Btn_DPad", tex_filename=None, base_col=(0.0085, 0.0090, 0.0098, 1.0), roughness=0.38)
    assign_single_material(dpad_ring, mat_dpad)
    set_smooth_and_weighted_normals(dpad_ring, sharp_angle_deg=35.0)

    # OK center button
    btn_ok = create_capsule_solid_xy(
        "Btn_OK", dcx, dcy, dcy, dr_ok,
        z0=z_top - socket_depth + 0.0001,
        z1=z_top + 0.00072,
        n_arc=56, top_bevel=0.00022, top_bevel_segs=5,
    )
    link_to_collection(btn_ok, col_btns)
    btn_ok.data.materials.append(mat_dpad)
    set_smooth_and_weighted_normals(btn_ok, sharp_angle_deg=35.0)

    # 5c. Circular Matte-Black Buttons: Back, Home, Menu, TV
    for obj_name, bkey, tex_name in [
        ("Btn_Back", "back", "tex_btn_back.png"),
        ("Btn_Home", "home", "tex_btn_home.png"),
        ("Btn_Menu", "menu", "tex_btn_menu.png"),
        ("Btn_TV", "tv", "tex_btn_tv.png"),
    ]:
        bi = btns[bkey]
        cx, cy = spec.px_to_xy(bi["cx_px"], bi["cy_px"])
        r_cap = spec.px_to_m(bi["r_px"] - 0.35)
        btn = create_capsule_solid_xy(
            obj_name, cx, cy, cy, r_cap,
            z0=z_top - socket_depth + 0.0001,
            z1=z_top + 0.00078,
            n_arc=48, top_bevel=0.00050, top_bevel_segs=6,
        )
        link_to_collection(btn, col_btns)
        assign_planar_top_uv(btn, cx - r_cap, cx + r_cap, cy - r_cap, cy + r_cap, only_top_normals=True)
        mat = make_matte_black_button_material(f"Mat_{obj_name}", tex_filename=tex_name, base_col=(0.0085, 0.0090, 0.0098, 1.0), roughness=0.38)
        btn.data.materials.append(mat)
        set_smooth_and_weighted_normals(btn, sharp_angle_deg=35.0)

    # 5d. Unified Vertical Capsule Volume Rocker (+ / -)
    vr_cap = spec.px_to_m(vol["r_px"] - 0.35)
    btn_vol = create_capsule_solid_xy(
        "Btn_Volume_Rocker", vcx, vy_bot, vy_top, vr_cap,
        z0=z_top - socket_depth + 0.0001,
        z1=z_top + 0.00080,
        n_arc=48, top_bevel=0.00050, top_bevel_segs=6,
        waist_dip=0.00018,
    )
    link_to_collection(btn_vol, col_btns)
    # Map UV strictly to exact capsule bounding box matching generate_textures.py!
    vx_min, vy_max_m = spec.px_to_xy(vol["x0"] - 0.5, vol["y0"] - 0.5)
    vx_max, vy_min_m = spec.px_to_xy(vol["x1"] + 0.5, vol["y1"] + 0.5)
    assign_planar_top_uv(btn_vol, vx_min, vx_max, vy_min_m, vy_max_m, only_top_normals=True)
    mat_vol = make_matte_black_button_material("Mat_Btn_Volume_Rocker", tex_filename="tex_btn_volume.png", base_col=(0.0085, 0.0090, 0.0098, 1.0), roughness=0.38)
    btn_vol.data.materials.append(mat_vol)
    set_smooth_and_weighted_normals(btn_vol, sharp_angle_deg=35.0)

    return col_body, col_btns, col_studio


# ---------------------------------------------------------------------------
# UI Anchors JSON Export (for rc003_ui_transparent.png)
# ---------------------------------------------------------------------------

def export_ui_anchors(spec, ui_w, ui_h, ui_pad, ui_body_w, ui_body_h):
    """Compute exact normalized [0.0, 1.0] (cx, cy, rx, ry) relative to rc003_ui_transparent.png
    for all 13 interactive button regions:
    power, voice, up, down, left, right, ok, back, home, menu, vol_up, vol_down, tv
    """
    btns = spec.meas["buttons"]
    scale = ui_body_w / spec.W_px  # exactly 4.0

    def ref_px_to_ui_norm(px, py):
        # Continuous coordinate inside body [0, W_px] x [0, H_px]
        # Note: body pixel indices are [bx0, bx1] -> continuous [bx0 - 0.5, bx1 + 0.5]
        ux_px = ui_pad + (px - (spec.bx0 - 0.5)) * scale
        uy_px = ui_pad + (py - (spec.by0 - 0.5)) * scale
        return ux_px / ui_w, uy_px / ui_h

    def ref_r_to_ui_norm(r_px):
        return (r_px * scale) / ui_w, (r_px * scale) / ui_h

    def circ_anchor(cx_px, cy_px, r_px):
        cx, cy = ref_px_to_ui_norm(cx_px, cy_px)
        rx, ry = ref_r_to_ui_norm(r_px)
        return {
            "cx": round(cx, 6),
            "cy": round(cy, 6),
            "rx": round(rx, 6),
            "ry": round(ry, 6),
            "shape": "circle",
        }

    dpad = btns["dpad"]
    dcx, dcy = dpad["cx_px"], dpad["cy_px"]
    r_out = dpad["r_outer_px"]
    r_in = dpad["r_inner_groove_px"]
    r_mid = 0.5 * (r_in + r_out)          # midpoint of directional ring (~45.5 px)
    r_dir_half = 0.5 * (r_out - r_in)     # half-thickness of directional ring (~14.0 px)

    vol = btns["volume"]
    vcx = vol["cx_px"]
    vr = vol["r_px"]

    anchors = {
        "image": "assets/blender/renders/rc003_ui_transparent.png",
        "width": ui_w,
        "height": ui_h,
        "padding_px": ui_pad,
        "body_rect": {
            "x": round(ui_pad / ui_w, 6),
            "y": round(ui_pad / ui_h, 6),
            "w": round(ui_body_w / ui_w, 6),
            "h": round(ui_body_h / ui_h, 6),
        },
        "buttons": {
            "power": circ_anchor(btns["power"]["cx_px"], btns["power"]["cy_px"], btns["power"]["r_px"]),
            "voice": circ_anchor(btns["voice"]["cx_px"], btns["voice"]["cy_px"], btns["voice"]["r_px"]),
            "ok": circ_anchor(dcx, dcy, r_in - 0.5),
            "up": {
                "cx": round(ref_px_to_ui_norm(dcx, dcy - r_mid)[0], 6),
                "cy": round(ref_px_to_ui_norm(dcx, dcy - r_mid)[1], 6),
                "rx": round(ref_r_to_ui_norm(r_dir_half * 1.45)[0], 6),
                "ry": round(ref_r_to_ui_norm(r_dir_half)[1], 6),
                "shape": "dpad_sector",
            },
            "down": {
                "cx": round(ref_px_to_ui_norm(dcx, dcy + r_mid)[0], 6),
                "cy": round(ref_px_to_ui_norm(dcx, dcy + r_mid)[1], 6),
                "rx": round(ref_r_to_ui_norm(r_dir_half * 1.45)[0], 6),
                "ry": round(ref_r_to_ui_norm(r_dir_half)[1], 6),
                "shape": "dpad_sector",
            },
            "left": {
                "cx": round(ref_px_to_ui_norm(dcx - r_mid, dcy)[0], 6),
                "cy": round(ref_px_to_ui_norm(dcx - r_mid, dcy)[1], 6),
                "rx": round(ref_r_to_ui_norm(r_dir_half)[0], 6),
                "ry": round(ref_r_to_ui_norm(r_dir_half * 1.45)[1], 6),
                "shape": "dpad_sector",
            },
            "right": {
                "cx": round(ref_px_to_ui_norm(dcx + r_mid, dcy)[0], 6),
                "cy": round(ref_px_to_ui_norm(dcx + r_mid, dcy)[1], 6),
                "rx": round(ref_r_to_ui_norm(r_dir_half)[0], 6),
                "ry": round(ref_r_to_ui_norm(r_dir_half * 1.45)[1], 6),
                "shape": "dpad_sector",
            },
            "back": circ_anchor(btns["back"]["cx_px"], btns["back"]["cy_px"], btns["back"]["r_px"]),
            "home": circ_anchor(btns["home"]["cx_px"], btns["home"]["cy_px"], btns["home"]["r_px"]),
            "menu": circ_anchor(btns["menu"]["cx_px"], btns["menu"]["cy_px"], btns["menu"]["r_px"]),
            "vol_up": {
                "cx": round(ref_px_to_ui_norm(vcx, vol["y_top_center_px"])[0], 6),
                "cy": round(ref_px_to_ui_norm(vcx, vol["y_top_center_px"])[1], 6),
                "rx": round(ref_r_to_ui_norm(vr)[0], 6),
                "ry": round(ref_r_to_ui_norm(vr)[1], 6),
                "shape": "capsule_top",
            },
            "vol_down": {
                "cx": round(ref_px_to_ui_norm(vcx, vol["y_bot_center_px"])[0], 6),
                "cy": round(ref_px_to_ui_norm(vcx, vol["y_bot_center_px"])[1], 6),
                "rx": round(ref_r_to_ui_norm(vr)[0], 6),
                "ry": round(ref_r_to_ui_norm(vr)[1], 6),
                "shape": "capsule_bottom",
            },
            "tv": circ_anchor(btns["tv"]["cx_px"], btns["tv"]["cy_px"], btns["tv"]["r_px"]),
        },
        "dpad_geometry": {
            "cx": round(ref_px_to_ui_norm(dcx, dcy)[0], 6),
            "cy": round(ref_px_to_ui_norm(dcx, dcy)[1], 6),
            "r_outer_x": round(ref_r_to_ui_norm(r_out)[0], 6),
            "r_outer_y": round(ref_r_to_ui_norm(r_out)[1], 6),
            "r_inner_x": round(ref_r_to_ui_norm(r_in)[0], 6),
            "r_inner_y": round(ref_r_to_ui_norm(r_in)[1], 6),
        },
    }

    with open(UI_ANCHORS_PATH, "w") as f:
        json.dump(anchors, f, indent=2)
    print(f"Exported UI anchors ({ui_w}x{ui_h}, pad={ui_pad}px) to {UI_ANCHORS_PATH}")


# ---------------------------------------------------------------------------
# Main Build, Pack, Export & Render Pipeline
# ---------------------------------------------------------------------------

def render_view(cam_obj, res_x, res_y, filepath, transparent=False, samples=64):
    scene = bpy.context.scene
    scene.camera = cam_obj
    scene.render.resolution_x = res_x
    scene.render.resolution_y = res_y
    scene.render.resolution_percentage = 100
    scene.render.film_transparent = transparent
    scene.cycles.samples = samples
    scene.render.filepath = filepath
    bpy.ops.render.render(write_still=True)
    print(f"Rendered {filepath} ({res_x}x{res_y}, transparent={transparent}, samples={samples})")


def main():
    with open(MEAS_PATH, "r") as f:
        meas = json.load(f)
    spec = RemoteSpec(meas)

    clear_scene()
    col_body, col_btns, col_studio = build_remote(spec)
    setup_studio_world_and_lighting(col_studio)
    cams = setup_cameras(spec, col_studio)
    configure_cycles_render(samples=64)

    # Set default active camera to front ortho
    bpy.context.scene.camera = cams["front_ortho"]

    # Pack all high-res textures into the .blend so it is 100% self-contained!
    bpy.ops.file.pack_all()
    bpy.ops.wm.save_as_mainfile(filepath=BLEND_PATH)
    print(f"Saved self-contained blend file: {BLEND_PATH}")

    # Export clean standalone .glb (Body + Buttons only, with packed textures & applied modifiers)
    bpy.ops.object.select_all(action='DESELECT')
    for col in (col_body, col_btns):
        for obj in col.objects:
            obj.select_set(True)
    bpy.ops.export_scene.gltf(
        filepath=GLB_PATH,
        export_format='GLB',
        use_selection=True,
        export_apply=True,
        export_texcoords=True,
        export_normals=True,
        export_materials='EXPORT',
    )
    print(f"Exported standalone glTF binary: {GLB_PATH}")

    # Render all required views!
    # 1. Exact 800x800 orthographic front render (white background for pixel comparison)
    render_view(
        cams["front_ortho"],
        int(spec.img_w), int(spec.img_h),
        os.path.join(RENDER_DIR, "front_ortho.png"),
        transparent=False, samples=64,
    )

    # 2. High-res transparent-background UI orthographic render (628 x 2336 px, exact 24px margin)
    cam_ui, ui_w, ui_h, ui_pad, ui_bw, ui_bh = cams["ui_transparent"]
    render_view(
        cam_ui, ui_w, ui_h,
        os.path.join(RENDER_DIR, "rc003_ui_transparent.png"),
        transparent=True, samples=72,
    )
    export_ui_anchors(spec, ui_w, ui_h, ui_pad, ui_bw, ui_bh)

    # 3. 3/4 Perspective bottom-end render (1080x800 with soft studio contact shadow floor!)
    shadow_floor = bpy.data.objects.get("Studio_ShadowFloor")
    if shadow_floor:
        shadow_floor.hide_render = False
    render_view(
        cams["persp_bottom_34"], 1080, 800,
        os.path.join(RENDER_DIR, "perspective_bottom_34.png"),
        transparent=False, samples=96,
    )

    # 4. 3/4 Perspective top/D-pad render (1080x800 with soft studio contact shadow floor!)
    render_view(
        cams["persp_top_34"], 1080, 800,
        os.path.join(RENDER_DIR, "perspective_top_34.png"),
        transparent=False, samples=96,
    )
    if shadow_floor:
        shadow_floor.hide_render = True


if __name__ == "__main__":
    main()
