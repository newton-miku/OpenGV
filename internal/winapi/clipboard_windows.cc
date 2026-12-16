// Win32 clipboard I/O shared by the viewer and the admitted host session.
#define WIN32_LEAN_AND_MEAN
#include <windows.h>
#include <cstdint>
#include <cstdlib>
#include <cwchar>

namespace {
constexpr int maxText = 1 << 20; // UTF-8 bytes on the wire
constexpr int maxPixels = 40000000;

// Viewers have independent echo cursors but share this registered name.
// Presence alone denotes a remote copy. Never cache a failed registration.
UINT remoteFormat() {
    return RegisterClipboardFormatW(L"OpenGV.RemoteClipboard.v1");
}

// Only retry a busy open, never a publication. A copy can win even between
// the last unlocked sequence check and the second OpenClipboard.
bool openForWrite(HWND owner) {
    const DWORD before = GetClipboardSequenceNumber();
    SetLastError(ERROR_SUCCESS);
    if (OpenClipboard(owner)) return true;
    const DWORD err = GetLastError();
    if ((err != ERROR_ACCESS_DENIED && err != ERROR_BUSY) ||
        !before || GetClipboardSequenceNumber() != before) return false;
    Sleep(2);
    if (GetClipboardSequenceNumber() != before || !OpenClipboard(owner)) return false;
    if (GetClipboardSequenceNumber() == before) return true;
    CloseClipboard();
    return false;
}

// Take ownership of data on entry. OpenClipboard(NULL) followed by
// EmptyClipboard leaves no owner for SetClipboardData. A non-UI sender
// uses a private message-only HWND, never the foreground application.
// No delayed formats: all handles are populated before emptying anything.
unsigned int publish(HWND owner, UINT format, HGLOBAL data) {
    const UINT origin = remoteFormat();
    HGLOBAL marker = origin ? GlobalAlloc(GMEM_MOVEABLE | GMEM_ZEROINIT, 1) : nullptr;
    if (!marker) {
        GlobalFree(data);
        return 0;
    }
    HWND temporary = nullptr;
    if (!owner) {
        temporary = CreateWindowExW(0, L"STATIC", L"", 0, 0, 0, 0, 0, HWND_MESSAGE,
                                    nullptr, GetModuleHandleW(nullptr), nullptr);
        owner = temporary;
    }
    unsigned int sequence = 0;
    if (owner && openForWrite(owner)) {
        // Publish the marker first so an unmarked payload is never visible.
        // Ownership transfers per handle, even if the final sequence is zero.
        if (EmptyClipboard() && SetClipboardData(origin, marker)) {
            marker = nullptr;
            if (SetClipboardData(format, data)) {
                data = nullptr;
                // After CloseClipboard the sequence may belong to another app.
                sequence = GetClipboardSequenceNumber();
            } else {
                EmptyClipboard(); // discard the system-owned marker, not a retry
            }
        }
        CloseClipboard();
    }
    if (temporary) DestroyWindow(temporary);
    if (marker) GlobalFree(marker);
    if (data) GlobalFree(data);
    return sequence;
}

struct ClipRead {
    bool open = OpenClipboard(nullptr) != 0;
    HGLOBAL handle = nullptr;
    ~ClipRead() {
        if (handle) GlobalUnlock(handle);
        if (open) CloseClipboard();
    }

    const void* lock(UINT format, SIZE_T& bytes) {
        if (!open || handle) return nullptr;
        HGLOBAL g = GetClipboardData(format);
        if (!g || !(bytes = GlobalSize(g))) return nullptr;
        void* p = GlobalLock(g);
        if (p) handle = g;
        return p;
    }
};

// -1: retry a busy/unavailable clipboard. 0: not a transferable text.
// -2: local text exceeds the UTF-8 budget. Never allocate or return a prefix.
int readText(char** out, bool localOnly) {
    *out = nullptr;
    const UINT origin = localOnly ? remoteFormat() : 0;
    if (localOnly && !origin) return -1; // cannot distinguish remote from local
    ClipRead clip;
    if (!clip.open) return -1;
    // Inspect both formats during this one open. Never fetch marked text
    // for forwarding, even when a different process owns the clipboard.
    if (origin && IsClipboardFormatAvailable(origin)) return 0;
    if (!IsClipboardFormatAvailable(CF_UNICODETEXT)) return 0;
    SIZE_T bytes = 0;
    const auto* w = static_cast<const wchar_t*>(clip.lock(CF_UNICODETEXT, bytes));
    if (!w) return -1;
    const SIZE_T units = bytes / sizeof(wchar_t);
    const auto* end = wmemchr(w, 0, units > maxText + 1 ? maxText + 1 : units);
    // Each non-NUL UTF-16 unit costs at least one UTF-8 byte. A large
    // allocation alone proves nothing; inspect only the bounded prefix.
    if (!end) return localOnly && units > maxText + 1 ? -2 : 0;
    if (end == w) return 0;
    const int chars = static_cast<int>(end - w);
    const int n = WideCharToMultiByte(CP_UTF8, 0, w, chars, nullptr, 0, nullptr, nullptr);
    if (n > maxText) return localOnly ? -2 : 0;
    if (n <= 0) return 0;
    auto* buf = static_cast<char*>(malloc(n));
    if (!buf) return -1;
    if (WideCharToMultiByte(CP_UTF8, 0, w, chars, buf, n, nullptr, nullptr) != n) {
        free(buf);
        return -1;
    }
    *out = buf;
    return n;
}
}  // namespace

extern "C" {

__declspec(dllexport) int ogv_clip_get(char** out) { return readText(out, false); }
__declspec(dllexport) int ogv_clip_get_local(char** out) { return readText(out, true); }

__declspec(dllexport) unsigned int ogv_clip_set(uintptr_t owner, const char* utf8) {
    const int n = MultiByteToWideChar(CP_UTF8, MB_ERR_INVALID_CHARS, utf8, -1, nullptr, 0);
    if (n <= 1 || n > maxText + 1) return 0;
    HGLOBAL g = GlobalAlloc(GMEM_MOVEABLE, static_cast<SIZE_T>(n) * sizeof(wchar_t));
    if (!g) return 0;
    auto* w = static_cast<wchar_t*>(GlobalLock(g));
    if (!w) { GlobalFree(g); return 0; }
    const int written = MultiByteToWideChar(CP_UTF8, MB_ERR_INVALID_CHARS, utf8, -1, w, n);
    GlobalUnlock(g);
    if (written != n) { GlobalFree(g); return 0; }
    return publish(reinterpret_cast<HWND>(owner), CF_UNICODETEXT, g);
}

__declspec(dllexport) unsigned int ogv_clip_seq(void) { return GetClipboardSequenceNumber(); }

// 读剪贴板位图（CF_DIBV5/CF_DIB, BI_RGB 24/32bpp），输出自顶向下 BGRA。
static int readImage(unsigned char** out, int* ow, int* oh, bool localOnly) {
    *out = nullptr; *ow = 0; *oh = 0;
    const UINT origin = localOnly ? remoteFormat() : 0;
    if (localOnly && !origin) return -1;
    ClipRead clip;
    if (!clip.open) return -1;
    if (origin && IsClipboardFormatAvailable(origin)) return 0;
    if (!IsClipboardFormatAvailable(CF_DIBV5) && !IsClipboardFormatAvailable(CF_DIB)) return 0;
    SIZE_T bytes = 0;
    const void* srcDIB = clip.lock(CF_DIBV5, bytes);
    if (!srcDIB) srcDIB = clip.lock(CF_DIB, bytes);
    if (!srcDIB) return -1;
    if (bytes < sizeof(BITMAPINFOHEADER)) return 0;
    const auto* bi = static_cast<const BITMAPINFOHEADER*>(srcDIB);
    const int W = bi->biWidth;
    int H = bi->biHeight;
    const int bpp = bi->biBitCount;
    if (W <= 0 || W > 20000 || !H || H < -20000 || H > 20000 || bi->biPlanes != 1 ||
        (bpp != 24 && bpp != 32) || bi->biSize < sizeof(BITMAPINFOHEADER) ||
        (bi->biCompression != BI_RGB && bi->biCompression != BI_BITFIELDS)) return 0;
    const bool topDown = H < 0;
    if (topDown) H = -H;
    if (W > maxPixels / H) return 0;
    // A BITMAPINFOHEADER carries its RGB masks after the header, not
    // inside it as with V4/V5. Only the standard byte layout is BGRA.
    SIZE_T offset = bi->biSize;
    if (bi->biCompression == BI_BITFIELDS) {
        if (bpp != 32 || bytes < sizeof(BITMAPINFOHEADER) + 3*sizeof(DWORD)) return 0;
        if (offset == sizeof(BITMAPINFOHEADER)) offset += 3*sizeof(DWORD);
        if (offset < sizeof(BITMAPINFOHEADER) + 3*sizeof(DWORD)) return 0;
        const DWORD* masks = reinterpret_cast<const DWORD*>(bi + 1);
        if (masks[0] != 0xff0000 || masks[1] != 0x00ff00 || masks[2] != 0x0000ff) return 0;
    }
    if (offset > bytes || bi->biClrUsed > (bytes - offset) / sizeof(RGBQUAD)) return 0;
    offset += static_cast<SIZE_T>(bi->biClrUsed) * sizeof(RGBQUAD);
    const int bypp = bpp / 8;
    const int stride = ((W * bpp + 31) / 32) * 4;
    if (static_cast<SIZE_T>(H) * stride > bytes - offset) return 0;
    const unsigned char* src = static_cast<const unsigned char*>(srcDIB) + offset;
    unsigned char* dst = (unsigned char*)malloc((size_t)W * H * 4);
    if (!dst) return -1;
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
    *out = dst; *ow = W; *oh = H;
    return 1;
}

__declspec(dllexport) int ogv_clip_get_image(unsigned char** out, int* ow, int* oh) {
    return readImage(out, ow, oh, false);
}

__declspec(dllexport) int ogv_clip_get_local_image(unsigned char** out, int* ow, int* oh) {
    return readImage(out, ow, oh, true);
}

// 写剪贴板位图（自顶向下 BGRA → 32bpp bottom-up CF_DIB）。
__declspec(dllexport) unsigned int ogv_clip_set_image(const unsigned char* bgra, int w, int h) {
    if (w <= 0 || h <= 0 || w > maxPixels / h || !bgra) return 0;
    const int stride = w * 4;
    const size_t sz = sizeof(BITMAPINFOHEADER) + (size_t)stride * h;
    HGLOBAL g = GlobalAlloc(GMEM_MOVEABLE, sz);
    if (g) {
        unsigned char* base = (unsigned char*)GlobalLock(g);
        if (!base) { GlobalFree(g); return 0; }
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
        return publish(nullptr, CF_DIB, g);
    }
    return 0;
}

}  // extern "C"
