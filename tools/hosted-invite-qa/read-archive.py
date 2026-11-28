"""Run isolated browser QA against the fixed runtime assets in a pinned release ZIP."""
import argparse
import hashlib
import io
import json
import os
import subprocess
import sys
import tempfile
import zipfile
from pathlib import Path


FILES = frozenset(json.loads(Path(__file__).with_name('viewer-assets.json').read_text(encoding='utf-8')))
ROOT = Path(__file__).resolve().parents[2]


def read_archive(path, expected):
    # Bound the compressed read and each decompressed member; no request-derived paths or ZipFile.extract.
    with path.open("rb") as stream:
        archive = stream.read(4 * 1024 * 1024 + 1)
    sha = hashlib.sha256(archive).hexdigest()
    if len(archive) > 4 * 1024 * 1024 or sha != expected.lower():
        raise ValueError("viewer archive does not match supplied SHA-256")
    out = {}
    with zipfile.ZipFile(io.BytesIO(archive)) as z:
        rows = z.infolist()
        if len(rows) != len(FILES) or {row.filename for row in rows} != FILES:
            raise ValueError("viewer archive does not match the fixed runtime manifest")
        for row in rows:
            if row.is_dir() or row.flag_bits & 1 or not 0 < row.file_size < 524288:
                raise ValueError("unexpected viewer asset size/format")
            with z.open(row) as f:
                data = f.read(524288)
            if len(data) != row.file_size:
                raise ValueError("incomplete viewer asset")
            out[row.filename] = data
    return sha, out


def main():
    cli = argparse.ArgumentParser(description=__doc__)
    cli.add_argument("--viewer-zip", required=True, type=Path)
    cli.add_argument("--expect-viewer-sha256", required=True)
    cli.add_argument("--signal", required=True, type=Path)
    cli.add_argument("--expect-sha256", required=True)
    cli.add_argument("--compact-invites", action="store_true", help="check the gated compact-link issuer instead of the backwards-compatible default")
    output = cli.add_mutually_exclusive_group()
    output.add_argument("--panel-preview", action="store_true", help="save a new private synthetic viewport PNG only after ZIP and suite verification")
    output.add_argument("--web-flow-evidence", action="store_true", help="verify and publish six untouched viewport PNGs plus JSON; refuses to overwrite evidence")
    output.add_argument("--toolbar-evidence", metavar="NEW_DIR", type=Path, help="publish verified synthetic window/fullscreen PNGs and a receipt into a new directory (requires Pillow)")
    args = cli.parse_args()
    if args.toolbar_evidence and (args.toolbar_evidence.exists() or not args.toolbar_evidence.parent.is_dir()):
        raise ValueError("toolbar evidence requires a new directory under an existing parent")
    sha, assets = read_archive(args.viewer_zip, args.expect_viewer_sha256)
    expected = {n: hashlib.sha256(b).hexdigest() for n, b in assets.items()}
    with tempfile.TemporaryDirectory(prefix="ogv-invite-assets-") as d:
        for n, b in assets.items():
            (Path(d) / n).write_bytes(b)
        cli = ["node", str(ROOT / "tools/hosted-invite-qa/run.mjs"), "--signal", str(args.signal.resolve()),
               "--expect-sha256", args.expect_sha256, "--assets", d]
        if args.compact_invites:
            cli.append("--compact-invites")
        env = dict(os.environ, OGV_QA_TOOLBAR_PNG="1" if args.toolbar_evidence else "0", OGV_QA_ARCHIVE_PANEL="1" if args.panel_preview else "0",
                   OGV_QA_WEB_FLOW="1" if args.web_flow_evidence else "0")
        task = subprocess.run(cli, cwd=ROOT, env=env, stdin=subprocess.DEVNULL, stdout=subprocess.PIPE, check=False)
        if task.returncode != 0:
            return 1
        if len(task.stdout) > (18 * 1024 * 1024 if args.web_flow_evidence else 6 * 1024 * 1024 if args.toolbar_evidence else 3 * 1024 * 1024 if args.panel_preview else 128 * 1024):
            raise ValueError("report exceeded QA size budget")
        report = json.loads(task.stdout)
        if (report.get("schema") != 3 or report.get("suite") != "complete" or report.get("passed") is not True
                or report.get("linkFormat") != ("compact" if args.compact_invites else "legacy")
                or report.get("assetCount") != len(FILES) or report.get("assetsRequested") != len(FILES)
                or report.get("assetSHA256") != expected):
            raise ValueError("E2E report did not match every original archive member")
    device = report.get("deviceDirectory") or {}
    positive, negative = device.get("approved", {}), device.get("declined", {})
    if (device.get("hostCounts") != {"claimed": 2, "delivered": 1, "declined": 1}
            or positive.get("verifiedJoinMACs") != 1 or positive.get("verifiedSDPMACs") != 2
            or positive.get("nativeAuth") != ["required", "wait", "ok"] or positive.get("nativeInputs") != 0
            or positive.get("directory", {}).get("accepted202") != 1 or positive.get("directory", {}).get("ready") != 1
            or negative.get("directory", {}).get("unavailable") != 1 or negative.get("nativeSessionsAdded") != 0
            or negative.get("webSockets") != 0):
        raise ValueError("missing real device-ID admission or explicit unavailable case")
    report["viewerArchive"] = {"sha256": sha, "assetCount": len(assets), "allAssetsVerified": True,
                               "testedFromReleaseZip": True, "originalConfigHashed": True}
    if args.panel_preview:
        import base64
        import binascii
        encoded = report.pop("privateArchivePanelPNG", None)
        if not isinstance(encoded, str) or len(encoded) > 2800000:
            raise ValueError("missing or oversized verified preview")
        try:
            png = base64.b64decode(encoded, validate=True)
        except binascii.Error as error:
            raise ValueError("invalid verified preview") from error
        if (not png.startswith(b"\x89PNG\r\n\x1a\n") or png[12:16] != b"IHDR" or len(png) < 128
                or not png.endswith(b"IEND\xaeB`\x82")):
            raise ValueError("invalid verified preview")
        preview = ROOT / "reports" / "hosted-invite" / "web-session-tools.png"
        with preview.open("xb") as out:
            out.write(png)
        report["syntheticPanelPreview"] = {"sha256": hashlib.sha256(png).hexdigest(),
                                           "kind": "private synthetic viewport"}
    elif "privateArchivePanelPNG" in report:
        raise ValueError("unexpected private preview")
    if args.web_flow_evidence:
        from web_flow_evidence import publish_web_flow
        report = publish_web_flow(ROOT, report, sha, args.expect_sha256.lower())
    elif "privateFlowPNGs" in report:
        raise ValueError("unexpected private viewports")
    if args.toolbar_evidence:
        from toolbar_evidence import publish_toolbar
        report = publish_toolbar(args.toolbar_evidence, report, sha, args.expect_sha256.lower())
    elif "privateToolbarPNGs" in report:
        raise ValueError("unexpected toolbar evidence")
    print(json.dumps(report, indent=2, ensure_ascii=True))
    return 0


if __name__ == "__main__":
    try:
        sys.exit(main())
    except (OSError, ValueError, zipfile.BadZipFile):
        # Neither unsigned archive entries, subprocess output, paths, credentials nor URLs go into errors.
        print("FAIL frozen viewer manifest, integrity or subprocess availability", file=sys.stderr)
        sys.exit(1)
