"""Read-only loopback view of an official sparse Go checksum cache; never a signer."""
import os
import re
import subprocess
import sys
import threading
from contextlib import contextmanager
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path
from urllib.parse import unquote

# Hash tiles only (height 8); data tiles and all other endpoints are denied.
TILE = re.compile(r"tile/8/(?:0|[1-9][0-9]*)/(?:x[0-9]{3}/)*[0-9]{3}(?:[.]p/([1-9][0-9]{0,2}))?")
LOOKUP = re.compile(r"lookup/(?:[a-zA-Z0-9!~._+-]+/)*[a-zA-Z0-9!~._+-]+@[a-zA-Z0-9!~._+-]+")
HASH_SIZE, FULL = 32, 256

def read_record(root, key):
    if any(part in {"", ".", ".."} for part in key.split("/")):
        raise FileNotFoundError(key)
    tile = TILE.fullmatch(key)
    if not tile and not LOOKUP.fullmatch(key):
        raise FileNotFoundError(key)
    width = int(tile[1]) if tile and tile[1] else FULL
    if width > FULL or (width == FULL and tile and tile[1]):
        raise FileNotFoundError(key)
    p = (root / key).resolve()
    if not p.is_relative_to(root):
        raise FileNotFoundError(key)
    if p.is_file():
        data = p.read_bytes()
        if tile and len(data) != width * HASH_SIZE:
            raise ValueError("malformed official tile")
        return data, None
    if not tile or not tile[1]:
        raise FileNotFoundError(key)
    # Keep level and numeric tile index unchanged. Only truncate complete hashes.
    for larger_width in range(width + 1, FULL + 1):
        larger = p.parent.with_suffix("") if larger_width == FULL else p.with_name(str(larger_width))
        larger = larger.resolve()
        if not larger.is_relative_to(root) or not larger.is_file():
            continue
        data = larger.read_bytes()
        if len(data) != larger_width * HASH_SIZE:
            raise ValueError("malformed official source tile")
        return data[:width * HASH_SIZE], (larger.relative_to(root).as_posix(), width * HASH_SIZE)
    raise FileNotFoundError(key)

@contextmanager
def mirror(root, observe=None):
    root = root.resolve(strict=True)
    class Handler(BaseHTTPRequestHandler):
        def do_GET(self):
            key = unquote(self.path[1:])
            try:
                data, prefix = read_record(root, key)
                if observe is not None:
                    data = observe(key, data, prefix)
            except FileNotFoundError:
                self.send_error(404); return
            except (OSError, ValueError):
                self.send_error(500); return
            self.send_response(200)
            self.send_header("Content-Type", "application/octet-stream")
            self.send_header("Content-Length", str(len(data)))
            self.end_headers()
            self.wfile.write(data)
        def log_message(self, fmt, *args):
            pass
    class Server(ThreadingHTTPServer):
        # Go verifies many sibling tiles concurrently; the default accept backlog is only five.
        request_queue_size = 128
    with Server(("127.0.0.1", 0), Handler) as server:
        thread = threading.Thread(target=server.serve_forever, daemon=True)
        thread.start()
        try:
            yield "http://127.0.0.1:" + str(server.server_port)
        finally:
            server.shutdown(); thread.join()

def local_go_env(url):
    return dict(os.environ, GOSUMDB="sum.golang.org " + url, GONOSUMDB="none", GOPRIVATE="",
                HTTP_PROXY="", HTTPS_PROXY="", ALL_PROXY="", NO_PROXY="127.0.0.1",
                http_proxy="", https_proxy="", all_proxy="", no_proxy="127.0.0.1")

if __name__ == "__main__":
    # No response mutation hook is reachable from the build CLI.
    if len(sys.argv) < 3 or os.environ.get("GOPROXY") != "off":
        sys.exit("expected signed-cache path and offline compiler command")
    db = Path(sys.argv[1]).resolve(strict=True)
    if db.name != "sum.golang.org" or db.parent.name != "sumdb" or db.parent.parent.name != "download":
        sys.exit("expected official download/sumdb/sum.golang.org layout")
    with mirror(db) as url:
        env = local_go_env(url)
        # Generated go mod tidy reads tool-only .mod records that were not in the product graph.
        # Canonical one-entry file URL, never HTTP or direct fallback for modules.
        env["GOPROXY"] = db.parent.parent.as_uri()
        sys.exit(subprocess.run(sys.argv[2:], env=env, check=False).returncode)
