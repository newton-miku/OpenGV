"""Static release acceptance: exact runtime assets and per-profile destinations."""
import json
import unittest
from html.parser import HTMLParser
from pathlib import Path
from hosted_viewer_assets import for_edgeone

ROOT = Path(__file__).resolve().parents[1]
ASSET_LIST = ROOT / "tools/hosted-invite-qa/viewer-assets.json"
HEADER = (ROOT / "deploy/hosted-invite/edgeone.json").read_text(encoding="utf-8")


class CSPs(HTMLParser):
    def __init__(self):
        super().__init__()
        self.values = []

    def handle_starttag(self, tag, attrs):
        a = dict(attrs)
        if tag == "meta" and a.get("http-equiv", "").lower() == "content-security-policy":
            self.values.append(a["content"])


class ViewerPolicyTest(unittest.TestCase):
    def setUp(self):
        self.names = json.loads(ASSET_LIST.read_text(encoding="utf-8"))
        self.site = {name: (ROOT / "web/hosted-invite" / name).read_bytes() for name in self.names}

    def test_public_profiles_ship_all_modules_and_only_the_selected_origins(self):
        for domain in ("ogv.hb.ddxnb.cn", "opengv.ddxnb.cn"):
            with self.subTest(domain=domain):
                files = for_edgeone(self.site, HEADER, domain)
                self.assertEqual(set(files), set(self.names) | {"edgeone.json"})
                self.assertEqual(json.loads(files["config.json"]), {
                    "signalingUrl": "wss://" + domain + "/v1/viewer",
                    "deviceApiUrl": "https://ogv.hb.ddxnb.cn/v1/web-id/request",
                })
                meta = CSPs()
                meta.feed(files["index.html"].decode("utf-8"))
                headers = {h["key"]: h["value"] for r in json.loads(files["edgeone.json"])["headers"]
                           if r["source"] == "/*" for h in r["headers"]}
                self.assertEqual(len(meta.values), 1)
                for csp in (meta.values[0], headers["Content-Security-Policy"]):
                    directives = [d.strip().split() for d in csp.split(";") if d.strip()]
                    self.assertEqual([d[1:] for d in directives if d[0] == "connect-src"],
                                     [["'self'", "wss://" + domain, "https://ogv.hb.ddxnb.cn"]])
                    self.assertIn(["form-action", "'none'"], directives)
                self.assertEqual(headers["Cache-Control"], "no-store")
                self.assertEqual(headers["Referrer-Policy"], "no-referrer")
                for name in set(self.names) - {"config.json", "index.html"}:
                    self.assertEqual(files[name], self.site[name])

    def test_reject_missing_module_extra_member_unapproved_host_and_preconfigured_source(self):
        domain = "ogv.hb.ddxnb.cn"
        missing = dict(self.site); del missing["web-id-crypto.mjs"]
        for site, host in ((missing, domain), ({**self.site, "old.log": b"unpublished"}, domain),
                           (self.site, "example.invalid"),
                           ({**self.site, "config.json": b'{"signalingUrl":"wss://example.invalid"}'}, domain)):
            with self.assertRaises(ValueError):
                for_edgeone(site, HEADER, host)


if __name__ == "__main__":
    unittest.main()
