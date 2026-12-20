// Window sharing never samples the desktop. Each item is bound to a single HWND
// and owns its D3D device, independently of the desktop encoder's DXGI state.
#define WIN32_LEAN_AND_MEAN
#define NOMINMAX
#include <windows.h>
#include <dwmapi.h>
#include <stdint.h>
#include <algorithm>
#include <vector>
#include <memory>
#include <d3d11.h>
#include <roapi.h>
#include <winstring.h>
#include <wrl/client.h>
#if __has_include(<windows.graphics.capture.interop.h>) && __has_include(<windows.graphics.capture.h>)
// MinGW typedefs boolean and BYTE identically. Omit the unused duplicate
// IReference<BYTE> specialization from windows.foundation.h.
#define ____FIReference_1_BYTE_INTERFACE_DEFINED__
#include <windows.graphics.capture.h>
#include <windows.graphics.capture.interop.h>
#endif

namespace {
// Return 1 for a visible, non-minimized window, 2 when minimized, 0 if
// unavailable. The enumeration's PID and thread must still own this handle.
int target(HWND h, DWORD pid, DWORD tid) {
    DWORD actual = 0, cloaked = 0, affinity = 0;
    if (!h || !pid || !tid || GetWindowThreadProcessId(h, &actual) != tid || actual != pid ||
        !IsWindowVisible(h) || GetAncestor(h, GA_ROOT) != h ||
        (GetWindowLongPtrW(h, GWL_EXSTYLE) & WS_EX_TOOLWINDOW) ||
        FAILED(DwmGetWindowAttribute(h, DWMWA_CLOAKED, &cloaked, sizeof(cloaked))) || cloaked ||
        (GetWindowDisplayAffinity(h, &affinity) && affinity != WDA_NONE)) return 0;
    return IsIconic(h) ? 2 : 1;
}

bool frameRect(HWND hwnd, int w, int h, RECT& r) {
    // WGC may use DWM's visible frame or the full outer rectangle. Never
    // project a click or a caret against a stale size during a resize.
    if (SUCCEEDED(DwmGetWindowAttribute(hwnd, DWMWA_EXTENDED_FRAME_BOUNDS, &r, sizeof(r))) &&
        r.right-r.left == w && r.bottom-r.top == h) return true;
    return GetWindowRect(hwnd, &r) && r.right-r.left == w && r.bottom-r.top == h;
}
}

extern "C" int ogv_window_state(uintptr_t h, uint32_t pid, uint32_t tid) {
    return target((HWND)h, pid, tid);
}

// Only expose geometry of a standard caret in this foreground window. Never
// query the focused control's text, return a handle, or send cursor pixels.
extern "C" int ogv_window_hints(uintptr_t handle, uint32_t pid, uint32_t tid, int w, int h,
                                int* x, int* y, int* height) {
    HWND hwnd = (HWND)handle;
    RECT r{};
    if (GetForegroundWindow() != hwnd || target(hwnd, pid, tid) != 1 || !frameRect(hwnd, w, h, r)) return 0;
    GUITHREADINFO info{sizeof(GUITHREADINFO)};
    if (GetGUIThreadInfo(tid, &info) && info.hwndCaret && GetAncestor(info.hwndCaret, GA_ROOT) == hwnd) {
        POINT top{info.rcCaret.left, info.rcCaret.top}, bottom{info.rcCaret.left, info.rcCaret.bottom};
        if (ClientToScreen(info.hwndCaret, &top) && ClientToScreen(info.hwndCaret, &bottom) &&
            PtInRect(&r, top) && bottom.y > top.y && bottom.y <= r.bottom) {
            *x = top.x - r.left;
            *y = top.y - r.top;
            *height = bottom.y - top.y;
        }
    }
    CURSORINFO cursor{sizeof(CURSORINFO)};
    if (!GetCursorInfo(&cursor) || !(cursor.flags & CURSOR_SHOWING) || !cursor.hCursor ||
        !PtInRect(&r, cursor.ptScreenPos) || GetAncestor(WindowFromPoint(cursor.ptScreenPos), GA_ROOT) != hwnd) return 0;
    // Indices are proto.AppCursor*. Unknown/custom cursors use the local arrow.
    static const HCURSOR cursors[] = {
        LoadCursor(nullptr, IDC_ARROW), LoadCursor(nullptr, IDC_IBEAM), LoadCursor(nullptr, IDC_HAND),
        LoadCursor(nullptr, IDC_SIZEALL), LoadCursor(nullptr, IDC_SIZEWE), LoadCursor(nullptr, IDC_SIZENS),
        LoadCursor(nullptr, IDC_SIZENWSE), LoadCursor(nullptr, IDC_SIZENESW), LoadCursor(nullptr, IDC_NO),
        LoadCursor(nullptr, IDC_CROSS), LoadCursor(nullptr, IDC_WAIT), LoadCursor(nullptr, IDC_APPSTARTING),
        LoadCursor(nullptr, IDC_HELP)
    };
    for (int i = 0; i < int(sizeof(cursors)/sizeof(*cursors)); ++i)
        if (cursor.hCursor == cursors[i]) return i;
    return 0;
}

// Never activate on hover and never click through an occluding window. Position
// against DWM's visible frame (GetWindowRect includes invisible resize borders).
extern "C" int ogv_window_point(uintptr_t handle, uint32_t pid, uint32_t tid, int w, int h,
                                int x, int y, int activate, int keyboard) {
    HWND hwnd = (HWND)handle;
    if (target(hwnd, pid, tid) != 1) return 0;
    if (activate && GetForegroundWindow() != hwnd) SetForegroundWindow(hwnd);
    if (GetForegroundWindow() != hwnd) return 0;
    RECT r{};
    if (!frameRect(hwnd, w, h, r)) return 0;
    if (keyboard) {
        // Never activate a target for a text commit. A modal dialog or
        // focus transfer invalidates the original click.
        GUITHREADINFO info{sizeof(GUITHREADINFO)};
        return GetGUIThreadInfo(tid, &info) && info.hwndFocus &&
               GetAncestor(info.hwndFocus, GA_ROOT) == hwnd && GetForegroundWindow() == hwnd;
    }
    POINT pt{r.left + MulDiv(x, w-1, 65535), r.top + MulDiv(y, h-1, 65535)};
    if (GetAncestor(WindowFromPoint(pt), GA_ROOT) != hwnd || !SetCursorPos(pt.x, pt.y)) return 0;
    POINT current{};
    return GetCursorPos(&current) && current.x == pt.x && current.y == pt.y && GetForegroundWindow() == hwnd;
}

#ifdef __IGraphicsCaptureItemInterop_INTERFACE_DEFINED__
// MinGW does not currently ship windows.graphics.directx.direct3d11.interop.h.
// Keep the COM interface externally linked: its implementation lives in Windows.
struct SurfaceAccess : IUnknown { virtual HRESULT STDMETHODCALLTYPE GetInterface(REFIID, void**) = 0; };
namespace {
using Microsoft::WRL::ComPtr;
namespace G = ABI::Windows::Graphics;
namespace GC = G::Capture;
namespace D = G::DirectX::Direct3D11;
using G::SizeInt32;
constexpr auto format = G::DirectX::DirectXPixelFormat_B8G8R8A8UIntNormalized;
constexpr GUID surfaceAccessID{0xa9b3d012,0x3df2,0x4ee3,{0xb8,0xd1,0x86,0x95,0xf4,0x57,0xd3,0xc1}};

template<class T> HRESULT factory(const wchar_t* name, ComPtr<T>& result) {
    HSTRING str{};
    HRESULT hr = WindowsCreateString(name, (UINT32)wcslen(name), &str);
    if (FAILED(hr)) return hr;
    hr = RoGetActivationFactory(str, __uuidof(T), (void**)result.GetAddressOf());
    WindowsDeleteString(str);
    return SUCCEEDED(hr) && !result ? E_POINTER : hr;
}
template<class T> void dispose(ComPtr<T>& object) {
    if (!object) return;
    ComPtr<ABI::Windows::Foundation::IClosable> closable;
    if (SUCCEEDED(object.As(&closable))) closable->Close();
    object.Reset();
}
bool valid(SizeInt32 s) {
    return s.Width > 0 && s.Height > 0 && s.Width <= 8192 && s.Height <= 8192 &&
           int64_t(s.Width)*s.Height <= 16*1024*1024;
}
struct WindowStream {
    ComPtr<ID3D11Device> device;
    ComPtr<ID3D11DeviceContext> context;
    ComPtr<D::IDirect3DDevice> winrt;
    ComPtr<GC::IGraphicsCaptureItem> item;
    ComPtr<GC::IDirect3D11CaptureFramePool> pool;
    ComPtr<GC::IGraphicsCaptureSession> session;
    ComPtr<ID3D11Texture2D> staging;
    SizeInt32 size{};
    std::vector<uint8_t> rgba;
    ~WindowStream() { dispose(session); dispose(pool); dispose(winrt); }
    HRESULT open(HWND hwnd, const char*& stage) {
        ComPtr<IGraphicsCaptureItemInterop> interop;
        ComPtr<GC::IDirect3D11CaptureFramePoolStatics2> pools;
        stage = "capture item factory";
        HRESULT hr = factory(L"Windows.Graphics.Capture.GraphicsCaptureItem", interop);
        if (FAILED(hr)) return hr;
        stage = "frame pool factory";
        if (FAILED(hr = factory(L"Windows.Graphics.Capture.Direct3D11CaptureFramePool", pools))) return hr;
        stage = "CreateForWindow";
        if (FAILED(hr = interop->CreateForWindow(hwnd, IID_PPV_ARGS(item.GetAddressOf())))) return hr;
        stage = "capture item size";
        if (FAILED(hr = item->get_Size(&size))) return hr;
        if (!valid(size)) return E_INVALIDARG;
        ComPtr<IDXGIDevice> dxgi;
        ComPtr<IInspectable> bridge;
        using Wrap = HRESULT (WINAPI*)(IDXGIDevice*, IInspectable**);
        stage = "D3D11 device";
        auto wrap = (Wrap)GetProcAddress(GetModuleHandleW(L"d3d11.dll"), "CreateDirect3D11DeviceFromDXGIDevice");
        if (!wrap) return HRESULT_FROM_WIN32(ERROR_PROC_NOT_FOUND);
        if (FAILED(hr = D3D11CreateDevice(nullptr, D3D_DRIVER_TYPE_HARDWARE, nullptr,
            D3D11_CREATE_DEVICE_BGRA_SUPPORT, nullptr, 0, D3D11_SDK_VERSION, &device, nullptr, &context))) return hr;
        stage = "WinRT D3D11 bridge";
        if (FAILED(hr = device.As(&dxgi)) || FAILED(hr = wrap(dxgi.Get(), &bridge)) ||
            FAILED(hr = bridge.As(&winrt))) return hr;
        stage = "CreateFreeThreaded";
        if (FAILED(hr = pools->CreateFreeThreaded(winrt.Get(), format, 2, size, &pool))) return hr;
        stage = "CreateCaptureSession";
        if (FAILED(hr = pool->CreateCaptureSession(item.Get(), &session))) return hr;
#ifdef ____x_ABI_CWindows_CGraphics_CCapture_CIGraphicsCaptureSession2_INTERFACE_DEFINED__
        // Prefer the immediate local cursor over a second cursor baked into
        // delayed JPEG frames. Older Windows builds can still start capture.
        ComPtr<GC::IGraphicsCaptureSession2> options;
        if (SUCCEEDED(session.As(&options))) options->put_IsCursorCaptureEnabled(false);
#endif
        stage = "StartCapture";
        return session->StartCapture();
    }
    int read(int limit, int* width, int* height, uint8_t** data) {
        ComPtr<GC::IDirect3D11CaptureFrame> frame;
        if (FAILED(pool->TryGetNextFrame(&frame))) return -1;
        SizeInt32 s{};
        if (FAILED(frame ? frame->get_ContentSize(&s) : item->get_Size(&s)) || !valid(s)) return -1;
        if (s.Width != size.Width || s.Height != size.Height) {
            dispose(frame);
            staging.Reset();
            size = s;
            return SUCCEEDED(pool->Recreate(winrt.Get(), format, 2, size)) ? 0 : -1;
        }
        if (!frame) return 0;
        ComPtr<D::IDirect3DSurface> surface;
        ComPtr<SurfaceAccess> access;
        ComPtr<ID3D11Texture2D> texture;
        if (FAILED(frame->get_Surface(&surface)) || !surface ||
            FAILED(surface->QueryInterface(surfaceAccessID, (void**)access.GetAddressOf())) || !access ||
            FAILED(access->GetInterface(IID_PPV_ARGS(texture.GetAddressOf())))) return -1;
        D3D11_TEXTURE2D_DESC desc{};
        texture->GetDesc(&desc);
        if (desc.Format != DXGI_FORMAT_B8G8R8A8_UNORM) return -1;
        // During a resize, WGC can deliver a surface from the previous pool.
        // Never read undefined pixels outside ContentSize or use a clipped frame.
        if (desc.Width < (UINT)s.Width || desc.Height < (UINT)s.Height) return 0;
        desc.Width = s.Width;
        desc.Height = s.Height;
        if (!staging) {
            desc.Usage = D3D11_USAGE_STAGING;
            desc.BindFlags = desc.MiscFlags = 0;
            desc.CPUAccessFlags = D3D11_CPU_ACCESS_READ;
            if (FAILED(device->CreateTexture2D(&desc, nullptr, &staging))) return -1;
        }
        D3D11_BOX region{0, 0, 0, desc.Width, desc.Height, 1};
        context->CopySubresourceRegion(staging.Get(), 0, 0, 0, 0, texture.Get(), 0, &region);
        int edge = std::max({limit, s.Width, s.Height});
        int w = std::max(1, MulDiv(s.Width, limit, edge)), h = std::max(1, MulDiv(s.Height, limit, edge));
        rgba.resize(size_t(w)*h*4);
        D3D11_MAPPED_SUBRESOURCE map{};
        if (FAILED(context->Map(staging.Get(), 0, D3D11_MAP_READ, 0, &map))) return -1;
        for (int y=0; y<h; ++y) {
            const auto* src = (const uint8_t*)map.pData + size_t(y*s.Height/h)*map.RowPitch;
            auto* dst = rgba.data()+size_t(y)*w*4;
            for (int x=0; x<w; ++x, dst+=4) {
                auto px = src + 4*(x*s.Width/w);
                dst[0]=px[2]; dst[1]=px[1]; dst[2]=px[0]; dst[3]=255;
            }
        }
        context->Unmap(staging.Get(), 0);
        *width=w; *height=h; *data=rgba.data();
        return 1;
    }
};
}
extern "C" int ogv_window_supported() {
    if (FAILED(RoInitialize(RO_INIT_MULTITHREADED))) return 0;
    boolean supported = false;
    {
        ComPtr<GC::IGraphicsCaptureSessionStatics> statics;
        ComPtr<IGraphicsCaptureItemInterop> interop;
        if (SUCCEEDED(factory(L"Windows.Graphics.Capture.GraphicsCaptureSession", statics)) &&
            SUCCEEDED(factory(L"Windows.Graphics.Capture.GraphicsCaptureItem", interop))) statics->IsSupported(&supported);
    }
    RoUninitialize();
    return supported;
}
extern "C" void* ogv_window_open(uintptr_t handle, const char** stage, int32_t* code) {
    *stage = "RoInitialize";
    *code = RoInitialize(RO_INIT_MULTITHREADED);
    if (FAILED(*code)) return nullptr;
    try {
        auto stream = std::make_unique<WindowStream>();
        *code = stream->open((HWND)handle, *stage);
        if (SUCCEEDED(*code)) return stream.release();
    } catch (...) { *code = E_FAIL; }
    RoUninitialize();
    return nullptr;
}
extern "C" int ogv_window_read(void* stream, int limit, int* w, int* h, int* sw, int* sh, uint8_t** data) {
    auto& capture = *(WindowStream*)stream;
    try {
        int rc = capture.read(limit, w, h, data);
        *sw = capture.size.Width; *sh = capture.size.Height;
        return rc;
    } catch (...) { return -1; }
}
extern "C" void ogv_window_close(void* stream) { delete (WindowStream*)stream; RoUninitialize(); }
#else
// Older MinGW builds retain normal desktop sharing without advertising WGC.
extern "C" int ogv_window_supported() { return 0; }
extern "C" void* ogv_window_open(uintptr_t, const char** stage, int32_t* code) {
    *stage = "WGC headers unavailable"; *code = E_NOTIMPL; return nullptr;
}
extern "C" int ogv_window_read(void*, int, int*, int*, int*, int*, uint8_t**) { return -1; }
extern "C" void ogv_window_close(void*) {}
#endif
