#define WIN32_LEAN_AND_MEAN
#include <windows.h>
#include <cstdint>
#include <cstdlib>

namespace {
RECT desktopBounds() {
    int x = GetSystemMetrics(SM_XVIRTUALSCREEN), y = GetSystemMetrics(SM_YVIRTUALSCREEN);
    return {x, y, x + GetSystemMetrics(SM_CXVIRTUALSCREEN), y + GetSystemMetrics(SM_CYVIRTUALSCREEN)};
}

// A raw device registration is process-wide. Never take one away from another
// component, and only remove a registration that still points to our window.
bool mouseRegisteredTo(HWND owner) {
    RAWINPUTDEVICE devices[32]{};
    UINT count = 32;
    UINT n = GetRegisteredRawInputDevices(devices, &count, sizeof(RAWINPUTDEVICE));
    if (n > 32) return false; // includes UINT(-1)
    for (UINT i = 0; i < n; ++i) {
        const auto& d = devices[i];
        if (d.usUsagePage == 1 && (d.usUsage == 2 || d.usUsage == 0))
            return owner && d.usUsage == 2 && d.hwndTarget == owner && !d.dwFlags;
    }
    return !owner;
}

void unregisterMouse() {
    RAWINPUTDEVICE remove{1, 2, RIDEV_REMOVE, nullptr};
    RegisterRawInputDevices(&remove, 1, sizeof(remove));
}

// The controller only has one live desktop. All accesses are on its UI thread.
HWND captureOwner = nullptr;
RECT capturePoint{};
}

// Host: a point-in-time observation, not a hook. Visible/suppressed cursors,
// unknown state and a foreground window on another monitor are not game hints.
extern "C" uintptr_t ogv_hidden_pointer(int x, int y, int w, int h, int* cx, int* cy, int* flags) {
    CURSORINFO info{sizeof(CURSORINFO)};
    if (!GetCursorInfo(&info) || (info.flags && (info.flags != CURSOR_SHOWING || info.hCursor))) return 0;
    HWND fg = GetForegroundWindow();
    RECT client{}, clip{}, screen{x, y, x + w, y + h};
    POINT origin{};
    if (!fg || fg == GetShellWindow() || !IsWindowVisible(fg) || IsIconic(fg) ||
        !GetClientRect(fg, &client) || !ClientToScreen(fg, &origin) || !GetClipCursor(&clip)) return 0;
    OffsetRect(&client, origin.x, origin.y);
    POINT center{(client.left + client.right) / 2, (client.top + client.bottom) / 2};
    if (!PtInRect(&screen, center) || !PtInRect(&screen, info.ptScreenPos) ||
        !PtInRect(&client, info.ptScreenPos) || fg != GetForegroundWindow()) return 0;
    const RECT full = desktopBounds();
    const bool confined = !EqualRect(&clip, &full) && !IsRectEmpty(&clip) &&
        clip.left >= client.left && clip.top >= client.top && clip.right <= client.right && clip.bottom <= client.bottom;
    const bool centered = labs(info.ptScreenPos.x - center.x) <= 3 && labs(info.ptScreenPos.y - center.y) <= 3;
    *cx = center.x - x;
    *cy = center.y - y;
    *flags = (confined ? 1 : 0) | (centered ? 2 : 0);
    return reinterpret_cast<uintptr_t>(fg);
}

// Controller: foreground mouse only. Keep legacy button/wheel messages for
// MyGo, and pin at the current pixel (no SetCursorPos/recenter messages).
extern "C" int ogv_start_mouse(uintptr_t window) {
    HWND h = reinterpret_cast<HWND>(window);
    POINT pt{};
    RECT old{}, full = desktopBounds();
    if (!h || captureOwner || h != GetForegroundWindow() || !GetCursorPos(&pt) ||
        GetAncestor(WindowFromPoint(pt), GA_ROOT) != h || !GetClipCursor(&old) ||
        !EqualRect(&old, &full) || !mouseRegisteredTo(nullptr)) return 0;
    RAWINPUTDEVICE mouse{1, 2, 0, h};
    if (!RegisterRawInputDevices(&mouse, 1, sizeof(mouse))) return 0;
    capturePoint = {pt.x, pt.y, pt.x + 1, pt.y + 1};
    if (GetForegroundWindow() != h || !ClipCursor(&capturePoint)) {
        unregisterMouse();
        return 0;
    }
    captureOwner = h;
    return 1;
}

extern "C" void ogv_stop_mouse(uintptr_t window) {
    HWND h = reinterpret_cast<HWND>(window);
    if (!h || captureOwner != h) return;
    captureOwner = nullptr;
    RECT clip{};
    if (GetClipCursor(&clip) && EqualRect(&clip, &capturePoint)) ClipCursor(nullptr);
    if (mouseRegisteredTo(h)) unregisterMouse();
}

// Called synchronously before DefSubclassProc consumes the WM_INPUT handle.
// Absolute tablet/virtual device coordinates must never be read as deltas.
extern "C" int ogv_raw_motion(uintptr_t window, uintptr_t handle, int* dx, int* dy) {
    HWND h = reinterpret_cast<HWND>(window);
    if (!h || h != captureOwner || h != GetForegroundWindow()) return -1;
    RAWINPUT raw{};
    UINT size = sizeof(raw);
    const UINT bytes = GetRawInputData(reinterpret_cast<HRAWINPUT>(handle), RID_INPUT, &raw, &size, sizeof(RAWINPUTHEADER));
    if (bytes == UINT(-1) || bytes < sizeof(RAWINPUTHEADER) + sizeof(RAWMOUSE) || bytes != raw.header.dwSize ||
        raw.header.dwType != RIM_TYPEMOUSE || GET_RAWINPUT_CODE_WPARAM(raw.header.wParam) != RIM_INPUT) return 0;
    if (raw.data.mouse.usFlags & MOUSE_MOVE_ABSOLUTE) return -1;
    *dx = raw.data.mouse.lLastX;
    *dy = raw.data.mouse.lLastY;
    return 1;
}
