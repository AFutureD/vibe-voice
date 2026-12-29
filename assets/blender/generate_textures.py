import json
import math
import os
import bpy
import numpy as np

MEAS_PATH = "/Users/huanan/Developer/xiaomi-remote-control-vide/assets/blender/measurements.json"
TEX_DIR = "/Users/huanan/Developer/xiaomi-remote-control-vide/assets/blender/textures"
os.makedirs(TEX_DIR, exist_ok=True)


def save_rgba_png(arr_topdown, path):
    """Save float32 RGBA (H, W, 4) top-down array to PNG via Blender."""
    h, w, _ = arr_topdown.shape
    arr_botup = np.ascontiguousarray(arr_topdown[::-1, :, :], dtype=np.float32)
    img = bpy.data.images.new(name=os.path.basename(path), width=w, height=h, alpha=True)
    img.colorspace_settings.name = 'sRGB'
    img.pixels.foreach_set(arr_botup.ravel())
    img.filepath_raw = path
    img.file_format = 'PNG'
    img.save()
    bpy.data.images.remove(img)


# --- Analytical 2D SDF primitives (operating on numpy arrays X, Y) ---

def sd_segment(px, py, ax, ay, bx, by):
    pax, pay = px - ax, py - ay
    bax, bay = bx - ax, by - ay
    denom = bax * bax + bay * bay + 1e-12
    h = np.clip((pax * bax + pay * bay) / denom, 0.0, 1.0)
    dx = pax - bax * h
    dy = pay - bay * h
    return np.hypot(dx, dy)


def sd_circle(px, py, cx, cy, r):
    return np.hypot(px - cx, py - cy) - r


def sd_rounded_box(px, py, cx, cy, hx, hy, r):
    dx = np.abs(px - cx) - (hx - r)
    dy = np.abs(py - cy) - (hy - r)
    outside = np.hypot(np.maximum(dx, 0.0), np.maximum(dy, 0.0))
    inside = np.minimum(np.maximum(dx, dy), 0.0)
    return outside + inside - r


def sd_arc(px, py, cx, cy, r, ang_start, ang_end):
    """Distance to circular arc from ang_start to ang_end (radians, CCW from +X, y-up)."""
    dx = px - cx
    dy = py - cy
    ang = np.arctan2(dy, dx)
    # Shift angles so mid-angle is 0
    mid = 0.5 * (ang_start + ang_end)
    half = 0.5 * (ang_end - ang_start)
    rel = (ang - mid + np.pi) % (2.0 * np.pi) - np.pi
    clamped = np.clip(rel, -half, half) + mid
    ax = cx + r * np.cos(clamped)
    ay = cy + r * np.sin(clamped)
    return np.hypot(px - ax, py - ay)


def cov_from_sdf(sdf, px_width):
    """Smooth anti-aliased alpha coverage [0..1] from signed distance (negative = inside)."""
    return np.clip(0.5 - sdf / max(px_width, 1e-6), 0.0, 1.0)


def make_grid(w, h, x_range=(-1.0, 1.0), y_range=(-1.0, 1.0)):
    """Return X, Y grids where Y goes +top to -bottom (standard math y-up)."""
    xs = np.linspace(x_range[0], x_range[1], w, endpoint=False) + 0.5 * (x_range[1] - x_range[0]) / w
    ys = np.linspace(y_range[1], y_range[0], h, endpoint=False) - 0.5 * (y_range[1] - y_range[0]) / h
    return np.meshgrid(xs, ys)


def render_icon_on_rgba(mask, fg_rgb, bg_rgba=(0.0, 0.0, 0.0, 0.0)):
    h, w = mask.shape
    out = np.zeros((h, w, 4), dtype=np.float32)
    a = np.clip(mask, 0.0, 1.0)
    if bg_rgba[3] > 0.0:
        out[:, :, 0] = bg_rgba[0] * (1.0 - a) + fg_rgb[0] * a
        out[:, :, 1] = bg_rgba[1] * (1.0 - a) + fg_rgb[1] * a
        out[:, :, 2] = bg_rgba[2] * (1.0 - a) + fg_rgb[2] * a
        out[:, :, 3] = 1.0
    else:
        out[:, :, 0] = fg_rgb[0]
        out[:, :, 1] = fg_rgb[1]
        out[:, :, 2] = fg_rgb[2]
        out[:, :, 3] = a
    return out


# --- Individual Icon Generators (normalized to button radius = 1.0) ---

def gen_power(size=512):
    # Power button cap radius ~ 15.5 px; icon radius ~ 6.6 px -> 0.425 * R_cap
    X, Y = make_grid(size, size)
    px_w = 2.0 / size
    r = 0.39
    sw = 0.052  # half stroke width (~0.104 full width -> ~1.6px on 31px cap)
    # Open at top: gap +/- 36 deg around +pi/2 (from 126 deg to 414 deg = 288 deg arc)
    a0 = math.radians(90 + 38)
    a1 = math.radians(90 + 360 - 38)
    d_arc = sd_arc(X, Y, 0.0, -0.02, r, a0, a1) - sw
    # Vertical bar from y = 0.02 to y = 0.44
    d_bar = sd_segment(X, Y, 0.0, 0.04, 0.0, 0.44) - sw
    d = np.minimum(d_arc, d_bar)
    return cov_from_sdf(d, px_w * 1.2)


def gen_voice(size=512):
    # Minimal Xiaomi Mic icon: rounded capsule + open U-cradle (NO bottom stem!)
    X, Y = make_grid(size, size)
    px_w = 2.0 / size
    sw = 0.046
    # Inner mic capsule outline: width ~0.34, height ~0.58, shifted slightly up
    d_cap_solid = sd_rounded_box(X, Y, 0.0, 0.09, 0.165, 0.285, 0.165)
    d_cap = np.abs(d_cap_solid) - sw
    # Outer U-cradle: bottom semicircle of radius 0.34 centered at (0, -0.06) + short vertical sides up to y=0.06
    r_u = 0.325
    yc_u = -0.055
    d_u_arc = sd_arc(X, Y, 0.0, yc_u, r_u, math.radians(180), math.radians(360)) - sw
    d_u_l = sd_segment(X, Y, -r_u, yc_u, -r_u, 0.07) - sw
    d_u_r = sd_segment(X, Y, r_u, yc_u, r_u, 0.07) - sw
    d = np.minimum(d_cap, np.minimum(d_u_arc, np.minimum(d_u_l, d_u_r)))
    return cov_from_sdf(d, px_w * 1.2)


def gen_back(size=512):
    # Back button cap radius ~ 23.15 px; `<` is w=7px, h=12px -> hx ~ 0.14, hy ~ 0.24
    X, Y = make_grid(size, size)
    px_w = 2.0 / size
    sw = 0.028
    x_tip = -0.14
    x_end = 0.11
    y_end = 0.24
    d1 = sd_segment(X, Y, x_end, y_end, x_tip, 0.0) - sw
    d2 = sd_segment(X, Y, x_tip, 0.0, x_end, -y_end) - sw
    return cov_from_sdf(np.minimum(d1, d2), px_w * 1.2)


def gen_home(size=512):
    # Home pentagon house outline: w=10px, h=12px on r=23.15px -> hx=0.205, hy=0.23
    X, Y = make_grid(size, size)
    px_w = 2.0 / size
    sw = 0.026
    hx = 0.195
    y_bot = -0.215
    y_eave = 0.045
    y_peak = 0.235
    segs = [
        (-hx, y_bot, hx, y_bot),
        (-hx, y_bot, -hx, y_eave),
        (hx, y_bot, hx, y_eave),
        (-hx, y_eave, 0.0, y_peak),
        (hx, y_eave, 0.0, y_peak),
    ]
    d = np.full_like(X, 1e6)
    for ax, ay, bx, by in segs:
        d = np.minimum(d, sd_segment(X, Y, ax, ay, bx, by) - sw)
    return cov_from_sdf(d, px_w * 1.2)


def gen_menu(size=512):
    # 3 equal horizontal bars: w=11px, h=10px on r=23.15px -> hx=0.215, dy=0.165
    X, Y = make_grid(size, size)
    px_w = 2.0 / size
    sw = 0.026
    hx = 0.215
    d = np.full_like(X, 1e6)
    for yy in (-0.165, 0.0, 0.165):
        d = np.minimum(d, sd_segment(X, Y, -hx, yy, hx, yy) - sw)
    return cov_from_sdf(d, px_w * 1.2)


def gen_tv(size=512):
    # Rounded square frame: w=15px, h=14px on r=23.15px -> hx=0.31, hy=0.265, r=0.075
    X, Y = make_grid(size, size)
    px_w = 2.0 / size
    sw = 0.025
    d_box = np.abs(sd_rounded_box(X, Y, 0.0, 0.0, 0.30, 0.245, 0.075)) - sw
    # 'T' on left half: x in [-0.175, -0.025], y in [-0.105, 0.105]
    sw_l = 0.022
    d_t1 = sd_segment(X, Y, -0.175, 0.095, -0.025, 0.095) - sw_l
    d_t2 = sd_segment(X, Y, -0.100, 0.095, -0.100, -0.100) - sw_l
    # 'V' on right half: x in [0.025, 0.175], y in [-0.100, 0.095]
    d_v1 = sd_segment(X, Y, 0.030, 0.095, 0.102, -0.100) - sw_l
    d_v2 = sd_segment(X, Y, 0.174, 0.095, 0.102, -0.100) - sw_l
    d = np.minimum(d_box, np.minimum(np.minimum(d_t1, d_t2), np.minimum(d_v1, d_v2)))
    return cov_from_sdf(d, px_w * 1.2)


def gen_volume(meas, w=512, h=1024):
    """Generate volume rocker top-face texture mapped exactly to capsule bbox."""
    vol = meas["buttons"]["volume"]
    vx0, vy0, vx1, vy1 = vol["x0"], vol["y0"], vol["x1"], vol["y1"]
    vw = vx1 - vx0 + 1.0
    vh = vy1 - vy0 + 1.0
    # Coordinates in pixels relative to capsule bbox
    X, Y = make_grid(w, h, x_range=(vx0, vx1 + 1.0), y_range=(vy1 + 1.0, vy0))
    # Note: make_grid maps y_range[1] at top (row 0) to y_range[0] at bottom!
    # Wait: let's make Y directly image pixel y (vy0 at top row 0, vy1+1 at bottom row h-1)
    xs = np.linspace(vx0, vx1 + 1.0, w, endpoint=False) + 0.5 * vw / w
    ys = np.linspace(vy0, vy1 + 1.0, h, endpoint=False) + 0.5 * vh / h
    PX, PY = np.meshgrid(xs, ys)
    px_w = vw / w

    cx = vol["cx_px"]
    y_plus = vol["plus_icon"]["cy"]
    y_minus = vol["minus_icon"]["cy"]

    # Measured: + is 11x11 px, - is 11x2 px (stroke ~1.4px -> half-width 0.72px)
    arm = 5.0
    sw = 0.72
    d_p1 = sd_segment(PX, PY, cx - arm, y_plus, cx + arm, y_plus) - sw
    d_p2 = sd_segment(PX, PY, cx, y_plus - arm, cx, y_plus + arm) - sw
    d_m = sd_segment(PX, PY, cx - arm, y_minus, cx + arm, y_minus) - sw
    d = np.minimum(np.minimum(d_p1, d_p2), d_m)
    return cov_from_sdf(d, px_w * 1.4)


# --- Body Front Markings (NFC N-Mark + xiaomi lowercase wordmark) ---

def sd_box(px, py, cx, cy, hx, hy):
    dx = np.abs(px - cx) - hx
    dy = np.abs(py - cy) - hy
    return np.hypot(np.maximum(dx, 0.0), np.maximum(dy, 0.0)) + np.minimum(np.maximum(dx, dy), 0.0)


def sd_oriented_box(px, py, ax, ay, bx, by, half_thick):
    """Flat-capped rectangle segment from (ax,ay) to (bx,by) with given half thickness."""
    mx, my = 0.5 * (ax + bx), 0.5 * (ay + by)
    dx, dy = bx - ax, by - ay
    length = math.hypot(dx, dy)
    ux, uy = dx / length, dy / length
    vx, vy = -uy, ux
    rx, ry = px - mx, py - my
    lx = np.abs(rx * ux + ry * uy) - 0.5 * length
    ly = np.abs(rx * vx + ry * vy) - half_thick
    return np.hypot(np.maximum(lx, 0.0), np.maximum(ly, 0.0)) + np.minimum(np.maximum(lx, ly), 0.0)


def sd_nfc_mark(PX, PY, cx, cy, w_px, h_px):
    """Official NFC Forum stylized N-Mark inside w_px x h_px centered at (cx, cy).
    Crisp rounded square silhouette split cleanly by a diagonal gap into:
    - Left half: clean hollow outline arch (left stem + top curve + diagonal)
    - Right half: clean solid filled right-hand N-shape
    """
    ux = (PX - cx) / (0.5 * w_px)
    uy = -(PY - cy) / (0.5 * h_px)

    # Outer rounded square boundary
    d_outer = sd_rounded_box(ux, uy, 0.0, 0.0, 0.88, 0.92, 0.24)
    # Inner rounded square cutout for hollow outline ring
    d_ring = np.maximum(d_outer, -sd_rounded_box(ux, uy, 0.0, 0.0, 0.60, 0.64, 0.12))

    # Central diagonal bar from top-left (-0.34, 0.78) to bottom-right (0.34, -0.78)
    # Actually NFC N-mark has a single bold diagonal dividing line + clean negative-space slits!
    # Left N-path: left vertical bar + top-left corner + diagonal stroke
    sw = 0.165
    d_left_stem = sd_box(ux, uy, -0.71, -0.02, sw, 0.80)
    d_left_diag = sd_oriented_box(ux, uy, -0.44, 0.72, 0.16, -0.76, sw * 0.90)
    d_left_top = sd_oriented_box(ux, uy, -0.70, 0.74, -0.34, 0.74, sw * 0.90)
    d_left = np.minimum(d_left_stem, np.minimum(d_left_diag, d_left_top))

    # Right solid half: right vertical + bottom curve + solid inner triangle up to diagonal gap
    gap_line = (ux - (-0.38 * uy + 0.16))  # >0 on right side
    d_right_half = np.maximum(d_outer, -gap_line)
    # Carve clean narrow slit inside right half near top-right so it reads clearly as stylized N
    d_right_slit = sd_oriented_box(ux, uy, 0.18, 0.08, 0.42, 0.68, 0.092)
    d_right = np.maximum(d_right_half, -d_right_slit)

    # Combine left N-stroke & right bold N-half, clipped to outer rounded box
    d = np.maximum(np.minimum(d_left, d_right), d_outer)
    return d * (0.5 * w_px)


def sd_xiaomi_wordmark(PX, PY, cx, cy, w_px, h_px):
    """Exact modern geometric lowercase 'xiaomi' wordmark matching reference pixel proportions.
    Flat-capped stems & clean rounded corners (x, dotless i, a, o, m, dotless i).
    """
    scale = 0.5 * h_px
    ux = (PX - cx) / scale
    uy = -(PY - cy) / scale
    sw = 0.205  # half stroke width
    h_top = 0.94
    d = np.full_like(ux, 1e6)

    # 1. 'x': flat-capped diagonals clipped vertically to [-h_top, +h_top]
    d_x1 = sd_oriented_box(ux, uy, -5.20, h_top, -3.72, -h_top, sw)
    d_x2 = sd_oriented_box(ux, uy, -5.20, -h_top, -3.72, h_top, sw)
    d_x = np.maximum(np.minimum(d_x1, d_x2), np.abs(uy) - h_top)
    d = np.minimum(d, d_x)

    # 2. dotless 'i': crisp vertical rectangle
    d_i1 = sd_box(ux, uy, -2.96, 0.0, sw, h_top)
    d = np.minimum(d, d_i1)

    # 3. geometric 'a': [-2.14, -0.66]
    # Outer top-right arch + right stem + lower closed rounded bowl
    ax0, ax1 = -2.06, -0.74
    # Top horizontal bar + top-right curved corner + right vertical stem
    d_a_outer = sd_rounded_box(ux, uy, 0.5 * (ax0 + ax1) - 0.15, 0.0, 0.5 * (ax1 - ax0) + 0.15, h_top, 0.52)
    d_a_inner = sd_rounded_box(ux, uy, 0.5 * (ax0 + ax1) - 0.15, 0.0, 0.5 * (ax1 - ax0) + 0.15 - 2*sw, h_top - 2*sw, 0.22)
    # Keep top + right portion of shell (exclude left stem above y=0.05 and bottom edge which bowl covers)
    d_a_top_right = np.maximum(d_a_outer, -d_a_inner)
    d_a_top_right = np.maximum(d_a_top_right, -(ux - (ax0 - 0.02)))  # clip left at ax0
    # Cut out left side above bowl (x < ax1 - 2*sw and y < h_top - 2*sw)
    d_a_cut = sd_box(ux, uy, ax0 + 0.25, -0.05, 0.45, h_top - 2*sw + 0.02)
    d_a_shell = np.maximum(d_a_top_right, -d_a_cut)
    # Clean lower bowl from x=[ax0, ax1], y=[-h_top, 0.18]
    bowl_cy = 0.5 * (-h_top + 0.20)
    bowl_hy = 0.5 * (0.20 + h_top)
    d_a_bowl_out = sd_rounded_box(ux, uy, 0.5 * (ax0 + ax1) - 0.03, bowl_cy, 0.5 * (ax1 - ax0) + 0.03, bowl_hy, 0.42)
    d_a_bowl_in = sd_rounded_box(ux, uy, 0.5 * (ax0 + ax1) - 0.03, bowl_cy, 0.5 * (ax1 - ax0) + 0.03 - 1.85*sw, bowl_hy - 1.85*sw, 0.18)
    d_a_bowl = np.maximum(d_a_bowl_out, -d_a_bowl_in)
    # Clean right stem bottom square corner
    d_a_stem = sd_box(ux, uy, ax1 - sw, -0.25, sw, h_top - 0.25)
    d = np.minimum(d, np.minimum(np.minimum(d_a_shell, d_a_bowl), d_a_stem))

    # 4. squircle 'o': [0.06, 1.56]
    d_o_out = sd_rounded_box(ux, uy, 0.81, 0.0, 0.76, h_top, 0.54)
    d_o_in = sd_rounded_box(ux, uy, 0.81, 0.0, 0.76 - 2*sw, h_top - 2*sw, 0.24)
    d = np.minimum(d, np.maximum(d_o_out, -d_o_in))

    # 5. rounded-arch 'm': [2.26, 4.44] (left stem, top bar, rounded top-right corner, right stem, middle stem)
    mx0, mx1 = 2.26, 4.44
    mxm = 0.5 * (mx0 + mx1)
    d_m_out = sd_rounded_box(ux, uy, mxm, -0.25, 0.5 * (mx1 - mx0), h_top + 0.25, 0.54)
    d_m_in = sd_rounded_box(ux, uy, mxm, -0.25, 0.5 * (mx1 - mx0) - 2*sw, h_top + 0.25 - 2*sw, 0.24)
    d_m_arch = np.maximum(np.maximum(d_m_out, -d_m_in), -(uy + h_top))
    # Square top-left corner of 'm' (Xiaomi 'm' has crisp left vertical + smooth top-right arch!)
    d_m_l = sd_box(ux, uy, mx0 + sw, 0.0, sw, h_top)
    d_m_top = sd_box(ux, uy, mx0 + 0.65, h_top - sw, 0.65, sw)
    d_m_mid = sd_box(ux, uy, mxm, -0.05, sw, h_top - 0.05)
    d_m_r_bot = sd_box(ux, uy, mx1 - sw, -0.45, sw, h_top - 0.45)
    d = np.minimum(d, np.minimum(np.minimum(d_m_arch, d_m_l), np.minimum(np.minimum(d_m_top, d_m_mid), d_m_r_bot)))

    # 6. dotless 'i': crisp vertical rectangle
    d_i2 = sd_box(ux, uy, 5.14, 0.0, sw, h_top)
    d = np.minimum(d, d_i2)

    return d * scale


def gen_body_front_markings(meas, w=1024, h=4040):
    """High-res texture mapped to the full body bounding box [bx0..bx1+1, by0..by1+1].
    H/W = 572/145 = 3.9448 -> 1024 x 4040 has exact square texels!
    """
    body = meas["body"]
    bx0, by0, bx1, by1 = body["x0"], body["y0"], body["x1"], body["y1"]
    bw = float(body["width_px"])
    bh = float(body["height_px"])

    xs = np.linspace(bx0, bx0 + bw, w, endpoint=False) + 0.5 * bw / w
    ys = np.linspace(by0, by0 + bh, h, endpoint=False) + 0.5 * bh / h
    PX, PY = np.meshgrid(xs, ys)
    px_w = bw / w  # ~0.14 ref px per texel!

    nfc = meas["markings"]["nfc"]
    xm = meas["markings"]["xiaomi"]

    # Render NFC and xiaomi SDFs
    d_nfc = sd_nfc_mark(PX, PY, nfc["cx"], nfc["cy"], float(nfc["w"]), float(nfc["h"]))
    d_xm = sd_xiaomi_wordmark(PX, PY, xm["cx"], xm["cy"], float(xm["w"]), float(xm["h"]))

    mask_nfc = cov_from_sdf(d_nfc, px_w * 1.4)
    mask_xm = cov_from_sdf(d_xm, px_w * 1.4)
    mask = np.maximum(mask_nfc, mask_xm)

    # Dark charcoal ink (alpha mask for mixing into anodized aluminum shader!)
    # Store dark charcoal RGB with alpha = mask
    return render_icon_on_rgba(mask, fg_rgb=(0.06, 0.06, 0.065))


def main():
    with open(MEAS_PATH, "r") as f:
        meas = json.load(f)

    # Dark charcoal ink for silver Power/Voice buttons
    dark_ink = (0.07, 0.07, 0.075)
    # Crisp light silver-gray ink for matte-black buttons (matches ref lum ~0.68-0.72)
    light_ink = (0.76, 0.77, 0.78)

    textures = {
        "tex_btn_power.png": render_icon_on_rgba(gen_power(512), dark_ink),
        "tex_btn_voice.png": render_icon_on_rgba(gen_voice(512), dark_ink),
        "tex_btn_back.png": render_icon_on_rgba(gen_back(512), light_ink),
        "tex_btn_home.png": render_icon_on_rgba(gen_home(512), light_ink),
        "tex_btn_menu.png": render_icon_on_rgba(gen_menu(512), light_ink),
        "tex_btn_tv.png": render_icon_on_rgba(gen_tv(512), light_ink),
        "tex_btn_volume.png": render_icon_on_rgba(gen_volume(meas, 512, 1024), light_ink),
        "tex_body_markings.png": gen_body_front_markings(meas, 1024, 4040),
    }

    for fname, arr in textures.items():
        path = os.path.join(TEX_DIR, fname)
        save_rgba_png(arr, path)
        print(f"Saved {fname} ({arr.shape[1]}x{arr.shape[0]}), alpha_max={arr[:,:,3].max():.3f}, nonzero={(arr[:,:,3]>0.1).sum()}")

    # Also build a quick visual preview contact sheet of all icons so we can inspect them!
    sheet = np.full((512, 1024, 4), (0.18, 0.18, 0.19, 1.0), dtype=np.float32)
    # Put 256x256 downsampled previews on a 2x4 grid
    preview_items = [
        ("power", textures["tex_btn_power.png"], (0.78, 0.78, 0.79)),
        ("voice", textures["tex_btn_voice.png"], (0.78, 0.78, 0.79)),
        ("back", textures["tex_btn_back.png"], (0.10, 0.10, 0.11)),
        ("home", textures["tex_btn_home.png"], (0.10, 0.10, 0.11)),
        ("menu", textures["tex_btn_menu.png"], (0.10, 0.10, 0.11)),
        ("tv", textures["tex_btn_tv.png"], (0.10, 0.10, 0.11)),
    ]
    for idx, (_, img, bg) in enumerate(preview_items):
        r_i, c_i = divmod(idx, 3)
        sub = img[::2, ::2]  # 256x256
        a = sub[:, :, 3:4]
        bg_arr = np.array(bg, dtype=np.float32).reshape(1, 1, 3)
        comp = bg_arr * (1.0 - a) + sub[:, :, :3] * a
        sheet[r_i*256:(r_i+1)*256, c_i*256:(c_i+1)*256, :3] = comp
    # Put volume in right column (256x512)
    vol_sub = textures["tex_btn_volume.png"][::2, ::2]
    a = vol_sub[:, :, 3:4]
    sheet[:, 768:1024, :3] = np.array([0.10, 0.10, 0.11]).reshape(1, 1, 3) * (1.0 - a) + vol_sub[:, :, :3] * a
    save_rgba_png(sheet, os.path.join(TEX_DIR, "_preview_icons.png"))

    # Also save cropped zoom of NFC + xiaomi on silver background
    bm = textures["tex_body_markings.png"]
    # NFC is around y_norm=0.7465 -> row ~3016; xiaomi is around y_norm=0.9178 -> row ~3708
    crop_nfc = bm[2910:3120, 380:644]
    crop_xm = bm[3630:3790, 260:764]
    # Compose on silver
    for cname, cr in [("_preview_nfc.png", crop_nfc), ("_preview_xiaomi.png", crop_xm)]:
        a = cr[:, :, 3:4]
        out = np.ones((cr.shape[0], cr.shape[1], 4), dtype=np.float32)
        out[:, :, :3] = np.array([0.74, 0.74, 0.75]).reshape(1, 1, 3) * (1.0 - a) + cr[:, :, :3] * a
        save_rgba_png(out, os.path.join(TEX_DIR, cname))
    print("Saved icon & marking previews!")


if __name__ == "__main__":
    main()
