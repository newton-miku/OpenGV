
// OpenGV Windows 输入/显示/剪贴板 原生层（cgo）
#define WIN32_LEAN_AND_MEAN
#include <windows.h>
#include <cstdint>
#include <cstring>
#include <cstdlib>
#include <string>
#include <dwmapi.h>
#include "window_catalog.h"

namespace {

RECT gRect{0, 0, 0, 0};
HSYNTHETICPOINTERDEVICE gTouch = nullptr;
bool gTouchTried = false;
volatile LONG gInputRejected = 0;

struct WindowEnumContext {
    OgvWindow* out;
    int max;
    int count;
};

BOOL CALLBACK collectShareableWindow(HWND hwnd, LPARAM value) {
    auto* ctx = reinterpret_cast<WindowEnumContext*>(value);
    if (!ctx || !ctx->out || ctx->count >= ctx->max) return FALSE;
    if (!IsWindow(hwnd) || !IsWindowVisible(hwnd) || GetAncestor(hwnd, GA_ROOT) != hwnd) return TRUE;

    const LONG_PTR exStyle = GetWindowLongPtrW(hwnd, GWL_EXSTYLE);
    if (exStyle & WS_EX_TOOLWINDOW) return TRUE;

    wchar_t className[128]{};
    const int classLen = GetClassNameW(hwnd, className, (int)(sizeof(className) / sizeof(className[0])));
    if (classLen <= 0 ||
        lstrcmpW(className, L"Progman") == 0 ||
        lstrcmpW(className, L"WorkerW") == 0 ||
        lstrcmpW(className, L"Shell_TrayWnd") == 0 ||
        lstrcmpW(className, L"Shell_SecondaryTrayWnd") == 0) return TRUE;

    DWORD cloaked = 0, affinity = 0, pid = 0;
    const DWORD tid = GetWindowThreadProcessId(hwnd, &pid);
    // GetWindowText sends WM_GETTEXT synchronously inside our own process.
    // Never wait for a different GUI thread (it may be joining this worker).
    if (!tid || !pid || (pid == GetCurrentProcessId() && tid != GetCurrentThreadId()) ||
        FAILED(DwmGetWindowAttribute(hwnd, DWMWA_CLOAKED, &cloaked, sizeof(cloaked))) ||
        cloaked || (GetWindowDisplayAffinity(hwnd, &affinity) && affinity != WDA_NONE)) return TRUE;

    wchar_t title[256]{};
    const int titleLen = GetWindowTextW(hwnd, title, (int)(sizeof(title) / sizeof(title[0])));
    if (titleLen <= 0) return TRUE;
    if (titleLen >= 255 && title[254] >= 0xD800 && title[254] <= 0xDBFF) title[254] = 0;

    RECT bounds{};
    if (!GetWindowRect(hwnd, &bounds)) return TRUE;
    const int64_t width = (int64_t)bounds.right - bounds.left;
    const int64_t height = (int64_t)bounds.bottom - bounds.top;
    if (width <= 0 || height <= 0 || width > 32768 || height > 32768) return TRUE;

    DWORD check = 0;
    if (GetWindowThreadProcessId(hwnd, &check) != tid || check != pid) return TRUE;

    OgvWindow& row = ctx->out[ctx->count++];
    row.hwnd = reinterpret_cast<uintptr_t>(hwnd);
    row.pid = pid;
    row.tid = tid;
    row.left = bounds.left;
    row.top = bounds.top;
    row.right = bounds.right;
    row.bottom = bounds.bottom;
    row.flags = IsIconic(hwnd) ? 1u : 0u;
    for (int i = 0; i < 255 && title[i] != 0; ++i) row.title[i] = (uint16_t)title[i];
    row.title[255] = 0;
    return ctx->count < ctx->max;
}

// Count incomplete calls, not characters or individual key transitions. A full
// return does not establish that the target application handled the input.
void sendInputs(INPUT* inputs, UINT count) {
    if (SendInput(count, inputs, sizeof(INPUT)) != count) {
        InterlockedIncrement(&gInputRejected);
    }
}

void sendInput(INPUT& in) {
    sendInputs(&in, 1);
}

void toVirtual(int x, int y, int* ox, int* oy) {
    const int vx = GetSystemMetrics(SM_XVIRTUALSCREEN);
    const int vy = GetSystemMetrics(SM_YVIRTUALSCREEN);
    const int vw = GetSystemMetrics(SM_CXVIRTUALSCREEN);
    const int vh = GetSystemMetrics(SM_CYVIRTUALSCREEN);
    *ox = (int)(((double)(x - vx) * 65535.0) / (vw > 1 ? vw - 1 : 1));
    *oy = (int)(((double)(y - vy) * 65535.0) / (vh > 1 ? vh - 1 : 1));
}

}  // namespace

extern "C" {

// Snapshot visible top-level app windows without activating, restoring or
// capturing them. HWND values are host-local and must never be trusted as a
// remotely supplied target identifier.
int ogv_enum_shareable_windows(OgvWindow* out, int max) {
    if (!out || max <= 0) return 0;
    std::memset(out, 0, sizeof(OgvWindow) * (size_t)max);
    WindowEnumContext ctx{out, max, 0};
    EnumWindows(collectShareableWindow, reinterpret_cast<LPARAM>(&ctx));
    return ctx.count;
}

// 发送安全注意序列。SendSAS 只对拥有 SeTcbPrivilege 的进程生效（以系统服务
// 运行时可用）；普通用户进程调用会失败，调用方必须据此提示用户。
__declspec(dllexport) int ogv_send_sas(void) {
    typedef BOOL (WINAPI *PFN_SendSAS)(BOOL);
    static PFN_SendSAS fn = nullptr;
    static bool tried = false;
    if (!tried) {
        tried = true;
        HMODULE sas = LoadLibraryW(L"sas.dll");
        if (sas) fn = (PFN_SendSAS)GetProcAddress(sas, "SendSAS");
    }
    if (!fn) return 0;
    return fn(FALSE) ? 1 : 0;
}

// 把本机光标移到窗口客户区中心，供相对鼠标模式在画面内循环移动。
__declspec(dllexport) void ogv_center_cursor(uintptr_t hwnd) {
    HWND h = (HWND)hwnd;
    RECT r;
    if (!h || !GetClientRect(h, &r)) return;
    POINT p;
    p.x = (r.right - r.left) / 2;
    p.y = (r.bottom - r.top) / 2;
    if (!ClientToScreen(h, &p)) return;
    SetCursorPos(p.x, p.y);
}

// 尽早设置 DPI 感知（PER_MONITOR_AWARE_V2）。返回 GetLastError：0 表示成功。
__declspec(dllexport) int ogv_set_dpi_aware(void) {
    SetLastError(0);
    HMODULE u = GetModuleHandleW(L"user32.dll");
    typedef BOOL (WINAPI *PFN_Ctx)(void*);
    PFN_Ctx f = (PFN_Ctx)GetProcAddress(u, "SetProcessDpiAwarenessContext");
    BOOL ok = FALSE;
    if (f) ok = f((void*)-4);
    if (!ok) {
        HMODULE sh = LoadLibraryW(L"shcore.dll");
        if (sh) {
            typedef HRESULT (WINAPI *PFN_Sh)(int);
            PFN_Sh g = (PFN_Sh)GetProcAddress(sh, "SetProcessDpiAwareness");
            if (g) { g(2); ok = TRUE; }
        }
    }
    if (!ok) SetProcessDPIAware();
    return (int)GetLastError();
}

__declspec(dllexport) int ogv_dpi_of_window(uintptr_t hwnd) {
    HMODULE u = GetModuleHandleW(L"user32.dll");
    typedef UINT (WINAPI *PFN_Gdw)(HWND);
    PFN_Gdw f = (PFN_Gdw)GetProcAddress(u, "GetDpiForWindow");
    return f ? (int)f((HWND)hwnd) : 0;
}

// 全局内存句柄加锁，返回可直接在 Go 侧切片使用的地址。
__declspec(dllexport) void* ogv_global_lock(uintptr_t handle) { return GlobalLock((HGLOBAL)handle); }

__declspec(dllexport) void ogv_win_init(void) {
    SetProcessDpiAwarenessContext((DPI_AWARENESS_CONTEXT)-4);  // PER_MONITOR_AWARE_V2
    SetThreadExecutionState(ES_CONTINUOUS | ES_DISPLAY_REQUIRED | ES_SYSTEM_REQUIRED);
}

__declspec(dllexport) void ogv_set_rect(int l, int t, int r, int b) {
    gRect.left = l; gRect.top = t; gRect.right = r; gRect.bottom = b;
}

// Process-wide count of incomplete SendInput calls (32-bit, wrapping).
__declspec(dllexport) int ogv_input_rejected(void) {
    return (int)InterlockedCompareExchange(&gInputRejected, 0, 0);
}

// 归一化绝对坐标（0..65535）映射到被推流的显示器矩形
__declspec(dllexport) void ogv_mouse_abs(int nx, int ny) {
    const int w = gRect.right - gRect.left, h = gRect.bottom - gRect.top;
    if (w <= 0 || h <= 0) return;
    int x = gRect.left + (int)((double)nx * (w - 1) / 65535.0);
    int y = gRect.top + (int)((double)ny * (h - 1) / 65535.0);
    int ax = 0, ay = 0;
    toVirtual(x, y, &ax, &ay);
    INPUT in{};
    in.type = INPUT_MOUSE;
    in.mi.dx = ax; in.mi.dy = ay;
    in.mi.dwFlags = MOUSEEVENTF_MOVE | MOUSEEVENTF_ABSOLUTE | MOUSEEVENTF_VIRTUALDESK;
    sendInput(in);
}

__declspec(dllexport) void ogv_mouse_rel(int dx, int dy) {
    INPUT in{};
    in.type = INPUT_MOUSE;
    in.mi.dx = dx; in.mi.dy = dy;
    in.mi.dwFlags = MOUSEEVENTF_MOVE;
    sendInput(in);
}

__declspec(dllexport) void ogv_mouse_btn(int idx, int down) {
    INPUT in{};
    in.type = INPUT_MOUSE;
    switch (idx) {
    case 1: in.mi.dwFlags = down ? MOUSEEVENTF_LEFTDOWN : MOUSEEVENTF_LEFTUP; break;
    case 2: in.mi.dwFlags = down ? MOUSEEVENTF_RIGHTDOWN : MOUSEEVENTF_RIGHTUP; break;
    case 3: in.mi.dwFlags = down ? MOUSEEVENTF_MIDDLEDOWN : MOUSEEVENTF_MIDDLEUP; break;
    case 4: in.mi.dwFlags = down ? MOUSEEVENTF_XDOWN : MOUSEEVENTF_XUP; in.mi.mouseData = XBUTTON1; break;
    case 5: in.mi.dwFlags = down ? MOUSEEVENTF_XDOWN : MOUSEEVENTF_XUP; in.mi.mouseData = XBUTTON2; break;
    default: return;
    }
    sendInput(in);
}

__declspec(dllexport) void ogv_mouse_wheel(int delta) {
    INPUT in{};
    in.type = INPUT_MOUSE;
    in.mi.dwFlags = MOUSEEVENTF_WHEEL;
    in.mi.mouseData = (DWORD)delta;
    sendInput(in);
}

__declspec(dllexport) void ogv_key(int vk, int scan, int down, int ext) {
    INPUT in{};
    in.type = INPUT_KEYBOARD;
    in.ki.wVk = (WORD)(scan ? 0 : vk);
    in.ki.wScan = (WORD)scan;
    in.ki.dwFlags = (scan ? KEYEVENTF_SCANCODE : 0) | (down ? 0 : KEYEVENTF_KEYUP) | (ext ? KEYEVENTF_EXTENDEDKEY : 0);
    sendInput(in);
}

// 以 KEYEVENTF_UNICODE 注入文本：每个 UTF-16 码元一对按下/抬起，全部装进同一次
// SendInput。中文按码元原样交给系统；emoji 的 surrogate pair 两个码元相邻送入，
// 由系统合成一个字符。
__declspec(dllexport) void ogv_key_unicode(const uint16_t* units, int n) {
    if (units == nullptr || n <= 0) return;
    INPUT* in = (INPUT*)calloc((size_t)n * 2, sizeof(INPUT));
    if (in == nullptr) return;
    for (int i = 0; i < n; i++) {
        in[i * 2].type = INPUT_KEYBOARD;
        in[i * 2].ki.wScan = units[i];
        in[i * 2].ki.dwFlags = KEYEVENTF_UNICODE;
        in[i * 2 + 1].type = INPUT_KEYBOARD;
        in[i * 2 + 1].ki.wScan = units[i];
        in[i * 2 + 1].ki.dwFlags = KEYEVENTF_UNICODE | KEYEVENTF_KEYUP;
    }
    sendInputs(in, static_cast<UINT>(n) * 2u);
    free(in);
}

__declspec(dllexport) int ogv_touch_init(void) {
    if (gTouchTried) return gTouch != nullptr;
    gTouchTried = true;
    gTouch = CreateSyntheticPointerDevice(PT_TOUCH, 10, POINTER_FEEDBACK_NONE);
    return gTouch != nullptr;
}

__declspec(dllexport) int ogv_touch(int nx, int ny, int flags, int id) {
    if (!gTouch) return 0;
    const int w = gRect.right - gRect.left, h = gRect.bottom - gRect.top;
    POINTER_TYPE_INFO pti{};
    pti.type = PT_TOUCH;
    POINTER_TOUCH_INFO& ti = pti.touchInfo;
    ti.pointerInfo.pointerType = PT_TOUCH;
    ti.pointerInfo.pointerId = (UINT32)id;
    ti.pointerInfo.ptPixelLocation.x = gRect.left + (int)((double)nx * (w - 1) / 65535.0);
    ti.pointerInfo.ptPixelLocation.y = gRect.top + (int)((double)ny * (h - 1) / 65535.0);
    ti.touchFlags = TOUCH_FLAG_NONE;
    ti.touchMask = TOUCH_MASK_CONTACTAREA | TOUCH_MASK_PRESSURE;
    ti.pressure = 320;
    ti.rcContact.left = ti.pointerInfo.ptPixelLocation.x - 2;
    ti.rcContact.top = ti.pointerInfo.ptPixelLocation.y - 2;
    ti.rcContact.right = ti.pointerInfo.ptPixelLocation.x + 2;
    ti.rcContact.bottom = ti.pointerInfo.ptPixelLocation.y + 2;
    if (flags == 1) {
        ti.pointerInfo.pointerFlags = POINTER_FLAG_DOWN | POINTER_FLAG_INRANGE | POINTER_FLAG_INCONTACT;
    } else if (flags == 2) {
        ti.pointerInfo.pointerFlags = POINTER_FLAG_UPDATE | POINTER_FLAG_INRANGE | POINTER_FLAG_INCONTACT;
    } else {
        ti.pointerInfo.pointerFlags = POINTER_FLAG_UP | POINTER_FLAG_INRANGE;
    }
    return InjectSyntheticPointerInput(gTouch, &pti, 1) ? 1 : 0;
}

__declspec(dllexport) int ogv_clip_get(char** out) {
    *out = nullptr;
    if (!OpenClipboard(nullptr)) return 0;
    HANDLE h = GetClipboardData(CF_UNICODETEXT);
    if (!h) { CloseClipboard(); return 0; }
    const wchar_t* w = (const wchar_t*)GlobalLock(h);
    if (!w) { CloseClipboard(); return 0; }
    const int n = WideCharToMultiByte(CP_UTF8, 0, w, -1, nullptr, 0, nullptr, nullptr);
    char* buf = (char*)malloc(n > 0 ? n : 1);
    if (n > 0) WideCharToMultiByte(CP_UTF8, 0, w, -1, buf, n, nullptr, nullptr);
    else buf[0] = 0;
    GlobalUnlock(h);
    CloseClipboard();
    *out = buf;
    return (int)strlen(buf);
}

__declspec(dllexport) unsigned int ogv_clip_set(const char* utf8) {
    if (!OpenClipboard(nullptr)) return GetClipboardSequenceNumber();
    EmptyClipboard();
    const int n = MultiByteToWideChar(CP_UTF8, 0, utf8, -1, nullptr, 0);
    HGLOBAL g = GlobalAlloc(GMEM_MOVEABLE, (size_t)n * sizeof(wchar_t));
    if (g) {
        wchar_t* w = (wchar_t*)GlobalLock(g);
        MultiByteToWideChar(CP_UTF8, 0, utf8, -1, w, n);
        GlobalUnlock(g);
        if (!SetClipboardData(CF_UNICODETEXT, g)) GlobalFree(g);
    }
    CloseClipboard();
    return GetClipboardSequenceNumber();
}

__declspec(dllexport) unsigned int ogv_clip_seq(void) { return GetClipboardSequenceNumber(); }

// 读剪贴板位图（CF_DIBV5/CF_DIB, BI_RGB 24/32bpp），输出自顶向下 BGRA。
__declspec(dllexport) int ogv_clip_get_image(unsigned char** out, int* ow, int* oh) {
    *out = nullptr; *ow = 0; *oh = 0;
    if (!OpenClipboard(nullptr)) return 0;
    HANDLE hd = GetClipboardData(CF_DIBV5);
    if (!hd) hd = GetClipboardData(CF_DIB);
    if (!hd) { CloseClipboard(); return 0; }
    const BITMAPINFOHEADER* bi = (const BITMAPINFOHEADER*)GlobalLock(hd);
    if (!bi) { CloseClipboard(); return 0; }
    int W = (int)bi->biWidth, H = (int)bi->biHeight;
    const int bpp = bi->biBitCount;
    const int comp = bi->biCompression;
    const int hdr = (int)bi->biSize;
    // CF_DIB 常见 BI_RGB(0) 与 BI_BITFIELDS(3)：32bpp 时掩码就是标准 BGRA，可直接按字节取用。
    if (W <= 0 || W > 20000 || H == 0 || H > 20000 || (bpp != 24 && bpp != 32) ||
        (comp != BI_RGB && comp != BI_BITFIELDS) || hdr < (int)sizeof(BITMAPINFOHEADER)) {
        GlobalUnlock(hd); CloseClipboard(); return 0;
    }
    const bool topDown = H < 0; if (H < 0) H = -H;
    const unsigned char* src = (const unsigned char*)bi + hdr;
    const int bypp = bpp / 8;
    const int stride = ((W * bpp + 31) / 32) * 4;
    unsigned char* dst = (unsigned char*)malloc((size_t)W * H * 4);
    if (!dst) { GlobalUnlock(hd); CloseClipboard(); return 0; }
    for (int y = 0; y < H; ++y) {
        const unsigned char* row = src + (size_t)(topDown ? y : (H - 1 - y)) * stride;
        unsigned char* o = dst + (size_t)y * W * 4;
        for (int x = 0; x < W; ++x) {
            o[x * 4 + 0] = row[x * bypp + 0];
            o[x * 4 + 1] = row[x * bypp + 1];
            o[x * 4 + 2] = row[x * bypp + 2];
            o[x * 4 + 3] = (bpp == 32) ? row[x * 4 + 3] : 255;
        }
    }
    GlobalUnlock(hd);
    CloseClipboard();
    *out = dst; *ow = W; *oh = H;
    return 1;
}

// 写剪贴板位图（自顶向下 BGRA → 32bpp bottom-up CF_DIB）。
__declspec(dllexport) unsigned int ogv_clip_set_image(const unsigned char* bgra, int w, int h) {
    if (w <= 0 || h <= 0 || !bgra) return GetClipboardSequenceNumber();
    const int stride = w * 4;
    const size_t sz = sizeof(BITMAPINFOHEADER) + (size_t)stride * h;
    HGLOBAL g = GlobalAlloc(GMEM_MOVEABLE, sz);
    if (g) {
        unsigned char* base = (unsigned char*)GlobalLock(g);
        if (!base) { GlobalFree(g); CloseClipboard(); return GetClipboardSequenceNumber(); }
        BITMAPINFOHEADER* bi = (BITMAPINFOHEADER*)base;
        ZeroMemory(bi, sizeof(*bi));
        bi->biSize = sizeof(BITMAPINFOHEADER);
        bi->biWidth = w; bi->biHeight = h;
        bi->biPlanes = 1; bi->biBitCount = 32;
        bi->biCompression = BI_RGB;
        bi->biSizeImage = (DWORD)((size_t)stride * h);
        unsigned char* px = base + sizeof(BITMAPINFOHEADER);
        for (int y = 0; y < h; ++y) {
            CopyMemory(px + (size_t)(h - 1 - y) * stride, bgra + (size_t)y * stride, (size_t)stride);
        }
        GlobalUnlock(g);
        if (!OpenClipboard(nullptr)) { GlobalFree(g); return GetClipboardSequenceNumber(); }
        EmptyClipboard();
        if (!SetClipboardData(CF_DIB, g)) GlobalFree(g);
        CloseClipboard();
    }
    return GetClipboardSequenceNumber();
}

// w/h/hz 全 0 = 恢复注册表里的模式；返回 DISP_CHANGE_*
__declspec(dllexport) int ogv_display_mode(const wchar_t* dev, unsigned int w, unsigned int h, unsigned int hz) {
    DEVMODEW dm{};
    dm.dmSize = sizeof(dm);
    if (w == 0) {
        if (!EnumDisplaySettingsExW(dev && dev[0] ? dev : nullptr, ENUM_REGISTRY_SETTINGS, &dm, 0)) return -1;
    } else {
        dm.dmFields = DM_PELSWIDTH | DM_PELSHEIGHT;
        dm.dmPelsWidth = w; dm.dmPelsHeight = h;
        if (hz) { dm.dmFields |= DM_DISPLAYFREQUENCY; dm.dmDisplayFrequency = hz; }
    }
    return (int)ChangeDisplaySettingsExW(dev && dev[0] ? dev : nullptr, &dm, nullptr, 0, nullptr);
}

__declspec(dllexport) int ogv_display_current(const wchar_t* dev, unsigned int* w, unsigned int* h, unsigned int* hz) {
    DEVMODEW dm{};
    dm.dmSize = sizeof(dm);
    if (!EnumDisplaySettingsExW(dev && dev[0] ? dev : nullptr, ENUM_CURRENT_SETTINGS, &dm, 0)) return 0;
    if (!(dm.dmFields & DM_PELSWIDTH) || !(dm.dmFields & DM_PELSHEIGHT)) return 0;
    *w = dm.dmPelsWidth; *h = dm.dmPelsHeight;
    *hz = (dm.dmFields & DM_DISPLAYFREQUENCY) ? dm.dmDisplayFrequency : 0;
    return 1;
}

// Read only the current mode of the monitor intersecting this process's window.
// No nearest-monitor/default-desktop guess, capture, display change or focus change.
__declspec(dllexport) unsigned int ogv_window_refresh_hz(uintptr_t window) {
    HWND hwnd = reinterpret_cast<HWND>(window);
    DWORD pid = 0;
    if (!hwnd || !IsWindow(hwnd) || IsIconic(hwnd) || !GetWindowThreadProcessId(hwnd, &pid) || pid != GetCurrentProcessId()) return 0;
    HMONITOR monitor = MonitorFromWindow(hwnd, MONITOR_DEFAULTTONULL);
    MONITORINFOEXW mi{};
    mi.cbSize = sizeof(mi);
    if (!monitor || !GetMonitorInfoW(monitor, reinterpret_cast<MONITORINFO*>(&mi)) || !mi.szDevice[0]) return 0;
    DEVMODEW dm{};
    dm.dmSize = sizeof(dm);
    if (!EnumDisplaySettingsExW(mi.szDevice, ENUM_CURRENT_SETTINGS, &dm, 0) || !(dm.dmFields & DM_DISPLAYFREQUENCY)) return 0;
    const DWORD hz = dm.dmDisplayFrequency;
    return (hz >= 24 && hz <= 1000) ? static_cast<unsigned int>(hz) : 0;
}

// 把当前模式原地再应用一次：DXGI 在刚切完模式时可能缓存旧尺寸
__declspec(dllexport) void ogv_display_resync(const wchar_t* dev) {
    DEVMODEW dm{};
    dm.dmSize = sizeof(dm);
    if (EnumDisplaySettingsExW(dev && dev[0] ? dev : nullptr, ENUM_CURRENT_SETTINGS, &dm, 0)) {
        ChangeDisplaySettingsExW(dev && dev[0] ? dev : nullptr, &dm, nullptr, 0, nullptr);
        Sleep(400);
    }
}

__declspec(dllexport) void ogv_monitor_power(int on) {
    PostMessage(HWND_BROADCAST, WM_SYSCOMMAND, SC_MONITORPOWER, on ? (LPARAM)-1 : (LPARAM)2);
}

__declspec(dllexport) void ogv_clip_cursor(int on, int l, int t, int r, int b) {
    if (!on) { ClipCursor(nullptr); return; }
    RECT rc{l, t, r, b};
    ClipCursor(&rc);
}

}  // extern "C"
