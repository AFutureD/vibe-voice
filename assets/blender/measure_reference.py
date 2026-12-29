import json
import math
import os
import bpy
import numpy as np

FRONT_PATH = "/Users/huanan/Downloads/D5AEE02AB01C470A83B30E0A5F48F73A.png"
PERSP_PATH = "/Users/huanan/Downloads/202604011821_2f639b5b169fc0afc6fd1dc8af458359.jpg"
OUT_JSON = "/Users/huanan/Developer/xiaomi-remote-control-vide/assets/blender/measurements.json"


def load_image_rgba(path):
    img = bpy.data.images.load(path, check_existing=False)
    w, h = img.size[0], img.size[1]
    arr = np.empty(w * h * 4, dtype=np.float32)
    img.pixels.foreach_get(arr)
    arr = arr.reshape((h, w, 4))
    arr = arr[::-1, :, :].copy()
    bpy.data.images.remove(img)
    return arr


def connected_components_bbox(mask):
    h, w = mask.shape
    visited = np.zeros_like(mask, dtype=bool)
    comps = []
    ys, xs = np.nonzero(mask)
    for y_start, x_start in zip(ys.tolist(), xs.tolist()):
        if visited[y_start, x_start]:
            continue
        stack = [(y_start, x_start)]
        visited[y_start, x_start] = True
        min_x = max_x = x_start
        min_y = max_y = y_start
        sum_x = 0.0
        sum_y = 0.0
        cnt = 0
        while stack:
            cy, cx = stack.pop()
            cnt += 1
            sum_x += cx
            sum_y += cy
            if cx < min_x: min_x = cx
            if cx > max_x: max_x = cx
            if cy < min_y: min_y = cy
            if cy > max_y: max_y = cy
            for ny, nx in ((cy-1, cx), (cy+1, cx), (cy, cx-1), (cy, cx+1)):
                if 0 <= ny < h and 0 <= nx < w and mask[ny, nx] and not visited[ny, nx]:
                    visited[ny, nx] = True
                    stack.append((ny, nx))
        comps.append({
            "area": cnt,
            "x0": min_x, "y0": min_y, "x1": max_x, "y1": max_y,
            "w": max_x - min_x + 1, "h": max_y - min_y + 1,
            "cx": sum_x / cnt, "cy": sum_y / cnt,
        })
    comps.sort(key=lambda c: c["area"], reverse=True)
    return comps


def main():
    front = load_image_rgba(FRONT_PATH)
    H, W, _ = front.shape
    rgb = front[:, :, :3]
    alpha = front[:, :, 3]
    lum = 0.2126 * rgb[:, :, 0] + 0.7152 * rgb[:, :, 1] + 0.0722 * rgb[:, :, 2]

    body_mask = alpha > 0.5
    ys, xs = np.nonzero(body_mask)
    bx0, bx1 = int(xs.min()), int(xs.max())
    by0, by1 = int(ys.min()), int(ys.max())
    bw = bx1 - bx0 + 1
    bh = by1 - by0 + 1
    bcx = 0.5 * (bx0 + bx1)
    bcy = 0.5 * (by0 + by1)

    angles = np.linspace(0, 2 * np.pi, 360, endpoint=False)

    # 1. Measure Power and Voice accurately using tight local windows avoiding the right curved edge
    top_btns = {}
    for bname, x_a, x_b, y_a, y_b in [
        ("power", 344, 381, 134, 172),
        ("voice", 418, 456, 134, 172),
    ]:
        sub = lum[y_a:y_b, x_a:x_b]
        # Ring gap is darker than local median (~0.70-0.78) by > 0.22
        med = float(np.median(sub))
        mask = sub < (med - 0.22)
        ys_b, xs_b = np.nonzero(mask)
        gx0, gx1 = int(xs_b.min()) + x_a, int(xs_b.max()) + x_a
        gy0, gy1 = int(ys_b.min()) + y_a, int(ys_b.max()) + y_a
        gcx = 0.5 * (gx0 + gx1)
        gcy = 0.5 * (gy0 + gy1)
        # Refine center by maximizing darkness of ring
        best_score = 999.0
        best_params = (gcx, gcy, 16.0)
        for dx in np.linspace(-1.0, 1.0, 9):
            for dy in np.linspace(-1.0, 1.0, 9):
                for r in np.linspace(15.0, 17.0, 9):
                    xs_r = np.round(gcx + dx + r * np.cos(angles)).astype(int)
                    ys_r = np.round(gcy + dy + r * np.sin(angles)).astype(int)
                    val = float(lum[ys_r, xs_r].mean())
                    if val < best_score:
                        best_score = val
                        best_params = (gcx + dx, gcy + dy, r)
        rcx, rcy, rr = best_params
        # Measure icon bbox inside r < rr - 3
        iy0, iy1 = int(rcy - rr + 3), int(rcy + rr - 3)
        ix0, ix1 = int(rcx - rr + 3), int(rcx + rr - 3)
        isub = lum[iy0:iy1+1, ix0:ix1+1]
        imask = isub < (np.median(isub) - 0.18)
        iys, ixs = np.nonzero(imask)
        icon_bbox = {
            "x0": int(ixs.min()) + ix0, "y0": int(iys.min()) + iy0,
            "x1": int(ixs.max()) + ix0, "y1": int(iys.max()) + iy0,
            "w": int(ixs.max() - ixs.min() + 1), "h": int(iys.max() - iys.min() + 1),
        }
        top_btns[bname] = {
            "cx_px": round(rcx, 3), "cy_px": round(rcy, 3),
            "r_px": round(rr, 3),
            "r_outer_gap_px": round(0.5 * ((gx1 - gx0 + 1) + (gy1 - gy0 + 1)) * 0.5, 3),
            "cx_norm": round((rcx - bx0) / bw, 6),
            "cy_norm": round((rcy - by0) / bh, 6),
            "r_norm_w": round(rr / bw, 6),
            "icon_bbox": icon_bbox,
        }
        print(f"{bname:5s}: c=({rcx:.2f}, {rcy:.2f}), r_ring={rr:.2f}, dx_from_center={rcx-bcx:+.2f}, icon={icon_bbox}")

    # 2. Dark matte-black buttons
    inner_mask = np.zeros_like(body_mask)
    inner_mask[by0+6:by1-6, bx0+8:bx1-8] = True
    dark_btn_mask = inner_mask & (lum < 0.35)
    comps = connected_components_bbox(dark_btn_mask)

    dark_objs = {}
    for c in comps:
        if c["area"] < 400:
            continue
        nx = (c["cx"] - bx0) / bw
        if c["w"] > 0.55 * bw:
            dark_objs["dpad"] = c
        elif c["h"] > 1.5 * c["w"] and nx > 0.5:
            dark_objs["volume"] = c
        elif nx < 0.5:
            dark_objs.setdefault("left_col", []).append(c)
        else:
            dark_objs.setdefault("right_col", []).append(c)
    left_col = sorted(dark_objs["left_col"], key=lambda c: c["cy"])
    dark_objs["back"], dark_objs["home"], dark_objs["menu"] = left_col[0], left_col[1], left_col[2]
    dark_objs["tv"] = dark_objs["right_col"][0]

    # Measure D-pad details
    dpad = dark_objs["dpad"]
    dcx = 0.5 * (dpad["x0"] + dpad["x1"])
    dcy = 0.5 * (dpad["y0"] + dpad["y1"])
    dr_outer = 0.25 * (dpad["w"] + dpad["h"])

    # Groove radius
    r_vals = []
    for r in np.linspace(28.0, 35.0, 29):
        xs_r = np.round(dcx + r * np.cos(angles)).astype(int)
        ys_r = np.round(dcy + r * np.sin(angles)).astype(int)
        r_vals.append((float(r), float(lum[ys_r, xs_r].mean())))
    groove_r = min(r_vals, key=lambda t: t[1])[0]

    # Micro-dots
    dot_radii = []
    for dx_dir, dy_dir in [(0, -1), (0, 1), (-1, 0), (1, 0)]:
        best_r, best_v = 54, 1.0
        for r in range(44, 57):
            px = int(round(dcx + dx_dir * r))
            py = int(round(dcy + dy_dir * r))
            v = float(lum[py, px])
            if v < best_v:
                best_v, best_r = v, r
        dot_radii.append(best_r)
    dot_r_avg = float(np.mean(dot_radii))

    # Measure bright icon bounding boxes inside Back, Home, Menu, TV, Volume+, Volume-
    def measure_bright_icon(cx, cy, half_box):
        x0, x1 = int(cx - half_box), int(cx + half_box)
        y0, y1 = int(cy - half_box), int(cy + half_box)
        sub = lum[y0:y1+1, x0:x1+1]
        med = float(np.median(sub))
        mask = sub > (med + 0.14)
        ys_i, xs_i = np.nonzero(mask)
        if len(xs_i) == 0:
            return None
        return {
            "x0": int(xs_i.min()) + x0, "y0": int(ys_i.min()) + y0,
            "x1": int(xs_i.max()) + x0, "y1": int(ys_i.max()) + y0,
            "w": int(xs_i.max() - xs_i.min() + 1), "h": int(ys_i.max() - ys_i.min() + 1),
            "cx": round(0.5 * (xs_i.min() + xs_i.max()) + x0, 2),
            "cy": round(0.5 * (ys_i.min() + ys_i.max()) + y0, 2),
        }

    vol = dark_objs["volume"]
    vcx = 0.5 * (vol["x0"] + vol["x1"])
    vr = 0.5 * vol["w"]
    vy_top = vol["y0"] + vr
    vy_bot = vol["y1"] - vr

    btn_icons = {
        "back": measure_bright_icon(0.5*(dark_objs["back"]["x0"]+dark_objs["back"]["x1"]),
                                    0.5*(dark_objs["back"]["y0"]+dark_objs["back"]["y1"]), 13),
        "home": measure_bright_icon(0.5*(dark_objs["home"]["x0"]+dark_objs["home"]["x1"]),
                                    0.5*(dark_objs["home"]["y0"]+dark_objs["home"]["y1"]), 13),
        "menu": measure_bright_icon(0.5*(dark_objs["menu"]["x0"]+dark_objs["menu"]["x1"]),
                                    0.5*(dark_objs["menu"]["y0"]+dark_objs["menu"]["y1"]), 13),
        "tv":   measure_bright_icon(0.5*(dark_objs["tv"]["x0"]+dark_objs["tv"]["x1"]),
                                    0.5*(dark_objs["tv"]["y0"]+dark_objs["tv"]["y1"]), 14),
        "vol_plus":  measure_bright_icon(vcx, vy_top, 12),
        "vol_minus": measure_bright_icon(vcx, vy_bot, 12),
    }
    print("\nButton bright icon bboxes:")
    for k, v in btn_icons.items():
        print(f"  {k:9s}: {v}")

    # NFC & xiaomi
    nfc_sub = lum[520:565, 370:430]
    nfc_m = nfc_sub < (np.median(nfc_sub) - 0.12)
    nys, nxs = np.nonzero(nfc_m)
    nfc_info = {
        "x0": int(nxs.min())+370, "y0": int(nys.min())+520,
        "x1": int(nxs.max())+370, "y1": int(nys.max())+520,
        "w": int(nxs.max()-nxs.min()+1), "h": int(nys.max()-nys.min()+1),
        "cx": round(0.5*(nxs.min()+nxs.max())+370, 3),
        "cy": round(0.5*(nys.min()+nys.max())+520, 3),
    }

    xm_sub = lum[620:660, 360:440]
    xm_m = xm_sub < (np.median(xm_sub) - 0.10)
    xys, xxs = np.nonzero(xm_m)
    xm_info = {
        "x0": int(xxs.min())+360, "y0": int(xys.min())+620,
        "x1": int(xxs.max())+360, "y1": int(xys.max())+620,
        "w": int(xxs.max()-xxs.min()+1), "h": int(xys.max()-xys.min()+1),
        "cx": round(0.5*(xxs.min()+xxs.max())+360, 3),
        "cy": round(0.5*(xys.min()+xys.max())+620, 3),
    }

    # 3. Accurately measure 3/4 Perspective bottom end-cap (exclude underside shadow)
    persp = load_image_rgba(PERSP_PATH)
    pH, pW, _ = persp.shape
    plum = 0.2126 * persp[:, :, 0] + 0.7152 * persp[:, :, 1] + 0.0722 * persp[:, :, 2]

    # Sample the bottom end-cap face directly:
    # From the photo, the dark stadium end-cap sits around x=[195..355], y=[465..575]
    # Note the remote's bright silver chamfer separates the dark end-cap from the rest!
    # Let's check luminance along the diagonal from top-left of end-cap to bottom-right of end-cap
    # End-cap major axis runs roughly from (206, 480) to (346, 558), angle ~ +29 deg!
    # Let's find the exact end-cap dark pixels with lum in [0.10, 0.30] inside the polygon
    ex0_s, ex1_s = 195, 360
    ey0_s, ey1_s = 460, 580
    patch = plum[ey0_s:ey1_s, ex0_s:ex1_s]
    # End-cap plastic face has lum ~ 0.14..0.28, whereas silver rim has lum > 0.38!
    # Wait: the underside shadow below the end-cap is outside the silver rim.
    # So flood-filling from the center of the end-cap (around x=276, y=520) with lum < 0.35
    # gives ONLY the interior of the bottom end-cap!
    seed_x, seed_y = 276 - ex0_s, 520 - ey0_s
    print(f"\nPerspective endcap seed lum at (276,520): {patch[seed_y, seed_x]:.3f}")
    # Flood fill with lum < 0.36
    ph, pw = patch.shape
    visited = np.zeros((ph, pw), dtype=bool)
    # find nearest dark pixel to seed
    if patch[seed_y, seed_x] >= 0.36:
        for dy in range(-15, 16):
            for dx in range(-15, 16):
                if patch[seed_y+dy, seed_x+dx] < 0.30:
                    seed_y += dy
                    seed_x += dx
                    break
            else:
                continue
            break
    stack = [(seed_y, seed_x)]
    visited[seed_y, seed_x] = True
    while stack:
        cy, cx = stack.pop()
        for ny, nx in ((cy-1, cx), (cy+1, cx), (cy, cx-1), (cy, cx+1)):
            if 0 <= ny < ph and 0 <= nx < pw and not visited[ny, nx]:
                if patch[ny, nx] < 0.35:
                    visited[ny, nx] = True
                    stack.append((ny, nx))
    ys_e, xs_e = np.nonzero(visited)
    pts = np.stack([xs_e + ex0_s, ys_e + ey0_s], axis=1).astype(np.float64)
    mean_pt = pts.mean(axis=0)
    centered = pts - mean_pt
    cov = np.cov(centered.T)
    eigvals, eigvecs = np.linalg.eigh(cov)
    major = eigvecs[:, 1]
    minor = eigvecs[:, 0]
    if major[0] < 0:
        major = -major
    if minor[1] < 0:
        minor = -minor
    proj_maj = centered @ major
    proj_min = centered @ minor
    ec_len = float(proj_maj.max() - proj_maj.min() + 1)
    ec_thick = float(proj_min.max() - proj_min.min() + 1)

    # Measure USB-C cavity (lum < 0.12 inside visited)
    usbc_mask = visited & (patch < 0.12)
    uys, uxs = np.nonzero(usbc_mask)
    upts = np.stack([uxs + ex0_s, uys + ey0_s], axis=1).astype(np.float64)
    uc_c = upts - mean_pt
    umaj = uc_c @ major
    umin = uc_c @ minor
    usbc_len = float(umaj.max() - umaj.min() + 1)
    usbc_thick = float(umin.max() - umin.min() + 1)

    # Measure LED pinhole (bright pixels enclosed by visited, i.e. not visited but surrounded by visited)
    led_pts = []
    for y in range(2, ph-2):
        for x in range(2, pw-2):
            if not visited[y, x] and patch[y, x] > 0.35:
                # surrounded on all 4 sides within 4px by visited
                if visited[y-3:y, x].any() and visited[y+1:y+4, x].any() and visited[y, x-3:x].any() and visited[y, x+1:x+4].any():
                    led_pts.append([x + ex0_s, y + ey0_s])
    led_info = {}
    if led_pts:
        lpts = np.array(led_pts, dtype=np.float64)
        lmean = lpts.mean(axis=0)
        lc = lmean - mean_pt
        led_info = {
            "pixel_count": len(led_pts),
            "center_px": [round(float(lmean[0]), 2), round(float(lmean[1]), 2)],
            "offset_maj_ratio": round(float((lc @ major) / ec_len), 4),
            "offset_min_ratio": round(float((lc @ minor) / ec_thick), 4),
        }

    # Measure silver wall/bevel thickness around the dark end-cap along minor axis at center
    # Step along -minor (top edge) and +minor (bottom edge) from mean_pt
    top_edge_t = proj_min.min()
    # Look for lum peak (silver rim) outside dark endcap
    rim_vals = []
    for d in np.linspace(top_edge_t - 10, top_edge_t + 3, 27):
        px = int(round(mean_pt[0] + d * minor[0]))
        py = int(round(mean_pt[1] + d * minor[1]))
        rim_vals.append((round(float(d - top_edge_t), 2), round(float(plum[py, px]), 3)))
    print(f"Endcap clean flood-fill: area={len(pts)}, center=({mean_pt[0]:.1f},{mean_pt[1]:.1f}), len={ec_len:.2f}px, thick={ec_thick:.2f}px, ratio T/W={ec_thick/ec_len:.4f}")
    print(f"  USB-C: len={usbc_len:.2f}px ({usbc_len/ec_len:.4f}*W), thick={usbc_thick:.2f}px ({usbc_thick/ec_thick:.4f}*T), offset_maj={float(umaj.mean()/ec_len):+.4f}, offset_min={float(umin.mean()/ec_thick):+.4f}")
    print(f"  LED: {led_info}")
    print(f"  Top silver rim profile (dist from dark edge -> lum): {rim_vals}")

    # Physical dimensions in meters:
    # Real Xiaomi Bluetooth Remote 2 Pro (RC003) width = 38.0 mm (0.038 m)
    # Exact length from front photo aspect ratio = 0.038 * (572 / 145) = 0.149903 m (~150 mm)
    # Thickness from end-cap ratio: ec_thick/ec_len (~0.25-0.27) + silver wall (~0.7mm each side) -> ~10.2 mm (0.0102 m)
    # Wait: let's check real ec_thick/ec_len printed above!

    def btn_entry(c, icon_info=None):
        cx = 0.5 * (c["x0"] + c["x1"])
        cy = 0.5 * (c["y0"] + c["y1"])
        r = 0.25 * (c["w"] + c["h"])
        out = {
            "cx_px": round(cx, 3), "cy_px": round(cy, 3), "r_px": round(r, 3),
            "cx_norm": round((cx - bx0) / bw, 6),
            "cy_norm": round((cy - by0) / bh, 6),
            "r_norm_w": round(r / bw, 6),
        }
        if icon_info:
            out["icon_bbox"] = icon_info
        return out

    spec = {
        "source_front": FRONT_PATH,
        "source_persp": PERSP_PATH,
        "image_size": {"width": W, "height": H},
        "body": {
            "x0": bx0, "y0": by0, "x1": bx1, "y1": by1,
            "width_px": bw, "height_px": bh,
            "cx_px": bcx, "cy_px": bcy,
            "aspect_h_over_w": round(bh / bw, 6),
        },
        "buttons": {
            "power": top_btns["power"],
            "voice": top_btns["voice"],
            "dpad": {
                "cx_px": round(dcx, 3), "cy_px": round(dcy, 3),
                "r_outer_px": round(dr_outer, 3),
                "r_inner_groove_px": round(groove_r, 3),
                "r_microdot_px": round(dot_r_avg, 3),
                "cx_norm": round((dcx - bx0) / bw, 6),
                "cy_norm": round((dcy - by0) / bh, 6),
                "r_outer_norm_w": round(dr_outer / bw, 6),
                "r_inner_norm_w": round(groove_r / bw, 6),
                "r_microdot_norm_w": round(dot_r_avg / bw, 6),
            },
            "back": btn_entry(dark_objs["back"], btn_icons["back"]),
            "home": btn_entry(dark_objs["home"], btn_icons["home"]),
            "menu": btn_entry(dark_objs["menu"], btn_icons["menu"]),
            "tv": btn_entry(dark_objs["tv"], btn_icons["tv"]),
            "volume": {
                "x0": vol["x0"], "y0": vol["y0"], "x1": vol["x1"], "y1": vol["y1"],
                "cx_px": round(vcx, 3), "r_px": round(vr, 3),
                "y_top_center_px": round(vy_top, 3), "y_bot_center_px": round(vy_bot, 3),
                "plus_icon": btn_icons["vol_plus"],
                "minus_icon": btn_icons["vol_minus"],
                "cx_norm": round((vcx - bx0) / bw, 6),
                "r_norm_w": round(vr / bw, 6),
                "y_top_norm": round((vol["y0"] - by0) / bh, 6),
                "y_bot_norm": round((vol["y1"] - by0) / bh, 6),
                "y_top_center_norm": round((vy_top - by0) / bh, 6),
                "y_bot_center_norm": round((vy_bot - by0) / bh, 6),
            },
        },
        "markings": {
            "nfc": {
                **nfc_info,
                "cx_norm": round((nfc_info["cx"] - bx0) / bw, 6),
                "cy_norm": round((nfc_info["cy"] - by0) / bh, 6),
                "w_norm_w": round(nfc_info["w"] / bw, 6),
                "h_norm_h": round(nfc_info["h"] / bh, 6),
            },
            "xiaomi": {
                **xm_info,
                "cx_norm": round((xm_info["cx"] - bx0) / bw, 6),
                "cy_norm": round((xm_info["cy"] - by0) / bh, 6),
                "w_norm_w": round(xm_info["w"] / bw, 6),
                "h_norm_h": round(xm_info["h"] / bh, 6),
            },
        },
        "perspective_endcap": {
            "endcap_len_px": round(ec_len, 2),
            "endcap_thick_px": round(ec_thick, 2),
            "thick_to_len_ratio": round(ec_thick / ec_len, 4),
            "usbc": {
                "len_px": round(usbc_len, 2),
                "thick_px": round(usbc_thick, 2),
                "len_ratio_to_endcap": round(usbc_len / ec_len, 4),
                "thick_ratio_to_endcap": round(usbc_thick / ec_thick, 4),
                "offset_maj_ratio": round(float(umaj.mean() / ec_len), 4),
                "offset_min_ratio": round(float(umin.mean() / ec_thick), 4),
            },
            "led": led_info,
        },
    }

    with open(OUT_JSON, "w") as f:
        json.dump(spec, f, indent=2)
    print(f"\nUpdated {OUT_JSON}")


if __name__ == "__main__":
    main()
