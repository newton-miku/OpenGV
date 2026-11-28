"""Runtime-only assets and exact-origin policies for the public hosted viewer."""
import json

# Do not archive arbitrary files from the source directory (fixtures, reports,
# editor backups, or unpublished configuration must never become public).
ASSETS = (
    "index.html", "boot.js", "app.mjs", "protocol.mjs", "input.mjs",
    "session-view.mjs", "rtc-stats.mjs", "web-id-crypto.mjs",
    "desktop-launch.mjs", "video-quality.mjs", "style.css", "config.json",
)
API_ORIGIN = "https://ogv.hb.ddxnb.cn"
DEVICE_API = API_ORIGIN + "/v1/web-id/request"
PUBLIC_SIGNALS = ("ogv.hb.ddxnb.cn", "opengv.ddxnb.cn")
SOURCE_CONNECT = "connect-src 'self' wss: ws://127.0.0.1:* https://ogv.hb.ddxnb.cn http://127.0.0.1:*;"
HEADER_CONNECT = "connect-src 'self' wss://opengv.ddxnb.cn;"


def for_edgeone(source, header_template, signal_host):
    """Use only release inputs and restrict *both* CSP layers to the selected origins."""
    if set(source) != set(ASSETS) or signal_host not in PUBLIC_SIGNALS:
        raise ValueError("unexpected viewer assets or public signaling profile")
    if json.loads(source["config.json"]) != {"signalingUrl": ""}:
        raise ValueError("expected the unconfigured source viewer")
    signal = "wss://" + signal_host
    policy = "connect-src 'self' " + signal + " " + API_ORIGIN + ";"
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
    config = {"signalingUrl": signal + "/v1/viewer", "deviceApiUrl": DEVICE_API}
    result["config.json"] = json.dumps(config, separators=(",", ":")).encode("ascii")
    return result
