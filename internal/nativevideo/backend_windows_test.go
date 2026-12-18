//go:build windows && cgo

package nativevideo

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

func TestBackendInvalidWindow(t *testing.T) {
	b, err := openBackend(0)
	if err == nil || b != nil || errors.Is(err, ErrShared) || errors.Is(err, ErrBusy) || errors.Is(err, ErrOccluded) {
		t.Fatalf("openBackend(0) = %v, %v", b, err)
	}
}

func TestBackendClosed(t *testing.T) {
	b := &backend{}
	b.close()
	b.close()
	f := Frame{Width: 1, Height: 1, RGBA: make([]byte, 4), OnDrawn: func() { t.Fatal("unexpected draw") }}
	if err := b.draw(f, 0); err == nil {
		t.Fatal("closed backend accepted a frame")
	}
}

// A private, never-shown window. Do not capture or activate any desktop.
func TestBackendSyntheticWindow(t *testing.T) {
	if os.Getenv("OGV_TEST_NATIVE_VIDEO") != "1" {
		t.Skip("set OGV_TEST_NATIVE_VIDEO=1 to exercise DirectComposition")
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	user := windows.NewLazySystemDLL("user32.dll")
	class, err := windows.UTF16PtrFromString("STATIC")
	if err != nil {
		t.Fatal(err)
	}
	const noActivate, noRedirect, popup = 0x08000000, 0x00200000, 0x80000000
	hwnd, _, winErr := user.NewProc("CreateWindowExW").Call(noActivate|noRedirect,
		uintptr(unsafe.Pointer(class)), 0, popup, 0, 0, 96, 72, 0, 0, 0, 0)
	runtime.KeepAlive(class)
	if hwnd == 0 {
		t.Fatal(winErr)
	}
	defer user.NewProc("DestroyWindow").Call(hwnd)
	b, err := openBackend(hwnd)
	if err != nil {
		t.Fatal(err)
	}
	defer b.close()
	drawn := 0
	f := Frame{Width: 4, Height: 2, NV12: []byte{16, 16, 235, 235, 16, 16, 235, 235, 128, 128, 128, 128},
		OnDrawn: func() { drawn++ }, OnPresented: func() { t.Error("backend invoked owner callback") }}
	if err := b.draw(f, 72); !errors.Is(err, ErrOccluded) || drawn != 0 {
		t.Fatalf("fully inset: %v, draws %d", err, drawn)
	}
	draw := func(top int) {
		t.Helper()
		deadline := time.Now().Add(time.Second)
		before := drawn
		for {
			err := b.draw(f, top)
			if drawn != before+1 {
				t.Fatalf("OnDrawn count %d, want %d, draw returned %v", drawn, before+1, err)
			}
			if err == nil {
				return
			}
			if !errors.Is(err, ErrBusy) || time.Now().After(deadline) {
				t.Fatal(err)
			}
			before = drawn
			time.Sleep(time.Millisecond)
		}
	}
	draw(12)
	resize := func(width, height uintptr) {
		t.Helper()
		const noMoveNoZOrderNoActivate = 0x0002 | 0x0004 | 0x0010
		if ok, _, err := user.NewProc("SetWindowPos").Call(hwnd, 0, 0, 0, width, height, noMoveNoZOrderNoActivate); ok == 0 {
			t.Fatal(err)
		}
	}
	resize(0, 48)
	if err := b.draw(f, 0); !errors.Is(err, ErrOccluded) {
		t.Fatalf("empty client: %v", err)
	}
	resize(65, 49)
	if err := b.draw(f, 49); !errors.Is(err, ErrOccluded) {
		t.Fatalf("title covers entire client: %v", err)
	}
	f.Scale, f.DPI = Original, 1.5
	draw(0)
	f.NV12, f.RGBA, f.Scale = nil, make([]byte, 32), Cover
	draw(9)
	f.Scale = Stretch
	draw(9)

	// A live event is not a DXGI resource. The caller must still own it.
	event, err := windows.CreateEvent(nil, 0, 0, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer windows.CloseHandle(event)
	before := drawn
	f.RGBA, f.Handle, f.TextureID = nil, uintptr(event), 1
	if err := b.draw(f, 9); !errors.Is(err, ErrShared) || drawn != before {
		t.Fatalf("bad shared handle: %v, draws %d", err, drawn-before)
	}
	if err := windows.SetEvent(event); err != nil {
		t.Fatalf("caller lost its handle: %v", err)
	}
	b.close()
	// Rebind the same HWND from a dedicated thread while the owner pumps
	// synchronous window messages. All media calls stay on the new thread.
	done := make(chan error, 1)
	go func() {
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		again, err := openBackend(hwnd)
		if err == nil {
			err = again.draw(Frame{Width: 1, Height: 1, RGBA: []byte{255, 0, 0, 255}}, 0)
			again.close()
		}
		done <- err
	}()
	poll := user.NewProc("PeekMessageW")
	var msg [8]uintptr // space for MSG, including its private field
	deadline := time.After(5 * time.Second)
	for {
		select {
		case err := <-done:
			if err != nil {
				t.Fatalf("reopen on worker thread: %v", err)
			}
			return
		case <-deadline:
			t.Fatal("worker did not finish")
		default:
			poll.Call(uintptr(unsafe.Pointer(&msg)), hwnd, 0, 0, 0)
			time.Sleep(time.Millisecond)
		}
	}
}

// Compile against the exact backend in isolation, so no readback hooks or
// synthetic decoder code end up in the production binary.
func TestBackendPixels(t *testing.T) {
	if os.Getenv("OGV_TEST_NATIVE_VIDEO") != "1" {
		t.Skip("set OGV_TEST_NATIVE_VIDEO=1 to exercise D3D11 pixel readback")
	}
	cxx := os.Getenv("CXX")
	if cxx == "" {
		cxx = "g++"
	}
	exe := filepath.Join(t.TempDir(), "video-pixels.exe")
	build := exec.CommandContext(t.Context(), cxx, "-std=c++17", "-O2", "-x", "c++", "-", "-o", exe,
		"-ld3d11", "-ldxgi", "-ldcomp", "-ld3dcompiler_47", "-luser32", "-lole32")
	build.Stdin = strings.NewReader(backendPixelFixture)
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("building fixture: %v\n%s", err, out)
	}
	for _, driver := range []string{"warp", "hardware"} {
		t.Run(driver, func(t *testing.T) {
			out, err := exec.CommandContext(t.Context(), exe, driver).CombinedOutput()
			if err != nil {
				t.Fatalf("%v\n%s", err, out)
			}
		})
	}
}

const backendPixelFixture = `
#include "backend_windows.cpp"
#include <cstdio>
#include <cstdlib>
#include <vector>

#define EXPECT(c) do { if (!(c)) { fprintf(stderr, "line %d: %s\n", __LINE__, #c); exit(1); } } while (0)
void ok(Result r) {
    if (r.status) {
        fprintf(stderr, "status %d: %s (0x%08x)\n", r.status, r.operation ? r.operation : "", r.code);
        exit(1);
    }
}

void present(ogv_video_backend& b) {
    for (int i = 0; i < 100; ++i) {
        Result r = b.present();
        if (r.status != OGV_VIDEO_BUSY) { ok(r); return; }
        Sleep(2);
    }
    EXPECT(false);
}

void drawShared(ogv_video_backend& b, const Frame& f) {
    for (int i = 0; i < 100; ++i) {
        Result r = b.draw(f, nullptr);
        if (r.status != OGV_VIDEO_BUSY) { ok(r); return; }
        Sleep(2);
    }
    EXPECT(false);
}

// Read the backend's private BGRA buffer before Present. No desktop access.
void pixel(ogv_video_backend& b, UINT x, UINT y, int r, int g, int blue) {
    ComPtr<ID3D11Texture2D> back, tmp;
    EXPECT(b.chain->GetBuffer(0, IID_PPV_ARGS(back.GetAddressOf())) == S_OK);
    D3D11_TEXTURE2D_DESC d{};
    back->GetDesc(&d);
    EXPECT(d.Width == 8 && d.Height == 8);
    d.Width = d.Height = 1;
    d.BindFlags = d.MiscFlags = 0;
    d.Usage = D3D11_USAGE_STAGING;
    d.CPUAccessFlags = D3D11_CPU_ACCESS_READ;
    EXPECT(b.device->CreateTexture2D(&d, nullptr, &tmp) == S_OK);
    D3D11_BOX box{x, y, 0, x+1, y+1, 1};
    b.ctx->CopySubresourceRegion(tmp.Get(), 0, 0, 0, 0, back.Get(), 0, &box);
    D3D11_MAPPED_SUBRESOURCE map{};
    EXPECT(b.ctx->Map(tmp.Get(), 0, D3D11_MAP_READ, 0, &map) == S_OK);
    auto p = static_cast<const BYTE*>(map.pData);
    if (abs(r-p[2]) > 1 || abs(g-p[1]) > 1 || abs(blue-p[0]) > 1 || p[3] != 255) {
        fprintf(stderr, "(%u,%u): got %d,%d,%d,%d, want %d,%d,%d,255\n",
                x,y,p[2],p[1],p[0],p[3],r,g,blue);
        exit(1);
    }
    b.ctx->Unmap(tmp.Get(), 0);
}

void cpu(ogv_video_backend& b) {
    Frame f{8,4,3,OGV_CONTAIN,1,1};
    BYTE rgba[8*4*4]{};
    for (int i = 0; i < 32; ++i) {
        rgba[4*i] = 20*(i%8);
        rgba[4*i+1] = 10 + 20*(i/8);
        rgba[4*i+2] = 50;
    }
    ok(b.draw(f, rgba));
    EXPECT(b.top == 3);
    pixel(b, 4,1, 0,0,0);
    pixel(b, 0,2, 0,10,50);
    pixel(b, 7,5, 140,70,50);
    pixel(b, 4,6, 0,0,0);
    present(b);
    f.scale = OGV_COVER;
    ok(b.draw(f, rgba));
    pixel(b, 0,0, 35,10,50);
    pixel(b, 7,7, 105,70,50);
    present(b);
    f.scale = OGV_STRETCH;
    ok(b.draw(f, rgba));
    pixel(b, 0,0, 0,10,50);
    pixel(b, 7,7, 140,70,50);
    present(b);
    f.scale = OGV_ORIGINAL;
    f.dpi = 1.5f;
    ok(b.draw(f, rgba));
    pixel(b, 4,0, 0,0,0);
    pixel(b, 0,1, 23,10,50);
    pixel(b, 7,6, 117,70,50);
    pixel(b, 4,7, 0,0,0);
    present(b);
    for (auto size : {std::pair<UINT,UINT>{8,4}, {1280,4}, {8,578}}) {
        f.width = size.first; f.height = size.second;
        f.rgba = 0; f.scale = OGV_STRETCH;
        const UINT y = f.width * f.height;
        std::vector<BYTE> nv(y * 3 / 2, 128);
        for (UINT i = y; i < nv.size(); i += 2) {
            nv[i] = 96; nv[i+1] = 176;
        }
        ok(b.draw(f, nv.data()));
        if (y == 32) pixel(b, 4,4, 207,104,66);
        else pixel(b, 4,4, 216,112,63);
        present(b);
    }
}

void shared(ogv_video_backend& b) {
    ComPtr<ID3D11Device> dev;
    ComPtr<ID3D11DeviceContext> ctx;
    EXPECT(D3D11CreateDevice(nullptr, D3D_DRIVER_TYPE_HARDWARE, nullptr,
        D3D11_CREATE_DEVICE_BGRA_SUPPORT, nullptr, 0, D3D11_SDK_VERSION, &dev, nullptr, &ctx) == S_OK);
    D3D11_TEXTURE2D_DESC d{};
    d.Width = d.Height = 8; d.MipLevels = d.ArraySize = d.SampleDesc.Count = 1;
    d.Format = DXGI_FORMAT_B8G8R8A8_UNORM;
    d.BindFlags = D3D11_BIND_RENDER_TARGET | D3D11_BIND_SHADER_RESOURCE;
    d.MiscFlags = D3D11_RESOURCE_MISC_SHARED_NTHANDLE | D3D11_RESOURCE_MISC_SHARED_KEYEDMUTEX;
    ComPtr<ID3D11Texture2D> tex;
    ComPtr<IDXGIKeyedMutex> mutex;
    ComPtr<IDXGIResource1> res;
    EXPECT(dev->CreateTexture2D(&d, nullptr, &tex) == S_OK);
    EXPECT(tex.As(&mutex) == S_OK && tex.As(&res) == S_OK);
    HANDLE h, dup;
    EXPECT(res->CreateSharedHandle(nullptr, DXGI_SHARED_RESOURCE_READ | DXGI_SHARED_RESOURCE_WRITE, nullptr, &h) == S_OK);
    EXPECT(DuplicateHandle(GetCurrentProcess(), h, GetCurrentProcess(), &dup, 0, FALSE, DUPLICATE_SAME_ACCESS));
    // sequence is the renderer-owned identity of a picture. The handle and
    // decoder slot ID can remain unchanged across successive pictures.
    Frame f{8,8,3,OGV_CONTAIN,1,0,uintptr_t(h),uint64_t(1)<<62,1};
    EXPECT(mutex->AcquireSync(0, 500) == S_OK);
    EXPECT(b.draw(f, nullptr).status == OGV_VIDEO_BUSY);
    UINT colors[64];
    std::fill_n(colors, 64, 0x00ff0000u);
    ctx->UpdateSubresource(tex.Get(), 0, nullptr, colors, 32, 0);
    EXPECT(mutex->ReleaseSync(0) == S_OK);
    drawShared(b, f);
    pixel(b, 2,2, 255,0,0);
    present(b);

    EXPECT(mutex->AcquireSync(0, 500) == S_OK);
    std::fill_n(colors, 64, 0x000000ffu);
    ctx->UpdateSubresource(tex.Get(), 0, nullptr, colors, 32, 0);
    f.scale = OGV_ORIGINAL; f.dpi = 1.5f;
    ok(b.draw(f, nullptr)); // redraw A while the producer owns the slot
    pixel(b, 2,2, 255,0,0);
    present(b);

    // B is busy. C has the exact same handle value and slot as A. Keep the
    // handle open to reproduce reuse deterministically on every Windows run.
    Frame other = f;
    other.sequence = 2;
    other.handle = uintptr_t(dup);
    EXPECT(b.draw(other, nullptr).status == OGV_VIDEO_BUSY);
    EXPECT(mutex->ReleaseSync(0) == S_OK);
    f.sequence = 3;
    drawShared(b, f);
    pixel(b, 2,2, 0,0,255);
    // Before a successful Present the producer may already have taken
    // its slot back. Reuse the pending snapshot only for the same frame.
    EXPECT(mutex->AcquireSync(0, 500) == S_OK);
    Frame different = f;
    different.sequence = 4;
    EXPECT(b.draw(different, nullptr).status == OGV_VIDEO_BUSY);
    ok(b.draw(f, nullptr));
    EXPECT(mutex->ReleaseSync(0) == S_OK);
    pixel(b, 2,2, 0,0,255);
    present(b);

    f.handle = uintptr_t(dup); // fresh handle, same texture ID and view
    f.sequence = 5;
    f.width = 6;
    EXPECT(b.draw(f, nullptr).status == OGV_VIDEO_SHARED);
    f.width = 8;
    drawShared(b, f);
    pixel(b, 2,2, 0,0,255);
    present(b);
    // An unassigned sequence cannot identify a picture, even on a retry.
    f.sequence = 0;
    drawShared(b, f);
    present(b);
    EXPECT(mutex->AcquireSync(0, 500) == S_OK);
    EXPECT(b.draw(f, nullptr).status == OGV_VIDEO_BUSY);
    EXPECT(mutex->ReleaseSync(0) == S_OK);
    EXPECT(b.next == 1);
    EXPECT(!b.color.texture && !b.chroma.texture);
    // The decoder can keep running across a switch to CPU readback.
    Frame cpuFrame{8,8,3,OGV_CONTAIN,1,1};
    ok(b.draw(cpuFrame, reinterpret_cast<const BYTE*>(colors)));
    pixel(b, 2,2, 255,0,0);
    present(b);
    EXPECT(!b.cache[0].view && !b.displayed.view && !b.staging.view);
    drawShared(b, f);
    pixel(b, 2,2, 0,0,255);
    present(b);
    EXPECT(CloseHandle(h) && CloseHandle(dup));
}

int main(int argc, char** argv) {
    bool hw = argc == 2 && !strcmp(argv[1], "hardware");
    HWND w = CreateWindowExW(WS_EX_NOACTIVATE | WS_EX_NOREDIRECTIONBITMAP, L"STATIC", L"",
                              WS_POPUP, 0, 0, 8, 11, nullptr, nullptr, nullptr, nullptr);
    EXPECT(w);
    {
        ogv_video_backend b;
        ok(b.init(w, hw ? D3D_DRIVER_TYPE_HARDWARE : D3D_DRIVER_TYPE_WARP));
        ComPtr<IDCompositionTarget> upper;
        EXPECT(b.composition->CreateTargetForHwnd(w, TRUE, &upper) == S_OK);
        cpu(b);
        if (hw) shared(b);
    }
    EXPECT(DestroyWindow(w));
}
`
