"""Static release acceptance: exact runtime assets and per-profile destinations."""
import json
import unittest
from unittest.mock import patch
from html.parser import HTMLParser
from pathlib import Path
from hosted_viewer_assets import for_edgeone

ROOT = Path(__file__).resolve().parents[1]
ASSET_LIST = ROOT / "tools/hosted-invite-qa/viewer-assets.json"
HEADER = (ROOT / "deploy/hosted-invite/edgeone.example.json").read_text(encoding="utf-8")


class CSPs(HTMLParser):
    def __init__(self):
        super().__init__()
        self.values = []

    def handle_starttag(self, tag, attrs):
        a = dict(attrs)
        if tag == "meta" and a.get("http-equiv", "").lower() == "content-security-policy":
            self.values.append(a["content"])


@patch.dict("os.environ", OGV_ACCOUNT_URL="https://account.example.org",
            OGV_WEB_SIGNAL_HOST="signal.example.org", OGV_WEB_CDN_SIGNAL_HOST="account.example.org")
class ViewerPolicyTest(unittest.TestCase):
    def setUp(self):
        self.names = json.loads(ASSET_LIST.read_text(encoding="utf-8"))
        self.site = {name: (ROOT / "web/hosted-invite" / name).read_bytes() for name in self.names}

    def test_public_profiles_ship_all_modules_and_only_the_selected_origins(self):
        for domain in ("account.example.org", "signal.example.org"):
            with self.subTest(domain=domain):
                files = for_edgeone(self.site, HEADER, domain)
                self.assertEqual(set(files), set(self.names) | {"edgeone.json"})
                self.assertEqual(json.loads(files["config.json"]), {
                    "signalingUrl": "wss://" + domain + "/v1/viewer",
                    "deviceApiUrl": "https://account.example.org/v1/web-id/request",
                })
                meta = CSPs()
                meta.feed(files["index.html"].decode("utf-8"))
                headers = {h["key"]: h["value"] for r in json.loads(files["edgeone.json"])["headers"]
                           if r["source"] == "/*" for h in r["headers"]}
                self.assertEqual(len(meta.values), 1)
                for csp in (meta.values[0], headers["Content-Security-Policy"]):
                    directives = [d.strip().split() for d in csp.split(";") if d.strip()]
                    self.assertEqual([d[1:] for d in directives if d[0] == "connect-src"],
                                     [["'self'", "wss://" + domain, "https://account.example.org"]])
                    self.assertIn(["form-action", "'none'"], directives)
                self.assertEqual(headers["Cache-Control"], "no-store")
                self.assertEqual(headers["Referrer-Policy"], "no-referrer")
                for name in set(self.names) - {"config.json", "index.html"}:
                    self.assertEqual(files[name], self.site[name])

    def test_operator_values_cannot_add_csp_destinations(self):
        for host in ("", "ws://example.org", "example.org; connect-src *", "a.example.org/extra",
                     "*.example.org", "user@example.org", "example.org:443"):
            with self.subTest(host=host), patch.dict("os.environ", OGV_WEB_SIGNAL_HOST=host):
                with self.assertRaises(ValueError):
                    for_edgeone(self.site, HEADER, host)
        for origin in ("", "http://account.example.org", "https://account.example.org/path",
                       "https://user:pass@account.example.org", "https://account.example.org?x=1"):
            with self.subTest(origin=origin), patch.dict("os.environ", OGV_ACCOUNT_URL=origin):
                with self.assertRaises(ValueError):
                    for_edgeone(self.site, HEADER, "signal.example.org")

    def test_reject_missing_module_extra_member_unapproved_host_and_preconfigured_source(self):
        domain = "account.example.org"
        missing = dict(self.site); del missing["web-id-crypto.mjs"]
        for site, host in ((missing, domain), ({**self.site, "old.log": b"unpublished"}, domain),
                           (self.site, "example.invalid"),
                           ({**self.site, "config.json": b'{"signalingUrl":"wss://example.invalid"}'}, domain)):
            with self.assertRaises(ValueError):
                for_edgeone(site, HEADER, host)


if __name__ == "__main__":
    unittest.main()
