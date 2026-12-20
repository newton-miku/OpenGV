#ifndef OGV_MEDIA_H
#define OGV_MEDIA_H

#include <stddef.h>
#include <stdint.h>

#ifdef __cplusplus
#include <cstring>
extern "C" {
#endif

// Half-open, in unrotated duplication-surface pixels. A zero-initialized
// record grants no permission to coalesce. Bounds is valid only when known.
typedef struct OgvActivity {
    uint32_t width, height;
    int32_t bounds[4];
    int known, newContent, pointer, moved, localInput, identical;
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

// Optional local diagnostics, aggregated over one synchronous decoder feed.
typedef struct OgvReadbackTiming {
    int64_t waitTicks, copyTicks, unmapTicks, frequency;
    unsigned int maps, busy;
    int result, direct;
} OgvReadbackTiming;
OgvReadbackTiming ogv_dec_feed_ex(const unsigned char* au, int len, int request, int timed,
                                  unsigned char* dst, size_t bytes, unsigned int w, unsigned int h);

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

// Only for ONE complete output buffer from a successful local NVENC lock.
// These are conservative framing checks, not decoders or checks of reference
// pictures. The limits are work budgets, not codec limits.
constexpr size_t maxEvidenceBytes = 8u << 20;
constexpr unsigned maxEvidenceUnits = 64;
constexpr size_t maxEvidenceZeros = 64u << 10; // bound slow paths on dense Annex B stuffing

namespace evidence_detail {
// Don't credit a terminator preceded only by zeros/emulation prevention.
// Both probes impose a separate minimum payload size, excluding framing.
inline bool codedTail(const uint8_t* p, size_t n, bool hevc) {
    if (n < 8 || !p[n-1]) return false;
    for (size_t i = n-8; i < n-1; ++i)
        if (p[i] && (!hevc || p[i] != 3)) return true;
    return false;
}
} // namespace evidence_detail

inline bool probeHEVCPicture(const uint8_t* p, size_t n, bool interOnly) {
    if (!p || n > maxEvidenceBytes) return false;
    size_t pos = 0, zeros = 0;
    auto skipZeros = [&] {
        while (pos < n && !p[pos]) {
            if (++zeros > maxEvidenceZeros) return false;
            ++pos;
        }
        return true;
    };
    if (!skipZeros() || pos < 2 || pos == n || p[pos++] != 1) return false;

    int picture = -1;
    unsigned params = 0;
    bool intraOnly = false, prefixSEI = false;
    for (unsigned units = 0; pos < n; ++units) {
        // forbidden_zero_bit=0, layer 0, temporal_id_plus1=1 (no SVC).
        if (units == maxEvidenceUnits || n-pos < 3 || (p[pos] & 0x81) || p[pos+1] != 1) return false;
        const unsigned type = p[pos] >> 1;
        pos += 2;
        // The readback path only accepts the low-delay NVENC subset:
        // TRAIL_R, PPS 0, first slice_type ue(1), then only matching
        // continuations (validated below). No AUD, parameters or SEI.
        if (interOnly && (type != 1 || (!units && (p[pos] & 0xf8) != 0xd0))) return false;
        const size_t start = pos;
        size_t end = n, escapes = 0, escapedByte = 0;
        // Consume the whole Annex B unit, excluding trailing_zero_8bits.
        // A 00 00 03 escape must have a following byte in this same NAL.
        while (pos < n) {
            const auto* zero = static_cast<const uint8_t*>(std::memchr(p + pos, 0, n - pos));
            if (!zero) { pos = n; break; }
            const size_t z = size_t(zero - p);
            pos = z;
            if (!skipZeros()) return false;
            if (pos == n) { end = z; break; }
            const size_t run = pos - z;
            const uint8_t b = p[pos++];
            if (run == 1) continue;
            if (b == 1) {
                if (pos == n) return false;
                end = z; break;
            }
            if (run > 2 || b == 2) return false;
            if (b == 3) {
                if (pos == n || p[pos] > 3) return false;
                escapedByte = pos;
                ++escapes;
            }
        }
        if (end == start || end == escapedByte) return false;
        const uint8_t* data = p + start;
        const size_t bytes = end - start - escapes;
        if (type == 35) { // optional leading AUD
            if (units || bytes != 1 || data[0] >= 0x60 || (data[0] & 31) != 16) return false;
            intraOnly = data[0] == 0x10;
            continue;
        }
        if (type >= 32 && type <= 34) { // optional VPS, SPS, PPS in order
            if (picture >= 0 || prefixSEI || type != 32 + params) return false;
            // Single layer, parameter set IDs 0, no extra slice header bits.
            if (type == 32 && (bytes < 16 || data[0] != 12 || data[1] != 1 ||
                               data[2] != 255 || data[3] != 255)) return false;
            if (type == 33 && (bytes < 16 || data[0] != 1)) return false;
            if (type == 34 && (bytes < 4 || (data[0] & 0xce) != 0xc0)) return false;
            ++params;
            continue;
        }
        if (type == 39) { // single short prefix SEI message and rbsp_trailing_bits
            if (picture >= 0 || bytes < 4 || data[0] == 255 || data[1] == 255 ||
                bytes != 3u + data[1] || p[end-1] != 0x80) return false;
            prefixSEI = true;
            continue;
        }

        // Low-delay TRAIL or IDR/CRA. Annex B has no final length field.
        // Reject short fragments (<12 RBSP bytes) and require a coded tail.
        // Only the encoder can vouch for the end of the entropy-coded data.
        const bool irap = type >= 19 && type <= 21;
        if ((!irap && type > 1) || (params && params != 3) || bytes < 12 ||
            !evidence_detail::codedTail(data, end-start, true)) return false;
        if (!(data[0] & (irap ? 0x20 : 0x40))) return false; // PPS id ue(0) after slice flags
        const bool first = (data[0] & 0x80) != 0;
        if (picture < 0) {
            const unsigned slice = (data[0] >> (irap ? 2 : 3)) & 7;
            const bool iSlice = slice == 3, pSlice = slice == 2; // ue(2)=011, ue(1)=010
            if (!first || !(iSlice || (pSlice && !irap && !intraOnly))) return false;
            picture = int(type);
        } else if (first || picture != int(type)) return false; // matching continuations only
    }
    return picture >= 0;
}

inline bool hasHEVCPicture(const uint8_t* p, size_t n) {
    return probeHEVCPicture(p, n, false);
}

inline bool hevcReadbackInter(const uint8_t* p, size_t n) {
    return probeHEVCPicture(p, n, true);
}

inline bool hasAV1Picture(const uint8_t* p, size_t n) {
    if (!p || n > maxEvidenceBytes) return false;
    bool sequence = false, picture = false, awaitingTiles = false;
    size_t pos = 0;
    for (unsigned units = 0; pos < n; ++units) {
        if (units == maxEvidenceUnits) return false;
        const uint8_t h = p[pos++];
        if ((h & 0x83) != 2) return false; // forbidden/reserved clear, explicit size
        const unsigned type = (h >> 3) & 15;
        if ((h & 4) && (type != 6 || pos == n || p[pos++] != 0)) return false; // base layer only

        // Allow padded AV1 LEB128 lengths. Never narrow before checking
        // against the remaining bytes, even on a 32-bit build.
        uint64_t size = 0;
        for (unsigned i = 0; ; ++i) {
            if (i == 8 || pos == n) return false;
            const uint8_t b = p[pos++];
            size |= uint64_t(b & 127) << (7 * i);
            if (!(b & 128)) break;
        }
        if (size > n - pos) return false;
        const auto* data = p + pos;
        pos += size_t(size);
        if (awaitingTiles && type != 4) return false;
        switch (type) {
        case 2: // temporal delimiter
            if (units || size) return false;
            break;
        case 1: // Main profile video, not (reduced-header) still picture
            if (sequence || picture || size < 8 || (data[0] & 0xf8) || !p[pos-1]) return false;
            sequence = true;
            break;
        case 3: // OBU_FRAME_HEADER (NVENC can split an UHD frame at this boundary)
        case 6: { // OBU_FRAME carries the frame header AND the complete tile group.
            // A conservative 24-byte floor for local desktop video. Only a
            // shown key/inter, never show_existing_frame or a hidden frame.
            if (picture || size < 24 || !evidence_detail::codedTail(data, size_t(size), false)) return false;
            const unsigned flags = data[0] & 0xf0;
            if (flags != 0x10 && (flags != 0x30 || sequence)) return false; // repeatSeqHdr on keys
            if (type == 3) {
                if (size > 256) return false;
                awaitingTiles = true;
            } else picture = true;
            break;
        }
        case 4: // one OBU_TILE_GROUP, all tiles, no explicit subset or extra units
            // For multiple tiles, tile_start_and_end_present_flag=0 and
            // byte_alignment() form a zero byte. Trust only this layout from
            // a complete NVENC lock, never partial/sub-frame bitstreams.
            if (!awaitingTiles || size < 24 || data[0] != 0 ||
                !evidence_detail::codedTail(data + 1, size_t(size) - 1, false)) return false;
            picture = true;
            awaitingTiles = false;
            break;
        case 15: // trailing padding, never evidence
            if (!picture || (size && p[pos-1] != 0x80)) return false;
            break;
        default:
            return false;
        }
    }
    return picture;
}

// Strict subset emitted by the UHD low-latency NVENC path. The frame
// header must be a single-layer, shown inter frame immediately after the
// temporal delimiter; hasAV1Picture validates the tile group and lengths.
inline bool av1ReadbackInter(const uint8_t* p, size_t n) {
    return p && n > 5 && n <= maxEvidenceBytes && p[0] == 0x12 && !p[1] && p[2] == 0x1a &&
        p[3] >= 24 && p[3] < 128 && (p[4] & 0xf0) == 0x30 && hasAV1Picture(p, n);
}

// Fit one edge exactly, rounding the other down to an even NV12 edge.
// Validate the full Go int before narrowing to a D3D11 UINT.
constexpr bool captureOutputSize(uint32_t sw, uint32_t sh, int64_t w, int64_t h) {
    if (w <= 0 || h <= 0 || w > sw || h > sh || w % 2 || h % 2) return false;
    const uint64_t byWidth = uint64_t(w) * sh, byHeight = uint64_t(h) * sw;
    return byWidth >= byHeight ? byWidth - byHeight < 2ULL * sw
                               : byHeight - byWidth < 2ULL * sh;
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
