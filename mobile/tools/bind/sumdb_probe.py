"""Host-only integrity contrast: real Go verifies cached official module checksums and Merkle tiles."""
import hashlib
import json
import os
import subprocess
import sys
from pathlib import Path
from offline_sumdb import local_go_env, mirror

TARGET = "tile/8/1/x001/111.p/23"
MOBILE = "golang.org/x/mobile@v0.0.0-20261202152028-1141fba19917"
GATEWAY = "github.com/huin/goupnp@v1.3.0"

def run(supply, state, locks, mutate):
    # Fresh cache/module context per case so a saved go.sum cannot satisfy the lookup.
    if (state / "modcache").exists() or (state / "module/go.sum").exists():
        raise ValueError("integrity probe requires a fresh state")
    observations = []
    def observe(key, data, prefix):
        if key == TARGET and prefix:
            out = bytes([data[0] ^ 1]) + data[1:] if mutate else data
            observations.append((key, *prefix, hashlib.sha256(data).hexdigest(), hashlib.sha256(out).hexdigest()))
            return out
        return data
    with mirror(supply / "sumdb/sum.golang.org", observe) as url:
        env = dict(local_go_env(url), GOPROXY=supply.as_uri(), GOPATH=str(state / "gopath"),
                   GOMODCACHE=str(state / "modcache"), GOWORK="off", GOENV="off", GOTOOLCHAIN="local")
        for mod in (GATEWAY, MOBILE):
            p = subprocess.run(["go", "mod", "download", "-json", mod], cwd=state / "module",
                               env=env, stdout=subprocess.PIPE, stderr=subprocess.PIPE, text=True)
            output = p.stdout + p.stderr
            if mutate and observations:
                if p.returncode == 0 or "downloaded inconsistent tile" not in output or not observations:
                    raise AssertionError("did not see native Go Merkle rejection: " + output)
                print("TAMPER REJECTED", json.loads(p.stdout).get("Error") if p.stdout.strip() else p.stderr)
                break
            else:
                if p.returncode:
                    raise ValueError(output)
                data = json.loads(p.stdout)
                path, version = mod.rsplit("@", 1)
                if f"{path} {version} {data['Sum']}" not in locks or f"{path} {version}/go.mod {data['GoModSum']}" not in locks:
                    raise AssertionError("Go digests differ from pinned Android go.sum")
                print("VERIFIED", mod, data["Sum"], data["GoModSum"])
    if not observations:
        raise AssertionError("probe did not request historical partial tile")
    print("PREFIX", observations)

if __name__ == "__main__":
    proxy, isolated = map(Path, sys.argv[1:])
    locks = (Path(__file__).with_name("android.sum")).read_text().splitlines()
    run(proxy.resolve(), (isolated / "positive").resolve(), locks, False)
    run(proxy.resolve(), (isolated / "negative").resolve(), locks, True)
