"""Validate private unmodified CDP PNGs against observed geometry and publish only a complete frozen-archive suite."""
import base64
import binascii
import hashlib
import io
import json
import math
from pathlib import Path

from PIL import Image


FILES = {kind + "-" + device: name + "-" + device + ".png"
         for kind, name in (("noInvite", "public-no-link"), ("invite", "invite-ready"), ("live", "session-readonly"))
         for device in ("desktop", "phone")}
SIZES = {"desktop": (1280, 800), "phone": (390, 844)}


def require(value, reason):
    if not value:
        raise ValueError(reason)


def sha256(data):
    return hashlib.sha256(data).hexdigest()


def checked_png(encoded, size):
    require(isinstance(encoded, str) and 100 < len(encoded) < 2800000, "unexpected viewport PNG length")
    try:
        raw = base64.b64decode(encoded, validate=True)
    except binascii.Error as error:
        raise ValueError("unexpected PNG encoding") from error
    require(raw.startswith(b"\x89PNG\r\n\x1a\n") and raw.endswith(b"IEND\xaeB`\x82"), "truncated private viewport PNG")
    # Check IHDR dimensions *before* decompression; encoded inputs and viewport sizes are both bounded.
    require(raw[12:16] == b"IHDR" and tuple(int.from_bytes(raw[i:i + 4], "big") for i in (16, 20)) == size,
            "viewport PNG dimensions differ from the tested desktop/phone CSS viewport")
    with Image.open(io.BytesIO(raw)) as img:
        require(img.format == "PNG" and img.size == size and getattr(img, "n_frames", 1) == 1, "not one unchanged viewport")
        img.load()
        return raw, img.convert("RGB")


def point_sample(img, x, y, expected, tolerance=0):
    ix, iy = math.floor(x), math.floor(y)
    require(0 <= ix < img.width and 0 <= iy < img.height and len(expected) == 3, "sample outside private viewport")
    actual = list(img.getpixel((ix, iy)))
    diff = max(abs(a - b) for a, b in zip(actual, expected))
    require(diff <= tolerance, "composited color did not match measured surface")
    return {"pointPx": [ix, iy], "rgb": actual, "referenceRGB": list(expected), "maxChannelDifference": diff}


def synthetic_quadrant(img, x, y, decoded, index):
    # Renderer colour management need not match drawImage byte-for-byte: e.g.
    # RGB (0,255,1) may composite as (63,251,0). Require the independent colour
    # class AND proximity to decoder output rather than asserting identical profiles.
    expected = ((255,0,0),(0,255,0),(0,0,255),(255,255,0))[index]
    require(max(abs(a-b) for a,b in zip(expected, decoded)) <= 18, 'wrong decoded synthetic quadrant')
    obs = point_sample(img, x, y, decoded, 70)
    require(all((val >= 185 if target else val <= 70) for val, target in zip(obs['rgb'], expected)), 'wrong composited quadrant order')
    return obs

def inspect_pixels(img, layout, kind):
    rects = layout["rects"]
    w, card = rects["workspace"], rects["card"]
    probes = {"page": point_sample(img, 2, w["y"] + 9, (246, 249, 251)),
              "panel": point_sample(img, card["x"] + 8, card["y"] + 8, (255, 255, 255))}
    if kind == "invite":
        join = rects["join"]
        probes["primary"] = point_sample(img, join["x"] + 7, join["y"] + join["height"] / 2, (53, 127, 245))
    if kind == "live":
        # Contain preserves the 4:3 source. Sample the actual CDP compositor image, not only OffscreenCanvas/DOM.
        video, decoder = rects["video"], layout["decoder"]
        require([decoder["width"], decoder["height"]] == [128, 96] and len(decoder["rgb"]) == 4, "unexpected synthetic stream")
        scale = min(video["width"] / decoder["width"], video["height"] / decoder["height"])
        pw, ph = decoder["width"] * scale, decoder["height"] * scale
        left = video["x"] + (video["width"] - pw) / 2
        top = video["y"] + (video["height"] - ph) / 2
        quadrants = ((.25, .25), (.75, .25), (.25, .75), (.75, .75))
        probes["syntheticQuadrants"] = [synthetic_quadrant(img, left + fx * pw, top + fy * ph, color, i)
                                       for i, ((fx, fy), color) in enumerate(zip(quadrants, decoder["rgb"]))]
    return probes


def publish_web_flow(root: Path, report, expected_archive, expected_signal):
    archive = report.get("viewerArchive", {})
    require(report.get("passed") is True and report.get("suite") == "complete" and archive.get("testedFromReleaseZip")
            and archive.get("allAssetsVerified") and archive.get("sha256") == expected_archive
            and report.get("signalSHA256") == expected_signal, "unverified archive or signal scope")
    shots = report.pop("privateFlowPNGs", None)
    require(isinstance(shots, dict) and set(shots) == set(FILES), "incomplete private web-flow screenshots")
    cases = report["cases"]
    require([c["scenario"] for c in cases] == ["receiver-revokes", "receiver-denies"], "complete receiver journeys required")
    approved = cases[0]
    layouts = {"noInvite": report["publicEntry"]["views"], "invite": approved["arrival"], "live": approved["liveReadonly"]}
    prepared, images = {}, []
    for key, filename in FILES.items():
        kind, device = key.split("-")
        layout, size = layouts[kind][device], SIZES[device]
        require(layout["viewport"] == list(size) and layout["dpr"] == 1 and layout["oldDesktopChrome"] == 0, "viewport observation mismatch")
        raw, img = checked_png(shots[key], size)
        with img:
            probes = inspect_pixels(img, layout, kind)
        prepared[filename] = raw
        images.append({"file": filename, "kind": kind, "device": device, "widthPx": size[0], "heightPx": size[1],
                       "pngBytes": len(raw), "sha256": sha256(raw), "viewerArchiveSHA256": expected_archive, "pixelProbes": probes})
    report["evidence"] = {"scope": "Unchanged viewport PNGs from disposable headless Chromium, no browser chrome, DPR 1. Screenshot compositor RGB independently compared to real WebRTC decoder quadrants; synthetic image keeps its 4:3 aspect ratio.",
                          "artifacts": images}
    receipt = "browser-acceptance.json"
    prepared[receipt] = (json.dumps(report, indent=2, ensure_ascii=True) + "\n").encode("utf-8")
    out = root / "reports" / "ui-web-flow"
    out.mkdir(parents=True, exist_ok=True)
    paths = [out / name for name in prepared]
    require(not any(p.exists() for p in paths), "evidence already exists; refusing to modify a historical report")
    created = []
    try:
        for path in paths:
            with path.open("xb") as stream:
                created.append(path)
                stream.write(prepared[path.name])
    except (OSError, ValueError):
        for path in reversed(created):
            path.unlink(missing_ok=True)
        raise
    return {"passed": True, "viewerArchiveSHA256": expected_archive, "signalSHA256": expected_signal,
            "report": "reports/ui-web-flow/" + receipt, "reportSHA256": sha256(prepared[receipt]),
            "screenshots": len(images), "compositedLiveQuadrants": sum(len(i["pixelProbes"].get("syntheticQuadrants", [])) for i in images)}
