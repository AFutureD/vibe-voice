import json
import math
import os
import bpy
import numpy as np

BASE_DIR = "/Users/huanan/Developer/xiaomi-remote-control-vide/assets/blender"
FRONT_REF = "/Users/huanan/Downloads/D5AEE02AB01C470A83B30E0A5F48F73A.png"
FRONT_RND = os.path.join(BASE_DIR, "renders/front_ortho.png")
UI_RND = os.path.join(BASE_DIR, "renders/rc003_ui_transparent.png")
UI_ANCHORS = os.path.join(BASE_DIR, "ui_anchors.json")
MEAS_PATH = os.path.join(BASE_DIR, "measurements.json")
COMP_OUT = os.path.join(BASE_DIR, "renders/front_comparison.png")
UI_OVERLAY_OUT = os.path.join(BASE_DIR, "renders/ui_anchors_check.png")
REPORT_OUT = os.path.join(BASE_DIR, "alignment_report.json")


def load_rgba(path):
    img = bpy.data.images.load(path, check_existing=False)
    w, h = img.size[0], img.size[1]
    arr = np.empty(w * h * 4, dtype=np.float32)
    img.pixels.foreach_get(arr)
    arr = arr.reshape((h, w, 4))[::-1].copy()
    bpy.data.images.remove(img)
    return arr


def save_rgba(arr, path):
    h, w, _ = arr.shape
    botup = np.ascontiguousarray(arr[::-1], dtype=np.float32)
    img = bpy.data.images.new(name=os.path.basename(path), width=w, height=h, alpha=True)
    img.colorspace_settings.name = 'sRGB'
    img.pixels.foreach_set(botup.ravel())
    img.filepath_raw = path
    img.file_format = 'PNG'
    img.save()
    bpy.data.images.remove(img)


def composite_white(rgba):
    a = rgba[:, :, 3:4]
    rgb = rgba[:, :, :3] * a + (1.0 - a)
    return np.clip(rgb, 0.0, 1.0)


def connected_components_bbox(mask):
    h, w = mask.shape
    visited = np.zeros_like(mask, dtype=bool)
    comps = []
    ys, xs = np.nonzero(mask)
    for y0, x0 in zip(ys.tolist(), xs.tolist()):
        if visited[y0, x0]:
            continue
        stack = [(y0, x0)]
        visited[y0, x0] = True
        mnx = mxx = x0
        mny = mxy = y0
        cnt = 0
        while stack:
            cy, cx = stack.pop()
            cnt += 1
            if cx < mnx: mnx = cx
            if cx > mxx: mxx = cx
            if cy < mny: mny = cy
            if cy > mxy: mxy = cy
            for ny, nx in ((cy-1, cx), (cy+1, cx), (cy, cx-1), (cy, cx+1)):
                if 0 <= ny < h and 0 <= nx < w and mask[ny, nx] and not visited[ny, nx]:
                    visited[ny, nx] = True
                    stack.append((ny, nx))
        comps.append({
            "area": cnt,
            "x0": mnx, "y0": mny, "x1": mxx, "y1": mxy,
            "w": mxx - mnx + 1, "h": mxy - mny + 1,
            "cx": 0.5 * (mnx + mxx), "cy": 0.5 * (mny + mxy),
        })
    comps.sort(key=lambda c: c["area"], reverse=True)
    return comps


def sobel_edges(lum):
    gx = (
        -lum[:-2, :-2] + lum[:-2, 2:]
        - 2.0 * lum[1:-1, :-2] + 2.0 * lum[1:-1, 2:]
        - lum[2:, :-2] + lum[2:, 2:]
    )
    gy = (
        -lum[:-2, :-2] - 2.0 * lum[:-2, 1:-1] - lum[:-2, 2:]
        + lum[2:, :-2] + 2.0 * lum[2:, 1:-1] + lum[2:, 2:]
    )
    mag = np.zeros_like(lum)
    mag[1:-1, 1:-1] = np.hypot(gx, gy)
    return np.clip(mag * 1.4, 0.0, 1.0)


def measure_buttons_on_lum(lum, bx0, by0, bx1, by1):
    bw = bx1 - bx0 + 1
    inner = np.zeros_like(lum, dtype=bool)
    inner[by0+6:by1-6, bx0+8:bx1-8] = True
    dark = inner & (lum < 0.35)
    comps = [c for c in connected_components_bbox(dark) if c["area"] >= 400]
    found = {}
    left_col = []
    right_col = []
    for c in comps:
        nx = (c["cx"] - bx0) / bw
        if c["w"] > 0.55 * bw:
            found["dpad"] = {"cx": c["cx"], "cy": c["cy"], "r": 0.25 * (c["w"] + c["h"])}
        elif c["h"] > 1.5 * c["w"] and nx > 0.5:
            vr = 0.5 * c["w"]
            found["volume"] = {
                "cx": c["cx"], "cy": c["cy"], "r": vr,
                "y0": c["y0"], "y1": c["y1"],
                "y_top_center": c["y0"] + vr, "y_bot_center": c["y1"] - vr,
            }
        elif nx < 0.5:
            left_col.append(c)
        else:
            right_col.append(c)
    left_col.sort(key=lambda c: c["cy"])
    if len(left_col) >= 3:
        for name, c in zip(["back", "home", "menu"], left_col[:3]):
            found[name] = {"cx": c["cx"], "cy": c["cy"], "r": 0.25 * (c["w"] + c["h"])}
    if right_col:
        c = right_col[0]
        found["tv"] = {"cx": c["cx"], "cy": c["cy"], "r": 0.25 * (c["w"] + c["h"])}

    # Power & Voice dark gap rings
    angles = np.linspace(0, 2 * np.pi, 180, endpoint=False)
    for bname, x_a, x_b, y_a, y_b in [
        ("power", 344, 381, 134, 172),
        ("voice", 418, 456, 134, 172),
    ]:
        sub = lum[y_a:y_b, x_a:x_b]
        med = float(np.median(sub))
        mask = sub < (med - 0.16)
        ys_b, xs_b = np.nonzero(mask)
        if len(xs_b) > 0:
            gcx = 0.5 * (xs_b.min() + xs_b.max()) + x_a
            gcy = 0.5 * (ys_b.min() + ys_b.max()) + y_a
            best_s, best_p = 999.0, (gcx, gcy, 15.8)
            for dx in np.linspace(-1.0, 1.0, 9):
                for dy in np.linspace(-1.0, 1.0, 9):
                    for r in np.linspace(14.5, 17.0, 11):
                        xr = np.round(gcx + dx + r * np.cos(angles)).astype(int)
                        yr = np.round(gcy + dy + r * np.sin(angles)).astype(int)
                        v = float(lum[yr, xr].mean())
                        if v < best_s:
                            best_s, best_p = v, (gcx + dx, gcy + dy, r)
            found[bname] = {"cx": best_p[0], "cy": best_p[1], "r": best_p[2]}

    return found


def main():
    ref_rgba = load_rgba(FRONT_REF)
    rnd_rgba = load_rgba(FRONT_RND)
    ref_rgb = composite_white(ref_rgba)
    rnd_rgb = composite_white(rnd_rgba)

    ref_lum = 0.2126 * ref_rgb[:, :, 0] + 0.7152 * ref_rgb[:, :, 1] + 0.0722 * ref_rgb[:, :, 2]
    rnd_lum = 0.2126 * rnd_rgb[:, :, 0] + 0.7152 * rnd_rgb[:, :, 1] + 0.0722 * rnd_rgb[:, :, 2]

    # Body silhouette masks
    ref_body = ref_rgba[:, :, 3] > 0.5
    rnd_body = rnd_lum < 0.985

    inter = int((ref_body & rnd_body).sum())
    union = int((ref_body | rnd_body).sum())
    iou = inter / max(union, 1)

    rys, rxs = np.nonzero(ref_body)
    nys, nxs = np.nonzero(rnd_body)
    ref_bbox = (int(rxs.min()), int(rys.min()), int(rxs.max()), int(rys.max()))
    rnd_bbox = (int(nxs.min()), int(nys.min()), int(nxs.max()), int(nys.max()))

    # Measure button centers & radii on BOTH ref and render using identical algorithm!
    with open(MEAS_PATH, "r") as f:
        meas = json.load(f)
    ref_btns = measure_buttons_on_lum(ref_lum, *ref_bbox)
    rnd_btns = measure_buttons_on_lum(rnd_lum, *rnd_bbox)

    btn_errors = {}
    max_center_err = 0.0
    max_r_err = 0.0
    print("=== PIXEL ALIGNMENT REPORT (800x800 Front Ortho) ===")
    print(f"Body Ref bbox: {ref_bbox} (w={ref_bbox[2]-ref_bbox[0]+1}, h={ref_bbox[3]-ref_bbox[1]+1})")
    print(f"Body Rnd bbox: {rnd_bbox} (w={rnd_bbox[2]-rnd_bbox[0]+1}, h={rnd_bbox[3]-rnd_bbox[1]+1})")
    print(f"Body Silhouette IoU: {iou:.6f} ({iou*100:.3f}%)")
    print(f"{'Button':10s} | {'Ref (cx, cy, r)':24s} | {'Rnd (cx, cy, r)':24s} | {'dCenter':8s} | {'dR':6s}")
    print("-" * 82)
    for k in ["power", "voice", "dpad", "back", "home", "menu", "volume", "tv"]:
        if k in ref_btns and k in rnd_btns:
            a, b = ref_btns[k], rnd_btns[k]
            dc = math.hypot(a["cx"] - b["cx"], a["cy"] - b["cy"])
            dr = abs(a["r"] - b["r"])
            max_center_err = max(max_center_err, dc)
            max_r_err = max(max_r_err, dr)
            btn_errors[k] = {
                "ref": {kk: round(float(vv), 2) for kk, vv in a.items()},
                "rnd": {kk: round(float(vv), 2) for kk, vv in b.items()},
                "center_err_px": round(dc, 3),
                "radius_err_px": round(dr, 3),
            }
            print(f"{k:10s} | ({a['cx']:6.2f},{a['cy']:6.2f}, r={a['r']:5.2f}) | ({b['cx']:6.2f},{b['cy']:6.2f}, r={b['r']:5.2f}) | {dc:6.2f}px | {dr:5.2f}px")

    # Sample aluminum luminance profile across body at y=468 for shading match!
    y_prof = 468
    bx0, _, bx1, _ = ref_bbox
    bw = bx1 - bx0 + 1
    ref_p = ref_lum[y_prof, bx0:bx1+1]
    rnd_p = rnd_lum[y_prof, bx0:bx1+1]
    print("\nAluminum horizontal brightness profile (y=468):")
    print("  Ref:", " ".join(f"{p}%:{ref_p[int(p/100*(bw-1))]:.2f}" for p in range(0, 101, 10)))
    print("  Rnd:", " ".join(f"{p}%:{rnd_p[int(p/100*(bw-1))]:.2f}" for p in range(0, 101, 10)))

    # Build 4-panel comparison image cropped tightly around remote: x=[260..540], y=[60..740]
    cx0, cx1, cy0, cy1 = 260, 540, 60, 740
    p_ref = ref_rgb[cy0:cy1, cx0:cx1]
    p_rnd = rnd_rgb[cy0:cy1, cx0:cx1]
    p_ovl = 0.5 * p_ref + 0.5 * p_rnd

    # Edge diff: Cyan = Ref edge, Magenta = Render edge, White = Exact match!
    e_ref = sobel_edges(ref_lum)[cy0:cy1, cx0:cx1]
    e_rnd = sobel_edges(rnd_lum)[cy0:cy1, cx0:cx1]
    p_diff = np.zeros_like(p_ref)
    # Dark neutral background with Cyan (0,1,1) for Ref edges, Red/Magenta (1,0.2,0.8) for Render edges
    # Overlap becomes bright white!
    p_diff[:, :, 0] = np.clip(e_rnd * 1.15, 0.0, 1.0)
    p_diff[:, :, 1] = np.clip(e_ref * 1.15, 0.0, 1.0)
    p_diff[:, :, 2] = np.clip(0.85 * e_ref + 0.85 * e_rnd, 0.0, 1.0)

    # Concatenate with 2px light-gray dividers
    ph, pw, _ = p_ref.shape
    div = np.full((ph, 2, 3), 0.78, dtype=np.float32)
    strip = np.concatenate([p_ref, div, p_rnd, div, p_ovl, div, p_diff], axis=1)
    strip_rgba = np.concatenate([strip, np.ones((ph, strip.shape[1], 1), dtype=np.float32)], axis=2)
    save_rgba(strip_rgba, COMP_OUT)
    print(f"\nSaved 4-panel front comparison to {COMP_OUT} ({strip.shape[1]}x{strip.shape[0]})")

    # Verify rc003_ui_transparent.png & ui_anchors.json
    ui_check = {}
    if os.path.exists(UI_RND) and os.path.exists(UI_ANCHORS):
        ui_rgba = load_rgba(UI_RND)
        uh, uw, _ = ui_rgba.shape
        u_mask = ui_rgba[:, :, 3] > 0.5
        uys, uxs = np.nonzero(u_mask)
        ux0, uy0, ux1, uy1 = int(uxs.min()), int(uys.min()), int(uxs.max()), int(uys.max())
        with open(UI_ANCHORS, "r") as f:
            anch = json.load(f)
        pad = anch["padding_px"]
        ui_check = {
            "image_size": [uw, uh],
            "expected_pad_px": pad,
            "actual_margins_px": {
                "left": ux0, "top": uy0,
                "right": uw - 1 - ux1, "bottom": uh - 1 - uy1,
            },
            "button_count": len(anch["buttons"]),
        }
        print(f"UI Transparent check: size={uw}x{uh}, margins={ui_check['actual_margins_px']} (expected {pad}px all sides)")

        # Draw crisp orange anchor crosshair overlays on a copy so we can visually verify every single one of the 13 UI anchors!
        vis = composite_white(ui_rgba)
        # Put dark checkerboard-ish light gray bg so transparent edge is visible
        bg = np.full_like(vis, 0.92)
        a = ui_rgba[:, :, 3:4]
        vis = ui_rgba[:, :, :3] * a + bg * (1.0 - a)
        for bname, b in anch["buttons"].items():
            px = b["cx"] * uw
            py = b["cy"] * uh
            rx = b["rx"] * uw
            ry = b["ry"] * uh
            # Draw ellipse outline in bright orange (1.0, 0.42, 0.0)
            yy, xx = np.ogrid[:uh, :uw]
            val = ((xx - px) / max(rx, 1.0)) ** 2 + ((yy - py) / max(ry, 1.0)) ** 2
            ring = (val >= 0.88) & (val <= 1.12)
            cross = ((np.abs(xx - px) <= 2) & (np.abs(yy - py) <= 10)) | ((np.abs(yy - py) <= 2) & (np.abs(xx - px) <= 10))
            col = np.array([1.0, 0.35, 0.0], dtype=np.float32) if bname != "voice" else np.array([0.45, 0.30, 1.0], dtype=np.float32)
            vis[ring | cross] = col
        vis_rgba = np.concatenate([vis, np.ones((uh, uw, 1), dtype=np.float32)], axis=2)
        save_rgba(vis_rgba, UI_OVERLAY_OUT)
        print(f"Saved UI anchor visual verification overlay to {UI_OVERLAY_OUT}")

    report = {
        "body_ref_bbox": ref_bbox,
        "body_rnd_bbox": rnd_bbox,
        "body_iou": round(iou, 6),
        "max_button_center_err_px": round(max_center_err, 3),
        "max_button_radius_err_px": round(max_r_err, 3),
        "buttons": btn_errors,
        "ui_transparent_check": ui_check,
    }
    with open(REPORT_OUT, "w") as f:
        json.dump(report, f, indent=2)
    print(f"Saved alignment report to {REPORT_OUT}")


if __name__ == "__main__":
    main()
