#ifndef OGV_MEDIA_H
#define OGV_MEDIA_H

#include <stddef.h>
#include <stdint.h>

#ifdef __cplusplus
extern "C" {
#endif

// Half-open, in unrotated duplication-surface pixels. A zero-initialized
// record grants no permission to coalesce. Bounds is valid only when known.
typedef struct OgvActivity {
    uint32_t width, height;
    int32_t bounds[4];
    int known, newContent, pointer, moved, localInput;
    unsigned int dirtyCount;
} OgvActivity;

int ogv_cap_next_activity(unsigned char** data, int timeoutMs, int* len, int* nv12, OgvActivity* activity);
int ogv_enc_encode_tracked(const unsigned char* data, int len, int nv12, uint64_t inputSeq,
                           unsigned char** out, int* outLen, int* isKey, uint64_t* outputSeq);
int ogv_nvenc_encode_tracked(int forceIdr, uint64_t inputSeq, unsigned char** out, int* len, uint64_t* outputSeq);

// Decoder path is evidence, not a requested mode. Only an actually copied
// decoder-bound DXGI NV12 sample qualifies for OGV_DEC_D3D11.
enum { OGV_DEC_PENDING, OGV_DEC_SYSTEM_MEMORY, OGV_DEC_D3D11 };
int ogv_dec_open_preferred(unsigned int w, unsigned int h, unsigned int fps, int preferD3D11);
int ogv_dec_path(void);
int ogv_dec_take_recovery_request(void);
unsigned int ogv_dec_recovery_hr(void);

#define OGV_TINY_EDGE 64
#define OGV_TINY_AREA_DIVISOR 1024

#ifdef __cplusplus
}

namespace ogv_media {

// Only exact, accepted submissions are candidates. Out-of-order output is
// valid; an absent, duplicated, evicted or reset timestamp proves nothing.
struct PendingTags {
    static constexpr unsigned capacity = 64;
    struct Slot { uint64_t stamp, tag; } slots[capacity]{};
    unsigned next = 0, live = 0;

    void remember(uint64_t stamp, uint64_t tag) {
        if (slots[next].tag) --live;
        slots[next] = {stamp, stamp ? tag : 0};
        if (slots[next].tag) ++live;
        next = (next + 1) % capacity;
    }
    uint64_t take(uint64_t stamp) {
        if (!stamp || !live) return 0; // shipping untagged path does not scan
        uint64_t resolved = 0; bool seen = false, duplicate = false;
        for (auto& slot : slots) {
            if (slot.stamp != stamp) continue;
            if (seen) duplicate = true;
            seen = true; resolved = slot.tag;
            if (slot.tag) --live;
            slot = {};
        }
        return duplicate ? 0 : resolved;
    }
    void clear() { *this = {}; }
};

// The legacy byte API can concatenate several output samples. Preserve the
// bytes; a mixed/partially unknown batch is not proof of one capture.
struct BatchTag {
    uint64_t tag = 0;
    bool have = false;
    void append(uint64_t resolved) {
        if (!have) { tag = resolved; have = true; }
        else if (tag != resolved) tag = 0;
    }
};

// Ignore parameter sets, AUDs and empty/malformed length-prefixed packets.
// A timestamp on codec configuration alone is not evidence of a picture.
inline bool hasPicture(const uint8_t* p, size_t n) {
    if (!p || n < 5) return false;
    auto unit = [](const uint8_t* nal, size_t len, bool& picture) {
        if (!len || (nal[0] & 128)) return false;
        const auto t = nal[0] & 31;
        if (!t || t >= 24) return false; // not a raw H.264 NAL unit
        if (t == 1 || t == 5) { if (len < 2) return false; picture = true; }
        return true;
    };
    size_t off = 0; bool picture = false;
    while (n - off >= 4) {
        const uint32_t len = (uint32_t(p[off]) << 24) | (uint32_t(p[off+1]) << 16) |
                             (uint32_t(p[off+2]) << 8) | p[off+3];
        off += 4;
        if (len > n - off || !unit(p + off, len, picture)) break;
        off += len;
        if (off == n) return picture;
    }
    // Parse complete units only; an empty slice preceding a start code, or a
    // coincidental 00 00 01 inside a non-Annex-B packet, proves no picture.
    size_t first = 0;
    while (first < n && p[first] == 0) ++first;
    if (first < 2 || first == n || p[first] != 1) return false;
    size_t start = first + 1; picture = false;
    auto finish = [&](size_t end) {
        while (end > start && !p[end-1]) --end; // Annex-B trailing_zero_8bits
        return unit(p + start, end - start, picture);
    };
    for (size_t i = start; i + 2 < n; ++i) {
        if (p[i] || p[i+1] || p[i+2] != 1) continue;
        if (!finish(i)) return false;
        start = i + 3; i += 2;
    }
    return finish(n) && picture;
}

struct Bounds {
    uint32_t w, h;
    int32_t r[4]{};
    bool have = false;
    bool add(int64_t x, int64_t y, int64_t right, int64_t bottom) {
        if (x < 0 || y < 0 || right <= x || bottom <= y || right > w || bottom > h ||
            right > INT32_MAX || bottom > INT32_MAX) return false;
        if (!have || x < r[0]) r[0] = (int32_t)x;
        if (!have || y < r[1]) r[1] = (int32_t)y;
        if (!have || right > r[2]) r[2] = (int32_t)right;
        if (!have || bottom > r[3]) r[3] = (int32_t)bottom;
        have = true;
        return true;
    }
    bool move(int32_t sx, int32_t sy, int32_t x, int32_t y, int32_t right, int32_t bottom) {
        return add(x, y, right, bottom) &&
               add(sx, sy, int64_t(sx) + right - x, int64_t(sy) + bottom - y);
    }
};

// Bound both the number of DXGI records and the exact byte accounting.
constexpr unsigned maxRects = 64;
inline bool completeMetadata(unsigned total, unsigned moveBytes, unsigned dirtyBytes,
                             unsigned moveSize, unsigned dirtySize) {
    return total && moveSize && dirtySize && !(moveBytes % moveSize) && !(dirtyBytes % dirtySize) &&
           uint64_t(moveBytes) + dirtyBytes == total &&
           uint64_t(moveBytes / moveSize) + dirtyBytes / dirtySize <= maxRects;
}

} // namespace ogv_media
#endif
#endif
