"""Explicit 2-module public supply step; Run manually, never as part of offline build."""
import json
import os
import subprocess
import sys
import urllib.request
from pathlib import Path
from offline_sumdb import local_go_env, mirror

# From immutable signed lookup records; neither modules nor expected h1 values are CLI inputs.
PINS = {
    ("golang.org/x/net", "v0.63.0"): ("h1:HCoTmNh9EpD1PpK8gBNFY4gcTY4N+KQEO8ylfIKqFJ0=", "h1:15JLg3IX1bLjHK264EZQEbIpTiR/KVLuo9CTRWd0pig="),
    ("golang.org/x/crypto", "v0.59.0"): ("h1:xS2jhqYbzNrpvkWP2YTDf4TJwBy3ykR03i8vFDxEc7c=", "h1:veDyUwATGs3c+vN3VfTbzViMGXeTBk3WyhBOkn+F/4U="),
}

def network_env():
    env = os.environ.copy()
    if env.get("GOPROXY") != "https://proxy.golang.org" or env.get("GOSUMDB") != "sum.golang.org https://sum.golang.org" or env.get("GONOSUMDB") != "none":
        raise SystemExit("unexpected Go trust configuration")
    # Preserve OS transport proxy support without changing Go TLS, sumdb, or module origin.
    for scheme, address in urllib.request.getproxies().items():
        if scheme.lower() in {"http", "https"}:
            env[scheme.upper() + "_PROXY"] = address
    return env

def verify(env):
    for name, version in PINS:
        p = subprocess.run(["go", "mod", "download", "-json", name + "@" + version], env=env,
                           stdout=subprocess.PIPE, stderr=subprocess.PIPE, text=True, timeout=120)
        if p.returncode != 0:
            raise SystemExit("official Go download failed for " + name + "@" + version + ": " + p.stdout + p.stderr)
        d = json.loads(p.stdout)
        if (d.get("Path"), d.get("Version"), d.get("Sum"), d.get("GoModSum")) != (name, version, *PINS[name, version]):
            raise SystemExit("signed module hash mismatch for " + name + "@" + version)
        print(name, version, d["Sum"], d["GoModSum"], flush=True)

if __name__ == "__main__":
    if sys.argv[1:] == ["official"]:
        verify(network_env())
    elif len(sys.argv) == 4 and sys.argv[1] == "local" and os.environ.get("GOPROXY") == "off":
        # Both inputs are purely local: verified module archive cache and preexisting immutable signed database.
        cache, db = (Path(arg).resolve(strict=True) for arg in sys.argv[2:])
        with mirror(db) as url:
            env = local_go_env(url)
            env["GOPROXY"] = cache.as_uri()
            verify(env)
    else:
        raise SystemExit("usage: verified-inputs.py official | local <file-proxy> <checksum-cache>")
