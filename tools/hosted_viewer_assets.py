"""Runtime-only assets and exact-origin policies for the public hosted viewer."""
import json
import os
import re

# Do not archive arbitrary files from the source directory (fixtures, reports,
# editor backups, or unpublished configuration must never become public).
ASSETS = (
    "index.html", "boot.js", "app.mjs", "protocol.mjs", "input.mjs",
    "session-view.mjs", "rtc-stats.mjs", "web-id-crypto.mjs",
    "desktop-launch.mjs", "video-quality.mjs", "style.css", "config.json",
)
SOURCE_CONNECT = "connect-src 'self' wss: ws://127.0.0.1:* http://127.0.0.1:*;"
HEADER_CONNECT = "connect-src 'self';"


def profiles():
    """Only operator-supplied DNS names may enter public packages."""
    return {"backend": os.environ.get("OGV_WEB_SIGNAL_HOST", ""),
            "free-cdn": os.environ.get("OGV_WEB_CDN_SIGNAL_HOST", "")}


def valid_host(host):
    if not isinstance(host, str) or not 1 <= len(host) <= 253:
        return False
    parts = host.split(".")
    return (len(parts) >= 2 and parts[-1].isalpha() and
            all(re.fullmatch(r"[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?", label)
                for label in parts))


def for_edgeone(source, header_template, signal_host):
    """Use only release inputs and restrict *both* CSP layers to the selected origins."""
    if set(source) != set(ASSETS) or signal_host not in profiles().values() or not valid_host(signal_host):
        raise ValueError("unexpected viewer assets or public signaling profile")
    if json.loads(source["config.json"]) != {"signalingUrl": ""}:
        raise ValueError("expected the unconfigured source viewer")
    api = os.environ.get("OGV_ACCOUNT_URL", "").removesuffix("/")
    if not api.startswith("https://") or not valid_host(api[8:]):
        raise ValueError("OGV_ACCOUNT_URL must be an HTTPS origin with a DNS hostname")
    signal = "wss://" + signal_host
    policy = "connect-src 'self' " + signal + " " + api + ";"
    result = dict(source)
    index = source["index.html"].decode("utf-8")
    if index.count(SOURCE_CONNECT) != 1:
        raise ValueError("unexpected viewer meta CSP")
    result["index.html"] = index.replace(SOURCE_CONNECT, policy).encode("utf-8")
    headers = json.loads(header_template)
    csps = [h for rule in headers["headers"] if rule["source"] == "/*"
            for h in rule["headers"] if h["key"] == "Content-Security-Policy"]
    if len(csps) != 1 or csps[0]["value"].count(HEADER_CONNECT) != 1:
        raise ValueError("unexpected EdgeOne header CSP")
    csps[0]["value"] = csps[0]["value"].replace(HEADER_CONNECT, policy)
    result["edgeone.json"] = (json.dumps(headers, ensure_ascii=True, indent=2) + "\n").encode("utf-8")
    config = {"signalingUrl": signal + "/v1/viewer", "deviceApiUrl": api + "/v1/web-id/request"}
    result["config.json"] = json.dumps(config, separators=(",", ":")).encode("ascii")
    return result
