"""Checked compositor images for the floating toolbar; only synthetic, pinned-archive runs may publish."""
import json
from pathlib import Path

from web_flow_evidence import checked_png, synthetic_quadrant, require, sha256

SIZE = (1280, 800)
CORNERS = ((.25, .25), (.75, .25), (.25, .75), (.75, .75))


def checked_toolbar_images(report):
    shots = report.pop("privateToolbarPNGs", None)
    require(isinstance(shots, dict) and set(shots) == {"window", "fullscreen"}, "expected two synthetic toolbar screenshots")
    cases = report["cases"]
    require([c["scenario"] for c in cases] == ["receiver-revokes", "receiver-denies"], "both complete approval scenarios required")
    media = cases[0]["media"]
    require(media["codec"].lower() == "video/h264" and (media["width"], media["height"]) == (128, 96)
            and len(media["rgb"]) == 4 and media["decoded"] > 0, "expected decoded synthetic H264 quadrants")
    tools = cases[0]["sessionTools"]["toolbar"]
    require(tools["tabSteps"] > 0 and tools["enterExpanded"] and tools["escapeRestoredFocus"] and tools["fullscreenExitRestoredFocus"]
            and not tools["localNativeInputs"] and tools["releaseChord"]["heldB"] == [1, 0] and not tools["releaseChord"]["remoteEscape"],
            "local keyboard/fullscreen behavior not recorded")
    images, prepared = [], {}
    for key, field in (("window", "windowed"), ("fullscreen", "fullscreen")):
        view = tools[field]; stage = view["stage"]; handle = view["handle"]
        require(tuple(view["viewport"]) == SIZE == tuple(view["screenshot"]["dimensions"])
                and (view["fullscreen"] is (key == "fullscreen")) and view["accessibleHandle"] and view["unobstructedPicture"]
                and view["inputSurfaceSeparate"] and not view["armed"], "unexpected toolbar or viewport state")
        raw, img = checked_png(shots[key], SIZE)
        require(sha256(raw) == view["screenshot"]["sha256"], "screenshot different from browser state capture")
        require(0 <= stage["right"] - handle["right"] <= 32 and 0 <= handle["top"] - stage["top"] <= 32
                and handle["height"] >= 40, "floating handle not anchored")
        if view["fullscreen"]:
            require((stage["left"], stage["top"], stage["width"], stage["height"]) == (0, 0, *SIZE), "not a fullscreen compositor image")
        scale = min(stage["width"] / media["width"], stage["height"] / media["height"])
        width, height = media["width"] * scale, media["height"] * scale
        left, top = stage["left"] + (stage["width"] - width) / 2, stage["top"] + (stage["height"] - height) / 2
        with img:
            pixels = [synthetic_quadrant(img, left + fx * width, top + fy * height, rgb, i) for i, ((fx, fy), rgb) in enumerate(zip(CORNERS, media["rgb"]))]
        name = "toolbar-" + key + ".png"
        prepared[name] = raw
        images.append({"file": name, "dimensions": list(SIZE), "bytes": len(raw), "sha256": sha256(raw), "compositedQuadrants": pixels})
    return images, prepared


def publish_toolbar(directory: Path, report, archive_sha, signal_sha):
    archive = report.get("viewerArchive", {})
    require(report.get("suite") == "complete" and report.get("passed") is True and report.get("schema") == 3
            and archive.get("testedFromReleaseZip") and archive.get("allAssetsVerified") and archive.get("sha256") == archive_sha
            and report.get("signalSHA256") == signal_sha, "need a complete pinned ZIP and pinned broker run")
    images, prepared = checked_toolbar_images(report)
    report["toolbarEvidence"] = {"scope": "Unmodified DPR-1 Chromium compositor PNGs, synthetic 128x96 H.264 quadrants, actual Fullscreen API. No device desktop or OS input.",
                                 "images": images}
    prepared["browser-acceptance.json"] = (json.dumps(report, indent=2, ensure_ascii=False) + "\n").encode("utf-8")
    # A new evidence directory is an explicit output, not a place to overwrite earlier receipts.
    directory.mkdir(exist_ok=False)
    created = []
    try:
        for name, data in prepared.items():
            path = directory / name
            with path.open("xb") as f:
                created.append(path)
                f.write(data)
    except OSError:
        for path in reversed(created):
            path.unlink(missing_ok=True)
        directory.rmdir()
        raise
    return {"passed": True, "viewerArchiveSHA256": archive_sha, "signalSHA256": signal_sha, "images": images,
            "reportSHA256": sha256(prepared["browser-acceptance.json"]), "directory": str(directory.resolve())}
