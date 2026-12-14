"""Cross-build the Go core and exercise the local C ABI with an isolated LAN peer."""
import ctypes as c
import json
import os
from pathlib import Path
import platform
import socket
import struct
import subprocess
import sys
import tempfile
import time

ROOT = Path(__file__).resolve().parents[2]


class Frame(c.Structure):
    _fields_ = ([(field, c.c_int64) for field in ("epoch", "pts", "width", "height")] +
                [("key", c.c_int32)] +
                [(field, c.c_void_p) for field in ("sample", "sps", "pps")] +
                [(field, c.c_size_t) for field in ("sample_len", "sps_len", "pps_len")])


def pictures(peer, word, handle, frame, free, ack):
    # Header fixtures from internal/mobilelive/fixture_test.go. No real decoder.
    sps = bytes.fromhex("6742001e25a0a37ab4")
    pps = bytes.fromhex("68290e3c80")
    idr = bytes.fromhex("65b2c0")
    prefix = bytes.fromhex("000001")
    au = bytes(1) + prefix + sps + prefix + pps + prefix + idr
    peer.sendall(struct.pack("<9I", 8, 1, 0, 0, 0, 158, 92, 0, 1) + bytes(32))
    assert word() == 9 and word() == 0
    with socket.socket(type=socket.SOCK_DGRAM) as video, socket.socket(type=socket.SOCK_DGRAM) as audio:
        for sock in (video, audio):
            sock.bind(("127.0.0.1", 0))
            sock.settimeout(5)
        binding = os.urandom(32)
        peer.sendall(struct.pack("<8I", 2, video.getsockname()[1], audio.getsockname()[1],
                                 158, 92, 30, 4000, 37) + binding + struct.pack("<2I", 7, 0))
        data, target = video.recvfrom(64)
        assert data == b"V" + binding
        for seq, fmt in enumerate((0, 1)):
            video.sendto(struct.pack("<5H", 0x564f, seq, 0, 1, len(au)) + au, target)
            deadline = time.monotonic() + 3
            while not (raw := frame(handle, fmt)):
                assert time.monotonic() < deadline, "timeout waiting for native sample"
                time.sleep(.005)
            try:
                f = Frame.from_address(raw)
                assert (f.width, f.height, f.key) == (158, 92, 1)
                assert c.string_at(f.sample, f.sample_len) == (struct.pack(">I", len(idr)) + idr if fmt else au)
                for ptr, size, nal in ((f.sps, f.sps_len, sps), (f.pps, f.pps_len, pps)):
                    assert c.string_at(ptr, size) == (nal if fmt else bytes(1) + prefix + nal)
                epoch, pts = f.epoch, f.pts
                assert not ack(handle, epoch, pts, 2)
                assert ack(handle, epoch, pts, 1)
            finally:
                free(raw)
            assert not ack(handle, epoch + 1, pts, 2)
            assert ack(handle, epoch, pts, 2)
            assert not ack(handle, epoch, pts, 2)


def smoke(lib):
    def bind(name, result, *args):
        f = getattr(lib, "OGV" + name)
        f.argtypes, f.restype = args, result
        return f

    ptr, handle, string = c.c_void_p, c.c_uint64, c.c_char_p
    start = bind("OpenViewer", handle, string, string, string)
    close = bind("CloseViewer", None, handle)
    status = bind("Status", ptr, handle)
    release = bind("FreeStatus", None, ptr)
    frame = bind("NextFrame", ptr, handle, c.c_int)
    free = bind("FreeFrame", None, ptr)
    ack = bind("Acknowledge", c.c_int, handle, c.c_int64, c.c_int64, c.c_int)
    assert not start(None, None, None)
    assert not start(b"127.0.0.1", b"", None)
    free(None)
    release(None)
    with socket.socket() as server:
        server.bind(("127.0.0.1", 0))
        server.listen()
        server.settimeout(5)
        addr = ("127.0.0.1:%d" % server.getsockname()[1]).encode()
        h = start(addr, b"fixture", "平板".encode())
        assert h
        try:
            with server.accept()[0] as peer, peer.makefile("rb") as stream:
                peer.settimeout(5)
                def word():
                    return struct.unpack("<I", stream.read(4))[0]

                assert word() == 35 and word() > 0  # watch-only, never a control hello
                peer.sendall(struct.pack("<III", 36, 20, 2))
                assert word() == 21 and word() == 7 and stream.read(7) == b"fixture"
                peer.sendall(struct.pack("<II", 20, 0))
                assert word() == 31
                identity = json.loads(stream.read(word()))
                assert identity["deviceName"] == "平板" and identity["mediaBindingV1"]
                assert not identity.get("smartMouseV1") and not identity.get("gameLayoutV1")
                raw = status(h)
                try:
                    assert raw and b"fixture" not in c.string_at(raw)
                    json.loads(c.string_at(raw))
                finally:
                    release(raw)
                assert not frame(h, 0) and not frame(h, 1)
                assert not ack(h, 1, 1, 2)
                pictures(peer, word, h, frame, free, ack)
        finally:
            close(h)
        close(h)
        assert not status(h) and not frame(h, 1)
    print("PASS native watch-only negotiation, both frame formats, ownership and stale handles")


def main():
    if not __debug__:
        raise RuntimeError("run without -O")
    for osname, arch in (("darwin", "arm64"), ("darwin", "amd64"),
                         ("ios", "arm64"), ("ios", "amd64"), ("linux", "arm64")):
        tags = ["-tags", "openharmony"] if osname == "linux" else []
        subprocess.run(["go", "build", *tags, "./mobile/mobileapi"], cwd=ROOT, check=True,
                       env=dict(os.environ, GOOS=osname, GOARCH=arch, CGO_ENABLED="0"))
        print("PASS shared core", osname, arch, *tags, flush=True)
    suffix = {"Windows": ".dll", "Darwin": ".dylib"}.get(platform.system(), ".so")
    with tempfile.TemporaryDirectory() as tmp:
        library = Path(tmp) / ("viewer" + suffix)
        subprocess.run(["go", "build", "-tags", "ogvnative", "-buildmode=c-shared",
                        "-o", library, "./mobile/native"], cwd=ROOT, check=True,
                       env=dict(os.environ, CGO_ENABLED="1"))
        header = library.with_suffix(".h")
        header.rename(Path(tmp) / "OGVViewer.h")
        adapter = Path(tmp) / ("adapter.exe" if os.name == "nt" else "adapter")
        subprocess.run([os.environ.get("CXX", "c++"), "-std=c++17", "-Wall", "-Wextra",
                        "-I", tmp, "-I", "mobile/native", "mobile/native/tests/viewer_test.cpp",
                        "-o", adapter], cwd=ROOT, check=True)
        subprocess.run([adapter], check=True)
        print("PASS C++ decoder ownership and late callbacks")
        # Windows keeps loaded libraries locked until process exit.
        subprocess.run([sys.executable, __file__, library], check=True)


if __name__ == "__main__":
    if len(sys.argv) == 1:
        main()
    else:
        smoke(c.CDLL(sys.argv[1]))
