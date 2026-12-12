// Shell metadata for a single already-authorized capture source. No paths,
// process handles or screenshots are needed to obtain an application's icon.
#define WIN32_LEAN_AND_MEAN
#define NOMINMAX
#include <windows.h>
#include <dwmapi.h>
#include <algorithm>
#include <cstdint>
#include <cstring>

extern "C" int ogv_window_state(uintptr_t, uint32_t, uint32_t);
extern "C" int ogv_dpi_of_window(uintptr_t);

namespace {
bool resizable(HWND hwnd) {
    return (GetWindowLongPtrW(hwnd, GWL_STYLE) & WS_THICKFRAME) &&
           !IsZoomed(hwnd) && !IsIconic(hwnd) && IsWindowEnabled(hwnd);
}

int dpiFor(HWND hwnd) {
    int dpi = ogv_dpi_of_window((uintptr_t)hwnd);
    return dpi >= 48 && dpi <= 960 ? dpi : 96;
}

// A timed-out app cannot stall the capture worker. The returned icon is
// borrowed. Rendering against two backgrounds also handles legacy AND masks.
bool readIcon(HWND hwnd, uint8_t* rgba) {
    DWORD_PTR icon = 0;
    SendMessageTimeoutW(hwnd, WM_GETICON, ICON_BIG, 0, SMTO_ABORTIFHUNG | SMTO_BLOCK, 35, &icon);
    if (!icon) icon = GetClassLongPtrW(hwnd, GCLP_HICON);
    if (!icon) SendMessageTimeoutW(hwnd, WM_GETICON, ICON_SMALL, 0, SMTO_ABORTIFHUNG | SMTO_BLOCK, 35, &icon);
    if (!icon) icon = GetClassLongPtrW(hwnd, GCLP_HICONSM);
    if (!icon) return false;
    constexpr int side = 32, bytes = side*side*4;
    BITMAPINFO info{};
    info.bmiHeader.biSize = sizeof(BITMAPINFOHEADER);
    info.bmiHeader.biWidth = side;
    info.bmiHeader.biHeight = -2*side;
    info.bmiHeader.biPlanes = 1;
    info.bmiHeader.biBitCount = 32;
    HDC dc = CreateCompatibleDC(nullptr);
    if (!dc) return false;
    void* pixels = nullptr;
    HBITMAP dib = CreateDIBSection(dc, &info, DIB_RGB_COLORS, &pixels, nullptr, 0);
    bool ok = false;
    if (dib && pixels) {
        auto old = SelectObject(dc, dib);
        auto* bg = static_cast<uint8_t*>(pixels);
        std::memset(bg, 0, bytes);
        std::memset(bg+bytes, 255, bytes);
        if (DrawIconEx(dc, 0, 0, (HICON)icon, side, side, 0, nullptr, DI_NORMAL) &&
            DrawIconEx(dc, 0, side, (HICON)icon, side, side, 0, nullptr, DI_NORMAL)) {
            GdiFlush();
            for (int i = 0; i < bytes; i += 4) {
                const int a = std::clamp(255 + bg[i] - bg[bytes+i], 0, 255);
                for (int j = 0; j < 3; ++j) rgba[i+j] = std::min<int>(a, bg[i+2-j]);
                rgba[i+3] = uint8_t(a);
                ok |= a != 0;
            }
        }
        SelectObject(dc, old);
    }
    if (dib) DeleteObject(dib);
    DeleteDC(dc);
    return ok;
}
}

extern "C" int ogv_window_details(uintptr_t handle, uint32_t pid, uint32_t tid,
                                  uint16_t* title, uint8_t* icon, int* dpi, int* resize) {
    if (ogv_window_state(handle, pid, tid) != 1) return 0;
    HWND hwnd = (HWND)handle;
    *dpi = dpiFor(hwnd);
    *resize = resizable(hwnd);
    // Never send a synchronous message to another thread of our own process.
    if (pid == GetCurrentProcessId() && tid != GetCurrentThreadId()) return 1;
    int n = GetWindowTextW(hwnd, (wchar_t*)title, 256);
    if (n && title[n-1] >= 0xd800 && title[n-1] <= 0xdbff) title[n-1] = 0;
    bool hasIcon = icon && readIcon(hwnd, icon);
    return ogv_window_state(handle, pid, tid) == 1 ? (hasIcon ? 2 : 1) : 0;
}

// Resize the visible WGC rectangle, not the invisible DWM resize margins.
// Never move, activate, restore or maximize a target. Respect a local user's
// own resize loop, and refuse stale dimensions from a previous capture.
extern "C" int ogv_window_resize(uintptr_t handle, uint32_t pid, uint32_t tid,
                                 int frameW, int frameH, int dipW, int dipH) {
    HWND hwnd = (HWND)handle;
    if (dipW < 160 || dipW > 8192 || dipH < 100 || dipH > 8192 ||
        ogv_window_state(handle, pid, tid) != 1 || !resizable(hwnd)) return 0;
    GUITHREADINFO gui{};
    gui.cbSize = sizeof(gui);
    if (!GetGUIThreadInfo(tid, &gui) || (gui.flags & GUI_INMOVESIZE)) return 0;
    RECT outer{}, frame{};
    if (!GetWindowRect(hwnd, &outer)) return 0;
    if (FAILED(DwmGetWindowAttribute(hwnd, DWMWA_EXTENDED_FRAME_BOUNDS, &frame, sizeof(frame))) ||
        frame.right-frame.left != frameW || frame.bottom-frame.top != frameH) {
        frame = outer;
        if (frame.right-frame.left != frameW || frame.bottom-frame.top != frameH) return 0;
    }
    MONITORINFO monitor{};
    monitor.cbSize = sizeof(monitor);
    if (!GetMonitorInfoW(MonitorFromWindow(hwnd, MONITOR_DEFAULTTONULL), &monitor)) return 0;
    const int dpi = dpiFor(hwnd);
    int width = std::min<int>(monitor.rcWork.right - frame.left, MulDiv(dipW, dpi, 96));
    int height = std::min<int>(monitor.rcWork.bottom - frame.top, MulDiv(dipH, dpi, 96));
    if (width < 160 || height < 100 || width > 8192 || height > 8192 ||
        (width == frameW && height == frameH)) return 0;
    width += outer.right - outer.left - frameW;
    height += outer.bottom - outer.top - frameH;
    if (width <= 0 || height <= 0 || ogv_window_state(handle, pid, tid) != 1) return 0;
    return SetWindowPos(hwnd, nullptr, 0, 0, width, height, SWP_NOMOVE | SWP_NOACTIVATE |
        SWP_NOZORDER | SWP_NOOWNERZORDER | SWP_ASYNCWINDOWPOS) != 0;
}
