
// OpenGV 原生媒体层（DXGI Desktop Duplication + Media Foundation H264 + WASAPI）
// 由 cgo 编译进 Go 主程序；对外只暴露 C ABI。
#define INITGUID
#define WIN32_LEAN_AND_MEAN
#include <windows.h>
#include <d3d11.h>
#include <d3d10.h>
#include <dxgi1_2.h>
#include <mfapi.h>
#include <mfidl.h>
#include <mftransform.h>
#include <mferror.h>
#include <icodecapi.h>
#include <codecapi.h>
#include <mmdeviceapi.h>
#include <audioclient.h>
#include "ffnvcodec/nvEncodeAPI.h"
#include "media.h"
#include <climits>
#include <new>
#include <utility>

#include <memory>
#include <vector>
#include <deque>
#include <cstring>
#include <cwchar>
#include <cstdio>
#include <cstdlib>

namespace {

template <class T> struct Cm {
    T* p = nullptr;
    Cm() = default;
    Cm(const Cm&) = delete;
    Cm& operator=(const Cm&) = delete;
    ~Cm() { reset(); }
    void reset() { if (p) { p->Release(); p = nullptr; } }
    T** operator&() { reset(); return &p; }
    T* get() const { return p; }
    T* operator->() const { return p; }
    explicit operator bool() const { return p != nullptr; }
};

void logf(const char* fmt, ...) {
    char buf[512];
    va_list ap; va_start(ap, fmt);
    vsnprintf(buf, sizeof(buf), fmt, ap);
    va_end(ap);
    OutputDebugStringA(buf);
}

// Update the packed capture cache in place. Only visible bytes count; skip
// the matching prefix and copy from the first differing block or row.
static bool storeVisible(std::vector<BYTE>& cache, const BYTE* src, size_t pitch,
                         size_t row, size_t rows, bool compare) {
    const size_t size = row * rows;
    if (cache.size() != size) {
        compare = false;
        cache.resize(size);
    }
    BYTE* dst = cache.data();
    if (pitch == row) {
        // Bound re-reading on a late mismatch; keep a single memcpy for motion.
        constexpr size_t block = 64 * 1024;
        size_t offset = 0;
        while (compare && offset < size) {
            const size_t n = size - offset < block ? size - offset : block;
            if (memcmp(dst + offset, src + offset, n)) break;
            offset += n;
        }
        if (offset == size) return compare;
        memcpy(dst + offset, src + offset, size - offset);
        return false;
    }
    size_t y = 0;
    while (compare && y < rows && !memcmp(dst + y * row, src + y * pitch, row)) ++y;
    if (y == rows) return compare;
    for (; y < rows; ++y) memcpy(dst + y * row, src + y * pitch, row);
    return false;
}

// ---------------- GPU BGRA -> NV12（D3D11 VideoProcessor） ----------------
// 相比 CPU 逐像素转换，这里用显卡的视频处理器做色彩空间转换（BT.601 studio），
// 再把 NV12（4K 约 12.4 MB）读回内存，避免 33 MB BGRA 的 CPU 运算与拷贝。
struct Conv {
    Cm<ID3D11VideoDevice> vd;
    Cm<ID3D11VideoContext> vc;
    Cm<ID3D11VideoProcessorEnumerator> ve;
    Cm<ID3D11VideoProcessor> vp;
    Cm<ID3D11Texture2D> nv12Tex, nv12Stage;
    Cm<ID3D11Texture2D> bgraTex;   // 自有的输入纹理：DXGI 帧先拷进来，view 只需建一次
    Cm<ID3D11VideoProcessorOutputView> ov;
    Cm<ID3D11VideoProcessorInputView> iv;
    UINT w = 0, h = 0; // NV12 output only; Dup owns the unscaled surface size.
    std::vector<BYTE> out;
    bool ok = false;

    bool init(ID3D11Device* dev, ID3D11DeviceContext* ctx, UINT inW, UINT inH, UINT outW, UINT outH) {
        w = outW; h = outH;
        if (FAILED(dev->QueryInterface(IID_ID3D11VideoDevice, (void**)&vd))) return false;
        if (FAILED(ctx->QueryInterface(IID_ID3D11VideoContext, (void**)&vc))) return false;
        D3D11_VIDEO_PROCESSOR_CONTENT_DESC cd{};
        cd.InputFrameFormat = D3D11_VIDEO_FRAME_FORMAT_PROGRESSIVE;
        cd.InputWidth = inW; cd.InputHeight = inH;
        cd.OutputWidth = w; cd.OutputHeight = h;
        cd.Usage = D3D11_VIDEO_USAGE_PLAYBACK_NORMAL;
        cd.InputFrameRate.Numerator = 60; cd.InputFrameRate.Denominator = 1;
        cd.OutputFrameRate.Numerator = 60; cd.OutputFrameRate.Denominator = 1;
        if (FAILED(vd->CreateVideoProcessorEnumerator(&cd, &ve))) return false;
        if (FAILED(vd->CreateVideoProcessor(ve.get(), 0, &vp))) return false;

        D3D11_TEXTURE2D_DESC td{};
        td.Width = w; td.Height = h; td.MipLevels = 1; td.ArraySize = 1;
        td.Format = DXGI_FORMAT_NV12; td.SampleDesc.Count = 1;
        td.Usage = D3D11_USAGE_DEFAULT; td.BindFlags = D3D11_BIND_RENDER_TARGET;
        if (FAILED(dev->CreateTexture2D(&td, nullptr, &nv12Tex))) return false;
        td.Usage = D3D11_USAGE_STAGING; td.BindFlags = 0; td.CPUAccessFlags = D3D11_CPU_ACCESS_READ;
        if (FAILED(dev->CreateTexture2D(&td, nullptr, &nv12Stage))) return false;

        D3D11_TEXTURE2D_DESC bd{};
        bd.Width = inW; bd.Height = inH; bd.MipLevels = 1; bd.ArraySize = 1;
        bd.Format = DXGI_FORMAT_B8G8R8A8_UNORM; bd.SampleDesc.Count = 1;
        bd.Usage = D3D11_USAGE_DEFAULT; bd.BindFlags = D3D11_BIND_RENDER_TARGET;
        if (FAILED(dev->CreateTexture2D(&bd, nullptr, &bgraTex))) return false;

        D3D11_VIDEO_PROCESSOR_OUTPUT_VIEW_DESC ovd{};
        ovd.ViewDimension = D3D11_VPOV_DIMENSION_TEXTURE2D;
        if (FAILED(vd->CreateVideoProcessorOutputView(nv12Tex.get(), ve.get(), &ovd, &ov))) return false;

        D3D11_VIDEO_PROCESSOR_INPUT_VIEW_DESC ivd{};
        ivd.FourCC = 0;
        ivd.ViewDimension = D3D11_VPIV_DIMENSION_TEXTURE2D;
        if (FAILED(vd->CreateVideoProcessorInputView(bgraTex.get(), ve.get(), &ivd, &iv))) return false;

        D3D11_VIDEO_PROCESSOR_COLOR_SPACE cs{};
        cs.Usage = 0; cs.RGB_Range = 0; cs.YCbCr_Matrix = 1; cs.YCbCr_xvYCC = 0;
        cs.Nominal_Range = D3D11_VIDEO_PROCESSOR_NOMINAL_RANGE_16_235;
        vc->VideoProcessorSetStreamColorSpace(vp.get(), 0, &cs);
        vc->VideoProcessorSetOutputColorSpace(vp.get(), &cs);
        vc->VideoProcessorSetStreamFrameFormat(vp.get(), 0, D3D11_VIDEO_FRAME_FORMAT_PROGRESSIVE);
        if (w != inW || h != inH) {
            const RECT src{0, 0, LONG(inW), LONG(inH)}, dst{0, 0, LONG(w), LONG(h)};
            vc->VideoProcessorSetStreamSourceRect(vp.get(), 0, TRUE, &src);
            vc->VideoProcessorSetStreamDestRect(vp.get(), 0, TRUE, &dst);
            vc->VideoProcessorSetOutputTargetRect(vp.get(), TRUE, &dst);
        }
        ok = true;
        return true;
    }

    // 提交一次 Blt（调用方随后释放 DXGI 帧）
    bool blt(ID3D11DeviceContext* ctx, ID3D11Texture2D* src) {
        if (!ok || !src) return false;
        // DXGI 帧纹理只在这一步使用：拷进自有纹理，随后即可释放帧
        ctx->CopyResource(bgraTex.get(), src);
        D3D11_VIDEO_PROCESSOR_STREAM st{};
        st.Enable = TRUE;
        st.OutputIndex = 0;
        st.InputFrameOrField = 0;
        st.pInputSurface = iv.get();
        if (FAILED(vc->VideoProcessorBlt(vp.get(), ov.get(), 0, 1, &st))) return false;
        ctx->CopyResource(nv12Stage.get(), nv12Tex.get());
        return true;
    }

    bool storeNV12(const BYTE* src, UINT pitch, bool compare) {
        return storeVisible(out, src, pitch, w, h + h / 2, compare);
    }

    // 读回 NV12（Y 平面 + 交织 UV 平面）
    bool readback(ID3D11DeviceContext* ctx, const BYTE** data, int* len, int* same = nullptr) {
        D3D11_MAPPED_SUBRESOURCE mp{};
        if (FAILED(ctx->Map(nv12Stage.get(), 0, D3D11_MAP_READ, 0, &mp))) return false;
        if (!mp.pData || mp.RowPitch < w) { ctx->Unmap(nv12Stage.get(), 0); return false; }
        const bool equal = storeNV12(static_cast<const BYTE*>(mp.pData), mp.RowPitch, same != nullptr);
        if (same) *same = equal;
        ctx->Unmap(nv12Stage.get(), 0);
        *data = out.data();
        *len = (int)out.size();
        return true;
    }

    void close() {
        iv.reset(); ov.reset(); nv12Tex.reset(); nv12Stage.reset(); bgraTex.reset();
        vp.reset(); ve.reset(); vc.reset(); vd.reset();
        out.clear(); w = h = 0; ok = false;
    }
};


// ---------------- NVENC 硬件编码（对齐 UU：nvEncodeAPI 动态装载 + 注册 D3D11 纹理） ----------------
// 关键点（与 docs/re/hardware-encoder.md 一致）：
//   1. nvEncodeAPI64.dll 运行期 LoadLibrary，不静态依赖
//   2. 输入是"注册一次的常驻 NV12 纹理"，每帧只 Map/Unmap（绝不每帧 Register）
//   3. 输出 Annex-B，转成 AVCC 长度前缀后再交网络层
//   4. 失败即整条回退到 MF 软件编码
static void annexb_to_avcc(const unsigned char* p, int n, std::vector<unsigned char>& out) {
    struct Nal { int off, len; };
    std::vector<Nal> nals;
    int i = 0, prev = -1;
    while (i + 3 <= n) {
        int sc = 0;
        if (i + 4 <= n && p[i] == 0 && p[i+1] == 0 && p[i+2] == 0 && p[i+3] == 1) sc = 4;
        else if (p[i] == 0 && p[i+1] == 0 && p[i+2] == 1) sc = 3;
        if (sc) {
            if (prev >= 0) {
                int e = i;
                while (e > prev && p[e-1] == 0) --e;   // 去掉尾随零字节
                if (e > prev) nals.push_back({prev, e - prev});
            }
            prev = i + sc;
            i += sc;
        } else {
            ++i;
        }
    }
    if (prev >= 0 && prev < n) {
        int e = n;
        while (e > prev && p[e-1] == 0) --e;
        if (e > prev) nals.push_back({prev, e - prev});
    }
    out.clear();
    if (nals.empty()) { out.assign(p, p + n); return; }
    for (size_t k = 0; k < nals.size(); ++k) {
        unsigned int L = (unsigned int)nals[k].len;
        out.push_back((unsigned char)(L >> 24));
        out.push_back((unsigned char)(L >> 16));
        out.push_back((unsigned char)(L >> 8));
        out.push_back((unsigned char)L);
        out.insert(out.end(), p + nals[k].off, p + nals[k].off + nals[k].len);
    }
}

// Shared 100-ns stream clock. Preserve a monotonic, nonzero tag key across
// reopens while carrying the fractional remainder (including 90 and 144 Hz).
struct VideoClock {
    uint64_t next = 1;
    unsigned int hz = 0, rem = 0;
    uint64_t take(unsigned int fps, uint64_t& duration) {
        duration = 0;
        if (!fps) return 0;
        if (hz != fps) { hz = fps; rem = 0; }
        const uint64_t ticks = 10000000ULL + rem;
        duration = ticks / fps; rem = (unsigned int)(ticks % fps);
        if (!next || !duration || next > INT64_MAX - duration) { next = 0; return 0; }
        const uint64_t stamp = next; next += duration; return stamp;
    }
};

// 10-second GOP: rely on requestIDR/forceIDR for new-viewer recovery instead of
// frequent periodic keyframes. Keeps I-frame overhead at ~1/10 of the 2-second baseline.
static UINT videoGOP(UINT fps) { return 10 * fps; }

enum class VideoFormat { AVC, HEVC, AV1, HEVC_PQ, AV1_PQ };
struct NVEnc {
    // Keep the same one-frame CBR budget across adaptive bitrate changes.
    // NVENC measures VBV in bits; retain a small floor at low rates.
    void applyRate(NV_ENC_CONFIG& config, unsigned int rateKbps) const {
        auto& rc = config.rcParams;
        rc.averageBitRate = rc.maxBitRate = rateKbps * 1000u;
        const unsigned int frameBits = rc.averageBitRate / (fps ? fps : 60u);
        rc.vbvBufferSize = frameBits < 16000u ? 16000u : frameBits;
        rc.vbvInitialDelay = rc.vbvBufferSize;
    }

    VideoFormat format = VideoFormat::AVC;
    HMODULE dll = nullptr;
    NV_ENCODE_API_FUNCTION_LIST fn = {};
    void* session = nullptr;
    NV_ENC_REGISTERED_PTR reg = nullptr;
    NV_ENC_OUTPUT_PTR bs = nullptr;
    NV_ENC_CONFIG cfg = {};
    NV_ENC_INITIALIZE_PARAMS ip = {};
    unsigned int w = 0, h = 0, fps = 0, kbps = 0;
    unsigned long long frameIdx = 0;
    VideoClock clock;
    ogv_media::PendingTags tags;
    bool inited = false, gotIDR = false;
    int lastStatus = 0;
    char err[256] = {0};
    std::vector<unsigned char> out;

    void destroy() {
        if (session && fn.nvEncDestroyBitstreamBuffer && bs) fn.nvEncDestroyBitstreamBuffer(session, bs);
        bs = nullptr;
        if (session && fn.nvEncUnregisterResource && reg) fn.nvEncUnregisterResource(session, reg);
        reg = nullptr;
        if (session && fn.nvEncDestroyEncoder) fn.nvEncDestroyEncoder(session);
        session = nullptr;
        inited = false;
        gotIDR = false;
        tags.clear();
        // 注意：dll 与 fn 保留，避免反复 LoadLibrary（与 UU 的 "reusing pre-set allocator" 同义）
    }

    bool loadApi() {
        if (fn.nvEncOpenEncodeSessionEx) return true;
        if (!dll) dll = LoadLibraryW(L"nvEncodeAPI64.dll");
        if (!dll) { snprintf(err, sizeof(err), "nvEncodeAPI64.dll not found"); return false; }
        typedef NVENCSTATUS (NVENCAPI *PFN_CREATE)(NV_ENCODE_API_FUNCTION_LIST*);
        PFN_CREATE create = (PFN_CREATE)GetProcAddress(dll, "NvEncodeAPICreateInstance");
        if (!create) { snprintf(err, sizeof(err), "NvEncodeAPICreateInstance not found"); return false; }
        // 关键：NV_ENCODE_API_FUNCTION_LIST.version 必须填 NV_ENCODE_API_FUNCTION_LIST_VER
        // （结构体版本 2 与编译期 API 版本打包），填 NVENCAPI_VERSION 驱动会直接回
        // NV_ENC_ERR_INVALID_VERSION(15)。NVENCAPI_VERSION 只用于 OPEN_ENCODE_SESSION_EX_PARAMS.apiVersion。
        typedef NVENCSTATUS (NVENCAPI *PFN_MAXVER)(unsigned int*);
        unsigned int drvMax = 0;
        PFN_MAXVER maxver = (PFN_MAXVER)GetProcAddress(dll, "NvEncodeAPIGetMaxSupportedVersion");
        if (maxver) maxver(&drvMax);

        NV_ENCODE_API_FUNCTION_LIST fl = {};
        fl.version = NV_ENCODE_API_FUNCTION_LIST_VER;
        NVENCSTATUS s = create(&fl);
        if (s != NV_ENC_SUCCESS) {
            snprintf(err, sizeof(err), "NvEncodeAPICreateInstance failed (%d) driverMax=0x%x header=%u.%u",
                     (int)s, drvMax, (unsigned)(NVENCAPI_VERSION & 0xff), (unsigned)(NVENCAPI_VERSION >> 24));
            return false;
        }
        snprintf(err, sizeof(err), "nvEncodeAPI %u.%u ready (driver max 0x%x)",
                 (unsigned)(NVENCAPI_VERSION & 0xff), (unsigned)(NVENCAPI_VERSION >> 24), drvMax);
        fn = fl;
        return true;
    }

    bool init(ID3D11Device* dev, ID3D11Texture2D* nv12, unsigned int W, unsigned int H,
              unsigned int FPS, unsigned int KBPS, VideoFormat requested = VideoFormat::AVC) {
        destroy();
        format = requested;
        const bool av1 = format == VideoFormat::AV1 || format == VideoFormat::AV1_PQ;
        const bool pq = format == VideoFormat::AV1_PQ || format == VideoFormat::HEVC_PQ;
        const GUID codec = av1 ? NV_ENC_CODEC_AV1_GUID : format == VideoFormat::AVC ? NV_ENC_CODEC_H264_GUID : NV_ENC_CODEC_HEVC_GUID;
        D3D11_TEXTURE2D_DESC desc{};
        if (!nv12) return false;
        nv12->GetDesc(&desc);
        if (desc.Format != (pq ? DXGI_FORMAT_P010 : DXGI_FORMAT_NV12) || desc.Width != W || desc.Height != H) {
            snprintf(err, sizeof(err), "incompatible encoder texture"); return false;
        }
        w = W; h = H; fps = FPS ? FPS : 60; kbps = KBPS ? KBPS : 20000;
        if (!loadApi()) return false;

        NV_ENC_OPEN_ENCODE_SESSION_EX_PARAMS sp = {};
        sp.version = NV_ENC_OPEN_ENCODE_SESSION_EX_PARAMS_VER;
        sp.deviceType = NV_ENC_DEVICE_TYPE_DIRECTX;
        sp.device = dev;
        sp.apiVersion = NVENCAPI_VERSION;
        NVENCSTATUS s = fn.nvEncOpenEncodeSessionEx(&sp, &session);
        if (s != NV_ENC_SUCCESS) {
            lastStatus = (int)s;
            snprintf(err, sizeof(err), "nvEncOpenEncodeSessionEx failed (%d)", (int)s);
            session = nullptr;
            return false;
        }

        NV_ENC_PRESET_CONFIG pc = {};
        pc.version = NV_ENC_PRESET_CONFIG_VER;
        pc.presetCfg.version = NV_ENC_CONFIG_VER;
        s = fn.nvEncGetEncodePresetConfigEx(session, codec,
                NV_ENC_PRESET_P1_GUID, NV_ENC_TUNING_INFO_ULTRA_LOW_LATENCY, &pc);
        if (s != NV_ENC_SUCCESS) {
            lastStatus = (int)s;
            snprintf(err, sizeof(err), "nvEncGetEncodePresetConfigEx failed (%d)", (int)s);
            destroy();
            return false;
        }

        cfg = pc.presetCfg;
        cfg.version = NV_ENC_CONFIG_VER;
        cfg.profileGUID = NV_ENC_H264_PROFILE_HIGH_GUID;
        cfg.gopLength = videoGOP(fps);
        cfg.frameIntervalP = 1;                       // 无 B 帧：最低延迟
        cfg.rcParams.rateControlMode = NV_ENC_PARAMS_RC_CBR;
        applyRate(cfg, kbps);
        cfg.rcParams.zeroReorderDelay = 1;
        cfg.rcParams.enableMinQP = 0;
        const auto depth = pq ? NV_ENC_BIT_DEPTH_10 : NV_ENC_BIT_DEPTH_8;
        if (av1) {
            cfg.profileGUID = NV_ENC_AV1_PROFILE_MAIN_GUID;
            auto& c = cfg.encodeCodecConfig.av1Config;
            c.inputBitDepth = c.outputBitDepth = depth;
            c.repeatSeqHdr = 1;
            c.idrPeriod = cfg.gopLength;
            if (pq) {
                c.colorPrimaries = NV_ENC_VUI_COLOR_PRIMARIES_BT2020;
                c.transferCharacteristics = NV_ENC_VUI_TRANSFER_CHARACTERISTIC_SMPTE2084;
                c.matrixCoefficients = NV_ENC_VUI_MATRIX_COEFFS_BT2020_NCL;
                c.colorRange = 0;
            }
        } else if (format != VideoFormat::AVC) {
            cfg.profileGUID = pq ? NV_ENC_HEVC_PROFILE_MAIN10_GUID : NV_ENC_HEVC_PROFILE_MAIN_GUID;
            auto& c = cfg.encodeCodecConfig.hevcConfig;
            c.inputBitDepth = c.outputBitDepth = depth;
            c.repeatSPSPPS = 1;
            c.idrPeriod = cfg.gopLength;
            if (pq) {
                auto& v = c.hevcVUIParameters;
                v.videoSignalTypePresentFlag = v.colourDescriptionPresentFlag = 1;
                v.videoFullRangeFlag = 0;
                v.colourPrimaries = NV_ENC_VUI_COLOR_PRIMARIES_BT2020;
                v.transferCharacteristics = NV_ENC_VUI_TRANSFER_CHARACTERISTIC_SMPTE2084;
                v.colourMatrix = NV_ENC_VUI_MATRIX_COEFFS_BT2020_NCL;
            }
        } else {
            cfg.encodeCodecConfig.h264Config.repeatSPSPPS = 1;
            cfg.encodeCodecConfig.h264Config.idrPeriod = videoGOP(fps);
            cfg.encodeCodecConfig.h264Config.outputAUD = 0;
            cfg.encodeCodecConfig.h264Config.sliceMode = 0;
            cfg.encodeCodecConfig.h264Config.sliceModeData = 0;
        }

        ip = {};
        ip.version = NV_ENC_INITIALIZE_PARAMS_VER;
        ip.encodeGUID = codec;
        ip.presetGUID = NV_ENC_PRESET_P4_GUID;
        ip.tuningInfo = NV_ENC_TUNING_INFO_ULTRA_LOW_LATENCY;
        ip.encodeWidth = w;
        ip.encodeHeight = h;
        ip.darWidth = w;
        ip.darHeight = h;
        ip.frameRateNum = fps;
        ip.frameRateDen = 1;
        ip.enablePTD = 1;
        ip.encodeConfig = &cfg;
        s = fn.nvEncInitializeEncoder(session, &ip);
        if (s != NV_ENC_SUCCESS) {
            lastStatus = (int)s;
            snprintf(err, sizeof(err), "nvEncInitializeEncoder failed (%d)", (int)s);
            destroy();
            return false;
        }

        NV_ENC_REGISTER_RESOURCE rr = {};
        rr.version = NV_ENC_REGISTER_RESOURCE_VER;
        rr.resourceType = NV_ENC_INPUT_RESOURCE_TYPE_DIRECTX;
        rr.width = w;
        rr.height = h;
        rr.pitch = 0;
        rr.subResourceIndex = 0;
        rr.resourceToRegister = (void*)nv12;
        rr.bufferFormat = pq ? NV_ENC_BUFFER_FORMAT_YUV420_10BIT : NV_ENC_BUFFER_FORMAT_NV12;
        rr.bufferUsage = NV_ENC_INPUT_IMAGE;
        s = fn.nvEncRegisterResource(session, &rr);
        if (s != NV_ENC_SUCCESS) {
            lastStatus = (int)s;
            D3D11_TEXTURE2D_DESC tdesc = {};
            if (nv12) nv12->GetDesc(&tdesc);
            snprintf(err, sizeof(err), "nvEncRegisterResource failed (%d, bind flags 0x%x)",
                     (int)s, (unsigned)tdesc.BindFlags);
            destroy();
            return false;
        }
        reg = rr.registeredResource;

        NV_ENC_CREATE_BITSTREAM_BUFFER cb = {};
        cb.version = NV_ENC_CREATE_BITSTREAM_BUFFER_VER;
        cb.size = 0;                                   // 0 = 驱动自选足够大小
        s = fn.nvEncCreateBitstreamBuffer(session, &cb);
        if (s != NV_ENC_SUCCESS) {
            lastStatus = (int)s;
            snprintf(err, sizeof(err), "nvEncCreateBitstreamBuffer failed (%d)", (int)s);
            destroy();
            return false;
        }
        bs = cb.bitstreamBuffer;
        inited = true;
        return true;
    }

    // 1=产出一帧码流 0=需要更多输入 -1=失败
    int encode(bool forceIdr, const unsigned char** data, int* len, uint64_t tag = 0, uint64_t* result = nullptr) {
        if (result) *result = 0;
        if (!inited) return -1;
        NV_ENC_MAP_INPUT_RESOURCE mi = {};
        mi.version = NV_ENC_MAP_INPUT_RESOURCE_VER;
        mi.registeredResource = reg;
        NVENCSTATUS s = fn.nvEncMapInputResource(session, &mi);
        if (s != NV_ENC_SUCCESS) {
            lastStatus = (int)s;
            snprintf(err, sizeof(err), "nvEncMapInputResource failed (%d)", (int)s);
            return -1;
        }
        NV_ENC_PIC_PARAMS pp = {};
        pp.version = NV_ENC_PIC_PARAMS_VER;
        pp.inputWidth = w;
        pp.inputHeight = h;
        pp.inputPitch = 0;
        pp.inputBuffer = mi.mappedResource;
        pp.outputBitstream = bs;
        pp.bufferFmt = mi.mappedBufferFmt;
        pp.pictureStruct = NV_ENC_PIC_STRUCT_FRAME;
        pp.frameIdx = (unsigned int)(frameIdx++);
        // Same per-submission clock as MF. OutputTimeStamp matches our nonzero
        // input key even if the backend buffered this offer.
        pp.inputTimeStamp = clock.take(fps, pp.inputDuration);
        if (forceIdr)
            pp.encodePicFlags = NV_ENC_PIC_FLAG_FORCEIDR | NV_ENC_PIC_FLAG_OUTPUT_SPSPPS;
        s = fn.nvEncEncodePicture(session, &pp);
        fn.nvEncUnmapInputResource(session, mi.mappedResource);
        if (s == NV_ENC_SUCCESS || s == NV_ENC_ERR_NEED_MORE_INPUT) tags.remember(pp.inputTimeStamp, tag);
        if (s == NV_ENC_ERR_NEED_MORE_INPUT) return 0;
        if (s != NV_ENC_SUCCESS) {
            lastStatus = (int)s;
            snprintf(err, sizeof(err), "nvEncEncodePicture failed (%d)", (int)s);
            return -1;
        }

        NV_ENC_LOCK_BITSTREAM lb = {};
        lb.version = NV_ENC_LOCK_BITSTREAM_VER;
        lb.outputBitstream = bs;
        lb.doNotWait = 0;
        s = fn.nvEncLockBitstream(session, &lb);
        if (s != NV_ENC_SUCCESS) {
            lastStatus = (int)s;
            snprintf(err, sizeof(err), "nvEncLockBitstream failed (%d)", (int)s);
            return -1;
        }
        const unsigned char* raw = (const unsigned char*)lb.bitstreamBufferPtr;
        if (lb.bitstreamSizeInBytes > INT_MAX || (!raw && lb.bitstreamSizeInBytes)) {
            tags.clear(); fn.nvEncUnlockBitstream(session, bs);
            snprintf(err, sizeof(err), "invalid NVENC output buffer"); return -1;
        }
        if (!lb.bitstreamSizeInBytes) {
            tags.take(lb.outputTimeStamp); fn.nvEncUnlockBitstream(session, bs);
            *data = nullptr; *len = 0; return 0;
        }
        int n = (int)lb.bitstreamSizeInBytes;
        gotIDR = (lb.pictureType == NV_ENC_PIC_TYPE_IDR) || (lb.pictureType == NV_ENC_PIC_TYPE_I);
        // NVENC 原始输出就是 Annex-B（00 00 00 01 起始码，IDR 帧自带 SPS/PPS）。
        // 客户端链路（isIDR / MF H264 解码器 / 空 avcC）与 MF 软件编码路径一致，都吃 Annex-B；
        // 若转成 AVCC 长度前缀，isIDR 找不到起始码、解码器又拿不到 MF_MT_USER_DATA，会全程 decOut=0 黑屏。
        out.assign(raw, raw + n);
        const uint64_t matched = tags.take(lb.outputTimeStamp);
        if (result && matched) {
            // A timestamp on configuration data alone must not retire the
            // last picture. Unknown framing opts out of coalescing.
            const bool picture = format == VideoFormat::AVC ? ogv_media::hasPicture(raw, out.size()) :
                format == VideoFormat::HEVC ? ogv_media::hasHEVCPicture(raw, out.size()) :
                format == VideoFormat::AV1 && ogv_media::hasAV1Picture(raw, out.size());
            if (picture) *result = matched;
        }
        fn.nvEncUnlockBitstream(session, bs);
        *data = out.data();
        *len = (int)out.size();
        return *len > 0 ? 1 : 0;
    }

    bool setBitrate(unsigned int KBPS) {
        if (!inited || !KBPS) return false;
        // Commit the driver-approved config only after success. A rejected
        // reconfigure must not poison later requests or fallback telemetry.
        NV_ENC_CONFIG next = cfg;
        applyRate(next, KBPS);
        NV_ENC_RECONFIGURE_PARAMS rp = {};
        rp.version = NV_ENC_RECONFIGURE_PARAMS_VER;
        rp.reInitEncodeParams = ip;
        rp.reInitEncodeParams.encodeConfig = &next;
        rp.resetEncoder = 1; rp.forceIDR = 1;
        NVENCSTATUS s = fn.nvEncReconfigureEncoder(session, &rp);
        if (s != NV_ENC_SUCCESS) {
            lastStatus = (int)s;
            snprintf(err, sizeof(err), "nvEncReconfigureEncoder failed (%d)", (int)s);
            return false;
        }
        kbps = KBPS; cfg = next; ip.encodeConfig = &cfg;
        tags.clear(); // resetEncoder invalidates the old timing window
        return true;
    }
};

static NVEnc gNvenc;

// ---------------- 采集 ----------------
struct Dup {
    Cm<ID3D11Device> dev;
    Cm<ID3D11DeviceContext> ctx;
    Cm<IDXGIOutputDuplication> dupl;
    Cm<ID3D11Texture2D> staging;
    UINT w = 0, h = 0;
    int index = 0;
    std::vector<BYTE> frame;
    Conv conv;
    bool outputPending = false;
    bool useConv = false;
    HRESULT lastAcquire = S_OK;
    enum Layout { Empty, BGRA, NV12 } last = Empty;
    bool legacyBGRA = false; // a raw next_nv12 caller may immediately request BGRA

    bool open(int idx, char* err, int errLen, const wchar_t* device = nullptr) {
        index = idx;
        Cm<IDXGIFactory1> factory;
        if (FAILED(CreateDXGIFactory1(IID_IDXGIFactory1, (void**)&factory))) {
            snprintf(err, errLen, "CreateDXGIFactory1 failed");
            return false;
        }
        int order = 0;
        for (UINT ai = 0;; ++ai) {
            Cm<IDXGIAdapter> ad;
            if (factory->EnumAdapters(ai, &ad) == DXGI_ERROR_NOT_FOUND) break;
            HRESULT hr = D3D11CreateDevice(ad.get(), D3D_DRIVER_TYPE_UNKNOWN, nullptr,
                                           D3D11_CREATE_DEVICE_BGRA_SUPPORT, nullptr, 0,
                                           D3D11_SDK_VERSION, &dev, nullptr, &ctx);
            if (FAILED(hr)) continue;
            for (UINT oi = 0;; ++oi) {
                Cm<IDXGIOutput> out;
                if (ad->EnumOutputs(oi, &out) == DXGI_ERROR_NOT_FOUND) break;
                if (!out) break;
                if (device) {
                    DXGI_OUTPUT_DESC desc{};
                    if (FAILED(out->GetDesc(&desc)) || !desc.AttachedToDesktop || std::wcscmp(desc.DeviceName, device) != 0) continue;
                } else if (order++ != idx) continue;
                Cm<IDXGIOutput1> o1;
                if (FAILED(out->QueryInterface(IID_IDXGIOutput1, (void**)&o1))) {
                    snprintf(err, errLen, "output %d has no IDXGIOutput1", idx);
                    return false;
                }
                HRESULT dhr = o1->DuplicateOutput(dev.get(), &dupl);
                if (FAILED(dhr)) {
                    snprintf(err, errLen, "DuplicateOutput(%d) failed: 0x%08lX", idx, (unsigned long)dhr);
                    return false;
                }
                DXGI_OUTDUPL_DESC dd{};
                dupl->GetDesc(&dd);
                w = dd.ModeDesc.Width;
                h = dd.ModeDesc.Height;
                if (!w || !h || uint64_t(w) * h > INT_MAX / 4) {
                    snprintf(err, errLen, "invalid duplication surface size"); return false;
                }
                D3D11_TEXTURE2D_DESC td{};
                td.Width = w; td.Height = h; td.MipLevels = 1; td.ArraySize = 1;
                td.Format = DXGI_FORMAT_B8G8R8A8_UNORM;
                td.SampleDesc.Count = 1;
                td.Usage = D3D11_USAGE_STAGING;
                td.CPUAccessFlags = D3D11_CPU_ACCESS_READ;
                if (FAILED(dev->CreateTexture2D(&td, nullptr, &staging))) {
                    snprintf(err, errLen, "CreateTexture2D failed");
                    return false;
                }
                // Choose the output once, before acquisition or registration.
                // Don't allocate a native-size NV12 pair just to replace it.
                outputPending = true;
                return true;
            }
            if (!device && order > idx) break;
        }
        if (device) snprintf(err, errLen, "display device no longer available");
        else snprintf(err, errLen, "no duplicatable output at %d", idx);
        return false;
    }

    bool initOutput(UINT outW, UINT outH) {
        outputPending = false;
        useConv = !(outW % 2 || outH % 2) && conv.init(dev.get(), ctx.get(), w, h, outW, outH);
        if (!useConv) conv.close(); // same-size BGRA staging remains available
        return useConv;
    }

    void ensureOutput() {
        if (outputPending) initOutput(w, h);
    }

    static bool inputPriority(bool available, DWORD last, DWORD now) {
        const DWORD elapsed = now - last; // modulo 2^32, reject ambiguous/future times
        return !available || !last || elapsed <= 250 || elapsed >= 0x80000000UL;
    }
    static bool sessionInputPriority() {
        LASTINPUTINFO li{}; li.cbSize = sizeof(li);
        const bool available = GetLastInputInfo(&li) != FALSE;
        return inputPriority(available, li.dwTime, GetTickCount());
    }

    template<class RectReader>
    static void describe(RectReader* dupl, UINT w, UINT h, const DXGI_OUTDUPL_FRAME_INFO& fi,
                         OgvActivity& a, bool (*input)() = sessionInputPriority) {
        a.width = w; a.height = h;
        a.newContent = fi.LastPresentTime.QuadPart > 0;
        a.pointer = fi.LastMouseUpdateTime.QuadPart != 0 || fi.PointerShapeBufferSize != 0;
        if (fi.RectsCoalesced || fi.ProtectedContentMaskedOut || fi.LastPresentTime.QuadPart < 0) return;
        if (!a.newContent) {
            // Pointer-only wakes have no desktop presentation and need full speed.
            a.known = a.pointer && !fi.AccumulatedFrames && !fi.TotalMetadataBufferSize;
            return;
        }
        const UINT total = fi.TotalMetadataBufferSize;
        if (fi.AccumulatedFrames != 1 || !total || total > ogv_media::maxRects * sizeof(DXGI_OUTDUPL_MOVE_RECT)) return;
        DXGI_OUTDUPL_MOVE_RECT moves[ogv_media::maxRects]; RECT dirty[ogv_media::maxRects];
        UINT nm = 0, nd = 0;
        if (dupl->GetFrameMoveRects(sizeof(moves), moves, &nm) != S_OK || nm > sizeof(moves) ||
            dupl->GetFrameDirtyRects(sizeof(dirty), dirty, &nd) != S_OK || nd > sizeof(dirty) ||
            !ogv_media::completeMetadata(total, nm, nd, sizeof(moves[0]), sizeof(dirty[0]))) return;
        ogv_media::Bounds box{w, h};
        for (UINT i = 0; i < nm / sizeof(moves[0]); ++i) {
            const auto& m = moves[i]; const auto& r = m.DestinationRect;
            if (!box.move(m.SourcePoint.x, m.SourcePoint.y, r.left, r.top, r.right, r.bottom)) return;
        }
        for (UINT i = 0; i < nd / sizeof(dirty[0]); ++i) {
            const auto& r = dirty[i];
            if (!box.add(r.left, r.top, r.right, r.bottom)) return;
        }
        if (!box.have) return;
        memcpy(a.bounds, box.r, sizeof(box.r));
        a.moved = nm != 0; a.dirtyCount = nd / sizeof(dirty[0]); a.known = 1;
        if (!a.pointer && !a.moved) a.localInput = input();
    }

    static bool canCheckRepaint(const OgvActivity& a) {
        return a.known && a.newContent && !a.pointer && !a.moved && !a.localInput;
    }

    bool storeBGRA(const D3D11_MAPPED_SUBRESOURCE& mp, Layout previous, bool conversionFailed, OgvActivity& a) {
        const UINT row = w * 4;
        if (!mp.pData || mp.RowPitch < row) return false;
        // Give the transition full priority even if a raw BGRA call preceded it.
        if (conversionFailed) a.known = 0;
        // Enc::toNV12 reads frame and writes its own buffer, never this cache.
        a.identical = storeVisible(frame, static_cast<const BYTE*>(mp.pData), mp.RowPitch,
                                   row, h, previous == BGRA && canCheckRepaint(a));
        return true;
    }

    // Metadata and both pixel paths refer to the same acquisition. A failed
    // conversion must not wait for another presentation on a static desktop.
    int next(int timeoutMs, bool preferGPU, unsigned char** data, int* len, int* nv12, OgvActivity* activity) {
        return nextFrom(dupl.get(), timeoutMs, preferGPU, data, len, nv12, activity);
    }

    template<class FrameSource>
    int nextFrom(FrameSource* source, int timeoutMs, bool preferGPU, unsigned char** data, int* len, int* nv12, OgvActivity* activity) {
        *data = nullptr; *len = 0; *nv12 = 0; legacyBGRA = false;
        if (activity) *activity = {};
        if (!source) { last = Empty; return -1; }
        ensureOutput();
        DXGI_OUTDUPL_FRAME_INFO fi{}; Cm<IDXGIResource> res;
        const HRESULT hr = source->AcquireNextFrame(timeoutMs, &fi, &res);
        lastAcquire = hr;
        if (hr == DXGI_ERROR_WAIT_TIMEOUT) return 0; // only timeout preserves the cache
        const Layout previous = std::exchange(last, Empty);
        if (hr == DXGI_ERROR_ACCESS_LOST || hr == DXGI_ERROR_DEVICE_REMOVED || hr == DXGI_ERROR_DEVICE_RESET) return -1;
        if (FAILED(hr)) return -2;
        Cm<ID3D11Texture2D> tex;
        if (res) res->QueryInterface(IID_ID3D11Texture2D, (void**)&tex);
        D3D11_TEXTURE2D_DESC d{}; if (tex) tex->GetDesc(&d);
        if (d.Width != w || d.Height != h || d.Format != DXGI_FORMAT_B8G8R8A8_UNORM ||
            d.MipLevels != 1 || d.ArraySize != 1 || d.SampleDesc.Count != 1 || d.SampleDesc.Quality) {
            source->ReleaseFrame(); return -1; // CopyResource would silently leave stale pixels on a mode change
        }
        OgvActivity candidate{};
        if (activity) describe(source, w, h, fi, candidate);
        const bool triedGPU = preferGPU && useConv;
        // NVENC owns one registered texture. Unresolved evidence for its old
        // pixels expires before that texture can be overwritten by a new blt.
        if (triedGPU && gNvenc.tags.live) gNvenc.tags.clear();
        const bool blt = triedGPU && conv.blt(ctx.get(), tex.get());
        if (!blt) ctx->CopyResource(staging.get(), tex.get());
        if (FAILED(source->ReleaseFrame())) return -1;
        if (blt) {
            const BYTE* p = nullptr;
            const bool compare = previous == NV12 && canCheckRepaint(candidate);
            if (conv.readback(ctx.get(), &p, len, compare ? &candidate.identical : nullptr)) {
                last = NV12; *data = const_cast<BYTE*>(p); *nv12 = 1;
                if (activity) *activity = candidate;
                return 1;
            }
            // blt copied this acquisition into our own BGRA texture before
            // releasing DXGI; it remains valid even though NV12 Map failed.
            ctx->CopyResource(staging.get(), conv.bgraTex.get());
        }
        if (triedGPU) useConv = false;
        D3D11_MAPPED_SUBRESOURCE mp{};
        if (FAILED(ctx->Map(staging.get(), 0, D3D11_MAP_READ, 0, &mp))) return -1;
        const bool valid = storeBGRA(mp, previous, triedGPU, candidate);
        ctx->Unmap(staging.get(), 0);
        if (!valid) return -1;
        last = BGRA; *data = frame.data(); *len = (int)frame.size();
        if (activity) *activity = candidate;
        return 1;
    }

    void close() {
        dupl.reset(); staging.reset(); conv.close(); outputPending = useConv = false;
        last = Empty; legacyBGRA = false; w = h = 0;
        ctx.reset(); dev.reset(); frame.clear();
    }
};

Dup gDup;

// ---------------- 编码 ----------------
static void mlog(const char* what) {
    FILE* f = fopen("media.log", "a");
    if (!f) return;
    SYSTEMTIME st; GetLocalTime(&st);
    fprintf(f, "%02d:%02d:%02d.%03d %s\n", st.wHour, st.wMinute, st.wSecond, st.wMilliseconds, what);
    fclose(f);
}

struct Enc {
    bool browser = false;
    Cm<IMFTransform> mft;
    UINT w = 0, h = 0, fps = 60;
    // Off the zero-based frame grid: a synthesized zero/rounded clock is not
    // a receipt. Keep the timeline monotonic across opens; forget the ledger.
    VideoClock clock;
    ogv_media::PendingTags tags;
    ogv_media::BatchTag batch;
    uint64_t hwStamps[3]{};
    DWORD outSize = 0;
    bool async = false;
    Cm<IMFActivate> hwActivation; // the component that calls ActivateObject must shut it down
    Cm<IMFMediaEventGenerator> eg;
    bool needInput = true;
    DWORD outFlags = 0;
    std::vector<BYTE> nv12, avcc, out;
    ULONGLONG inCount = 0, outCount = 0;

    // 硬件编码用的 D3D11 设备与 NV12 输入纹理
    Cm<ID3D11Device> hwDev;
    Cm<ID3D11DeviceContext> hwCtx;
    Cm<IMFDXGIDeviceManager> hwMgr;
    UINT hwToken = 0;
    Cm<ID3D11Texture2D> hwTex[3];
    int hwTexIdx = 0;
    long long upUs = 0, pumpUs = 0;
    int pumpMax = 0, pinOk = 0, pinOkStat = 0;
    bool gotIDR = false;

    void forgetTags() { tags.clear(); batch = {}; memset(hwStamps, 0, sizeof(hwStamps)); }

    uint64_t stampSample(IMFSample* s) {
        uint64_t dur = 0; const uint64_t stamp = clock.take(fps, dur);
        const HRESULT hr = s->SetSampleTime((LONGLONG)stamp);
        const HRESULT hd = s->SetSampleDuration((LONGLONG)dur);
        if (!stamp) tags.clear();
        return SUCCEEDED(hr) && SUCCEEDED(hd) ? stamp : 0;
    }

    void appendOutput(IMFSample* got, DWORD status) {
        if (!got) return;
        Cm<IMFMediaBuffer> cont;
        if (FAILED(got->ConvertToContiguousBuffer(&cont)) || !cont) return;
        BYTE* p = nullptr; DWORD max = 0, len = 0;
        if (FAILED(cont->Lock(&p, &max, &len))) return;
        if (len && (!p || len > max || out.size() > INT_MAX || len > INT_MAX - out.size())) {
            batch.append(0); // preserve earlier bytes but never certify a corrupt batch
        } else if (len) {
            out.insert(out.end(), p, p + len);
            LONGLONG t = 0;
            const uint64_t seq = tags.live && SUCCEEDED(got->GetSampleTime(&t)) && t > 0 ? tags.take((uint64_t)t) : 0;
            batch.append(seq && !status && ogv_media::hasPicture(p, len) ? seq : 0);
        }
        cont->Unlock();
    }

    void makeOutType(UINT kbps, IMFMediaType** mt) {
        MFCreateMediaType(mt);
        (*mt)->SetGUID(MF_MT_MAJOR_TYPE, MFMediaType_Video);
        (*mt)->SetGUID(MF_MT_SUBTYPE, MFVideoFormat_H264);
        MFSetAttributeSize(*mt, MF_MT_FRAME_SIZE, w, h);
        MFSetAttributeRatio(*mt, MF_MT_FRAME_RATE, fps, 1);
        (*mt)->SetUINT32(MF_MT_AVG_BITRATE, kbps * 1000);
        (*mt)->SetUINT32(MF_MT_INTERLACE_MODE, MFVideoInterlace_Progressive);
        MFSetAttributeRatio(*mt, MF_MT_PIXEL_ASPECT_RATIO, 1, 1);
        (*mt)->SetUINT32(MF_MT_MPEG2_PROFILE, browser ? eAVEncH264VProfile_Main : eAVEncH264VProfile_High);
        // Let the MFT negotiate a level for the actual frame size, rate and bitrate.
    }
    void makeInType(IMFMediaType** mt) {
        MFCreateMediaType(mt);
        (*mt)->SetGUID(MF_MT_MAJOR_TYPE, MFMediaType_Video);
        (*mt)->SetGUID(MF_MT_SUBTYPE, MFVideoFormat_NV12);
        MFSetAttributeSize(*mt, MF_MT_FRAME_SIZE, w, h);
        (*mt)->SetUINT32(MF_MT_DEFAULT_STRIDE, w);
        MFSetAttributeRatio(*mt, MF_MT_FRAME_RATE, fps, 1);
        (*mt)->SetUINT32(MF_MT_INTERLACE_MODE, MFVideoInterlace_Progressive);
        MFSetAttributeRatio(*mt, MF_MT_PIXEL_ASPECT_RATIO, 1, 1);
    }
    bool negotiatedProfile(IMFTransform* t, UINT kbps) {
        Cm<IMFMediaType> in, outType;
        if (FAILED(t->GetInputCurrentType(0, &in)) || FAILED(t->GetOutputCurrentType(0, &outType))) return false;
        auto matches = [&](IMFMediaType* type) {
            UINT32 n = 0, d = 0;
            return type && SUCCEEDED(MFGetAttributeRatio(type, MF_MT_FRAME_RATE, &n, &d)) && d && uint64_t(fps) * d == n;
        };
        UINT32 bits = 0;
        return matches(in.get()) && matches(outType.get()) &&
               SUCCEEDED(outType->GetUINT32(MF_MT_AVG_BITRATE, &bits)) && bits == kbps * 1000;
    }

    bool setTypesOn(IMFTransform* t, UINT kbps) {
        Cm<IMFMediaType> ot, it;
        makeOutType(kbps, &ot.p);
        makeInType(&it.p);
        if (FAILED(t->SetOutputType(0, ot.get(), 0))) return false;
        return SUCCEEDED(t->SetInputType(0, it.get(), 0)) && negotiatedProfile(t, kbps);
    }

    // 硬件异步 MFT（NVIDIA/AMD/Intel）：输入是 D3D11 NV12 纹理
    bool openHW(UINT kbps) {
        D3D_FEATURE_LEVEL fl;
        if (FAILED(D3D11CreateDevice(nullptr, D3D_DRIVER_TYPE_HARDWARE, nullptr,
                D3D11_CREATE_DEVICE_BGRA_SUPPORT | D3D11_CREATE_DEVICE_VIDEO_SUPPORT,
                nullptr, 0, D3D11_SDK_VERSION, &hwDev, &fl, &hwCtx))) {
            mlog("openHW: d3d11 device failed");
            return false;
        }
        // MFT driver callbacks and the uploader share this immediate context.
        Cm<ID3D10Multithread> mt;
        if (FAILED(hwCtx->QueryInterface(IID_PPV_ARGS(&mt.p))) &&
            FAILED(hwDev->QueryInterface(IID_PPV_ARGS(&mt.p)))) return false;
        if (!mt) return false;
        mt->SetMultithreadProtected(TRUE);
        if (!mt->GetMultithreadProtected()) return false;
        if (FAILED(MFCreateDXGIDeviceManager(&hwToken, &hwMgr)) || !hwMgr) return false;
        if (FAILED(hwMgr->ResetDevice(hwDev.get(), hwToken))) { mlog("openHW: ResetDevice failed"); return false; }

        IMFActivate** acts = nullptr; UINT32 n = 0;
        const MFT_REGISTER_TYPE_INFO input = {MFMediaType_Video, MFVideoFormat_NV12};
        const MFT_REGISTER_TYPE_INFO output = {MFMediaType_Video, MFVideoFormat_H264};
        if (FAILED(MFTEnumEx(MFT_CATEGORY_VIDEO_ENCODER, MFT_ENUM_FLAG_HARDWARE, &input, &output, &acts, &n))) return false;
        bool ok = false;
        for (UINT32 i = 0; i < n; ++i) {
            // MFTEnumEx owns a reference per entry, including entries after
            // the selected transform. Frequent profile reopens must release all.
            Cm<IMFActivate> activation; activation.p = acts[i];
            if (ok || !activation) continue;
            UINT32 flags = 0; activation->GetUINT32(MF_TRANSFORM_FLAGS_Attribute, &flags);
            if (!(flags & MFT_ENUM_FLAG_HARDWARE)) continue;
            Cm<IMFTransform> cand;
            if (FAILED(activation->ActivateObject(IID_PPV_ARGS(&cand.p))) || !cand) continue;
            // A candidate that activated but fails negotiation also owns an event queue.
            // On success move the activation to the encoder; otherwise shut it down here.
            struct EndCandidate {
                Cm<IMFActivate>& activation;
                ~EndCandidate() { if (activation) activation->ShutdownObject(); }
            } endCandidate{activation};
            IMFTransform* t = cand.get();
            Cm<IMFAttributes> at;
            if (FAILED(t->GetAttributes(&at)) || !at) continue;
            UINT32 isAsync = 0; at->GetUINT32(MF_TRANSFORM_ASYNC, &isAsync);
            if (!isAsync) continue;
            if (FAILED(at->SetUINT32(MF_TRANSFORM_ASYNC_UNLOCK, 1))) continue;
            at->SetUINT32(MF_LOW_LATENCY, 1);
            if (FAILED(t->ProcessMessage(MFT_MESSAGE_SET_D3D_MANAGER, (ULONG_PTR)hwMgr.get()))) continue;
            if (!setTypesOn(t,kbps)) continue;
            Cm<IMFMediaEventGenerator> g;
            if (FAILED(t->QueryInterface(IID_IMFMediaEventGenerator, (void**)&g))) continue;

            D3D11_TEXTURE2D_DESC td{};
            td.Width = w; td.Height = h; td.MipLevels = 1; td.ArraySize = 1;
            td.Format = DXGI_FORMAT_NV12; td.SampleDesc.Count = 1;
            td.Usage = D3D11_USAGE_DEFAULT; td.BindFlags = D3D11_BIND_RENDER_TARGET;
            bool texOk = true;
            for (int k = 0; k < 3; ++k) {
                if (FAILED(hwDev->CreateTexture2D(&td, nullptr, &hwTex[k]))) texOk = false;
            }
            if (!texOk) { for (int k = 0; k < 3; ++k) hwTex[k].reset(); continue; }

            configureGOP(t);
            t->ProcessMessage(MFT_MESSAGE_NOTIFY_BEGIN_STREAMING, 0);
            t->ProcessMessage(MFT_MESSAGE_NOTIFY_START_OF_STREAM, 0);
            MFT_OUTPUT_STREAM_INFO osi{};
            DWORD fl2 = 0;
            if (SUCCEEDED(t->GetOutputStreamInfo(0, &osi))) { outSize = osi.cbSize; fl2 = osi.dwFlags; }
            eg.p = g.p; g.p = nullptr;
            outFlags = fl2; needInput = false; async = true;
            mft.p = cand.p; cand.p = nullptr;
            hwActivation.p = activation.p; activation.p = nullptr;
            ok = true;
        }
        if (acts) CoTaskMemFree(acts);
        mlog(ok ? "openHW success (d3d11 nv12 texture)" : "openHW failed");
        return ok;
    }

    bool takeOutput(bool discard = false) {
        MFT_OUTPUT_DATA_BUFFER odb{};
        odb.dwStreamID = 0;
        Cm<IMFSample> provided;
        Cm<IMFMediaBuffer> ob;
        Cm<IMFSample> owned;
        if (!(outFlags & MFT_OUTPUT_STREAM_PROVIDES_SAMPLES)) {
            if (FAILED(MFCreateSample(&provided)) || !provided ||
                FAILED(MFCreateMemoryBuffer(outSize ? outSize : w * h * 4, &ob)) || !ob ||
                FAILED(provided->AddBuffer(ob.get()))) return false;
            odb.pSample = provided.get();
        }
        DWORD st = 0;
        HRESULT hr = mft->ProcessOutput(0, 1, &odb, &st);
        Cm<IMFCollection> events; events.p = odb.pEvents;
        if (odb.pSample && odb.pSample != provided.get()) owned.p = odb.pSample;
        if (discard) return SUCCEEDED(hr);
        if (hr == MF_E_TRANSFORM_STREAM_CHANGE) {
            tags.clear(); if (!out.empty()) batch.append(0); // the output stream has renegotiated
            Cm<IMFMediaType> avail;
            if (SUCCEEDED(mft->GetOutputAvailableType(0, 0, &avail))) mft->SetOutputType(0, avail.get(), 0);
            return false;
        }
        if (FAILED(hr)) return false;
        IMFSample* got = odb.pSample ? odb.pSample : provided.get();
        appendOutput(got, odb.dwStatus);
        needInput = true;
        return true;
    }

    // 事件泵：返回 true 表示这次取到了一段输出
    bool pump() {
        for (int i = 0; i < 64; ++i) {
            if (!eg) return false;
            Cm<IMFMediaEvent> ev;
            HRESULT hr = eg->GetEvent(MF_EVENT_FLAG_NO_WAIT, &ev);
            if (FAILED(hr)) return false;
            MediaEventType t = 0; ev->GetType(&t);
            if (t == METransformNeedInput) needInput = true;
            else if (t == METransformHaveOutput) {
                if (takeOutput()) return true;
            }
        }
        return false;
    }

    // 返回第一个 VCL（切片）NAL 的类型：5=IDR，1=非关键帧。
    static int firstVclType(const std::vector<BYTE>& d) {
        for (size_t i = 0; i + 4 < d.size(); ++i) {
            if (d[i] == 0 && d[i + 1] == 0 && d[i + 2] == 1) {
                int t = d[i + 3] & 0x1F;
                if (t == 1 || t == 5) return t;
            }
        }
        return 0;
    }

    // 扫描 AnnexB 码流里是否出现 IDR(5) 或 SPS(7)。
    static bool hasIDR(const std::vector<BYTE>& d) {
        for (size_t i = 0; i + 4 < d.size(); ++i) {
            if (d[i] == 0 && d[i + 1] == 0 && d[i + 2] == 1) {
                int t = d[i + 3] & 0x1F;
                if (t == 5 || t == 7) return true;
            }
        }
        return false;
    }

    bool submitAsync(const BYTE* nv, uint64_t tag) {
        // 先收掉已完成输出（异步 MFT 有 1-3 帧流水延迟，绝不阻塞等待）
        pump();
        // 第一个关键帧出来之前，每帧都向 MFT 请求 IDR：NVENC 有时第一帧给的是 P 帧，
        // 客户端拿不到 SPS/PPS 就永远解不出画面。
        if (!gotIDR) codecAPI(CODECAPI_AVEncVideoForceKeyFrame, 1);
        const int slot = hwTexIdx;
        // The three-input texture pool may lap an asynchronous MFT. Reusing a
        // surface before its timestamp was observed means its old pixels are
        // no longer provable; keep encoding but never report that old receipt.
        tags.take(hwStamps[slot]); hwStamps[slot] = 0;
        ID3D11Texture2D* tex = hwTex[slot].get();
        hwTexIdx = (hwTexIdx + 1) % 3;
        LARGE_INTEGER q0, q1, q2, freq;
        QueryPerformanceFrequency(&freq);
        QueryPerformanceCounter(&q0);
        hwCtx->UpdateSubresource(tex, 0, nullptr, nv, w, 0);
        Cm<IMFMediaBuffer> buf;
        if (FAILED(MFCreateDXGISurfaceBuffer(__uuidof(ID3D11Texture2D), tex, 0, FALSE, &buf))) return false;
        Cm<IMFSample> s;
        if (FAILED(MFCreateSample(&s)) || FAILED(s->AddBuffer(buf.get()))) return false;
        const uint64_t stamp = stampSample(s.get());
        HRESULT pin = E_FAIL;
        for (int tries = 0; tries < 4; ++tries) {
            pin = mft->ProcessInput(0, s.get(), 0);
            if (SUCCEEDED(pin)) { tags.remember(stamp, tag); hwStamps[slot] = stamp; ++inCount; break; }
            Sleep(1);
            pump();
        }
        QueryPerformanceCounter(&q1);
        pump();
        QueryPerformanceCounter(&q2);
        if (pinOkStat >= 0) {
            upUs += (q1.QuadPart - q0.QuadPart) * 1000000 / freq.QuadPart;
            pumpUs += (q2.QuadPart - q1.QuadPart) * 1000000 / freq.QuadPart;
            ++pumpMax;
            if (pumpMax >= 60) {
                char b[128];
                snprintf(b, sizeof b, "enc stat submit=%d update=%lldus pump=%lldus out=%d",
                         (int)pinOk, (long long)(upUs / pumpMax), (long long)(pumpUs / pumpMax), (int)out.size());
                mlog(b);
                upUs = 0; pumpUs = 0; pumpMax = 0; pinOk = 0;
            }
        }
        (void)q1; (void)q2;
        return SUCCEEDED(pin);
    }

    // The pump can drain a previous picture before we allocate a sample or
    // while ProcessInput is rejecting this one. Publish those bytes exactly
    // once, with their own timestamp evidence, even on a failed submission.
    int finishAsync(bool accepted, int* isKey, int* outLen) {
        if (accepted) ++pinOkStat;
        *isKey = 0;
        *outLen = (int)out.size();
        if (!*outLen) return 0;
        ++outCount;
        // out 前面通常还有 AUD(9)/SPS(7)/PPS(8)，要扫到第一个 VCL NAL 才知道是不是 IDR
        if (out.size() > 4) {
            int t = firstVclType(out);
            *isKey = (t == 5) ? 1 : 0;
        }
        if (!gotIDR && hasIDR(out)) gotIDR = true;
        return *outLen;
    }

    int encodeAsync(const BYTE* nv, size_t nvSize, int* isKey, int* outLen, uint64_t tag) {
        out.clear();
        const bool accepted = hwCtx && hwTex[0] && nv && nvSize && submitAsync(nv, tag);
        return finishAsync(accepted, isKey, outLen);
    }

    bool open(UINT width, UINT height, UINT f, UINT kbps) {
        w = width; h = height; fps = f ? f : 60;
        if (openHW(kbps)) { logf("Encoder: hardware H.264 MFT (async)"); return true; }
        return openSW(kbps);
    }

    bool openSW(UINT kbps) {
        logf("Encoder: software H.264 MFT");
        if (FAILED(CoCreateInstance(CLSID_MSH264EncoderMFT, nullptr, CLSCTX_ALL, IID_IMFTransform, (void**)&mft)))
            return false;
        // The standard software encoder otherwise buffers a lookahead window
        // even on a low-delay remote stream. These are optional: the existing
        // compatibility path still works on older transforms.
        Cm<IMFAttributes> at;
        if (SUCCEEDED(mft->GetAttributes(&at)) && at) at->SetUINT32(MF_LOW_LATENCY, TRUE);
        Cm<ICodecAPI> api;
        if (SUCCEEDED(mft->QueryInterface(IID_ICodecAPI,(void**)&api)) && api) {
            VARIANT v; VariantInit(&v); v.vt = VT_BOOL; v.boolVal = VARIANT_TRUE;
            (void)api->SetValue(&CODECAPI_AVLowLatencyMode, &v);
        }
        if (!setTypesOn(mft.get(), kbps)) return false;
        configureGOP(mft.get());

        mft->ProcessMessage(MFT_MESSAGE_NOTIFY_BEGIN_STREAMING, 0);
        mft->ProcessMessage(MFT_MESSAGE_NOTIFY_START_OF_STREAM, 0);
        MFT_OUTPUT_STREAM_INFO osi{};
        if (SUCCEEDED(mft->GetOutputStreamInfo(0, &osi))) outSize = osi.cbSize;

        Cm<IMFMediaType> cur;
        if (SUCCEEDED(mft->GetOutputCurrentType(0, &cur))) {
            UINT32 len = 0;
            if (SUCCEEDED(cur->GetBlobSize(MF_MT_USER_DATA, &len)) && len > 0) {
                avcc.resize(len);
                if (FAILED(cur->GetBlob(MF_MT_USER_DATA, avcc.data(), len, nullptr))) avcc.clear();
            }
        }
        return true;
    }

    static BYTE clip(int v) { return (BYTE)(v < 0 ? 0 : (v > 255 ? 255 : v)); }

    void toNV12(const BYTE* bgra) {
        const size_t px = (size_t)w * h;
        nv12.resize(px * 3 / 2);
        BYTE* yp = nv12.data();
        BYTE* up = yp + px;
        for (UINT y = 0; y < h; ++y) {
            const BYTE* s = bgra + (size_t)y * w * 4;
            BYTE* d = yp + (size_t)y * w;
            for (UINT x = 0; x < w; ++x) {
                const int b = s[x * 4], g = s[x * 4 + 1], r = s[x * 4 + 2];
                d[x] = clip(((66 * r + 129 * g + 25 * b + 128) >> 8) + 16);
            }
        }
        for (UINT y = 0; y < h; y += 2) {
            for (UINT x = 0; x < w; x += 2) {
                int sr = 0, sg = 0, sb = 0;
                for (UINT dy = 0; dy < 2; ++dy) {
                    const BYTE* s = bgra + (size_t)(y + dy) * w * 4 + (size_t)x * 4;
                    for (UINT dx = 0; dx < 2; ++dx) { sb += s[dx * 4]; sg += s[dx * 4 + 1]; sr += s[dx * 4 + 2]; }
                }
                const int r = (sr + 2) >> 2, g = (sg + 2) >> 2, b = (sb + 2) >> 2;
                const size_t o = (size_t)(y / 2) * w + x;
                up[o] = clip(((-38 * r - 74 * g + 112 * b + 128) >> 8) + 128);
                up[o + 1] = clip(((112 * r - 94 * g - 18 * b + 128) >> 8) + 128);
            }
        }
    }

    // 返回编码出的字节数；out 指向内部缓冲，下一次调用前有效
    int encode(const BYTE* bgra, int* isKey, int* outLen, uint64_t tag = 0) {
        if (!mft) return -1;
        toNV12(bgra);
        return encodeRaw(nv12.data(), nv12.size(), isKey, outLen, tag);
    }

    // 直接编码外部 NV12 帧（GPU 转换结果），免去 CPU 色彩转换
    int encodeNV12(const BYTE* data, size_t sz, int* isKey, int* outLen, uint64_t tag = 0) {
        if (!mft || !data || sz == 0) { *outLen = 0; return -1; }
        return encodeRaw(data, sz, isKey, outLen, tag);
    }

    int encodeRaw(const BYTE* nv, size_t nvSize, int* isKey, int* outLen, uint64_t tag) {
        batch = {}; // output may be collected before AND after ProcessInput
        if (async) return encodeAsync(nv, nvSize, isKey, outLen, tag);
        Cm<IMFMediaBuffer> buf;
        MFCreateMemoryBuffer((DWORD)nvSize, &buf);
        BYTE* dst = nullptr; DWORD mx = 0, cur = 0;
        buf->Lock(&dst, &mx, &cur);
        memcpy(dst, nv, nvSize);
        buf->SetCurrentLength((DWORD)nvSize);
        buf->Unlock();
        Cm<IMFSample> s;
        if (FAILED(MFCreateSample(&s)) || FAILED(s->AddBuffer(buf.get()))) { *outLen = 0; return 0; }
        const uint64_t stamp = stampSample(s.get());
        ++inCount;
        if (FAILED(mft->ProcessInput(0, s.get(), 0))) { *outLen = 0; return 0; }
        tags.remember(stamp, tag);
        out.clear();
        *isKey = 0;
        for (;;) {
            MFT_OUTPUT_DATA_BUFFER odb{};
            odb.dwStreamID = 0;
            Cm<IMFSample> provided;
            MFCreateSample(&provided);
            Cm<IMFMediaBuffer> ob;
            MFCreateMemoryBuffer(outSize ? outSize : w * h * 4, &ob);
            provided->AddBuffer(ob.get());
            odb.pSample = provided.get();
            DWORD st = 0;
            HRESULT hr = mft->ProcessOutput(0, 1, &odb, &st);
            if (hr == MF_E_TRANSFORM_NEED_MORE_INPUT) break;
            if (hr == MF_E_TRANSFORM_STREAM_CHANGE) {
                tags.clear(); if (!out.empty()) batch.append(0);
                Cm<IMFMediaType> avail;
                if (SUCCEEDED(mft->GetOutputAvailableType(0, 0, &avail))) mft->SetOutputType(0, avail.get(), 0);
                continue;
            }
            if (FAILED(hr)) break;
            if (!odb.pSample) { if (odb.pEvents) odb.pEvents->Release(); break; }
            Cm<IMFSample> owned; if (odb.pSample != provided.get()) owned.p = odb.pSample;
            appendOutput(odb.pSample, odb.dwStatus);
            if (odb.pEvents) odb.pEvents->Release();
        }
        ++outCount;
        *outLen = (int)out.size();
        if (out.size() > 4) *isKey = (out[4] & 0x1F) == 5 ? 1 : 0;  // NAL type 5=IDR（AVCC 4 字节长度前缀后）
        return *outLen;
    }

    static bool codecValue(IMFTransform* target, GUID g, ULONG v) {
        Cm<ICodecAPI> api;
        if (!target || FAILED(target->QueryInterface(IID_ICodecAPI, (void**)&api))) return false;
        VARIANT var; VariantInit(&var); var.vt = VT_UI4; var.ulVal = v;
        return SUCCEEDED(api->SetValue(&g, &var));
    }

    // Bitrate-only changes may be write-only on older transforms. Treat a
    // missing/mismatched read-back as unconfirmed; the worker can reopen at
    // a verified media type instead (or restore the last working profile).
    bool liveBitrate(UINT kbps) {
        if (!mft || !kbps || kbps > UINT32_MAX/1000) return false;
        Cm<ICodecAPI> api;
        if (FAILED(mft->QueryInterface(IID_ICodecAPI, (void**)&api)) || !api) return false;
        VARIANT v, actual; VariantInit(&v); VariantInit(&actual);
        v.vt = VT_UI4; v.ulVal = kbps * 1000;
        bool ok = SUCCEEDED(api->SetValue(&CODECAPI_AVEncCommonMeanBitRate, &v)) &&
                  SUCCEEDED(api->GetValue(&CODECAPI_AVEncCommonMeanBitRate, &actual)) &&
                  actual.vt == VT_UI4 && actual.ulVal == v.ulVal;
        VariantClear(&actual);
        return ok;
    }

    void configureGOP(IMFTransform* target) {
        // Not all hardware transforms expose this optional CodecAPI property.
        // The host also requests a clean IDR every two seconds of active video.
        codecValue(target, CODECAPI_AVEncMPVGOPSize, videoGOP(fps));
    }

    bool codecAPI(GUID g, ULONG v) { return codecValue(mft.get(), g, v); }

    // A hardware transform may still be using the last submitted sample
    // on a Media Foundation work queue. Retire pending outputs before
    // ending streaming; never put them on the wire during teardown.
    bool drainForClose() {
        if (!async || !hwActivation || !mft || !eg) return false;
        if (FAILED(mft->ProcessMessage(MFT_MESSAGE_NOTIFY_END_OF_STREAM, 0)) ||
            FAILED(mft->ProcessMessage(MFT_MESSAGE_COMMAND_DRAIN, 0))) return false;
        const ULONGLONG started = GetTickCount64();
        for (unsigned i = 0; i < 64 && GetTickCount64() - started < 48; ++i) {
            Cm<IMFMediaEvent> ev;
            HRESULT hr = eg->GetEvent(MF_EVENT_FLAG_NO_WAIT, &ev);
            if (hr == MF_E_NO_EVENTS_AVAILABLE) {
                Sleep(1);
                continue;
            }
            MediaEventType type = 0;
            if (FAILED(hr) || !ev || FAILED(ev->GetType(&type))) return false;
            if (type == METransformDrainComplete) {
                HRESULT status = E_FAIL;
                return SUCCEEDED(ev->GetStatus(&status)) && SUCCEEDED(status);
            }
            if (type == MEError) return false;
            if (type == METransformHaveOutput && !takeOutput(true)) return false;
        }
        return false;
    }

    void close() {
        if (mft && !drainForClose()) mft->ProcessMessage(MFT_MESSAGE_COMMAND_FLUSH, 0);
        if (hwActivation) {
            // Some NVIDIA H.264 MFTs report MFSHUTDOWN_COMPLETED while
            // their final RTWorkQ callback is still returning. Releasing
            // the last COM references immediately can crash that worker.
            // Scope this retirement grace to a used transform from the
            // affected vendor, never a frame, direct NVENC or software.
            wchar_t vendor[32]{}; UINT32 length = 0;
            const bool retire = inCount && SUCCEEDED(hwActivation->GetString(
                MFT_ENUM_HARDWARE_VENDOR_ID_Attribute, vendor, ARRAYSIZE(vendor), &length)) &&
                _wcsicmp(vendor, L"VEN_10DE") == 0;
            if (mft) mft->ProcessMessage(MFT_MESSAGE_NOTIFY_END_STREAMING, 0);
            hwActivation->ShutdownObject(); // before releasing the device, textures or MFStartup reference
            if (retire) Sleep(3);
        }
        eg.reset();
        mft.reset();
        hwActivation.reset();
        for (int k = 0; k < 3; ++k) hwTex[k].reset();
        hwMgr.reset(); hwCtx.reset(); hwDev.reset();
        async = false; needInput = true; outFlags = 0; hwTexIdx = 0;
        inCount = outCount = 0;
        nv12.clear(); out.clear(); avcc.clear();
        outSize = 0; gotIDR = false; forgetTags();
    }
};

Enc gEnc;

// ---------------- 音频采集（WASAPI Loopback） ----------------
struct Loop {
    Cm<IMMDeviceEnumerator> en;
    Cm<IMMDevice> dev;
    Cm<IAudioClient> client;
    Cm<IAudioCaptureClient> cap;
    WAVEFORMATEX* mix = nullptr;
    UINT srcRate = 48000;
    std::vector<short> pending;   // 48k 立体声待发样本（帧对）

    bool open() {
        if (FAILED(CoCreateInstance(CLSID_MMDeviceEnumerator, nullptr, CLSCTX_ALL, IID_IMMDeviceEnumerator, (void**)&en)))
            return false;
        if (FAILED(en->GetDefaultAudioEndpoint(eRender, eConsole, &dev))) return false;
        if (FAILED(dev->Activate(IID_IAudioClient, CLSCTX_ALL, nullptr, (void**)&client))) return false;
        if (FAILED(client->GetMixFormat(&mix))) return false;
        REFERENCE_TIME dur = 200000;
        if (FAILED(client->Initialize(AUDCLNT_SHAREMODE_SHARED, AUDCLNT_STREAMFLAGS_LOOPBACK, dur, 0, mix, nullptr)))
            return false;
        if (FAILED(client->GetService(IID_IAudioCaptureClient, (void**)&cap))) return false;
        if (FAILED(client->Start())) return false;
        srcRate = mix->nSamplesPerSec;
        return true;
    }

    // 拉一次数据：转 48k 立体声 int16 追加进 pending
    void pump() {
        UINT32 pkt = 0;
        if (FAILED(cap->GetNextPacketSize(&pkt))) return;
        while (pkt > 0) {
            BYTE* data = nullptr; UINT32 frames = 0; DWORD flags = 0; UINT64 pos = 0, qpc = 0;
            if (FAILED(cap->GetBuffer(&data, &frames, &flags, &pos, &qpc))) return;
            std::vector<float> tmp((size_t)frames * 2, 0.f);
            if (!(flags & AUDCLNT_BUFFERFLAGS_SILENT) && data) {
                const WORD extTag = (mix->wFormatTag == WAVE_FORMAT_EXTENSIBLE)
                    ? ((WAVEFORMATEXTENSIBLE*)mix)->SubFormat.Data1 : mix->wFormatTag;
                const UINT ch = mix->nChannels;
                if (extTag == WAVE_FORMAT_IEEE_FLOAT) {
                    const float* f = (const float*)data;
                    for (UINT32 i = 0; i < frames; ++i)
                        for (int c = 0; c < 2; ++c) {
                            const UINT s = (ch == 1) ? 0 : (c < (int)ch ? c : ch - 1);
                            tmp[(size_t)i * 2 + c] = f[(size_t)i * ch + s];
                        }
                } else if (mix->wBitsPerSample == 16) {
                    const short* s16 = (const short*)data;
                    for (UINT32 i = 0; i < frames; ++i)
                        for (int c = 0; c < 2; ++c) {
                            const UINT s = (ch == 1) ? 0 : (c < (int)ch ? c : ch - 1);
                            tmp[(size_t)i * 2 + c] = s16[(size_t)i * ch + s] / 32768.f;
                        }
                }
            }
            cap->ReleaseBuffer(frames);
            // 线性重采样到 48k
            const size_t outFrames = srcRate == 48000 ? frames : (size_t)((double)frames * 48000.0 / srcRate);
            for (size_t i = 0; i < outFrames; ++i) {
                const double sp = (double)i * srcRate / 48000.0;
                size_t i0 = (size_t)sp;
                size_t i1 = i0 + 1 < frames ? i0 + 1 : i0;
                const double fr = sp - (double)i0;
                for (int c = 0; c < 2; ++c) {
                    const double v = tmp[i0 * 2 + c] * (1 - fr) + tmp[i1 * 2 + c] * fr;
                    short s = (short)(v * 32767.0);
                    pending.push_back(s);
                }
            }
            if (FAILED(cap->GetNextPacketSize(&pkt))) return;
        }
    }

    void close() {
        if (client) client->Stop();
        cap.reset();
        client.reset();
        dev.reset();
        en.reset();
        if (mix) { CoTaskMemFree(mix); mix = nullptr; }
        pending.clear();
    }
};

Loop gLoop;

// ---------------- 视频解码（MF H264 -> NV12） ----------------
struct CloseShared { void operator()(void* p) const { CloseHandle(p); } };
struct DecodedNV12 {
    UINT width, height;
    std::vector<BYTE> pixels;
    std::unique_ptr<void,CloseShared> shared;
    uint64_t id=0;
};

struct NV12Layout {
    UINT width = 0, height = 0, stride = 0, codedHeight = 0, left = 0, top = 0;
    DWORD length = 0;

    static bool typeSize(IMFMediaType* type, UINT32& cw, UINT32& ch) {
        GUID subtype{};
        return type && SUCCEEDED(type->GetGUID(MF_MT_SUBTYPE, &subtype)) && subtype == MFVideoFormat_NV12 &&
            SUCCEEDED(MFGetAttributeSize(type, MF_MT_FRAME_SIZE, &cw, &ch)) && cw && ch &&
            cw <= 8192 && ch <= 8192 && !((cw | ch) & 1);
    }

    bool read(IMFMediaType* type, DWORD len) {
        UINT32 cw = 0, ch = 0;
        if (!typeSize(type, cw, ch)) return false;
        UINT32 pitch = 0;
        HRESULT hr = type->GetUINT32(MF_MT_DEFAULT_STRIDE, &pitch);
        if (hr == MF_E_ATTRIBUTENOTFOUND) pitch = cw;
        else if (FAILED(hr)) return false;
        // NV12 is top-down. Require the exact two-plane size for this layout,
        // not capacity and not a guessed stride derived from the byte count.
        if (pitch < cw || pitch > 16384 || (pitch & 1) ||
            size_t(pitch) * (ch + ch / 2) != len) return false;
        return visible(type, cw, ch, pitch, ch, len);
    }

    bool readSurface(IMFMediaType* type, UINT textureWidth, UINT textureHeight) {
        UINT32 cw = 0, ch = 0;
        if (!typeSize(type, cw, ch) || textureWidth < cw || textureHeight < ch ||
            textureWidth > 8192 || textureHeight > 8192 || ((textureWidth | textureHeight) & 1)) return false;
        // MF describes the visible rectangle; Map supplies the pitch and
        // the texture (which may be macroblock padded) locates the UV plane.
        return visible(type, cw, ch, textureWidth, textureHeight, 0);
    }

    bool visible(IMFMediaType* type, UINT cw, UINT ch, UINT pitch, UINT planeHeight, DWORD len) {
        MFVideoArea area{};
        UINT32 actual = 0;
        HRESULT hr = type->GetBlob(MF_MT_GEOMETRIC_APERTURE, reinterpret_cast<UINT8*>(&area), sizeof(area), &actual);
        if (hr == MF_E_ATTRIBUTENOTFOUND)
            hr = type->GetBlob(MF_MT_MINIMUM_DISPLAY_APERTURE, reinterpret_cast<UINT8*>(&area), sizeof(area), &actual);
        if (hr == MF_E_ATTRIBUTENOTFOUND) {
            area = {};
            area.Area.cx = cw;
            area.Area.cy = ch;
        } else if (FAILED(hr) || actual != sizeof(area)) return false;
        if (area.OffsetX.fract || area.OffsetY.fract || area.OffsetX.value < 0 || area.OffsetY.value < 0 ||
            area.Area.cx <= 0 || area.Area.cy <= 0) return false;
        const UINT x = area.OffsetX.value, y = area.OffsetY.value;
        const UINT w = area.Area.cx, h = area.Area.cy;
        if ((x | y | w | h) & 1 || x >= cw || y >= ch || w > cw - x || h > ch - y ||
            w * h > 8192u * 4320u) return false;
        *this = {w, h, pitch, planeHeight, x, y, len};
        return true;
    }

    size_t pixelBytes() const { return size_t(width) * height * 3 / 2; }

    // Both paths copy exactly the visible rectangle from the validated
    // layout. Texture height (not visible height) locates the chroma plane.
    void copyInto(const BYTE* p, BYTE* y) const {
        if (!left && !top && width == stride && height == codedHeight) {
            memcpy(y, p, pixelBytes());
            return;
        }
        const BYTE* srcY = p + size_t(top) * stride + left;
        const BYTE* srcUV = p + size_t(codedHeight + top / 2) * stride + left;
        BYTE* uv = y + size_t(width) * height;
        for (UINT row = 0; row < height; ++row)
            memcpy(y + size_t(row) * width, srcY + size_t(row) * stride, width);
        for (UINT row = 0; row < height / 2; ++row)
            memcpy(uv + size_t(row) * width, srcUV + size_t(row) * stride, width);
    }

    DecodedNV12 copy(const BYTE* p, std::vector<BYTE> spare = {}) const {
        spare.resize(pixelBytes());
        copyInto(p, spare.data());
        return {width, height, std::move(spare)};
    }
};

// Stack-only output loan for one synchronous feed. Neither the decoder nor
// any queued frame keeps the Go pointer. Only the first picture can use it.
struct NV12Target {
    BYTE* data;
    size_t length;
    UINT width, height;
    bool written = false;

    bool write(const NV12Layout& layout, const BYTE* src) {
        if (written || !data || !src || width != layout.width || height != layout.height ||
            !length || length != layout.pixelBytes()) return false;
        layout.copyInto(src, data);
        written = true;
        return true;
    }
};

#include "shared_video.h"
#include "decoder_d3d11.h"

struct Dec {
    // Declare the device first: a fixture using automatic COM destruction
    // still releases its transform before the associated device/manager.
    DecoderDevice hw;
    Cm<IMFTransform> mft;
    MFT_OUTPUT_STREAM_INFO stream{};
    NV12Layout layout;
    unsigned long long inCount = 0, outCount = 0, errCount = 0;
    std::deque<DecodedNV12> frames;
    std::vector<BYTE> spare; // Only recycle after the consumer has released the front picture.
    UINT w = 0, h = 0, fps = 0;
    int path = OGV_DEC_PENDING;
    bool onDevice = false, deviceInputSeen = false, recoveryPending = false;
    HRESULT recoveryHR = S_OK, lastDeviceHR = S_OK;
    ULONGLONG waitingSince = 0;
    ULONGLONG lastModernOutput = 0;
    unsigned inputsWithoutSurface = 0;
    static constexpr unsigned maxProbeInputs = 32, maxFirstFrameMs = 1500;

    VideoFormat format = VideoFormat::AVC;
    // The live worker prepares AVC before registration. Its first actual
    // IDR may select HEVC/AV1. Recreating the device here can cost several
    // frame intervals while the first GOP is already on the wire. Retain
    // only this worker's unused device and protected immediate context.
    bool canReuseBootstrap(UINT width, UINT height, UINT rate, VideoFormat requested) const {
        return format == VideoFormat::AVC && (requested == VideoFormat::HEVC || requested == VideoFormat::AV1) &&
            w == width && h == height && fps == (rate ? rate : 60) &&
            onDevice && mft && hw.manager && hw.device && hw.context && path == OGV_DEC_PENDING &&
            !inCount && !outCount && !errCount && !deviceInputSeen && !recoveryPending &&
            frames.empty() && !hw.share && !hw.shared && !hw.staging && !hw.readback.held() &&
            SUCCEEDED(hw.device->GetDeviceRemovedReason());
    }

    bool open(UINT width, UINT height, UINT rate, bool preferDevice = false, VideoFormat requested = VideoFormat::AVC) {
        Cm<ID3D11Device> bootstrap;
        Cm<ID3D11DeviceContext> context;
        if (preferDevice && canReuseBootstrap(width, height, rate, requested)) {
            bootstrap.p = hw.device.get(); bootstrap->AddRef();
            context.p = hw.context.get(); context->AddRef();
        }
        close();
        format = requested;
        if (!width || !height || width > 8192 || height > 8192 || ((width | height) & 1) ||
            width * height > 8192u * 4320u) return false;
        w = width; h = height; fps = rate ? rate : 60;
        if (preferDevice) {
            const bool reused = bootstrap.get() != nullptr;
            std::swap(hw.device.p, bootstrap.p);
            std::swap(hw.context.p, context.p);
            lastDeviceHR = makeTransform(true);
            if (reused && FAILED(lastDeviceHR)) {
                releaseTransform();
                lastDeviceHR = makeTransform(true); // retry the ordinary cold path once
            }
            if (SUCCEEDED(lastDeviceHR)) { onDevice = true; return true; }
            logf("decoder D3D11 unavailable 0x%lx; opening system-memory", (unsigned long)lastDeviceHR);
            // No input accepted yet: destroy this MFT, not its reference
            // pictures. Cold fallback does not ask for a redundant IDR.
            releaseTransform();
        }
        HRESULT hr = makeTransform(false);
        if (FAILED(hr)) { releaseTransform(); return false; }
        path = OGV_DEC_SYSTEM_MEMORY;
        return true;
    }

    HRESULT makeTransform(bool gpu) {
        GUID subtype = MFVideoFormat_H264;
        HRESULT hr;
        if (format == VideoFormat::AVC) {
            hr = CoCreateInstance(CLSID_MSH264DecoderMFT, nullptr, CLSCTX_ALL, IID_IMFTransform, (void**)&mft);
        } else {
            if (format == VideoFormat::HEVC) subtype = MFVideoFormat_HEVC;
            else if (format == VideoFormat::AV1) subtype.Data1 = 0x31305641; // AV01
            else return MF_E_INVALIDMEDIATYPE;
            MFT_REGISTER_TYPE_INFO input{MFMediaType_Video, subtype};
            IMFActivate** acts = nullptr;
            UINT count = 0;
            hr = MFTEnumEx(MFT_CATEGORY_VIDEO_DECODER, MFT_ENUM_FLAG_SYNCMFT | MFT_ENUM_FLAG_SORTANDFILTER,
                           &input, nullptr, &acts, &count);
            if (FAILED(hr)) return hr;
            hr = MF_E_TOPO_CODEC_NOT_FOUND;
            for (UINT i=0; i<count; ++i) {
                if (!mft) hr = acts[i]->ActivateObject(IID_IMFTransform, (void**)&mft);
                acts[i]->Release();
            }
            CoTaskMemFree(acts);
        }
        if (FAILED(hr)) { logf("decoder create failed 0x%lx", (unsigned long)hr); return hr; }
        if (gpu && FAILED(hr = hw.attach(mft.get()))) return hr;
        Cm<IMFMediaType> in;
        if (FAILED(hr = MFCreateMediaType(&in))) return hr;
        if (FAILED(hr = in->SetGUID(MF_MT_MAJOR_TYPE, MFMediaType_Video)) ||
            FAILED(hr = in->SetGUID(MF_MT_SUBTYPE, subtype)) ||
            FAILED(hr = MFSetAttributeSize(in.get(), MF_MT_FRAME_SIZE, w, h)) ||
            FAILED(hr = MFSetAttributeRatio(in.get(), MF_MT_FRAME_RATE, fps, 1))) return hr;
        hr = mft->SetInputType(0, in.get(), 0);
        if (FAILED(hr)) { logf("decoder SetInputType 0x%lx", (unsigned long)hr); return hr; }
        Cm<IMFMediaType> out;
        if (FAILED(hr = MFCreateMediaType(&out))) return hr;
        if (FAILED(hr = out->SetGUID(MF_MT_MAJOR_TYPE, MFMediaType_Video)) ||
            FAILED(hr = out->SetGUID(MF_MT_SUBTYPE, MFVideoFormat_NV12)) ||
            FAILED(hr = MFSetAttributeSize(out.get(), MF_MT_FRAME_SIZE, w, h)) ||
            FAILED(hr = MFSetAttributeRatio(out.get(), MF_MT_FRAME_RATE, fps, 1))) return hr;
        hr = setOutputType(out.get());
        if (FAILED(hr)) { logf("decoder SetOutputType 0x%lx", (unsigned long)hr); return hr; }
        Cm<IMFAttributes> attr;
        if (SUCCEEDED(mft->GetAttributes(&attr)) && attr) attr->SetUINT32(MF_LOW_LATENCY, TRUE);
        if (gpu) {
            hr = mft->ProcessMessage(MFT_MESSAGE_NOTIFY_BEGIN_STREAMING, 0);
            if (FAILED(hr) && hr != E_NOTIMPL) return hr;
            hr = mft->ProcessMessage(MFT_MESSAGE_NOTIFY_START_OF_STREAM, 0);
            if (FAILED(hr) && hr != E_NOTIMPL) return hr;
        }
        return S_OK;
    }

    HRESULT setOutputType(IMFMediaType* type) {
        layout = {};
        stream = {};
        HRESULT hr = mft->SetOutputType(0, type, 0);
        if (FAILED(hr)) return hr;
        return mft->GetOutputStreamInfo(0, &stream);
    }

    bool selectNativeNV12(DWORD len) {
        // The Microsoft H.264 decoder's available type includes coded size,
        // stride and crop even when the manually negotiated type does not.
        for (DWORD i = 0; i < 32; ++i) {
            Cm<IMFMediaType> type;
            if (FAILED(mft->GetOutputAvailableType(0, i, &type))) return false;
            GUID subtype{};
            if (FAILED(type->GetGUID(MF_MT_SUBTYPE, &subtype)) || subtype != MFVideoFormat_NV12) continue;
            if (len ? layout.read(type.get(), len) : SUCCEEDED(setOutputType(type.get()))) return true;
        }
        return false;
    }

    HRESULT queuePicture(DecodedNV12&& frame, bool restored = false) {
        try {
            if (restored) frames.emplace_front(std::move(frame));
            else frames.emplace_back(std::move(frame));
        } catch (const std::bad_alloc&) { return E_OUTOFMEMORY; }
        // Keep the latest visible geometry for a decoder restart, even when
        // prepending a recovered picture. Only new surfaces end a wait.
        w = frames.back().width; h = frames.back().height;
        ++outCount; path = OGV_DEC_D3D11;
        return S_OK;
    }

    HRESULT drainDevice(ReadbackStep* step = nullptr, NV12Target* target = nullptr) {
        unsigned changes = 0;
        for (unsigned spin = 0; spin < 64; ++spin) {
            // Never give this MFT a CPU destination, or wrap a CPU output
            // in a texture ourselves. Only its own sample qualifies.
            MFT_OUTPUT_DATA_BUFFER odb{};
            DWORD status = 0;
            HRESULT hr = mft->ProcessOutput(0, 1, &odb, &status);
            Cm<IMFCollection> events; events.p = odb.pEvents;
            Cm<IMFSample> sample; sample.p = odb.pSample;
            if (hr == MF_E_TRANSFORM_NEED_MORE_INPUT) return S_OK;
            if (hr == MF_E_TRANSFORM_STREAM_CHANGE) {
                if (step) { step->safe = false; step->streamChanged = true; }
                // A fresh first-frame loan has no pre-change pixels.
                // Validate the actual output size in NV12Target::write.
                if (target && (outCount || target->written)) *target = {};
                hw.readback.clear(); // never restore pixels across output types
                if (++changes > 3 || !selectNativeNV12(0)) return hr;
                frames.clear(); std::vector<BYTE>().swap(spare); hw.dropStaging(); path = OGV_DEC_PENDING;
                if (!inputsWithoutSurface) { inputsWithoutSurface = 1; waitingSince = GetTickCount64(); }
                continue;
            }
            if (FAILED(hr)) return hr;
            if (!sample || (odb.dwStatus & MFT_OUTPUT_DATA_BUFFER_NO_SAMPLE)) return MF_E_INVALIDMEDIATYPE;
            changes = 0;
            if (step && step->safe) {
                // CleanPoint on uncompressed NV12 says nothing about the
                // compressed slice type. The caller admits consecutive P AUs.
                LONGLONG stamp = -1;
                UINT32 discontinuity = 0;
                HRESULT flag = sample->GetUINT32(MFSampleExtension_Discontinuity, &discontinuity);
                bool ordinary = hr == S_OK && !status && !odb.dwStatus && !events && !hw.share &&
                    (flag == MF_E_ATTRIBUTENOTFOUND || (flag == S_OK && !discontinuity)) &&
                    sample->GetSampleTime(&stamp) == S_OK;
                step->observe(stamp, ordinary);
            }
            DecodedNV12 frame{};
            frame.pixels.swap(spare);
            NV12Target* first = target && !target->written && frames.empty() ? target : nullptr;
            hr = hw.readPicture(mft.get(), sample.get(), frame, step, first);
            if (FAILED(hr)) return hr;
            if (first && first->written) {
                frame.pixels.swap(spare);
                w = first->width; h = first->height;
                ++outCount; path = OGV_DEC_D3D11; // returned to the caller, not in Pending
            } else if (step && hr == S_FALSE) frame.pixels.swap(spare); // held, not published
            else if (FAILED(hr = queuePicture(std::move(frame)))) return hr;
            inputsWithoutSurface = 0; waitingSince = 0;
        }
        return E_UNEXPECTED; // synchronous decoder must eventually need input
    }

    HRESULT drain(ReadbackStep* step = nullptr, NV12Target* target = nullptr) {
        if (onDevice) return drainDevice(step, target);
        drainSystemMemory();
        return S_OK;
    }

    void drainSystemMemory() {
        unsigned changes = 0;
        for (;;) {
            MFT_OUTPUT_DATA_BUFFER odb{};
            Cm<IMFSample> provided;
            Cm<IMFMediaBuffer> providedBuf;
            if (!(stream.dwFlags & MFT_OUTPUT_STREAM_PROVIDES_SAMPLES)) {
                if (!stream.cbSize || stream.cbSize > 8192u * 16384u * 2u ||
                    FAILED(MFCreateSample(&provided)) || FAILED(MFCreateMemoryBuffer(stream.cbSize, &providedBuf)) ||
                    FAILED(provided->AddBuffer(providedBuf.get()))) return;
                odb.pSample = provided.get();
            }
            DWORD status = 0;
            HRESULT hr = mft->ProcessOutput(0, 1, &odb, &status);
            Cm<IMFCollection> events;
            events.p = odb.pEvents;
            Cm<IMFSample> returned;
            if (odb.pSample != provided.get()) returned.p = odb.pSample;
            if (hr == MF_E_TRANSFORM_NEED_MORE_INPUT) break;
            if (hr == MF_E_TRANSFORM_STREAM_CHANGE && ++changes <= 3 && selectNativeNV12(0)) continue;
            if (FAILED(hr)) { if (++errCount <= 3) logf("decoder ProcessOutput 0x%lx", (unsigned long)hr); break; }
            if (!odb.pSample || (odb.dwStatus & MFT_OUTPUT_DATA_BUFFER_NO_SAMPLE) == MFT_OUTPUT_DATA_BUFFER_NO_SAMPLE) break;
            changes = 0;
            Cm<IMFMediaBuffer> buf;
            if (SUCCEEDED(odb.pSample->ConvertToContiguousBuffer(&buf))) {
                BYTE* p = nullptr; DWORD mx = 0, len = 0;
                if (SUCCEEDED(buf->Lock(&p, &mx, &len))) {
                    bool ok = p && len && len <= mx;
                    if (ok && layout.length != len) {
                        Cm<IMFMediaType> cur;
                        ok = (SUCCEEDED(mft->GetOutputCurrentType(0, &cur)) && layout.read(cur.get(), len)) || selectNativeNV12(len);
                    }
                    if (ok) {
                        frames.emplace_back(layout.copy(p, std::move(spare)));
                        ++outCount;
                    } else if (++errCount <= 3) {
                        logf("decoder unsupported NV12 output (%lu bytes)", (unsigned long)len);
                    }
                    buf->Unlock();
                }
            }
        }
    }

    HRESULT submit(const unsigned char* data, int len, ReadbackStep* step = nullptr,
                   NV12Target* target = nullptr, bool localDelimiter = false) {
        Cm<IMFMediaBuffer> buf;
        HRESULT hr = MFCreateMemoryBuffer(len, &buf);
        if (FAILED(hr)) return hr;
        BYTE* dst = nullptr; DWORD mx = 0, cur = 0;
        if (FAILED(hr = buf->Lock(&dst, &mx, &cur))) return hr;
        bool fits = dst && mx >= (DWORD)len;
        if (fits) memcpy(dst, data, (size_t)len);
        if (FAILED(hr = buf->Unlock())) return hr;
        if (!fits) return E_UNEXPECTED;
        if (FAILED(hr = buf->SetCurrentLength(len))) return hr;
        Cm<IMFSample> sample;
        if (FAILED(hr = MFCreateSample(&sample)) || FAILED(hr = sample->AddBuffer(buf.get()))) return hr;
        LONGLONG stamp = 0, duration = 0;
        if (onDevice) {
            duration = 10000000LL / fps;
            if (!duration) duration = 1;
            stamp = inCount * duration;
            // This local OBU belongs to the preceding picture, not a new
            // frame interval. Keep the next real sample's PTS unchanged.
            if (localDelimiter) { --stamp; duration = 1; }
            if (FAILED(hr = sample->SetSampleTime(stamp)) ||
                FAILED(hr = sample->SetSampleDuration(duration))) return hr;
        }
        if (!localDelimiter) ++inCount;
        hr = mft->ProcessInput(0, sample.get(), 0);
        if (step) step->submitted(hr, stamp, duration, hw.readback.stamp);
        if (hr == MF_E_NOTACCEPTING) {
            if (FAILED(hr = drain(step, target))) return hr;
            hr = mft->ProcessInput(0, sample.get(), 0);
        }
        if (FAILED(hr)) {
            if (localDelimiter) return S_FALSE; // optional boundary rejected; leave the watchdog armed
            if (inCount <= 3) logf("decoder ProcessInput 0x%lx", (unsigned long)hr);
            if (!onDevice) {
                // Only the device path counts a failed submission in checkProgress.
                ++errCount;
                drainSystemMemory(); // preserve legacy delayed output
            }
            return hr;
        }
        if (onDevice && !localDelimiter && !inputsWithoutSurface++) waitingSince = GetTickCount64();
        return drain(step, target);
    }

    bool canDeferReadback(const unsigned char* data, int len) const {
        // Both modern AUs must be ordinary inter pictures on an active
        // decoder. Keep idle wakeups, parameter changes and unknown layouts
        // on the ordinary path regardless of the caller's request.
        const bool inter = lastModernOutput && GetTickCount64() - lastModernOutput < 500 &&
            ((format == VideoFormat::AV1 && ogv_media::av1ReadbackInter(data, size_t(len))) ||
             (format == VideoFormat::HEVC && ogv_media::hevcReadbackInter(data, size_t(len))));
        return onDevice && (format == VideoFormat::AVC || inter) && path == OGV_DEC_D3D11 && !hw.share &&
            uint64_t(w) * h >= 3840u * 2160u && hw.staging && frames.empty() && !inputsWithoutSurface && !recoveryPending && SUCCEEDED(recoveryHR);
    }

    // A second output can invalidate replacement after we already mapped
    // the first. Put that picture back ahead of the other outputs before
    // restoring the older GPU picture. It was already counted once.
    HRESULT requeueTarget(NV12Target& target) {
        if (!target.written) return S_OK;
        try {
            frames.push_front({target.width, target.height,
                std::vector<BYTE>(target.data, target.data + target.length)});
        } catch (const std::bad_alloc&) { return E_OUTOFMEMORY; }
        target.written = false;
        return S_OK;
    }

    ReadbackStep::Result feed(const unsigned char* data, int len, ReadbackStep::Request request = ReadbackStep::Normal,
                              NV12Target* target = nullptr) {
        using R = ReadbackStep;
        if (!mft || !data || len <= 0) return R::Plain;
        if (onDevice) deviceInputSeen = true; // a dropped first IDR needs replacement too
        auto& slot = hw.readback;
        if (!slot.held() && (request != R::Defer || !canDeferReadback(data, len))) {
            if (slot.texture) slot.clear(); // end of a burst of pairs
            const bool first = target && path == OGV_DEC_PENDING && !inCount && !outCount && !errCount &&
                fps >= 120 && fps <= 240 && uint64_t(w) * h >= 3840u * 2160u && target->width == w && target->height == h;
            if (target && (request != R::Normal || !onDevice || (!first && path != OGV_DEC_D3D11) || hw.share ||
                          !frames.empty() || recoveryPending || FAILED(recoveryHR))) target = nullptr;
            // Some AV1 MFTs buffer the first picture after a quiet desktop
            // until the next temporal delimiter. Only help an established
            // D3D11 decoder with no older pending input or output. Do not
            // add a wire AU, advance frame stats, or wait for another Feed.
            const bool av1 = onDevice && format == VideoFormat::AV1;
            const bool wake = av1 && lastModernOutput && GetTickCount64() - lastModernOutput >= 500 &&
                path == OGV_DEC_D3D11 && !inputsWithoutSurface && frames.empty() && !recoveryPending;
            const auto prior = outCount;
            HRESULT hr = submit(data, len, nullptr, target);
            if (!onDevice) return R::Plain;
            if (wake && hr == S_OK && outCount == prior && inputsWithoutSurface == 1 &&
                path == OGV_DEC_D3D11 && len > 2 && data[0] == 0x12 && data[1] == 0 &&
                ogv_media::hasAV1Picture(data, size_t(len))) {
                static const BYTE delimiter[] = {0x12, 0x00}; // sized, empty OBU_TEMPORAL_DELIMITER
                hr = submit(delimiter, sizeof(delimiter), nullptr, target, true);
            }
            if (format != VideoFormat::AVC && outCount != prior) lastModernOutput = GetTickCount64();
            checkProgress(FAILED(hr) ? hr : hw.device->GetDeviceRemovedReason(), GetTickCount64());
            return onDevice ? R::Plain : R::Aborted;
        }

        // Only an explicit Finish can replace. An ordinary Feed or a second
        // Defer still resolves the slot, without dropping the older frame.
        R step{request, slot.held(), hw.share, w, h};
        if (step.finishing && !canDeferReadback(data, len)) step.safe = false;
        if (target && (!step.finishing || !step.safe)) target = nullptr;
        const auto prior = outCount;
        HRESULT hr = submit(data, len, &step, target);
        if (SUCCEEDED(hr)) hr = hw.device->GetDeviceRemovedReason();
        const size_t outputs = frames.size() + (target && target->written);
        auto result = step.decide(slot.held() && slot.texture, outputs, hr);
        if (result == R::Tail || result == R::Both) {
            if (target) hr = requeueTarget(*target);
            DecodedNV12 older{};
            older.pixels.swap(spare);
            if (SUCCEEDED(hr)) hr = hw.restorePicture(older, frames.empty());
            if (SUCCEEDED(hr)) hr = queuePicture(std::move(older), true);
        }
        if (result != R::Held) slot.stamp = -1;
        if (format != VideoFormat::AVC && SUCCEEDED(hr) && (outCount != prior || result == R::Held))
            lastModernOutput = GetTickCount64();
        // Both maps use the normal timeout. No sample reference survives
        // submit, so a failure can rebuild the decoder immediately.
        checkProgress(hr, GetTickCount64());
        return onDevice && SUCCEEDED(hr) ? result : R::Aborted;
    }

    void checkProgress(HRESULT deviceStatus, ULONGLONG now) {
        if (!onDevice) return;
        bool stalled = inputsWithoutSurface >= maxProbeInputs ||
            (path == OGV_DEC_PENDING && inputsWithoutSurface && now - waitingSince >= maxFirstFrameMs);
        if (SUCCEEDED(deviceStatus) && !stalled) return;
        lastDeviceHR = FAILED(deviceStatus) ? deviceStatus : HRESULT_FROM_WIN32(WAIT_TIMEOUT);
        bool lostReferences = deviceInputSeen;
        ++errCount;
        logf("decoder D3D11 output failed 0x%lx; rebuilding system-memory once", (unsigned long)lastDeviceHR);
        releaseTransform(); // clear stale frames/layout before exposing the new MFT
        recoveryHR = makeTransform(false);
        if (FAILED(recoveryHR)) { releaseTransform(); return; }
        path = OGV_DEC_SYSTEM_MEMORY;
        recoveryPending = lostReferences;
    }

    bool takeRecoveryRequest() {
        // No background thread touches the immediate context, COM apartment
        // or borrowed frame queue. The owner polls this even with no packets.
        if (onDevice) checkProgress(hw.device->GetDeviceRemovedReason(), GetTickCount64());
        return std::exchange(recoveryPending, false);
    }

    void releaseTransform() {
        onDevice = deviceInputSeen = false; path = OGV_DEC_PENDING;
        if (mft) {
            mft->ProcessMessage(MFT_MESSAGE_COMMAND_FLUSH, 0);
            if (hw.manager) {
                mft->ProcessMessage(MFT_MESSAGE_NOTIFY_END_STREAMING, 0);
                mft->ProcessMessage(MFT_MESSAGE_SET_D3D_MANAGER, 0);
            }
        }
        mft.reset(); hw.close(); frames.clear(); std::vector<BYTE>().swap(spare); stream = {}; layout = {};
        lastModernOutput = waitingSince = 0; inputsWithoutSurface = 0;
    }

    void close() {
        releaseTransform();
        w = h = fps = 0; inCount = outCount = errCount = 0;
        recoveryPending = false; recoveryHR = lastDeviceHR = S_OK;
    }
};

Dec gDec;

// ---------------- 音频播放（WASAPI 共享模式，48k 立体声 PCM16） ----------------
struct AOut {
    Cm<IMMDeviceEnumerator> en;
    Cm<IMMDevice> dev;
    Cm<IAudioClient> client;
    Cm<IAudioRenderClient> render;
    UINT32 bufFrames = 0;
    bool running = false;

    bool open() {
        if (FAILED(CoCreateInstance(CLSID_MMDeviceEnumerator, nullptr, CLSCTX_ALL,
                                    IID_IMMDeviceEnumerator, (void**)&en))) return false;
        if (FAILED(en->GetDefaultAudioEndpoint(eRender, eConsole, &dev))) return false;
        if (FAILED(dev->Activate(IID_IAudioClient, CLSCTX_ALL, nullptr, (void**)&client))) return false;
        WAVEFORMATEX fmt{};
        fmt.wFormatTag = WAVE_FORMAT_PCM;
        fmt.nChannels = 2;
        fmt.nSamplesPerSec = 48000;
        fmt.wBitsPerSample = 16;
        fmt.nBlockAlign = 4;
        fmt.nAvgBytesPerSec = 192000;
        fmt.cbSize = 0;
        if (FAILED(client->Initialize(AUDCLNT_SHAREMODE_SHARED, 0, 400000, 0, &fmt, nullptr))) return false;
        if (FAILED(client->GetBufferSize(&bufFrames))) return false;
        if (FAILED(client->GetService(IID_IAudioRenderClient, (void**)&render))) return false;
        // 预填静音，避免起播爆音
        BYTE* p = nullptr;
        if (SUCCEEDED(render->GetBuffer(bufFrames, &p)) && p) {
            memset(p, 0, (size_t)bufFrames * 4);
            render->ReleaseBuffer(bufFrames, 0);
        }
        if (FAILED(client->Start())) return false;
        running = true;
        return true;
    }

    // 写 frames 帧；设备按实时节奏消费，写满即阻塞，形成音频时钟
    int write(const short* pcm, int frames, int waitMs) {
        if (!running || frames <= 0) return 0;
        int written = 0;
        const int spins = waitMs / 4 + 1;
        for (int s = 0; s < spins && written < frames; ++s) {
            UINT32 pad = 0;
            if (FAILED(client->GetCurrentPadding(&pad))) break;
            UINT32 avail = bufFrames > pad ? bufFrames - pad : 0;
            if (avail == 0) { Sleep(4); continue; }
            UINT32 n = (UINT32)(frames - written);
            if (n > avail) n = avail;
            BYTE* p = nullptr;
            if (FAILED(render->GetBuffer(n, &p)) || !p) break;
            memcpy(p, pcm + (size_t)written * 2, (size_t)n * 4);
            render->ReleaseBuffer(n, 0);
            written += (int)n;
            if (written < frames) Sleep(2);
        }
        return written;
    }

    void close() {
        if (client) client->Stop();
        running = false;
        render.reset();
        client.reset();
        dev.reset();
        en.reset();
    }
};

AOut gOut;

// ---------------- NV12 -> 窗口（GDI 缩放绘制，BT.601 limited -> RGB） ----------------
struct Blit {
    HDC mem = nullptr;
    HBITMAP bmp = nullptr;
    HGDIOBJ old = nullptr;
    int w = 0, h = 0;
    std::vector<unsigned char> bgra;
    BITMAPINFO bi{};

    void ensure(HDC dc, int nw, int nh) {
        if (nw == w && nh == h && bmp) return;
        if (bmp) { if (old) SelectObject(mem, old); DeleteObject(bmp); bmp = nullptr; old = nullptr; }
        if (mem) { DeleteDC(mem); mem = nullptr; }
        w = nw; h = nh;
        mem = CreateCompatibleDC(dc);
        bi.bmiHeader.biSize = sizeof(BITMAPINFOHEADER);
        bi.bmiHeader.biWidth = w;
        bi.bmiHeader.biHeight = -h;  // top-down
        bi.bmiHeader.biPlanes = 1;
        bi.bmiHeader.biBitCount = 32;
        bi.bmiHeader.biCompression = BI_RGB;
        void* bits = nullptr;
        bmp = CreateDIBSection(dc, &bi, DIB_RGB_COLORS, &bits, nullptr, 0);
        old = SelectObject(mem, bmp);
        bgra.assign((size_t)w * h * 4, 0);
    }

    void draw(HDC dc, const unsigned char* nv12, int sw, int sh, int ox, int oy, int dw, int dh) {
        ensure(dc, dw, dh);
        if (!bmp || !mem || w <= 0 || h <= 0) return;
        unsigned char* out = bgra.data();
        const unsigned char* Y = nv12;
        const unsigned char* UV = nv12 + (size_t)sw * sh;
        const int ux = sw >> 1;
        for (int y = 0; y < dh; ++y) {
            const int sy = (int)(((long long)y * sh) / dh);
            const unsigned char* yrow = Y + (size_t)sy * sw;
            const unsigned char* uvrow = UV + (size_t)(sy >> 1) * ux;
            unsigned char* orow = out + (size_t)y * w * 4;
            for (int x = 0; x < dw; ++x) {
                const int sx = (int)(((long long)x * sw) / dw);
                const int c = (yrow[sx] - 16) * 298;
                const int u = uvrow[(sx >> 1) * 2] - 128;
                const int v = uvrow[(sx >> 1) * 2 + 1] - 128;
                int r = (c + 409 * v + 128) >> 8;
                int g = (c - 100 * u - 208 * v + 128) >> 8;
                int b = (c + 516 * u + 128) >> 8;
                r = r < 0 ? 0 : (r > 255 ? 255 : r);
                g = g < 0 ? 0 : (g > 255 ? 255 : g);
                b = b < 0 ? 0 : (b > 255 ? 255 : b);
                unsigned char* p = orow + (size_t)x * 4;
                p[0] = (unsigned char)b; p[1] = (unsigned char)g; p[2] = (unsigned char)r; p[3] = 255;
            }
        }
        SetStretchBltMode(dc, COLORONCOLOR);
        StretchDIBits(dc, ox, oy, dw, dh, 0, 0, dw, dh, out, &bi, DIB_RGB_COLORS, SRCCOPY);
    }

    void close() {
        if (bmp) { if (old && mem) SelectObject(mem, old); DeleteObject(bmp); bmp = nullptr; old = nullptr; }
        if (mem) { DeleteDC(mem); mem = nullptr; }
        bgra.clear();
        w = h = 0;
    }
};

Blit gBlit;

// ---------------- D3D11 GPU 渲染：NV12 双平面 + BT.601 展开（低延迟、硬件缩放） ----------------
typedef HRESULT (WINAPI *PFN_D3DCompile)(LPCVOID, SIZE_T, LPCSTR, const D3D_SHADER_MACRO*, ID3DInclude*,
                                        LPCSTR, LPCSTR, UINT, UINT, ID3DBlob**, ID3DBlob**);

static const char* kGpuHLSL =
"Texture2D<float>  texY  : register(t0);\n"
"Texture2D<float2> texUV : register(t1);\n"
"SamplerState      samp  : register(s0);\n"
"struct VSOut { float4 pos : SV_Position; float2 uv : TEXCOORD0; };\n"
"VSOut VSMain(uint id : SV_VertexID) {\n"
"    VSOut o;\n"
"    float2 p = float2((id == 2) ? 3.0 : -1.0, (id == 1) ? 3.0 : -1.0);\n"
"    o.pos = float4(p, 0.0, 1.0);\n"
"    o.uv  = float2((p.x + 1.0) * 0.5, 1.0 - (p.y + 1.0) * 0.5);\n"
"    return o;\n"
"}\n"
"float4 PSMain(VSOut i) : SV_Target {\n"
"    float  y  = texY.Sample(samp, i.uv);\n"
"    float2 uv = texUV.Sample(samp, i.uv);\n"
"    float Y = (y * 255.0 - 16.0) * 1.164383;\n"
"    float U = uv.x * 255.0 - 128.0;\n"
"    float V = uv.y * 255.0 - 128.0;\n"
"    float3 rgb;\n"
"    rgb.r = (Y + 1.596027 * V) / 255.0;\n"
"    rgb.g = (Y - 0.391762 * U - 0.812968 * V) / 255.0;\n"
"    rgb.b = (Y + 2.017232 * U) / 255.0;\n"
"    return float4(saturate(rgb), 1.0);\n"
"}\n";

struct Gpu {
    Cm<ID3D11Device> dev;
    Cm<ID3D11DeviceContext> ctx;
    Cm<IDXGISwapChain1> sc;
    Cm<ID3D11RenderTargetView> rtv;
    Cm<ID3D11Texture2D> tY;
    Cm<ID3D11ShaderResourceView> sY;
    Cm<ID3D11Texture2D> tUV;
    Cm<ID3D11ShaderResourceView> sUV;
    Cm<ID3D11VertexShader> vs;
    Cm<ID3D11PixelShader> ps;
    Cm<ID3D11SamplerState> samp;
    HWND hwnd = nullptr;
    int sw = 0, sh = 0, cw = 0, chh = 0, top = 0, frames = 0;
    bool ok = false;

    void dropPlanes() { tY.reset(); sY.reset(); tUV.reset(); sUV.reset(); sw = sh = 0; }
    void dropTarget() { rtv.reset(); cw = chh = 0; }

    void close() {
        dropTarget(); dropPlanes();
        vs.reset(); ps.reset(); samp.reset(); sc.reset(); ctx.reset(); dev.reset();
        hwnd = nullptr; ok = false; frames = 0;
    }

    bool initPlanes(int w, int h) {
        dropPlanes();
        D3D11_TEXTURE2D_DESC d = {};
        d.Width = (UINT)w; d.Height = (UINT)h; d.MipLevels = 1; d.ArraySize = 1;
        d.Format = DXGI_FORMAT_R8_UNORM; d.SampleDesc.Count = 1;
        d.Usage = D3D11_USAGE_DEFAULT; d.BindFlags = D3D11_BIND_SHADER_RESOURCE;
        if (FAILED(dev->CreateTexture2D(&d, nullptr, &tY))) return false;
        if (FAILED(dev->CreateShaderResourceView(tY.get(), nullptr, &sY))) return false;
        d.Width = (UINT)(w / 2); d.Height = (UINT)(h / 2); d.Format = DXGI_FORMAT_R8G8_UNORM;
        if (FAILED(dev->CreateTexture2D(&d, nullptr, &tUV))) return false;
        if (FAILED(dev->CreateShaderResourceView(tUV.get(), nullptr, &sUV))) return false;
        sw = w; sh = h;
        return true;
    }

    bool ensureTarget() {
        if (!hwnd || !sc) return false;
        RECT rc; GetClientRect(hwnd, &rc);
        int w = rc.right - rc.left, h = rc.bottom - rc.top;
        if (w <= 0 || h <= 0) return false;
        if (w == cw && h == chh && rtv) return true;
        dropTarget();
        if (FAILED(sc->ResizeBuffers(2, (UINT)w, (UINT)h, DXGI_FORMAT_B8G8R8A8_UNORM, 0))) {
            if (FAILED(sc->ResizeBuffers(2, (UINT)w, (UINT)h, DXGI_FORMAT_UNKNOWN, 0))) return false;
        }
        Cm<ID3D11Texture2D> back;
        if (FAILED(sc->GetBuffer(0, IID_ID3D11Texture2D, (void**)&back))) return false;
        if (FAILED(dev->CreateRenderTargetView(back.get(), nullptr, &rtv))) return false;
        cw = w; chh = h;
        return true;
    }

    bool init(HWND h, int topInset) {
        close();
        hwnd = h; top = topInset;
        UINT flags = D3D11_CREATE_DEVICE_BGRA_SUPPORT;
#ifdef _DEBUG
        flags |= D3D11_CREATE_DEVICE_DEBUG;
#endif
        D3D_FEATURE_LEVEL fl[] = { D3D_FEATURE_LEVEL_11_0, D3D_FEATURE_LEVEL_10_1, D3D_FEATURE_LEVEL_10_0 };
        D3D_FEATURE_LEVEL got;
        if (FAILED(D3D11CreateDevice(nullptr, D3D_DRIVER_TYPE_HARDWARE, nullptr, flags, fl, 3,
                                     D3D11_SDK_VERSION, &dev, &got, &ctx))) return false;
        Cm<IDXGIDevice> dxdev; Cm<IDXGIAdapter> ad; Cm<IDXGIFactory2> fac;
        if (FAILED(dev->QueryInterface(IID_IDXGIDevice, (void**)&dxdev))) return false;
        if (FAILED(dxdev->GetAdapter(&ad))) return false;
        if (FAILED(ad->GetParent(IID_IDXGIFactory2, (void**)&fac))) return false;
        DXGI_SWAP_CHAIN_DESC1 sd = {};
        sd.Width = 0; sd.Height = 0; sd.Format = DXGI_FORMAT_B8G8R8A8_UNORM;
        sd.SampleDesc.Count = 1; sd.BufferUsage = DXGI_USAGE_RENDER_TARGET_OUTPUT;
        sd.BufferCount = 2; sd.Scaling = DXGI_SCALING_STRETCH;
        sd.SwapEffect = DXGI_SWAP_EFFECT_FLIP_DISCARD; sd.AlphaMode = DXGI_ALPHA_MODE_IGNORE;
        if (FAILED(fac->CreateSwapChainForHwnd(dev.get(), hwnd, &sd, nullptr, nullptr, &sc))) {
            sd.SwapEffect = DXGI_SWAP_EFFECT_DISCARD; sd.BufferCount = 1;
            if (FAILED(fac->CreateSwapChainForHwnd(dev.get(), hwnd, &sd, nullptr, nullptr, &sc))) return false;
        }
        HMODULE lib = LoadLibraryA("d3dcompiler_47.dll");
        PFN_D3DCompile comp = lib ? (PFN_D3DCompile)GetProcAddress(lib, "D3DCompile") : nullptr;
        if (!comp) { logf("GPU: D3DCompile unavailable"); return false; }
        Cm<ID3DBlob> vb, pb, err;
        if (FAILED(comp(kGpuHLSL, strlen(kGpuHLSL), "ogv", nullptr, nullptr, "VSMain", "vs_4_0", 0, 0, &vb, &err))) {
            logf("GPU: VS compile failed %s", err ? (const char*)err->GetBufferPointer() : ""); return false;
        }
        err.reset();
        if (FAILED(comp(kGpuHLSL, strlen(kGpuHLSL), "ogv", nullptr, nullptr, "PSMain", "ps_4_0", 0, 0, &pb, &err))) {
            logf("GPU: PS compile failed %s", err ? (const char*)err->GetBufferPointer() : ""); return false;
        }
        if (FAILED(dev->CreateVertexShader(vb->GetBufferPointer(), vb->GetBufferSize(), nullptr, &vs))) return false;
        if (FAILED(dev->CreatePixelShader(pb->GetBufferPointer(), pb->GetBufferSize(), nullptr, &ps))) return false;
        D3D11_SAMPLER_DESC sdsc = {};
        sdsc.Filter = D3D11_FILTER_MIN_MAG_MIP_LINEAR;
        sdsc.AddressU = D3D11_TEXTURE_ADDRESS_CLAMP; sdsc.AddressV = D3D11_TEXTURE_ADDRESS_CLAMP;
        sdsc.AddressW = D3D11_TEXTURE_ADDRESS_CLAMP; sdsc.ComparisonFunc = D3D11_COMPARISON_NEVER;
        sdsc.MaxLOD = D3D11_FLOAT32_MAX;
        if (FAILED(dev->CreateSamplerState(&sdsc, &samp))) return false;
        ok = true;
        logf("GPU renderer ready (D3D11 fl=0x%x)", (unsigned)got);
        return true;
    }

    bool draw(const unsigned char* nv12, int w, int h) {
        if (!ok) return false;
        if (w != sw || h != sh) { if (!initPlanes(w, h)) return false; }
        if (!ensureTarget()) return false;
        ctx->UpdateSubresource(tY.get(), 0, nullptr, nv12, (UINT)w, 0);
        ctx->UpdateSubresource(tUV.get(), 0, nullptr, nv12 + (size_t)w * h, (UINT)w, 0);
        float black[4] = { 0.f, 0.f, 0.f, 1.f };
        ctx->OMSetRenderTargets(1, &rtv.p, nullptr);
        ctx->ClearRenderTargetView(rtv.get(), black);

        int vh = chh - top; if (vh < 1) vh = chh;
        // 等比居中 letterbox：窗口/显示器比例与远端不一致时也绝不拉伸画面。
        double ar = (double)w / (double)h;
        int dw = cw, dh = (int)(cw / ar + 0.5);
        if (dh > vh) { dh = vh; dw = (int)(vh * ar + 0.5); }
        if (dw > cw) dw = cw;
        if (dh > vh) dh = vh;
        if (dw < 1) dw = 1;
        if (dh < 1) dh = 1;
        int dx = (cw - dw) / 2, dy = top + (vh - dh) / 2;
        D3D11_VIEWPORT vp;
        vp.TopLeftX = (float)dx; vp.TopLeftY = (float)dy;
        vp.Width = (float)dw; vp.Height = (float)dh;
        vp.MinDepth = 0; vp.MaxDepth = 1;
        ctx->RSSetViewports(1, &vp);
        ctx->IASetInputLayout(nullptr);
        ctx->IASetPrimitiveTopology(D3D11_PRIMITIVE_TOPOLOGY_TRIANGLELIST);
        ctx->VSSetShader(vs.get(), nullptr, 0);
        ctx->PSSetShader(ps.get(), nullptr, 0);
        ID3D11ShaderResourceView* srvs[2] = { sY.get(), sUV.get() };
        ctx->PSSetShaderResources(0, 2, srvs);
        ID3D11SamplerState* samps[1] = { samp.get() };
        ctx->PSSetSamplers(0, 1, samps);
        ctx->Draw(3, 0);
        sc->Present(0, 0);
        if (frames++ == 0) logf("GPU first frame %dx%d -> %dx%d (bar %d)", w, h, cw, vh, top);
        return true;
    }
};

Gpu gGpu;

// ---------------- AAC 音频编解码（Media Foundation，ADTS 输出/输入） ----------------
struct AEnc {
    Cm<IMFTransform> mft;
    int sr = 48000, ch = 2, br = 128000;
    UINT32 outSize = 4096, outFlags = 0;
    LONGLONG pos = 0;
    std::vector<BYTE> acc;
    unsigned int inCount = 0, outCount = 0;

    bool open(int bitrateKbps) {
        br = bitrateKbps * 1000;
        IMFActivate** acts = nullptr;
        UINT32 n = 0;
        if (FAILED(MFTEnumEx(MFT_CATEGORY_AUDIO_ENCODER, MFT_ENUM_FLAG_ALL | MFT_ENUM_FLAG_SORTANDFILTER,
                             nullptr, nullptr, &acts, &n))) return false;
        for (UINT32 i = 0; i < n && !mft.get(); ++i) {
            IMFTransform* t = nullptr;
            if (FAILED(acts[i]->ActivateObject(IID_PPV_ARGS(&t)))) continue;
            Cm<IMFMediaType> ot;
            MFCreateMediaType(&ot);
            ot->SetGUID(MF_MT_MAJOR_TYPE, MFMediaType_Audio);
            ot->SetGUID(MF_MT_SUBTYPE, MFAudioFormat_AAC);
            ot->SetUINT32(MF_MT_AUDIO_SAMPLES_PER_SECOND, sr);
            ot->SetUINT32(MF_MT_AUDIO_NUM_CHANNELS, ch);
            ot->SetUINT32(MF_MT_AUDIO_BITS_PER_SAMPLE, 16);
            ot->SetUINT32(MF_MT_AUDIO_AVG_BYTES_PER_SECOND, (UINT32)(br / 8));
            ot->SetUINT32(MF_MT_AAC_PAYLOAD_TYPE, 1);  // ADTS
            ot->SetUINT32(MF_MT_AAC_AUDIO_PROFILE_LEVEL_INDICATION, 0x29);
            if (FAILED(t->SetOutputType(0, ot.get(), 0))) { t->Release(); continue; }
            Cm<IMFMediaType> it;
            MFCreateMediaType(&it);
            it->SetGUID(MF_MT_MAJOR_TYPE, MFMediaType_Audio);
            it->SetGUID(MF_MT_SUBTYPE, MFAudioFormat_PCM);
            it->SetUINT32(MF_MT_AUDIO_SAMPLES_PER_SECOND, sr);
            it->SetUINT32(MF_MT_AUDIO_NUM_CHANNELS, ch);
            it->SetUINT32(MF_MT_AUDIO_BITS_PER_SAMPLE, 16);
            it->SetUINT32(MF_MT_AUDIO_BLOCK_ALIGNMENT, ch * 2);
            it->SetUINT32(MF_MT_AUDIO_AVG_BYTES_PER_SECOND, sr * ch * 2);
            if (FAILED(t->SetInputType(0, it.get(), 0))) { t->Release(); continue; }
            mft.p = t;
        }
        for (UINT32 i = 0; i < n; ++i) acts[i]->Release();
        CoTaskMemFree(acts);
        if (!mft.get()) return false;
        MFT_OUTPUT_STREAM_INFO osi{};
        if (SUCCEEDED(mft->GetOutputStreamInfo(0, &osi))) {
            if (osi.cbSize) outSize = osi.cbSize;
            outFlags = osi.dwFlags;
        }
        mft->ProcessMessage(MFT_MESSAGE_COMMAND_FLUSH, 0);
        mft->ProcessMessage(MFT_MESSAGE_NOTIFY_BEGIN_STREAMING, 0);
        mft->ProcessMessage(MFT_MESSAGE_NOTIFY_START_OF_STREAM, 0);
        logf("AAC encoder open %dHz %dch %dkbps outSize=%u flags=0x%x", sr, ch, bitrateKbps, outSize, outFlags);
        return true;
    }

    int encode(const short* pcm, int frames, int* outLen) {
        *outLen = 0;
        if (!mft.get() || frames <= 0) return 0;
        const DWORD bytes = (DWORD)frames * ch * 2;
        Cm<IMFMediaBuffer> buf;
        if (FAILED(MFCreateMemoryBuffer(bytes, &buf))) return 0;
        BYTE* d = nullptr;
        if (FAILED(buf->Lock(&d, nullptr, nullptr))) return 0;
        memcpy(d, pcm, bytes);
        buf->Unlock();
        buf->SetCurrentLength(bytes);
        Cm<IMFSample> s;
        MFCreateSample(&s);
        s->AddBuffer(buf.get());
        const LONGLONG dur = (LONGLONG)frames * 10000000LL / sr;
        s->SetSampleTime(pos);
        s->SetSampleDuration(dur);
        pos += dur;
        if (SUCCEEDED(mft->ProcessInput(0, s.get(), 0))) ++inCount;
        acc.clear();
        const bool provide = (outFlags & MFT_OUTPUT_STREAM_PROVIDES_SAMPLES) != 0;
        for (int k = 0; k < 8; ++k) {
            MFT_OUTPUT_DATA_BUFFER odb{};
            odb.dwStreamID = 0;
            Cm<IMFSample> owned;
            Cm<IMFMediaBuffer> ob;
            if (!provide) {
                if (FAILED(MFCreateSample(&owned))) break;
                if (FAILED(MFCreateMemoryBuffer(outSize, &ob))) break;
                owned->AddBuffer(ob.get());
                odb.pSample = owned.get();
            }
            DWORD st = 0;
            HRESULT r = mft->ProcessOutput(0, 1, &odb, &st);
            if (r == MF_E_TRANSFORM_NEED_MORE_INPUT) break;
            if (FAILED(r)) { logf("AAC encode ProcessOutput hr=0x%08lx", (unsigned long)r); break; }
            Cm<IMFMediaBuffer> cb;
            if (odb.pSample && SUCCEEDED(odb.pSample->ConvertToContiguousBuffer(&cb)) && cb.get()) {
                BYTE* p = nullptr;
                DWORD len = 0;
                if (SUCCEEDED(cb->Lock(&p, nullptr, &len)) && p && len) {
                    acc.insert(acc.end(), p, p + len);
                    cb->Unlock();
                }
            }
            if (provide && odb.pSample) odb.pSample->Release();
            ++outCount;
        }
        *outLen = (int)acc.size();
        return *outLen;
    }

    BYTE* data() { return acc.empty() ? nullptr : acc.data(); }
    void close() { mft.reset(); acc.clear(); }
};

struct ADec {
    Cm<IMFTransform> mft;
    UINT32 outSize = 8192, outFlags = 0;
    std::vector<short> acc;
    unsigned int inCount = 0, outCount = 0;

    bool open() {
        IMFActivate** acts = nullptr;
        UINT32 n = 0;
        if (FAILED(MFTEnumEx(MFT_CATEGORY_AUDIO_DECODER, MFT_ENUM_FLAG_ALL | MFT_ENUM_FLAG_SORTANDFILTER,
                             nullptr, nullptr, &acts, &n))) return false;
        for (UINT32 i = 0; i < n && !mft.get(); ++i) {
            IMFTransform* t = nullptr;
            if (FAILED(acts[i]->ActivateObject(IID_PPV_ARGS(&t)))) continue;
            Cm<IMFMediaType> it;
            MFCreateMediaType(&it);
            it->SetGUID(MF_MT_MAJOR_TYPE, MFMediaType_Audio);
            it->SetGUID(MF_MT_SUBTYPE, MFAudioFormat_AAC);
            it->SetUINT32(MF_MT_AUDIO_SAMPLES_PER_SECOND, 48000);
            it->SetUINT32(MF_MT_AUDIO_NUM_CHANNELS, 2);
            it->SetUINT32(MF_MT_AUDIO_BITS_PER_SAMPLE, 16);
            it->SetUINT32(MF_MT_AAC_PAYLOAD_TYPE, 1);
            HRESULT hi = t->SetInputType(0, it.get(), 0);
            if (FAILED(hi)) {
                logf("AAC dec SetInputType(ADTS) hr=0x%08lx, probing available types", (unsigned long)hi);
                for (DWORD k = 0; k < 16 && FAILED(hi); ++k) {
                    IMFMediaType* cand = nullptr;
                    if (FAILED(t->GetInputAvailableType(0, k, &cand))) break;
                    GUID sub{};
                    UINT32 pt = 0, sr2 = 0, chn2 = 0, bits2 = 0;
                    cand->GetGUID(MF_MT_SUBTYPE, &sub);
                    cand->GetUINT32(MF_MT_AAC_PAYLOAD_TYPE, &pt);
                    cand->GetUINT32(MF_MT_AUDIO_SAMPLES_PER_SECOND, &sr2);
                    cand->GetUINT32(MF_MT_AUDIO_NUM_CHANNELS, &chn2);
                    cand->GetUINT32(MF_MT_AUDIO_BITS_PER_SAMPLE, &bits2);
                    logf("AAC dec in cand %u sub=%08lx pt=%u %uHz %uch %ubit hr(set)=0x%08lx", k,
                         (unsigned long)sub.Data1, pt, sr2, chn2, bits2,
                         (unsigned long)FAILED(hi));
                    hi = t->SetInputType(0, cand, 0);
                    cand->Release();
                }
            }
            if (FAILED(hi)) { logf("AAC dec no input type accepted"); t->Release(); continue; }
            bool ok = false;
            for (DWORD k = 0; k < 32 && !ok; ++k) {
                IMFMediaType* cand = nullptr;
                if (FAILED(t->GetOutputAvailableType(0, k, &cand))) break;
                GUID sub{};
                UINT32 sr = 0, chn = 0, bits = 0;
                cand->GetGUID(MF_MT_SUBTYPE, &sub);
                cand->GetUINT32(MF_MT_AUDIO_SAMPLES_PER_SECOND, &sr);
                cand->GetUINT32(MF_MT_AUDIO_NUM_CHANNELS, &chn);
                cand->GetUINT32(MF_MT_AUDIO_BITS_PER_SAMPLE, &bits);
                logf("AAC dec out cand %u sub=%08lx %uHz %uch %ubit", k, (unsigned long)sub.Data1, sr, chn, bits);
                if (sub == MFAudioFormat_PCM && sr == 48000 && chn == 2 && bits == 16) {
                    if (SUCCEEDED(t->SetOutputType(0, cand, 0))) ok = true;
                }
                cand->Release();
            }
            if (!ok) { t->Release(); continue; }
            mft.p = t;
        }
        for (UINT32 i = 0; i < n; ++i) acts[i]->Release();
        CoTaskMemFree(acts);
        if (!mft.get()) return false;
        MFT_OUTPUT_STREAM_INFO osi{};
        if (SUCCEEDED(mft->GetOutputStreamInfo(0, &osi))) {
            if (osi.cbSize) outSize = osi.cbSize;
            outFlags = osi.dwFlags;
        }
        mft->ProcessMessage(MFT_MESSAGE_COMMAND_FLUSH, 0);
        mft->ProcessMessage(MFT_MESSAGE_NOTIFY_BEGIN_STREAMING, 0);
        mft->ProcessMessage(MFT_MESSAGE_NOTIFY_START_OF_STREAM, 0);
        logf("AAC decoder open outSize=%u flags=0x%x", outSize, outFlags);
        return true;
    }

    int decode(const BYTE* data, int len, int* samples) {
        *samples = 0;
        if (!mft.get() || len <= 0) return 0;
        Cm<IMFMediaBuffer> buf;
        if (FAILED(MFCreateMemoryBuffer((DWORD)len, &buf))) return 0;
        BYTE* d = nullptr;
        if (FAILED(buf->Lock(&d, nullptr, nullptr))) return 0;
        memcpy(d, data, len);
        buf->Unlock();
        buf->SetCurrentLength((DWORD)len);
        Cm<IMFSample> s;
        MFCreateSample(&s);
        s->AddBuffer(buf.get());
        if (SUCCEEDED(mft->ProcessInput(0, s.get(), 0))) ++inCount;
        acc.clear();
        const bool provide = (outFlags & MFT_OUTPUT_STREAM_PROVIDES_SAMPLES) != 0;
        for (int k = 0; k < 24; ++k) {
            MFT_OUTPUT_DATA_BUFFER odb{};
            odb.dwStreamID = 0;
            Cm<IMFSample> owned;
            Cm<IMFMediaBuffer> ob;
            if (!provide) {
                if (FAILED(MFCreateSample(&owned))) break;
                if (FAILED(MFCreateMemoryBuffer(outSize, &ob))) break;
                owned->AddBuffer(ob.get());
                odb.pSample = owned.get();
            }
            DWORD st = 0;
            HRESULT r = mft->ProcessOutput(0, 1, &odb, &st);
            if (r == MF_E_TRANSFORM_NEED_MORE_INPUT) break;
            if (FAILED(r)) { logf("AAC decode ProcessOutput hr=0x%08lx", (unsigned long)r); break; }
            Cm<IMFMediaBuffer> cb;
            if (odb.pSample && SUCCEEDED(odb.pSample->ConvertToContiguousBuffer(&cb)) && cb.get()) {
                BYTE* p = nullptr;
                DWORD blen = 0;
                if (SUCCEEDED(cb->Lock(&p, nullptr, &blen)) && p && blen) {
                    const size_t n2 = blen / 2;
                    const size_t base = acc.size();
                    acc.resize(base + n2);
                    memcpy(acc.data() + base, p, n2 * 2);
                    cb->Unlock();
                }
            }
            if (provide && odb.pSample) odb.pSample->Release();
            ++outCount;
        }
        *samples = (int)acc.size() / 2;
        return *samples;
    }

    short* data() { return acc.empty() ? nullptr : acc.data(); }
    void close() { mft.reset(); acc.clear(); }
};

AEnc gAEnc;
ADec gADec;

}  // namespace

extern "C" {

// 每个会调用 MF/WASAPI 的 OS 线程都必须自己初始化 COM 公寓。
__declspec(dllexport) int ogv_co_init(void) { return (int)CoInitializeEx(nullptr, COINIT_MULTITHREADED); }
__declspec(dllexport) void ogv_co_uninit(void) { CoUninitialize(); }

__declspec(dllexport) int ogv_start_foundation(void) { return (int)MFStartup(MF_VERSION, MFSTARTUP_FULL); }
__declspec(dllexport) void ogv_stop_foundation(void) { MFShutdown(); }

__declspec(dllexport) int ogv_init(void) {
    CoInitializeEx(nullptr, COINIT_MULTITHREADED);
    return (int)MFStartup(MF_VERSION, MFSTARTUP_FULL);
}

__declspec(dllexport) int ogv_gpu_init(uintptr_t hwnd, int topInset) { return gGpu.init((HWND)hwnd, topInset) ? 1 : 0; }
__declspec(dllexport) int ogv_gpu_draw(const unsigned char* nv12, int w, int h) { return gGpu.draw(nv12, w, h) ? 1 : 0; }
__declspec(dllexport) void ogv_gpu_close(void) { gGpu.close(); }
__declspec(dllexport) int ogv_dec_pending(void) { return (int)gDec.frames.size(); }

__declspec(dllexport) void ogv_shutdown(void) {
    gNvenc.destroy();
    gEnc.close();
    gDup.close();
    MFShutdown();
    CoUninitialize();
}

typedef struct { unsigned int id; int x, y; unsigned int w, h, rot, primary; char name[60], device[128]; } OgvDisplay;

__declspec(dllexport) int ogv_displays(OgvDisplay* out, int max) {
    Cm<IDXGIFactory1> f;
    if (FAILED(CreateDXGIFactory1(IID_IDXGIFactory1, (void**)&f))) return 0;
    int n = 0;
    for (UINT ai = 0;; ++ai) {
        Cm<IDXGIAdapter> ad;
        if (f->EnumAdapters(ai, &ad) == DXGI_ERROR_NOT_FOUND) break;
        for (UINT oi = 0;; ++oi) {
            Cm<IDXGIOutput> o;
            if (ad->EnumOutputs(oi, &o) == DXGI_ERROR_NOT_FOUND) break;
            DXGI_OUTPUT_DESC d{};
            if (!o) break;
            if (FAILED(o->GetDesc(&d)) || !d.AttachedToDesktop) continue;
            if (n < max) {
                OgvDisplay& e = out[n];
                memset(&e, 0, sizeof(e));
                e.id = (unsigned)n;
                e.x = d.DesktopCoordinates.left;
                e.y = d.DesktopCoordinates.top;
                e.w = (unsigned)(d.DesktopCoordinates.right - d.DesktopCoordinates.left);
                e.h = (unsigned)(d.DesktopCoordinates.bottom - d.DesktopCoordinates.top);
                // GetDesc can return DPI-virtualized coordinates; capture and
                // input use physical pixels. Current display settings are
                // not DPI-virtualized, including a secondary screen's origin.
                DEVMODEW mode{};
                mode.dmSize = sizeof(mode);
                if (EnumDisplaySettingsExW(d.DeviceName, ENUM_CURRENT_SETTINGS, &mode, 0) &&
                    mode.dmPelsWidth > 0 && mode.dmPelsHeight > 0) {
                    e.x = mode.dmPosition.x;
                    e.y = mode.dmPosition.y;
                    e.w = mode.dmPelsWidth;
                    e.h = mode.dmPelsHeight;
                }
                switch (d.Rotation) {
                case DXGI_MODE_ROTATION_ROTATE90:  e.rot = 90; break;
                case DXGI_MODE_ROTATION_ROTATE180: e.rot = 180; break;
                case DXGI_MODE_ROTATION_ROTATE270: e.rot = 270; break;
                default: e.rot = 0; break;
                }
                e.primary = (e.x == 0 && e.y == 0) ? 1u : 0u;
                const wchar_t* monName = d.DeviceName;
                DISPLAY_DEVICEW monDev{};
                monDev.cb = sizeof(monDev);
                if (EnumDisplayDevicesW(d.DeviceName, 0, &monDev, 0) && monDev.DeviceString[0]) {
                    monName = monDev.DeviceString;   // 监视器型号，如 LEN LI2241wA
                }
                WideCharToMultiByte(CP_UTF8, 0, d.DeviceName, -1, e.device, sizeof(e.device), nullptr, nullptr);
                WideCharToMultiByte(CP_UTF8, 0, monName, -1, e.name, sizeof(e.name), nullptr, nullptr);
            }
            ++n;
        }
    }
    return n;
}

static void releaseCapturePipeline() {
    gNvenc.destroy(); gDup.close();
    gEnc.forgetTags(); // capture may be replaced even if the MF transform survives
}

__declspec(dllexport) int ogv_cap_open(int index, unsigned int* w, unsigned int* h, char* err, int errLen) {
    releaseCapturePipeline();
    if (!gDup.open(index, err, errLen)) return 0;
    *w = gDup.w; *h = gDup.h;
    return 1;
}

__declspec(dllexport) int ogv_cap_open_device(const char* device, unsigned int* w, unsigned int* h, char* err, int errLen) {
    wchar_t name[32]{};
    if (!device || !*device || !MultiByteToWideChar(CP_UTF8, MB_ERR_INVALID_CHARS, device, -1, name, 32)) {
        snprintf(err, errLen, "invalid display device");
        return 0;
    }
    releaseCapturePipeline();
    if (!gDup.open(-1, err, errLen, name)) {
        gDup.close();
        return 0;
    }
    *w = gDup.w; *h = gDup.h;
    return 1;
}

__declspec(dllexport) int ogv_cap_set_output_size(int64_t w, int64_t h) {
    if (!gDup.outputPending || !ogv_media::captureOutputSize(gDup.w, gDup.h, w, h)) return 0;
    return gDup.initOutput(UINT(w), UINT(h));
}

// 1=frame, 0=true DXGI timeout, -1=rebuild. All Go capture APIs share one acquisition.
__declspec(dllexport) int ogv_cap_next_activity(unsigned char** data, int timeoutMs, int* len, int* nv12, OgvActivity* a) {
    return gDup.next(timeoutMs, true, data, len, nv12, a);
}

__declspec(dllexport) int ogv_cap_next(unsigned char** bgra, int timeoutMs, int* len) {
    if (gDup.legacyBGRA && gDup.last == Dup::BGRA) {
        gDup.legacyBGRA = false; *bgra = gDup.frame.data(); *len = (int)gDup.frame.size(); return 1;
    }
    int format = 0; return gDup.next(timeoutMs, false, bgra, len, &format, nullptr);
}

// Raw NV12 ABI keeps its -3 signal; the following BGRA call can borrow
// this acquisition rather than waiting for a second desktop change.
__declspec(dllexport) int ogv_cap_next_nv12(unsigned char** nv12, int timeoutMs, int* len, int* gpu) {
    gDup.ensureOutput();
    *nv12 = nullptr; *len = 0; if (gpu) *gpu = gDup.useConv;
    if (!gDup.useConv) return -3;
    int format = 0; int r = gDup.next(timeoutMs, true, nv12, len, &format, nullptr);
    if (gpu) *gpu = gDup.useConv;
    if (r == 1 && !format) { gDup.legacyBGRA = true; *nv12 = nullptr; *len = 0; return -3; }
    return r;
}

__declspec(dllexport) int ogv_cap_next_damage(unsigned char** data, int timeoutMs, int* len, int* nv12, int* rect) {
    memset(rect, 0, 4 * sizeof(*rect)); OgvActivity a{};
    const int r = ogv_cap_next_activity(data, timeoutMs, len, nv12, &a);
    // Preserve the legacy single-dirty-rectangle fast path.
    if (r == 1 && a.known && a.newContent && !a.pointer && !a.moved && !a.localInput && a.dirtyCount == 1) {
        const uint64_t rw = a.bounds[2] - a.bounds[0], rh = a.bounds[3] - a.bounds[1];
        if (rw <= OGV_TINY_EDGE && rh <= OGV_TINY_EDGE && rw * rh * OGV_TINY_AREA_DIVISOR <= uint64_t(a.width) * a.height)
            for (unsigned i = 0; i < 4; ++i) rect[i] = a.bounds[i];
    }
    return r;
}

__declspec(dllexport) unsigned int ogv_cap_last_acquire(void) { return (unsigned int)gDup.lastAcquire; }

// Publish the layout of the successfully delivered pixels, never infer it
// from the presence of an old GPU/CPU allocation. Close or failed capture
// invalidates the cache; a wait timeout alone does not.
__declspec(dllexport) void ogv_cap_last_frame(unsigned char** data, int* len, int* nv12) {
    *data = nullptr; *len = 0; *nv12 = 0;
    if (gDup.last == Dup::Empty) return;
    auto& frame = gDup.last == Dup::NV12 ? gDup.conv.out : gDup.frame;
    *data = frame.data(); *len = (int)frame.size(); *nv12 = gDup.last == Dup::NV12;
}

__declspec(dllexport) void ogv_cap_close(void) { releaseCapturePipeline(); }

// ---- NVENC：采集纹理直送编码器（零拷贝，4K120 的关键路径） ----
__declspec(dllexport) int ogv_nvenc_open_format(unsigned int fps, unsigned int kbps, int codec) {
    gNvenc.destroy();
    gDup.ensureOutput();
    if (!gDup.useConv || !gDup.conv.nv12Tex.get()) {
        snprintf(gNvenc.err, sizeof(gNvenc.err), "gpu nv12 texture not ready");
        return 0;
    }
    return gNvenc.init(gDup.dev.get(), gDup.conv.nv12Tex.get(), gDup.conv.w, gDup.conv.h, fps, kbps,
                       codec == 2 ? VideoFormat::AV1 : codec == 1 ? VideoFormat::HEVC : VideoFormat::AVC) ? 1 : 0;
}
__declspec(dllexport) int ogv_nvenc_open(unsigned int fps, unsigned int kbps) {
    return ogv_nvenc_open_format(fps,kbps,0);
}
// Probe a private transform, never reset the process-wide live decoder.
__declspec(dllexport) int ogv_decoder_mask(int requireDevice) {
    int mask = 0;
    for (auto format : {VideoFormat::HEVC, VideoFormat::AV1}) {
        Dec probe;
        if (probe.open(1920,1080,60,true,format) && (!requireDevice || probe.onDevice))
            mask |= format == VideoFormat::AV1 ? 2 : 1;
        probe.close();
    }
    return mask;
}
__declspec(dllexport) int ogv_dec_format(unsigned int w, unsigned int h, unsigned int fps, int gpu, int codec) {
    return gDec.open(w,h,fps,gpu != 0,codec == 2 ? VideoFormat::AV1 : VideoFormat::HEVC) ? 1 : 0;
}
// 1=出帧 0=需要更多输入 -1=失败
__declspec(dllexport) int ogv_nvenc_encode_tracked(int forceIdr, uint64_t inputSeq, unsigned char** out, int* len, uint64_t* outputSeq) {
    *out = nullptr; *len = 0; *outputSeq = 0;
    if (gDup.last != Dup::NV12 || !gDup.useConv) {
        snprintf(gNvenc.err, sizeof(gNvenc.err), "no committed NV12 capture texture"); return -1;
    }
    const unsigned char* p = nullptr;
    const int r = gNvenc.encode(forceIdr != 0, &p, len, inputSeq, outputSeq);
    *out = const_cast<unsigned char*>(p); return r;
}

__declspec(dllexport) int ogv_nvenc_encode(int forceIdr, unsigned char** out, int* len) {
    uint64_t ignored = 0; return ogv_nvenc_encode_tracked(forceIdr, 0, out, len, &ignored);
}
__declspec(dllexport) int ogv_nvenc_ready(void) { return gNvenc.inited ? 1 : 0; }
__declspec(dllexport) int ogv_nvenc_bitrate(unsigned int kbps) { return gNvenc.setBitrate(kbps) ? 1 : 0; }
__declspec(dllexport) int ogv_nvenc_got_idr(void) { return gNvenc.gotIDR ? 1 : 0; }
__declspec(dllexport) const char* ogv_nvenc_err(void) { return gNvenc.err; }
__declspec(dllexport) void ogv_nvenc_close(void) { gNvenc.destroy(); }

__declspec(dllexport) int ogv_enc_open(unsigned int w, unsigned int h, unsigned int fps, unsigned int kbps, int browser) {
    gEnc.close();
    gEnc.browser = browser != 0;
    if (gEnc.open(w, h, fps, kbps)) return 1;
    gEnc.close();
    return 0;
}

// The selected MFT, not the pixel conversion or the renderer, determines this.
__declspec(dllexport) int ogv_enc_hardware(void) { return gEnc.mft && gEnc.async ? 1 : 0; }

__declspec(dllexport) int ogv_enc_encode(const unsigned char* bgra, unsigned char** out, int* outLen, int* isKey) {
    int n = gEnc.encode(bgra, isKey, outLen);
    *out = n > 0 ? gEnc.out.data() : nullptr;
    return n;
}

__declspec(dllexport) int ogv_enc_encode_nv12(const unsigned char* nv12, int len, unsigned char** out, int* outLen, int* isKey) {
    int n = gEnc.encodeNV12(nv12, (size_t)len, isKey, outLen);
    *out = n > 0 ? gEnc.out.data() : nullptr;
    return n;
}

__declspec(dllexport) int ogv_enc_encode_tracked(const unsigned char* data, int len, int nv12, uint64_t inputSeq,
                                               unsigned char** out, int* outLen, int* isKey, uint64_t* outputSeq) {
    *out = nullptr; *outLen = 0; *isKey = 0; *outputSeq = 0;
    const uint64_t px = uint64_t(gEnc.w) * gEnc.h;
    if (!gEnc.mft || !data || !px || px > INT_MAX || (gEnc.w % 2 || gEnc.h % 2) || len <= 0 ||
        uint64_t(len) != (nv12 ? px + px / 2 : px * 4)) return 0;
    const int n = nv12 ? gEnc.encodeNV12(data, (size_t)len, isKey, outLen, inputSeq)
                       : gEnc.encode(data, isKey, outLen, inputSeq);
    if (n > 0) { *out = gEnc.out.data(); *outputSeq = gEnc.batch.tag; }
    return n;
}

__declspec(dllexport) int ogv_enc_bitrate(unsigned int kbps) { return gEnc.liveBitrate(kbps) ? 1 : 0; }
__declspec(dllexport) int ogv_enc_force_key(void) { return gEnc.codecAPI(CODECAPI_AVEncVideoForceKeyFrame, 1) ? 1 : 0; }
__declspec(dllexport) int ogv_enc_got_idr(void) { return gEnc.gotIDR ? 1 : 0; }
__declspec(dllexport) int ogv_enc_avcc(unsigned char** buf, int* len) { *buf = gEnc.avcc.data(); *len = (int)gEnc.avcc.size(); return *len; }
__declspec(dllexport) void ogv_enc_close(void) { gEnc.close(); }

__declspec(dllexport) int ogv_aud_open(void) { gLoop.close(); return gLoop.open() ? 1 : 0; }
__declspec(dllexport) int ogv_aud_rate(void) { return (int)gLoop.srcRate; }

// 取 frames 帧 48k 立体声 int16；不足则等待最多 waitMs
__declspec(dllexport) int ogv_aud_read(short* pcm, int frames, int waitMs) {
    const int need = frames * 2;
    int spins = 0;
    while ((int)gLoop.pending.size() < need) {
        gLoop.pump();
        if ((int)gLoop.pending.size() >= need) break;
        if (spins++ * 5 >= waitMs) break;
        Sleep(5);
    }
    const int have = (int)gLoop.pending.size() / 2;
    const int n = have < frames ? have : frames;
    if (n > 0) {
        memcpy(pcm, gLoop.pending.data(), (size_t)n * 2 * sizeof(short));
        gLoop.pending.erase(gLoop.pending.begin(), gLoop.pending.begin() + (size_t)n * 2);
    }
    return n;
}

__declspec(dllexport) void ogv_aud_close(void) { gLoop.close(); }

__declspec(dllexport) int ogv_dec_open(unsigned int w, unsigned int h, unsigned int fps) {
    return gDec.open(w, h, fps) ? 1 : 0;
}
__declspec(dllexport) int ogv_dec_open_preferred(unsigned int w, unsigned int h, unsigned int fps, int preferD3D11) {
    return gDec.open(w, h, fps, preferD3D11 != 0) ? 1 : 0;
}
__declspec(dllexport) int ogv_dec_path(void) { return gDec.path; }
__declspec(dllexport) int ogv_dec_take_recovery_request(void) { return gDec.takeRecoveryRequest(); }
__declspec(dllexport) unsigned int ogv_dec_recovery_hr(void) { return (unsigned int)gDec.recoveryHR; }

__declspec(dllexport) void ogv_dec_feed(const unsigned char* nal, int len) { gDec.feed(nal, len); }
__declspec(dllexport) int ogv_dec_feed_readback_pair(const unsigned char* au, int len, int deferCurrent) {
    return gDec.feed(au, len, deferCurrent ? ReadbackStep::Defer : ReadbackStep::Finish);
}

OgvReadbackTiming ogv_dec_feed_ex(const unsigned char* au, int len, int request, int timed,
                                  unsigned char* dst, size_t bytes, unsigned int w, unsigned int h) {
    OgvReadbackTiming timing{};
    if (timed) {
        LARGE_INTEGER freq{};
        if (QueryPerformanceFrequency(&freq)) timing.frequency = freq.QuadPart;
        gDec.hw.timing = &timing;
    }
    NV12Target target{dst, bytes, w, h};
    timing.result = gDec.feed(au, len, request == 1 ? ReadbackStep::Defer :
        request == 2 ? ReadbackStep::Finish : ReadbackStep::Normal, dst ? &target : nullptr);
    gDec.hw.timing = nullptr;
    timing.direct = target.written && gDec.path == OGV_DEC_D3D11 &&
        (timing.result == ReadbackStep::Plain || timing.result == ReadbackStep::Replaced);
    return timing;
}

// 1=取到一帧 0=暂无 -1=错误；nv12 指向内部缓冲（下一次 next 前有效）
__declspec(dllexport) void ogv_dec_share(int enable) { gDec.hw.share = enable != 0; }
__declspec(dllexport) uintptr_t ogv_dec_texture(int* w,int* h,uint64_t* id) {
    if (gDec.frames.empty()) return 0;
    auto& f=gDec.frames.front(); *w=f.width; *h=f.height; *id=f.id;
    return reinterpret_cast<uintptr_t>(f.shared.release());
}
__declspec(dllexport) int ogv_dec_next(unsigned char** nv12, int* w, int* h, int* len) {
    if (gDec.frames.empty()) { *nv12 = nullptr; *len = 0; return 0; }
    auto& f = gDec.frames.front();
    *nv12 = f.pixels.data();
    *len = (int)f.pixels.size();
    *w = (int)f.width;
    *h = (int)f.height;
    return 1;
}

__declspec(dllexport) void ogv_dec_pop(void) {
    if (gDec.frames.empty()) return;
    gDec.spare = std::move(gDec.frames.front().pixels);
    gDec.frames.pop_front();
}
__declspec(dllexport) void ogv_dec_close(void) { gDec.close(); }
__declspec(dllexport) unsigned int ogv_dec_out_count(void) { return (unsigned int)gDec.outCount; }
__declspec(dllexport) unsigned int ogv_dec_in_count(void) { return (unsigned int)gDec.inCount; }
__declspec(dllexport) unsigned int ogv_dec_err_count(void) { return (unsigned int)gDec.errCount; }

#ifdef OGV_TRAFFIC_TEST
#include "traffic_fixture.h"
#endif

#ifdef OGV_READBACK_TEST
// Memory-only bridge for the native policy and queue, not the live decoder.
bool ogv_test_readback_copy(BYTE* dst, size_t n, UINT w, UINT h, bool cropped) {
    // 4x2 visible, width and height padding, nonzero luma/chroma offsets.
    NV12Layout layout = cropped ? NV12Layout{4, 2, 10, 6, 2, 2} : NV12Layout{4, 2, 4, 2};
    BYTE src[90]{};
    for (unsigned i = 0; i < sizeof(src); ++i) src[i] = BYTE(i);
    NV12Target target{dst, n, w, h};
    if (!target.write(layout, src)) return false;
    memset(src, 0, sizeof(src));
    return !target.write(layout, src); // no overwrite by a later output
}

int ogv_test_readback_step(LONGLONG previous, LONGLONG input, LONGLONG duration, LONGLONG output,
                           unsigned samples, bool flagged, bool retry, bool noTexture, bool change, bool failed) {
    bool held = previous >= 0;
    ReadbackStep step{held ? ReadbackStep::Finish : ReadbackStep::Defer, held, false, 2, 2};
    step.submitted(retry ? MF_E_NOTACCEPTING : S_OK, input, duration, previous);
    unsigned queued = 0;
    for (unsigned i = 0; i < samples; ++i) {
        step.observe(output, !flagged);
        if (step.canHold() && !noTexture) held = true;
        else ++queued;
    }
    step.streamChanged = change;
    HRESULT hr = S_OK;
    if (failed) hr = retry ? MF_E_NOTACCEPTING : HRESULT_FROM_WIN32(WAIT_TIMEOUT);
    return step.decide(held && !change && !noTexture, queued, hr);
}

bool ogv_test_readback_guards() {
    using R = ReadbackStep;
    if (R{R::Defer, false, true, 4, 2}.safe || R{R::Finish, true, true, 4, 2}.safe ||
        R{R::Normal, true, false, 4, 2}.safe || R{R::Defer, true, false, 4, 2}.safe) return false;
    R start{R::Defer, false, false, 4, 2}, finish{R::Finish, true, false, 4, 2};
    D3D11_TEXTURE2D_DESC old{}, current{};
    old.Width = current.Width = 8; old.Height = current.Height = 4;
    NV12Layout visible{4, 2};
    if (!finish.matches(visible, current, old) || start.matches(NV12Layout{4, 4}, current, old)) return false;
    current.Height += 2;
    if (finish.matches(visible, current, old)) return false;
    visible.left = 2;
    return !start.matches(visible, current, old);
}

bool ogv_test_readback_queue(unsigned newer) {
    Dec d;
    d.hw.readback.stamp = 0;
    for (UINT i = 0; i < newer; ++i) {
        if (FAILED(d.queuePicture(DecodedNV12{4 + i * 2, 2, {BYTE(i + 2)}}))) return false;
    }
    d.inputsWithoutSurface = newer ? 0 : 1;
    if (FAILED(d.queuePicture(DecodedNV12{2, 2, {1}}, true))) return false;
    if (d.frames.size() != newer + 1 || d.w != 2 * (newer + 1) ||
        d.outCount != d.frames.size() || d.inputsWithoutSurface != (newer ? 0u : 1u)) return false;
    for (UINT i = 0; i <= newer; ++i) {
        if (d.frames[i].pixels.empty() || d.frames[i].pixels.front() != i + 1) return false;
    }
    d.releaseTransform();
    if (d.hw.readback.held() || !d.frames.empty() || d.inputsWithoutSurface) return false;
    // Direct successor followed by unexpected additional output. Materialize
    // it exactly once before restoring the older retained picture.
    BYTE pixels[]{2, 3, 4, 5, 6, 7};
    NV12Target successor{pixels, sizeof(pixels), 2, 2, true};
    d.outCount = 1;
    if (FAILED(d.queuePicture(DecodedNV12{4, 4, {3}})) ||
        FAILED(d.requeueTarget(successor)) || successor.written ||
        FAILED(d.requeueTarget(successor)) ||
        FAILED(d.queuePicture(DecodedNV12{2, 2, {1}}, true))) return false;
    pixels[0] = 0;
    return d.outCount == 3 && d.w == 4 && d.h == 4 && d.frames.size() == 3 &&
        d.frames[0].pixels.front() == 1 && d.frames[1].pixels == std::vector<BYTE>({2,3,4,5,6,7}) &&
        d.frames[2].pixels.front() == 3;
}
#endif

__declspec(dllexport) int ogv_out_open(void) { gOut.close(); return gOut.open() ? 1 : 0; }
__declspec(dllexport) int ogv_out_write(const short* pcm, int frames, int waitMs) { return gOut.write(pcm, frames, waitMs); }
__declspec(dllexport) void ogv_out_close(void) { gOut.close(); }

__declspec(dllexport) int ogv_aenc_open(int kbps) { gAEnc.close(); return gAEnc.open(kbps > 0 ? kbps : 128) ? 1 : 0; }
__declspec(dllexport) int ogv_aenc_encode(const short* pcm, int frames, unsigned char** out, int* len) {
    *out = nullptr; *len = 0;
    gAEnc.encode(pcm, frames, len);
    if (*len > 0) *out = gAEnc.data();
    return *len;
}
__declspec(dllexport) void ogv_aenc_close(void) { gAEnc.close(); }
__declspec(dllexport) unsigned int ogv_aenc_in_count(void) { return gAEnc.inCount; }
__declspec(dllexport) unsigned int ogv_aenc_out_count(void) { return gAEnc.outCount; }

__declspec(dllexport) int ogv_adec_open(void) { gADec.close(); return gADec.open() ? 1 : 0; }
__declspec(dllexport) int ogv_adec_decode(const unsigned char* adts, int len, short** pcm, int* samples) {
    *pcm = nullptr; *samples = 0;
    gADec.decode(adts, len, samples);
    if (*samples > 0) *pcm = gADec.data();
    return *samples;
}
__declspec(dllexport) void ogv_adec_close(void) { gADec.close(); }


__declspec(dllexport) int ogv_blit(uintptr_t hwnd, const unsigned char* nv12, int sw, int sh) {
    if (!hwnd || !nv12 || sw <= 0 || sh <= 0) return 0;
    RECT rc{};
    if (!GetClientRect((HWND)hwnd, &rc)) return 0;
    const int dw = rc.right - rc.left, dh = rc.bottom - rc.top;
    if (dw <= 0 || dh <= 0) return 0;
    HDC dc = GetDC((HWND)hwnd);
    if (!dc) return 0;
    double ar = (double)sw / (double)sh;
    int vw = dw, vh = (int)(dw / ar + 0.5);
    if (vh > dh) { vh = dh; vw = (int)(dh * ar + 0.5); }
    if (vw > dw) vw = dw;
    if (vh > dh) vh = dh;
    if (vw < 1) vw = 1;
    if (vh < 1) vh = 1;
    int ox = (dw - vw) / 2, oy = (dh - vh) / 2;
    HBRUSH blk = CreateSolidBrush(RGB(0, 0, 0));
    RECT b1 = { 0, 0, ox, dh }, b2 = { ox + vw, 0, dw, dh };
    RECT b3 = { ox, 0, ox + vw, oy }, b4 = { ox, oy + vh, ox + vw, dh };
    FillRect(dc, &b1, blk); FillRect(dc, &b2, blk);
    FillRect(dc, &b3, blk); FillRect(dc, &b4, blk);
    DeleteObject(blk);
    gBlit.draw(dc, nv12, sw, sh, ox, oy, vw, vh);
    ReleaseDC((HWND)hwnd, dc);
    return 1;
}

__declspec(dllexport) void ogv_blit_close(void) { gBlit.close(); }

}  // extern "C"
