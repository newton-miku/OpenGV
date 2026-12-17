"""Offline updater tests. Only the local Go module file parser is invoked."""
from contextlib import redirect_stdout
from io import StringIO
import json
import os
from pathlib import Path
from tempfile import TemporaryDirectory
import unittest
from unittest.mock import patch

if __package__:
    from . import update_mygo as mygo
else:
    import update_mygo as mygo

SHA = "f94f6f9d7fe423624e20afbff6a03aef6726d762"
SNAPSHOT = "v0.11.2-0.20261213140746-f94f6f9d7fe4"
VIEWER = "internal/mygobridge/beta13.mod"
ANDROID = "mobile/tools/bind/android.mod"
MOD = mygo.MODULE
ZIP_SUM = "h1:" + "A" * 43 + "="
MOD_SUM = "h1:" + "E" * 43 + "="
LOCAL = mygo.run


class UpdateTest(unittest.TestCase):
    def setUp(self):
        temp = TemporaryDirectory()
        self.addCleanup(temp.cleanup)
        self.root = Path(temp.name).resolve()
        self.refs = f"{SHA}\trefs/heads/v0\n"
        self.tags("v0.11.1", "v1.0.0-beta.13", "v1.0.0-beta.9", "v2.0.0", "v0.99.0-beta.1")
        self.head = {"Version": SNAPSHOT, "Path": MOD, "Origin": {"Hash": SHA}}
        self.downloaded = []
        self.bad_viewer = {}
        for name in ("go.mod", mygo.BRIDGE, ANDROID, VIEWER):
            path = self.root / name
            path.parent.mkdir(parents=True, exist_ok=True)
            version = "v1.0.0-beta.9" if name == VIEWER else "v0.11.1"
            req = f"{MOD} {version}"
            if name == "go.mod":
                req = f"(\n\t{req} // keep\n\t{MOD}/opengvbridge v0.0.0\n)"
            path.write_bytes(f"module example\nrequire {req}\n".replace("\n", "\r\n").encode())
            if name != mygo.BRIDGE:
                path.with_suffix(".sum").write_text(
                    f"{MOD} {version} {MOD_SUM}\n{MOD}/other v1.2.3 {ZIP_SUM}\n", encoding="utf-8")
        fake = patch.object(mygo, "run", self.command)
        fake.start()
        self.addCleanup(fake.stop)

    def tags(self, *versions):
        self.refs += "".join(f"{SHA}\trefs/tags/{v}\n" for v in versions)

    def command(self, cwd, *args):
        self.assertNotEqual(Path(cwd), self.root)
        if args[:4] == ("go", "mod", "edit", "-json"):
            return LOCAL(cwd, *args)
        if args[0] == "git":
            self.assertEqual(args, ("git", "ls-remote", "--heads", "--tags", "--refs", f"https://{MOD}.git"))
            return self.refs
        if args[:2] == ("go", "list"):
            self.assertEqual(args, ("go", "list", "-m", "-json", f"{MOD}@{SHA}"))
            return json.dumps(self.head)
        self.assertEqual(args[:4], ("go", "mod", "download", "-json"))
        version = args[4].removeprefix(MOD + "@")
        self.downloaded.append(version)
        info = dict(Path=MOD, Version=version, Sum=ZIP_SUM, GoModSum=MOD_SUM)
        if version.startswith("v1."):
            info.update(self.bad_viewer)
        return json.dumps(info)

    def files(self):
        return {p: p.read_bytes() for p in self.root.rglob("*") if p.is_file()}

    def update(self, apply=True):
        with redirect_stdout(StringIO()):
            mygo.update(self.root, apply)

    def test_check_downloads_both_without_writing(self):
        before = self.files()
        self.update(apply=False)
        self.assertEqual(self.downloaded, [SNAPSHOT, "v1.0.0-beta.13"])
        self.assertEqual(self.files(), before)

    def test_apply_both_tracks_and_repeat(self):
        self.update()
        for name in ("go.mod", mygo.BRIDGE, ANDROID, VIEWER):
            path = self.root / name
            target = "v1.0.0-beta.13" if name == VIEWER else SNAPSHOT
            self.assertIn(f"{MOD} {target}", path.read_text())
            if name != mygo.BRIDGE:
                self.assertEqual(path.with_suffix(".sum").read_text(),
                                 f"{MOD} {target} {ZIP_SUM}\n{MOD} {target}/go.mod {MOD_SUM}\n"
                                 f"{MOD}/other v1.2.3 {ZIP_SUM}\n")
        self.assertIn(b" // keep\r\n\tgithub.com/egoist/mygo/opengvbridge", (self.root / "go.mod").read_bytes())
        self.assertFalse((self.root / mygo.BRIDGE).with_suffix(".sum").exists())
        with patch.object(mygo, "apply_changes") as write:
            self.update()
            write.assert_not_called()

    def test_stable_beats_same_patch_prerelease(self):
        self.tags("v0.11.2", "v1.0.0", "v1.0.0-beta.100", "v1.01.0", "v1.3.0-beta.04")
        self.update()
        self.assertEqual(self.downloaded, ["v0.11.2", "v1.0.0"])

    def test_tagged_branch_and_existing_bridge_sum(self):
        self.head["Version"] = "v0.11.1"
        self.tags("v0.11.3", "v1.0.0", "v1.1.0-beta.2")
        bridge_sum = (self.root / mygo.BRIDGE).with_suffix(".sum")
        bridge_sum.write_bytes((self.root / "go.sum").read_bytes())
        self.update()
        self.assertEqual(self.downloaded, ["v0.11.3", "v1.1.0-beta.2"])
        self.assertEqual(bridge_sum.read_bytes(), (self.root / "go.sum").read_bytes())

    def test_no_downgrade_even_if_android_is_ahead(self):
        for name, version in ((ANDROID, "v0.12.0"), (VIEWER, "v1.1.0")):
            (self.root / name).write_text(f"module example\nrequire {MOD} {version}\n")
        self.update()
        self.assertEqual(self.downloaded, ["v0.12.0", "v1.1.0"])
        self.assertIn("v0.12.0", (self.root / mygo.BRIDGE).read_text())

    def test_invalid_head_or_missing_track_fails_closed(self):
        before = self.files()
        for data in ({"Version": "v1.0.0"}, {"Path": "example.org/fake"}, {"Origin": {"Hash": "b" * 40}},
                     {"Version": SNAPSHOT[:-1] + "0"}, {"Version": SNAPSHOT.replace("1213", "1332")}):
            with self.subTest(data=data), patch.dict(self.head, data), self.assertRaises(ValueError):
                self.update()
        for self.refs in ("", "bad\trefs/heads/v0\n", f"{SHA}\trefs/heads/v0\n", self.refs * 2):
            with self.assertRaises(ValueError):
                self.update()
        self.assertEqual(self.files(), before)
        self.assertFalse(self.downloaded)

    def test_reject_wrong_or_ambiguous_existing_lock(self):
        for req in ("v1.0.0", "latest", f"v0.1.0\nrequire {MOD} v0.2.0", f"v0.1.0\nreplace {MOD} => ./local"):
            (self.root / ANDROID).write_text(f"module example\nrequire {MOD} {req}\n")
            with self.subTest(req=req), self.assertRaises(ValueError):
                self.update()
        self.assertFalse(self.downloaded)

    def test_bad_second_download_never_updates_first_track(self):
        before = self.files()
        for self.bad_viewer in ({"Error": "failed"}, {"Sum": "h1:bad"}, {"GoModSum": None},
                                {"Path": "example.org/fake"}, {"Version": "v1.0.0"}):
            with self.subTest(info=self.bad_viewer), self.assertRaises(ValueError):
                self.update()
            self.assertEqual(self.files(), before)

    def test_existing_checksum_cannot_be_overwritten(self):
        (self.root / "go.sum").write_text(f"{MOD} {SNAPSHOT} {MOD_SUM}\n")
        before = self.files()
        with self.assertRaisesRegex(ValueError, "checksum"):
            self.update()
        self.assertEqual(self.files(), before)

    def test_abort_if_files_changed_during_download(self):
        path = self.root / ANDROID
        before = self.files()
        before[path] += b"// concurrent edit\n"

        def download(cwd, version):
            path.write_bytes(before[path])
            return {version: ZIP_SUM, version + "/go.mod": MOD_SUM}

        with patch.object(mygo, "download", download), self.assertRaisesRegex(ValueError, "changed"):
            self.update()
        self.assertEqual(self.files(), before)

    def test_write_failure_rolls_back_both_tracks(self):
        replace = os.replace

        def fail_last(src, dst):
            if dst == (self.root / VIEWER).with_suffix(".sum"):
                raise PermissionError("busy")
            replace(src, dst)

        before = self.files()
        with patch.object(os, "replace", fail_last), self.assertRaises(PermissionError):
            self.update()
        self.assertEqual(self.files(), before)


if __name__ == "__main__":
    unittest.main()
