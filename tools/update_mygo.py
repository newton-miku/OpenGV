"""Check and download MyGo for both clients. Only --apply changes the locks."""
import argparse
from contextlib import ExitStack
from datetime import datetime
import json
import os
from pathlib import Path
import re
import shutil
import subprocess
import sys
from tempfile import TemporaryDirectory

MODULE = "github.com/egoist/mygo"
BRIDGE = "internal/mygobridge/go.mod"
TRACKS = {
    0: ("go.mod", BRIDGE, "mobile/tools/bind/android.mod"),
    1: ("internal/mygobridge/beta13.mod",),
}
NUM = r"(0|[1-9][0-9]*)"
STABLE = rf"v0\.{NUM}\.{NUM}"
V0 = re.compile(rf"{STABLE}(?:-0\.([0-9]{{14}})-[0-9a-f]{{12}})?")
V1 = re.compile(rf"v1\.{NUM}\.{NUM}(?:-beta\.{NUM})?")
PIN = re.compile(rf"(?m)^[ \t]*(?:require[ \t]+)?{re.escape(MODULE)}[ \t]+(\S+)")


def version_key(version):
    """Order the supported Go versions, including numeric betas and v0 snapshots."""
    match = V0.fullmatch(version) or V1.fullmatch(version)
    if not match:
        raise ValueError(f"unsupported MyGo version {version!r}")
    minor, patch, pre = match.groups()
    if version.startswith("v0.") and pre:
        datetime.strptime(pre, "%Y%m%d%H%M%S")
    return int(version[1]), int(minor), int(patch), pre is None, int(pre or 0), version


def run(cwd, *args):
    # Keep module queries outside the checkout. Never switch toolchains or
    # exempt this public module from checksum verification.
    env = dict(os.environ, GOWORK="off", GOTOOLCHAIN="local", GOFLAGS="",
               GOSUMDB="sum.golang.org", GONOSUMDB="none", GIT_TERMINAL_PROMPT="0")
    result = subprocess.run(args, cwd=cwd, env=env, capture_output=True,
                            encoding="utf-8", timeout=120)
    if result.returncode:
        raise ValueError(f"{' '.join(args)} failed: {result.stderr or result.stdout}")
    return result.stdout


def query(cwd, command, revision):
    info = json.loads(run(cwd, "go", *command, "-json", f"{MODULE}@{revision}"))
    if (not isinstance(info, dict) or info.get("Error") or info.get("Path") != MODULE
            or not isinstance(info.get("Version"), str)):
        raise ValueError(f"invalid Go response for {MODULE}@{revision}")
    return info


def upstream(cwd):
    refs = run(cwd, "git", "ls-remote", "--heads", "--tags", "--refs", f"https://{MODULE}.git")
    heads, stable, viewer = [], [], []
    for line in refs.splitlines():
        sha, ref = line.split(maxsplit=1)
        if not re.fullmatch(r"[0-9a-f]{40}", sha) or sha == "0" * 40:
            raise ValueError("invalid upstream Git hash")
        if ref == "refs/heads/v0":
            heads.append(sha)
        elif ref.startswith("refs/tags/"):
            tag = ref.removeprefix("refs/tags/")
            if V1.fullmatch(tag):
                viewer.append(tag)
            elif re.fullmatch(STABLE, tag):
                stable.append(tag)
    if len(heads) != 1 or not viewer:
        raise ValueError("expected one v0 branch and at least one v1 release tag")
    sha = heads[0]
    info = query(cwd, ("list", "-m"), sha)
    version = info["Version"]
    origin = info.get("Origin", {})
    if (not V0.fullmatch(version) or info.get("Query", sha) != sha
            or not isinstance(origin, dict) or origin.get("Hash", sha) != sha
            or (version not in stable and not version.endswith("-" + sha[:12]))):
        raise ValueError(f"unexpected MyGo v0 resolution for {sha}: {version}")
    return {0: max([version, *stable], key=version_key), 1: max(viewer, key=version_key)}


def download(cwd, version):
    info = query(cwd, ("mod", "download"), version)
    sums = {version: info.get("Sum"), version + "/go.mod": info.get("GoModSum")}
    if info["Version"] != version or not all(
            isinstance(s, str) and re.fullmatch(r"h1:[A-Za-z0-9+/]{43}=", s) for s in sums.values()):
        raise ValueError(f"invalid MyGo download or checksums for {version}")
    return sums


def read(path):
    if path.resolve() != path:
        raise ValueError(f"unexpected link in lock path {path}")
    return path.read_bytes().decode("utf-8")


def pin(cwd, path, text, major):
    # Let Go validate the directive, but edit only its version token to avoid
    # reformatting unrelated requirements, comments or line endings.
    mod = json.loads(run(cwd, "go", "mod", "edit", "-json", str(path)))
    versions = [r["Version"] for r in mod.get("Require") or [] if r["Path"] == MODULE]
    if (len(versions) != 1 or PIN.findall(text) != versions or version_key(versions[0])[0] != major
            or any(r["Old"]["Path"] == MODULE for r in mod.get("Replace") or [])):
        raise ValueError(f"expected one unmodified v{major} MyGo requirement in {path}")
    return versions[0]


def update_sum(text, sums):
    eol = "\r\n" if "\r\n" in text else "\n"
    lines = []
    for line in text.splitlines(keepends=True):
        fields = line.split()
        if fields[:1] != [MODULE]:
            lines.append(line)
            continue
        _, version, digest = fields
        if version in sums and digest != sums[version]:
            raise ValueError(f"existing checksum differs for {MODULE} {version}")
    index = next((i for i, line in enumerate(lines) if line > MODULE), len(lines))
    if index and not lines[index - 1].endswith("\n"):
        lines[index - 1] += eol
    lines[index:index] = [f"{MODULE} {v} {s}{eol}" for v, s in sums.items()]
    return "".join(lines)


def apply_changes(root, originals, changes):
    # Stage on the same filesystem and undo completed replacements on failure.
    with TemporaryDirectory(dir=root) as tmp:
        staged = {}
        for i, (path, text) in enumerate(changes.items()):
            old, new = Path(tmp) / f"{i}.old", Path(tmp) / f"{i}.new"
            shutil.copy2(path, old)
            new.write_bytes(text.encode("utf-8"))
            shutil.copymode(path, new)
            staged[path] = (old, new)
        for path, text in originals.items():
            if read(path) != text:
                raise ValueError(f"{path} changed during the check, please retry")
        with ExitStack() as rollback:
            for path, (old, new) in staged.items():
                os.replace(new, path)
                rollback.callback(os.replace, old, path)
            rollback.pop_all()


def update(root, apply=False):
    originals, pins, changes = {}, {}, {}
    with TemporaryDirectory() as cwd:
        # Bound module discovery even when TMPDIR lives inside another module.
        (Path(cwd) / "go.mod").write_text("module mygo-check\n", encoding="ascii")
        for major, names in TRACKS.items():
            for name in names:
                path = root / name
                originals[path] = read(path)
                pins[path] = pin(cwd, path, originals[path], major)
                checksum = path.with_suffix(".sum")
                if name != BRIDGE or checksum.exists():
                    originals[checksum] = read(checksum)

        latest = upstream(cwd)
        for major, names in TRACKS.items():
            paths = [root / name for name in names]
            current = [pins[p] for p in paths]
            target = max([latest[major], *current], key=version_key)
            sums = download(cwd, target)
            print(f"MyGo v{major}: {', '.join(dict.fromkeys(current))} -> {target} (verified)")
            for path in paths:
                start, end = PIN.search(originals[path]).span(1)
                changes[path] = originals[path][:start] + target + originals[path][end:]
                checksum = path.with_suffix(".sum")
                if checksum in originals:
                    changes[checksum] = update_sum(originals[checksum], sums)

    changes = {p: text for p, text in changes.items() if text != originals[p]}
    if not changes:
        print("MyGo locks are up to date.")
    elif apply:
        apply_changes(root, originals, changes)
        print(f"Updated {len(changes)} lock files.")
    else:
        print(f"{len(changes)} lock files would change. Use --apply to update them.")


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__, allow_abbrev=False)
    parser.add_argument("--apply", action="store_true", help="write the verified versions and checksums")
    args = parser.parse_args()
    try:
        update(Path(__file__).resolve().parents[1], args.apply)
    except (OSError, ValueError, subprocess.SubprocessError) as error:
        sys.exit(f"MyGo update failed: {error}")
