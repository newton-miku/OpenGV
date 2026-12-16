// Real UTF conversion and movable allocations only. Clipboard, registration,
// window ownership, busy errors and the 2 ms pause are all simulated.
#ifdef NDEBUG
#undef NDEBUG
#endif
#define WIN32_LEAN_AND_MEAN
#include <windows.h>
#include <cassert>
#include <cstdint>
#include <cstdlib>
#include <cstring>
#include <cwchar>
#include <initializer_list>

namespace fake {
constexpr UINT remote = 0xc001;
HWND openedBy = nullptr;
HWND temporary = reinterpret_cast<HWND>(UINT_PTR(21));
bool opened = false, ownerAvailable = true, registered = true, markerMemory = true;
DWORD lastError = ERROR_SUCCESS, openError = ERROR_ACCESS_DENIED;
unsigned sequence = 7, windows = 0, live = 0, busy = 0, failEmptyAt = 0;
HGLOBAL marker = nullptr, data = nullptr;
UINT format = 0, refuse = 0;
struct Counts { unsigned opens, waits, empties, sets, gets; };
Counts calls{};
enum class CopyAt { Never, BusyOpen, Wait, BeforeLock, AfterClose };
CopyAt copyAt = CopyAt::Never;

// Keep clipboard contents, reset fault injection and check ownership at
// every case boundary. No unpublished handles may survive a call.
void nextCase() {
    assert(!opened && !windows && copyAt == CopyAt::Never);
    assert(live == unsigned(marker != nullptr) + unsigned(data != nullptr));
    calls = {};
    ownerAvailable = registered = markerMemory = true;
    busy = failEmptyAt = refuse = 0;
    openError = ERROR_ACCESS_DENIED;
}
UINT registerFormat(const wchar_t* name) {
    assert(!opened && std::wcscmp(name, L"OpenGV.RemoteClipboard.v1") == 0);
    return registered ? remote : 0;
}
HGLOBAL alloc(UINT flags, SIZE_T size) {
    assert(flags & GMEM_MOVEABLE);
    if (size == 1) {
        assert(flags & GMEM_ZEROINIT);
        if (!markerMemory) return nullptr;
    }
    HGLOBAL g = GlobalAlloc(flags, size);
    assert(g);
    ++live;
    return g;
}
HGLOBAL release(HGLOBAL g) {
    assert(g && live && g != marker && g != data);
    HGLOBAL remaining = GlobalFree(g);
    assert(!remaining);
    --live;
    return remaining;
}
void drop(HGLOBAL& slot) {
    HGLOBAL g = slot;
    slot = nullptr;
    if (g) release(g);
}
void clear() {
    drop(marker);
    drop(data);
    format = 0;
}
void maybeCopy(CopyAt point) {
    if (copyAt != point) return;
    assert(!opened && data);
    drop(marker); // a new local copy of the very same bytes, without our format
    ++sequence;
    copyAt = CopyAt::Never;
}
void pauseForRetry(DWORD ms) {
    assert(!opened && ms == 2);
    ++calls.waits;
    maybeCopy(CopyAt::Wait);
}

HWND create(HWND parent) {
    assert(parent == HWND_MESSAGE);
    if (!ownerAvailable) return nullptr;
    ++windows;
    return temporary;
}
void destroy(HWND h) { assert(h == temporary && !opened && windows == 1); --windows; }
bool open(HWND h) {
    assert(!opened);
    ++calls.opens;
    if (busy) {
        --busy;
        maybeCopy(CopyAt::BusyOpen);
        lastError = openError;
        return false;
    }
    maybeCopy(CopyAt::BeforeLock);
    openedBy = h;
    return opened = true;
}
void close() {
    assert(opened);
    opened = false;
    maybeCopy(CopyAt::AfterClose);
}
bool empty() {
    assert(opened && openedBy);
    if (++calls.empties == failEmptyAt) return false;
    clear();
    ++sequence;
    return true;
}
HANDLE set(UINT fmt, HGLOBAL g) {
    ++calls.sets;
    assert(opened && openedBy && !data && g);
    if (fmt == remote) {
        const auto* value = static_cast<const BYTE*>(GlobalLock(g));
        assert(!marker && value && *value == 0);
        GlobalUnlock(g);
        if (refuse == fmt) return nullptr;
        marker = g;
    } else {
        assert(marker && (fmt == CF_UNICODETEXT || fmt == CF_DIB));
        if (refuse == fmt) return nullptr;
        format = fmt;
        data = g;
    }
    ++sequence;
    return g;
}
bool available(UINT fmt) {
    assert(opened);
    return fmt == remote ? marker != nullptr : fmt == format;
}
HANDLE get(UINT fmt) {
    assert(opened && fmt != remote);
    ++calls.gets;
    return fmt == format ? data : nullptr;
}
}  // namespace fake

#define RegisterClipboardFormatW fake::registerFormat
#define GlobalAlloc fake::alloc
#define GlobalFree fake::release
#define GetLastError() fake::lastError
#define SetLastError(e) (fake::lastError = (e))
#define Sleep fake::pauseForRetry
#define OpenClipboard fake::open
#define CloseClipboard fake::close
#define GetClipboardSequenceNumber() fake::sequence
#define IsClipboardFormatAvailable fake::available
#define GetClipboardData fake::get
#define SetClipboardData fake::set
#define EmptyClipboard fake::empty
// Discard the module handle expression too; only the synthetic parent is used.
#define CreateWindowExW(a,b,c,d,e,f,g,h,parent,i,j,k) fake::create(parent)
#define DestroyWindow fake::destroy
#include "../clipboard_windows.cc"

static void expectText(int (*read)(char**), const char* want) {
    char* text = nullptr;
    const int n = read(&text);
    if (!want) {
        assert(n == 0 && !text);
        return;
    }
    assert(text && n == int(strlen(want)) && memcmp(text, want, n) == 0);
    free(text);
}

static void checkForwarding() {
    using namespace fake;
    expectText(ogv_clip_get, nullptr);
    const char* message = u8"Hello, \u4e16\u754c\U0001f4bb";
    const auto start = ogv_clip_seq();
    const auto seq = ogv_clip_set(0, message);
    assert(seq == start + 3 && seq == sequence && marker && openedBy == temporary);

    // A different poller has no knowledge of the writer's HWND or sequence.
    nextCase();
    expectText(ogv_clip_get_local, nullptr);
    assert(calls.opens == 1 && !calls.gets); // do not fetch remote bytes
    expectText(ogv_clip_get, message);
    assert(calls.gets == 1 && sequence == seq);

    nextCase();
    registered = false;
    char* text = nullptr;
    assert(ogv_clip_get_local(&text) < 0 && !text && !calls.opens);
    expectText(ogv_clip_get, message); // ordinary reads never depend on registration

    nextCase();
    busy = 2;
    assert(ogv_clip_get(&text) < 0 && !text);
    assert(ogv_clip_get_local(&text) < 0 && !text);
    assert(calls.opens == 2 && !calls.waits);

    nextCase();
    ownerAvailable = false;
    copyAt = CopyAt::AfterClose;
    const auto ownerSeq = ogv_clip_set(31, message);
    assert(ownerSeq == seq + 3 && sequence == ownerSeq + 1 && UINT_PTR(openedBy) == 31);
    assert(!marker);
    expectText(ogv_clip_get_local, message); // same bytes, genuinely re-copied
    nextCase();
    assert(ogv_clip_set(41, message) && marker && UINT_PTR(openedBy) == 41);
    expectText(ogv_clip_get_local, nullptr); // a new remote copy marks them again
    assert(!calls.gets);
    clear();
}

static void checkBusyOpen() {
    using namespace fake;
    nextCase();
    const auto start = sequence;
    busy = 1;
    const auto seq = ogv_clip_set(0, "kept");
    assert(seq == start + 3 && marker && calls.opens == 2 && calls.waits == 1);
    assert(calls.empties == 1 && calls.sets == 2);
    nextCase();
    busy = 3;
    assert(!ogv_clip_set(31, "still busy") && sequence == seq);
    assert(calls.opens == 2 && calls.waits == 1 && !calls.empties);
    nextCase();
    busy = 1;
    openError = ERROR_INVALID_WINDOW_HANDLE;
    assert(!ogv_clip_set(31, "invalid") && sequence == seq);
    assert(calls.opens == 1 && !calls.waits && !calls.empties);
    nextCase();
    busy = 1;
    sequence = 0;
    assert(!ogv_clip_set(31, "unknown") && !sequence);
    assert(calls.opens == 1 && !calls.waits && !calls.empties);
    sequence = seq;

    // Race each gap, including the one after the unlocked check but before
    // the retry acquires the clipboard. No new copy may be emptied.
    const CopyAt races[] = {CopyAt::BusyOpen, CopyAt::Wait, CopyAt::BeforeLock};
    for (auto race : races) {
        nextCase();
        busy = 1;
        copyAt = race;
        const auto before = sequence;
        assert(!ogv_clip_set(0, "late") && sequence == before + 1);
        assert(!calls.empties && !calls.sets && !marker);
        assert(calls.opens == (race == CopyAt::BeforeLock ? 2u : 1u));
        assert(calls.waits == (race == CopyAt::BusyOpen ? 0u : 1u));
        expectText(ogv_clip_get_local, "kept");
    }
    clear();
}

static void checkPublicationFailures() {
    using namespace fake;
    nextCase();
    const auto seq = ogv_clip_set(0, "preserved");
    assert(seq && marker && data);
    nextCase();
    registered = false;
    assert(!ogv_clip_set(0, "unregistered") && !calls.opens && sequence == seq);
    nextCase();
    markerMemory = false;
    assert(!ogv_clip_set(0, "unallocated") && !calls.opens && sequence == seq);
    nextCase();
    ownerAvailable = false;
    assert(!ogv_clip_set(0, "no owner") && !calls.opens && sequence == seq);
    assert(!ogv_clip_set(31, "\xff") && !calls.opens && sequence == seq);
    nextCase();
    failEmptyAt = 1;
    assert(!ogv_clip_set(31, "empty failed") && sequence == seq);
    assert(calls.opens == 1 && !calls.waits && calls.empties == 1 && !calls.sets);
    expectText(ogv_clip_get, "preserved");
    nextCase();
    refuse = remote;
    assert(!ogv_clip_set(31, "marker rejected") && !marker && !data);
    assert(calls.opens == 1 && !calls.waits && calls.empties == 1 && calls.sets == 1);
    nextCase();
    refuse = CF_UNICODETEXT;
    assert(!ogv_clip_set(31, "text rejected") && !marker && !data);
    assert(calls.opens == 1 && !calls.waits && calls.empties == 2 && calls.sets == 2);
    nextCase();
    refuse = CF_UNICODETEXT;
    failEmptyAt = 2; // even failed cleanup must not free a system-owned handle
    assert(!ogv_clip_set(0, "cleanup failed") && marker && !data && live == 1);
    assert(calls.opens == 1 && !calls.waits && calls.empties == 2 && calls.sets == 2);
    clear();

    nextCase();
    sequence = ~0u - 2;
    assert(!ogv_clip_set(0, "wrapped") && !sequence && data && marker);
    assert(calls.opens == 1 && !calls.waits && calls.sets == 2);
    expectText(ogv_clip_get_local, nullptr);
    expectText(ogv_clip_get, "wrapped");
    clear();
}

static void checkTextLimit() {
    using namespace fake;
    nextCase();
    format = CF_UNICODETEXT;
    data = GlobalAlloc(GMEM_MOVEABLE, (maxText + 2) * sizeof(wchar_t));
    auto* w = static_cast<wchar_t*>(GlobalLock(data));
    std::wmemset(w, L'x', maxText);
    w[maxText] = 0;
    GlobalUnlock(data);
    char* text = nullptr;
    assert(ogv_clip_get_local(&text) == maxText && text);
    free(text);

    for (bool wide : {false, true}) {
        w = static_cast<wchar_t*>(GlobalLock(data));
        w[maxText] = L'x';
        w[maxText + 1] = 0;
        if (wide) { // fewer UTF-16 units, still maxText + 1 UTF-8 bytes
            w[0] = L'\u6587';
            w[maxText - 1] = 0;
        }
        GlobalUnlock(data);
        assert(ogv_clip_get_local(&text) == -2 && !text);
        expectText(ogv_clip_get, nullptr);
    }
    nextCase();
    marker = GlobalAlloc(GMEM_MOVEABLE | GMEM_ZEROINIT, 1);
    expectText(ogv_clip_get_local, nullptr);
    assert(!calls.gets && !calls.sets && !calls.empties);
    clear();
}

static void checkFormats() {
    using namespace fake;
    nextCase();
    sequence = 42;
    // Missing terminators are not read through allocation boundaries.
    data = GlobalAlloc(GMEM_MOVEABLE, 32);
    format = CF_UNICODETEXT;
    memset(GlobalLock(data), 'x', GlobalSize(data));
    GlobalUnlock(data);
    expectText(ogv_clip_get, nullptr);
    expectText(ogv_clip_get_local, nullptr);

    const BYTE bgra[] = {9,8,7,255, 6,5,4,255, 3,2,1,255, 1,2,3,255};
    const auto before = sequence;
    nextCase();
    assert(!ogv_clip_set_image(nullptr, 2, 2));
    busy = 2;
    assert(!ogv_clip_set_image(bgra, 2, 2) && sequence == before);
    assert(calls.opens == 2 && calls.waits == 1 && !calls.empties);
    nextCase();
    busy = 1;
    openError = ERROR_BUSY;
    copyAt = CopyAt::AfterClose;
    const auto imageSeq = ogv_clip_set_image(bgra, 2, 2);
    assert(imageSeq == before + 3 && sequence == imageSeq + 1 && format == CF_DIB);
    assert(calls.opens == 2 && calls.waits == 1 && calls.sets == 2);
    nextCase();
    assert(ogv_clip_set_image(bgra, 2, 2) && marker && format == CF_DIB);
    expectText(ogv_clip_get_local, nullptr);
    int width, height;
    BYTE* image = nullptr;
    assert(!ogv_clip_get_local_image(&image, &width, &height) && !image && !width && !height);
    assert(ogv_clip_get_image(&image, &width, &height) == 1);
    assert(width == 2 && height == 2 && !memcmp(image, bgra, sizeof(bgra)));
    free(image);
    copyAt = CopyAt::AfterClose;
    maybeCopy(CopyAt::AfterClose);
    assert(ogv_clip_get_local_image(&image, &width, &height) == 1);
    assert(width == 2 && height == 2 && !memcmp(image, bgra, sizeof(bgra)));
    free(image);
    auto* bi = static_cast<BITMAPINFOHEADER*>(GlobalLock(data));
    bi->biHeight = -20001;
    GlobalUnlock(data);
    assert(!ogv_clip_get_image(&image, &width, &height) && !image);
    bi = static_cast<BITMAPINFOHEADER*>(GlobalLock(data));
    bi->biHeight = 256;
    GlobalUnlock(data);
    assert(!ogv_clip_get_image(&image, &width, &height) && !image);
    nextCase();
    refuse = CF_DIB;
    assert(!ogv_clip_set_image(bgra, 2, 2) && !data && !marker);
    assert(calls.opens == 1 && !calls.waits && calls.empties == 2 && calls.sets == 2);
    clear();
}

int main() {
    checkForwarding();
    checkBusyOpen();
    checkPublicationFailures();
    checkTextLimit();
    checkFormats();
    fake::nextCase();
    assert(!fake::live);
}
