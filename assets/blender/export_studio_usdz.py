import os
import tempfile
import bpy
import numpy as np

SCRATCH = "/Users/huanan/.gemini/antigravity/brain/74db7baa-a312-4344-96d4-41a76b26d62c/scratch"
OUT_USDZ = os.path.join(SCRATCH, "rc003_studio.usdz")
TEX_OUT = os.path.join(SCRATCH, "baked_textures")
os.makedirs(TEX_OUT, exist_ok=True)


def linear_to_srgb(c):
    c = np.clip(c, 0.0, 1.0)
    return np.where(c <= 0.0031308, c * 12.92, 1.055 * np.power(c, 1.0 / 2.4) - 0.055)


def srgb_to_linear(c):
    c = np.clip(c, 0.0, 1.0)
    return np.where(c <= 0.04045, c / 12.92, np.power((c + 0.055) / 1.055, 2.4))


def save_png(name, arr_float, is_srgb=True, channels=3):
    """arr_float: H x W x C in [0,1] (linear if is_srgb=True, Blender expects linear in img.pixels for sRGB images!)."""
    h, w = arr_float.shape[:2]
    path = os.path.join(TEX_OUT, name)
    img = bpy.data.images.new(name=name, width=w, height=h, alpha=False, float_buffer=False)
    rgba = np.ones((h, w, 4), dtype=np.float32)
    if channels == 1:
        rgba[:, :, 0] = arr_float[:, :, 0]
        rgba[:, :, 1] = arr_float[:, :, 0]
        rgba[:, :, 2] = arr_float[:, :, 0]
    else:
        rgba[:, :, :3] = arr_float[:, :, :3]
    # Blender image.pixels is linear float when colorspace is sRGB (Blender encodes on save)
    # Wait: verify! When saving a newly created 8-bit PNG in Blender:
    # - if colorspace is 'sRGB', Blender expects linear in pixels? Actually img.pixels is stored in file colorspace for byte buffers!
    # Wait: let's be 100% deterministic and encode sRGB explicitly with colorspace='Raw' OR use PIL!
    # Let's check if PIL is available or just verify how Blender saves it.
    img.pixels.foreach_set(rgba.ravel())
    img.colorspace_settings.name = 'sRGB' if is_srgb else 'Non-Color'
    img.filepath_raw = path
    img.file_format = 'PNG'
    # Save RGB (no alpha!) using scene image settings
    scene = bpy.context.scene
    scene.render.image_settings.file_format = 'PNG'
    scene.render.image_settings.color_mode = 'RGB' if channels == 3 else 'BW'
    scene.render.image_settings.color_depth = '8'
    scene.view_settings.view_transform = 'Standard'
    img.save_render(path)
    bpy.data.images.remove(img)
    loaded = bpy.data.images.load(path, check_existing=False)
    loaded.colorspace_settings.name = 'sRGB' if is_srgb else 'Non-Color'
    return loaded


def composite_material_textures(mat_name, src_img_name, base_linear_rgb, met_base, met_ink, rgh_base, rgh_ink):
    src = bpy.data.images.get(src_img_name)
    if src is None:
        raise RuntimeError(f"Missing packed image: {src_img_name}")
    w, h = src.size
    px = np.empty(w * h * 4, dtype=np.float32)
    src.pixels.foreach_get(px)
    px = px.reshape((h, w, 4))
    # src.pixels in Blender 8-bit sRGB image are already in sRGB [0,1] for RGB and linear [0,1] for A!
    # Let's convert src RGB -> linear, blend in linear space, then convert back to sRGB for PNG output.
    ink_lin = srgb_to_linear(px[:, :, :3])
    alpha = np.clip(px[:, :, 3:4], 0.0, 1.0)
    base_lin = np.array(base_linear_rgb, dtype=np.float32).reshape((1, 1, 3))
    out_lin = base_lin * (1.0 - alpha) + ink_lin * alpha
    # Ensure corners/border are pure base_col so EXTEND wrap on sides/back is spotless
    out_lin[0, :, :] = base_lin
    out_lin[-1, :, :] = base_lin
    out_lin[:, 0, :] = base_lin
    out_lin[:, -1, :] = base_lin

    # Use Blender's direct PNG save via image.save() (no view transform applied, exact pixel values!)
    def write_exact_png(filename, data_01, is_srgb, is_gray=False):
        path = os.path.join(TEX_OUT, filename)
        im = bpy.data.images.new(name=filename, width=w, height=h, alpha=False, float_buffer=False)
        buf = np.ones((h, w, 4), dtype=np.float32)
        if is_gray:
            buf[:, :, 0] = data_01[:, :, 0]
            buf[:, :, 1] = data_01[:, :, 0]
            buf[:, :, 2] = data_01[:, :, 0]
        else:
            buf[:, :, :3] = data_01[:, :, :3]
        # For byte images, img.pixels stores values directly in the image's encoded space (sRGB for sRGB PNG, linear for Non-Color PNG)
        im.pixels.foreach_set(buf.ravel())
        im.filepath_raw = path
        im.file_format = 'PNG'
        im.save()
        bpy.data.images.remove(im)
        # Re-encode as 24-bit RGB or 8-bit Grayscale without alpha if needed (Blender im.save() with alpha=False writes RGB 24-bit!)
        loaded = bpy.data.images.load(path, check_existing=False)
        loaded.colorspace_settings.name = 'sRGB' if is_srgb else 'Non-Color'
        return loaded

    out_srgb = linear_to_srgb(out_lin)
    col_img = write_exact_png(f"baked_{mat_name}_basecolor.png", out_srgb, is_srgb=True, is_gray=False)

    met_img = None
    if abs(met_base - met_ink) > 1e-4:
        met_arr = met_base * (1.0 - alpha) + met_ink * alpha
        met_arr[0, :, :] = met_base; met_arr[-1, :, :] = met_base
        met_arr[:, 0, :] = met_base; met_arr[:, -1, :] = met_base
        met_img = write_exact_png(f"baked_{mat_name}_metallic.png", met_arr, is_srgb=False, is_gray=True)

    rgh_img = None
    if abs(rgh_base - rgh_ink) > 1e-4:
        rgh_arr = rgh_base * (1.0 - alpha) + rgh_ink * alpha
        rgh_arr[0, :, :] = rgh_base; rgh_arr[-1, :, :] = rgh_base
        rgh_arr[:, 0, :] = rgh_base; rgh_arr[:, -1, :] = rgh_base
        rgh_img = write_exact_png(f"baked_{mat_name}_roughness.png", rgh_arr, is_srgb=False, is_gray=True)

    return col_img, met_img, rgh_img


def rebuild_usd_pbr_material(mat, col_img, met_val_or_img, rgh_val_or_img, base_col=None):
    mat.use_nodes = True
    nt = mat.node_tree
    nt.nodes.clear()
    out = nt.nodes.new("ShaderNodeOutputMaterial")
    bsdf = nt.nodes.new("ShaderNodeBsdfPrincipled")
    bsdf.inputs["IOR"].default_value = 1.5
    nt.links.new(bsdf.outputs["BSDF"], out.inputs["Surface"])

    if col_img is not None:
        t = nt.nodes.new("ShaderNodeTexImage")
        t.image = col_img
        t.extension = 'EXTEND'
        nt.links.new(t.outputs["Color"], bsdf.inputs["Base Color"])
    elif base_col is not None:
        bsdf.inputs["Base Color"].default_value = (*base_col, 1.0)

    if isinstance(met_val_or_img, bpy.types.Image):
        t = nt.nodes.new("ShaderNodeTexImage")
        t.image = met_val_or_img
        t.extension = 'EXTEND'
        nt.links.new(t.outputs["Color"], bsdf.inputs["Metallic"])
    else:
        bsdf.inputs["Metallic"].default_value = float(met_val_or_img)

    if isinstance(rgh_val_or_img, bpy.types.Image):
        t = nt.nodes.new("ShaderNodeTexImage")
        t.image = rgh_val_or_img
        t.extension = 'EXTEND'
        nt.links.new(t.outputs["Color"], bsdf.inputs["Roughness"])
    else:
        bsdf.inputs["Roughness"].default_value = float(rgh_val_or_img)


# 1. Bake & rebuild all textured PBR materials so UsdPreviewSurface gets 100% faithful albedo/metallic/roughness!
MATERIAL_SPECS = [
    ("Mat_Aluminum_Body",     "tex_body_markings.png", (0.58, 0.585, 0.595), 0.88, 0.05, 0.28, 0.55),
    ("Mat_Btn_Power",         "tex_btn_power.png",     (0.62, 0.625, 0.635), 0.86, 0.05, 0.27, 0.55),
    ("Mat_Btn_Voice",         "tex_btn_voice.png",     (0.62, 0.625, 0.635), 0.86, 0.05, 0.27, 0.55),
    ("Mat_Btn_Back",          "tex_btn_back.png",      (0.011, 0.0115, 0.0125), 0.0, 0.0, 0.36, 0.32),
    ("Mat_Btn_Home",          "tex_btn_home.png",      (0.011, 0.0115, 0.0125), 0.0, 0.0, 0.36, 0.32),
    ("Mat_Btn_Menu",          "tex_btn_menu.png",      (0.011, 0.0115, 0.0125), 0.0, 0.0, 0.36, 0.32),
    ("Mat_Btn_TV",            "tex_btn_tv.png",        (0.011, 0.0115, 0.0125), 0.0, 0.0, 0.36, 0.32),
    ("Mat_Btn_Volume_Rocker", "tex_btn_volume.png",    (0.011, 0.0115, 0.0125), 0.0, 0.0, 0.36, 0.32),
]

for mat_name, tex_name, base_rgb, met_b, met_i, rgh_b, rgh_i in MATERIAL_SPECS:
    mat = bpy.data.materials.get(mat_name)
    if mat is None:
        print(f"WARN: material {mat_name} not found")
        continue
    col_img, met_img, rgh_img = composite_material_textures(mat_name, tex_name, base_rgb, met_b, met_i, rgh_b, rgh_i)
    rebuild_usd_pbr_material(
        mat,
        col_img,
        met_img if met_img is not None else met_b,
        rgh_img if rgh_img is not None else rgh_b,
    )

# Clean Mat_Btn_DPad (remove procedural noise bump that USD ignores) and split Mat_Btn_OK so OK can glow independently!
if (mat_dpad := bpy.data.materials.get("Mat_Btn_DPad")):
    rebuild_usd_pbr_material(mat_dpad, None, 0.0, 0.36, base_col=(0.011, 0.0115, 0.0125))
    mat_ok = mat_dpad.copy()
    mat_ok.name = "Mat_Btn_OK"
    if (btn_ok := bpy.data.objects.get("Btn_OK")):
        btn_ok.data.materials.clear()
        btn_ok.data.materials.append(mat_ok)

# 2. Apply scale on Inner_Socket_Backing and USBC_Tongue so bounding boxes are clean & exact
bpy.ops.object.select_all(action='DESELECT')
for name in ("Inner_Socket_Backing", "USBC_Tongue"):
    obj = bpy.data.objects.get(name)
    if obj:
        obj.select_set(True)
        bpy.context.view_layer.objects.active = obj
        bpy.ops.object.transform_apply(location=False, rotation=False, scale=True)
        obj.select_set(False)

# 3. Triangulate all exported meshes cleanly (preserving custom split/weighted normals!)
# SceneKit/ModelIO drops concave n-gons with boolean holes (like Remote_Body_Shell's top face with 8 button sockets)!
bpy.ops.object.select_all(action='DESELECT')
export_objs = []
for o in bpy.data.objects:
    cols = {c.name for c in o.users_collection}
    if o.type == 'MESH' and ('Body' in cols or 'Buttons' in cols):
        export_objs.append(o)

for o in export_objs:
    bpy.context.view_layer.objects.active = o
    o.select_set(True)
    # Apply existing modifiers (e.g. WeightedNormal) first so custom normals are baked cleanly
    for existing in list(o.modifiers):
        bpy.ops.object.modifier_apply(modifier=existing.name)
    mod = o.modifiers.new(name="Triangulate_USD", type='TRIANGULATE')
    mod.quad_method = 'BEAUTY'
    mod.ngon_method = 'BEAUTY'
    mod.keep_custom_normals = True
    bpy.ops.object.modifier_apply(modifier=mod.name)
    o.select_set(False)

for o in export_objs:
    o.select_set(True)

bpy.ops.wm.usd_export(
    filepath=OUT_USDZ,
    selected_objects_only=True,
    export_materials=True,
    export_textures_mode='NEW',
    generate_preview_surface=True,
    export_uvmaps=True,
    export_normals=True,
    use_instancing=False,
    triangulate_meshes=True,
)
print(f"Exported studio USDZ: {OUT_USDZ}")
