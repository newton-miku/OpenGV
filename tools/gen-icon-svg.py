#!/usr/bin/env python3
"""Rasterize the OpenGV brand mark for the EXE icon and the tray icon.

Single source of truth: the iconBrand SVG in internal/desktopui/icons.go (the
mark shown in the main window). Paths are flattened exactly (M/L/H/V/A/Z, abs
and rel) and drawn supersampled, then downsampled premultiplied, so every size
matches the in-app mark. Requires Pillow.
"""
import io, math, os, re, struct, sys
from PIL import Image, ImageDraw

ROOT = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
ICO_SIZES = [16, 20, 24, 32, 40, 48, 64, 96, 128, 256]
TRAY_SIZE = 32


def brand_paths():
    src = open(os.path.join(ROOT, "internal", "desktopui", "icons.go"), encoding="utf-8").read()
    m = re.search(r"iconBrand\s*=\s*ui\.MustParseSVG\(\[\]byte\(`(.*?)`", src, re.S)
    if not m:
        sys.exit("iconBrand SVG not found in icons.go")
    svg = m.group(1)
    if 'viewBox="0 0 24 24"' not in svg:
        sys.exit("unexpected iconBrand viewBox")
    paths = re.findall(r'<path fill="#([0-9A-Fa-f]{6})" d="([^"]+)"', svg)
    if not paths:
        sys.exit("no paths in iconBrand")
    return [(tuple(int(c[i:i + 2], 16) for i in (0, 2, 4)), d) for c, d in paths]


TOKEN = re.compile(r"[MmLlHhVvAaZz]|[-+]?(?:\d+\.?\d*|\.\d+)(?:[eE][-+]?\d+)?")


def arc_points(x1, y1, rx, ry, phi, fa, fs, x2, y2, steps=48):
    # SVG implementation notes F.6.5: endpoint to center parameterization.
    if rx == 0 or ry == 0:
        return [(x2, y2)]
    rx, ry = abs(rx), abs(ry)
    c, s = math.cos(math.radians(phi)), math.sin(math.radians(phi))
    dx, dy = (x1 - x2) / 2, (y1 - y2) / 2
    xp, yp = c * dx + s * dy, -s * dx + c * dy
    lam = (xp * xp) / (rx * rx) + (yp * yp) / (ry * ry)
    if lam > 1:
        rx, ry = rx * math.sqrt(lam), ry * math.sqrt(lam)
    num = rx * rx * ry * ry - rx * rx * yp * yp - ry * ry * xp * xp
    den = rx * rx * yp * yp + ry * ry * xp * xp
    co = math.sqrt(max(0.0, num / den)) if den else 0.0
    if fa == fs:
        co = -co
    cxp, cyp = co * rx * yp / ry, -co * ry * xp / rx
    cx = c * cxp - s * cyp + (x1 + x2) / 2
    cy = s * cxp + c * cyp + (y1 + y2) / 2
    def ang(ux, uy, vx, vy):
        a = math.atan2(ux * vy - uy * vx, ux * vx + uy * vy)
        return a
    t1 = ang(1, 0, (xp - cxp) / rx, (yp - cyp) / ry)
    dt = ang((xp - cxp) / rx, (yp - cyp) / ry, (-xp - cxp) / rx, (-yp - cyp) / ry)
    if not fs and dt > 0:
        dt -= 2 * math.pi
    elif fs and dt < 0:
        dt += 2 * math.pi
    out = []
    for i in range(1, steps + 1):
        t = t1 + dt * i / steps
        ex, ey = rx * math.cos(t), ry * math.sin(t)
        out.append((c * ex - s * ey + cx, s * ex + c * ey + cy))
    return out


def flatten(d):
    toks = TOKEN.findall(d)
    i, cmd = 0, None
    x = y = sx = sy = 0.0
    polys, cur = [], []
    def num():
        nonlocal i
        v = float(toks[i]); i += 1
        return v
    while i < len(toks):
        if toks[i].isalpha():
            cmd = toks[i]; i += 1
            if cmd in "Zz":
                if cur:
                    polys.append(cur); cur = []
                x, y = sx, sy
                continue
        elif cmd is None:
            sys.exit("path data must start with a command")
        rel = cmd.islower()
        C = cmd.upper()
        if C == "M":
            if cur:
                polys.append(cur)
            nx, ny = num(), num()
            x, y = (x + nx, y + ny) if rel else (nx, ny)
            sx, sy = x, y
            cur = [(x, y)]
            cmd = "l" if rel else "L"  # implicit lineto after moveto
        elif C == "L":
            nx, ny = num(), num()
            x, y = (x + nx, y + ny) if rel else (nx, ny)
            cur.append((x, y))
        elif C == "H":
            v = num(); x = x + v if rel else v
            cur.append((x, y))
        elif C == "V":
            v = num(); y = y + v if rel else v
            cur.append((x, y))
        elif C == "A":
            rx, ry, phi, fa, fs, nx, ny = (num() for _ in range(7))
            ex, ey = (x + nx, y + ny) if rel else (nx, ny)
            cur.extend(arc_points(x, y, rx, ry, phi, int(fa), int(fs), ex, ey))
            x, y = ex, ey
        else:
            sys.exit("unsupported path command " + cmd)
    if cur:
        polys.append(cur)
    return polys


def render(size, paths):
    ss = max(8, 1024 // size)  # supersampling factor
    big = size * ss
    img = Image.new("RGBA", (big, big), (0, 0, 0, 0))
    draw = ImageDraw.Draw(img)
    k = big / 24.0
    for rgb, d in paths:
        for poly in flatten(d):
            draw.polygon([(px * k, py * k) for px, py in poly], fill=rgb + (255,))
    return img.convert("RGBa").resize((size, size), Image.LANCZOS).convert("RGBA")


def png_bytes(img):
    buf = io.BytesIO()
    img.save(buf, format="PNG", optimize=True)
    return buf.getvalue()


def make_ico(paths):
    pngs = [(s, png_bytes(render(s, paths))) for s in ICO_SIZES]
    offset = 6 + 16 * len(pngs)
    entries = b""
    for s, data in pngs:
        dim = s if s < 256 else 0
        entries += struct.pack("<BBBBHHII", dim, dim, 0, 0, 1, 32, len(data), offset)
        offset += len(data)
    return struct.pack("<HHH", 0, 1, len(pngs)) + entries + b"".join(d for _, d in pngs)


if __name__ == "__main__":
    paths = brand_paths()
    out_dir = os.path.join(ROOT, "cmd", "opengv")
    ico = make_ico(paths)
    with open(os.path.join(out_dir, "opengv.ico"), "wb") as f:
        f.write(ico)
    with open(os.path.join(out_dir, "tray_icon.png"), "wb") as f:
        f.write(png_bytes(render(TRAY_SIZE, paths)))
    render(256, paths).save(os.path.join(out_dir, "opengv-preview.png"))
    print("opengv.ico", len(ico), "bytes; tray_icon.png", TRAY_SIZE, "px; preview opengv-preview.png")
