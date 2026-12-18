"""Check and download MyGo for both clients. Only --apply changes the locks."""
import argparse
from contextlib import ExitStack
import json
import os
from pathlib import Path
import re
import shutil
import subprocess
import sys
from tempfile import TemporaryDirectory

MODULE = "github.com/egoist/mygo"
LOCKS = ("go.mod", "mobile/tools/bind/android.mod")
NUM = r"(0|[1-9][0-9]*)"
V1 = re.compile(rf"v1\.{NUM}\.{NUM}(?:-(alpha|beta|rc)\.{NUM})?")
PIN = re.compile(rf"(?m)^[ \t]*(?:require[ \t]+)?{re.escape(MODULE)}[ \t]+(\S+)")


def version_key(version):
    """Compare v1 tags numerically. Prefer final over RC, beta and alpha."""
    match = V1.fullmatch(version)
    if not match:
        raise ValueError(f"unsupported MyGo version {version!r}")
    minor, patch, pre, number = match.groups()
    return int(minor), int(patch), ("alpha", "beta", "rc", None).index(pre), int(number or 0)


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
    refs = run(cwd, "git", "ls-remote", "--tags", "--refs", f"https://{MODULE}.git", "refs/tags/v1.*")
    tags = set()
    for line in refs.splitlines():
        sha, ref = line.split(maxsplit=1)
        if not re.fullmatch(r"[0-9a-f]{40}", sha) or sha == "0" * 40:
            raise ValueError("invalid upstream Git hash")
        if ref.startswith("refs/tags/") and V1.fullmatch(tag := ref.removeprefix("refs/tags/")):
            if tag in tags:
                raise ValueError("duplicate MyGo tag")
            tags.add(tag)
    if not tags:
        raise ValueError("no supported v1 release tag found")
    return max(tags, key=version_key)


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


def pin(cwd, path, text):
    # Let Go validate the directive, but edit only its version token to avoid
    # reformatting unrelated requirements, comments or line endings.
    mod = json.loads(run(cwd, "go", "mod", "edit", "-json", str(path)))
    versions = [r["Version"] for r in mod.get("Require") or [] if r["Path"] == MODULE]
    if (len(versions) != 1 or PIN.findall(text) != versions or not V1.fullmatch(versions[0])
            or any(r["Old"]["Path"] == MODULE for r in mod.get("Replace") or [])):
        raise ValueError(f"expected one unmodified v1 MyGo requirement in {path}")
    excluded = {r["Version"] for r in mod.get("Exclude") or [] if r["Path"] == MODULE}
    return versions[0], excluded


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
    originals, pins, excluded, changes = {}, {}, {}, {}
    with TemporaryDirectory() as cwd:
        # Bound module discovery even when TMPDIR lives inside another module.
        (Path(cwd) / "go.mod").write_text("module mygo-check\n", encoding="ascii")
        for name in LOCKS:
            path = root / name
            originals[path] = read(path)
            pins[path], excluded[path] = pin(cwd, path, originals[path])
            checksum = path.with_suffix(".sum")
            originals[checksum] = read(checksum)

        target = max([upstream(cwd), *pins.values()], key=version_key)
        for path, versions in excluded.items():
            if target in versions:
                raise ValueError(f"MyGo {target} is excluded in {path}")
        sums = download(cwd, target)
        current = ', '.join(dict.fromkeys(pins.values()))
        print(f"MyGo: {current} -> {target} (verified)")
        for path in pins:
            start, end = PIN.search(originals[path]).span(1)
            changes[path] = originals[path][:start] + target + originals[path][end:]
            checksum = path.with_suffix(".sum")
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
