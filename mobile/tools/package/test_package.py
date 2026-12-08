"""Host-only unit checks for fail-closed gates; never compile a substitute AAR/APK."""
import unittest
import xml.etree.ElementTree as ET

from binding import ANDROID
from toolchain import MISSING, OUT, PROJECT, check_binding
from verify import PERMISSION, check_manifest


class PackageGuardTests(unittest.TestCase):
    def test_missing_aar_rejected_before_digest(self):
        never = OUT / "not-built-by-any-product-task.aar"
        self.assertFalse(never.exists())
        with self.assertRaisesRegex(ValueError, MISSING):
            check_binding(never, "")

    def test_real_source_manifest_scope(self):
        manifest = ET.parse(PROJECT / "app/src/main/AndroidManifest.xml").getroot()
        self.assertEqual([n.get(ANDROID + "name") for n in manifest if n.tag.startswith("uses-permission")], [PERMISSION])
        self.assertEqual([n.tag for n in manifest.find("application")], ["activity"])
        self.assertEqual(manifest.find("application").get(ANDROID + "allowBackup"), "false")
        self.assertEqual(manifest.find("application").get(ANDROID + "usesCleartextTraffic"), "false")

    def merged_manifest_for_checker_test(self):
        # XML fixture solely to test the verifier's rejection rules. Never used by the build or presented as a compiled manifest.
        xml = ET.parse(PROJECT / "app/src/main/AndroidManifest.xml").getroot()
        xml.set("package", "org.opengv.controller")
        ET.SubElement(xml, "uses-sdk", {ANDROID + "minSdkVersion": "29", ANDROID + "targetSdkVersion": "35"})
        app = xml.find("application")
        app.set(ANDROID + "debuggable", "true")
        app.set(ANDROID + "extractNativeLibs", "false")
        return xml

    def test_extra_permissions_deep_links_and_background_components_rejected(self):
        for case in ("extra_permission", "deep_link", "background_component", "cleartext", "backup"):
            with self.subTest(case=case):
                root = self.merged_manifest_for_checker_test()
                app = root.find("application")
                if case == "extra_permission":
                    ET.SubElement(root, "uses-permission-sdk-23", {ANDROID + "name": "android.permission.CAMERA"})
                elif case == "deep_link":
                    ET.SubElement(app.find("activity/intent-filter"), "data", {ANDROID + "scheme": "https"})
                elif case == "background_component":
                    ET.SubElement(app, "service", {ANDROID + "name": ".Unwanted"})
                else:
                    app.set(ANDROID + ("usesCleartextTraffic" if case == "cleartext" else "allowBackup"), "true")
                with self.assertRaises(ValueError):
                    check_manifest(ET.tostring(root))

    def test_accept_only_verified_config_shape(self):
        self.assertEqual(check_manifest(ET.tostring(self.merged_manifest_for_checker_test()))["permissions"], [PERMISSION])


if __name__ == "__main__":
    unittest.main()
