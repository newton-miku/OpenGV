"""Read go list -deps -json from stdin; emit repo-relative target-selected files as JSON."""
import json
import sys
from pathlib import Path

def paths(stream, root):
    decoder = json.JSONDecoder()
    rest = stream.read().lstrip()
    files = set()
    packages = set()
    while rest:
        item, end = decoder.raw_decode(rest)
        rest = rest[end:].lstrip()
        mod = item.get("Module") or {}
        if mod.get("Main") or mod.get("Path") == "github.com/wlynxg/anet":
            rel = Path(item["Dir"]).relative_to(root)
            if rel.parts[0] not in {"mobile", "internal"}:
                raise ValueError(f"unexpected product package path: {rel}")
            packages.add(item["ImportPath"])
            for field in ("GoFiles", "CgoFiles", "CFiles", "CXXFiles", "HFiles", "FFiles", "MFiles", "SFiles", "SysoFiles", "SwigFiles", "SwigCXXFiles", "EmbedFiles"):
                for name in item.get(field, []):
                    path = rel / name
                    if path.is_absolute() or ".." in path.parts:
                        raise ValueError(f"unexpected package member: {path}")
                    files.add(path.as_posix())
    if not {"opengv/mobile/mobileapi", "opengv/internal/mobiledial", "opengv/internal/mobilelive", "github.com/wlynxg/anet"}.issubset(packages):
        raise ValueError("incomplete product transport source graph")
    return {"packages": sorted(packages), "files": sorted(files | {"mobile/androidnet/go.mod"})}

if __name__ == "__main__":
    print(json.dumps(paths(sys.stdin, Path.cwd()), sort_keys=True))
