//go:build ignore

// Independent GPU textures. No user capture, host or network required.
#include "native.cc"
#include <d3d11_1.h>
#include <cstdio>
#include <cassert>

static NVENCSTATUS NVENCAPI checkRate(void*, NV_ENC_RECONFIGURE_PARAMS* p) {
    const auto& rc = p->reInitEncodeParams.encodeConfig->rcParams;
    assert(rc.averageBitRate == 12000000 && rc.maxBitRate == 12000000);
    assert(rc.vbvBufferSize == 100000 && rc.vbvInitialDelay == 100000);
    return NV_ENC_SUCCESS;
}

static int testRate() {
    NVEnc enc;
    enc.fps = 120;
    enc.applyRate(enc.cfg, 20000);
    const auto& rc = enc.cfg.rcParams;
    assert(rc.vbvBufferSize == 166666 && rc.vbvInitialDelay == 166666);
    enc.inited = true;
    enc.fn.nvEncReconfigureEncoder = checkRate;
    assert(enc.setBitrate(12000));
    assert(rc.vbvBufferSize == 100000);
    enc.fps = 60;
    enc.applyRate(enc.cfg, 12000);
    assert(rc.vbvBufferSize == 200000);
    enc.applyRate(enc.cfg, 500);
    assert(rc.vbvBufferSize == 16000 && rc.vbvInitialDelay == 16000);
    return 0;
}

static int testRing() {
    for (UINT start : {0u, 1u, 2u, 3u, UINT_MAX}) {
        for (UINT busy = 0; busy <= 3; ++busy) {
            UINT calls = 0;
            int offset = SharedVideo::chooseSlot(start, [&](UINT slot) {
                assert(slot == (start + calls) % 4 && slot != (start - 1) % 4);
                return calls++ < busy ? HRESULT(WAIT_TIMEOUT) : S_OK;
            });
            assert(calls == (busy == 3 ? 3 : busy + 1));
            assert(offset == (busy == 3 ? -1 : int(busy)));
        }
        for (HRESULT error : {HRESULT(WAIT_ABANDONED), E_FAIL, S_FALSE, DXGI_ERROR_DEVICE_REMOVED}) {
            unsigned calls = 0;
            assert(SharedVideo::chooseSlot(start, [&](UINT) { ++calls; return error; }) < 0 && calls == 1);
        }
    }
    return 0;
}

int main(int argc, char** argv) {
    if (argc != 2) return 2;
    if (!strcmp(argv[1], "rate-test")) return testRate();
    if (!strcmp(argv[1], "ring-test")) return testRing();
    VideoFormat fmt;
    if (!strcmp(argv[1], "hevc")) fmt = VideoFormat::HEVC;
    else if (!strcmp(argv[1], "av1")) fmt = VideoFormat::AV1;
    else if (!strcmp(argv[1], "hevc-pq")) fmt = VideoFormat::HEVC_PQ;
    else if (!strcmp(argv[1], "av1-pq")) fmt = VideoFormat::AV1_PQ;
    else return 2;
    const bool pq = fmt == VideoFormat::HEVC_PQ || fmt == VideoFormat::AV1_PQ;
    #ifdef OGV_LOOPBACK
    constexpr UINT W = 640, H = 480;
#else
    constexpr UINT W = 3840, H = 2160;
#endif
    Cm<ID3D11Device> dev;
    Cm<ID3D11DeviceContext> ctx;
    Cm<ID3D11Texture2D> tex;
    if (FAILED(D3D11CreateDevice(nullptr, D3D_DRIVER_TYPE_HARDWARE, nullptr, D3D11_CREATE_DEVICE_VIDEO_SUPPORT,
        nullptr, 0, D3D11_SDK_VERSION, &dev, nullptr, &ctx))) return 77;
    D3D11_TEXTURE2D_DESC d{};
    d.Width = W; d.Height = H; d.MipLevels = d.ArraySize = d.SampleDesc.Count = 1;
    d.Format = pq ? DXGI_FORMAT_P010 : DXGI_FORMAT_NV12;
    d.BindFlags = D3D11_BIND_RENDER_TARGET;
    if (FAILED(dev->CreateTexture2D(&d, nullptr, &tex))) return 77;
    if (FAILED(CoInitializeEx(nullptr, COINIT_MULTITHREADED)) || FAILED(MFStartup(MF_VERSION))) return 1;
    Dec dec;
    if (!pq && !dec.open(W,H,144,true,fmt)) { puts("decoder open failed"); return 1; }
    const bool shared = !pq && getenv("OGV_TEST_SHARED");
    const bool contend = shared && getenv("OGV_TEST_SHARED_CONTENTION");
    Cm<ID3D11Device1> consumer;
    if (contend && FAILED(dev->QueryInterface(__uuidof(ID3D11Device1), (void**)&consumer))) return 1;
    unsigned tested = 0;
    if (shared) dec.hw.share=true;
    bool dark = false, bright = false; NVEnc enc;
    if (!enc.init(dev.get(), tex.get(), W, H, 144, 60000, fmt)) { puts(enc.err); return 1; }
    std::vector<BYTE> nv(W*H*3/2, 128);
    std::vector<uint16_t> p010(W*H*3/2, 512u << 6);
    for (int i = 0; i < 24; ++i) {
        if (i%12 == 0) {
            if (pq) std::fill_n(p010.begin(), W*H, (i ? 721 : 97) << 6);
            else std::fill_n(nv.begin(), W*H, i ? 192 : 30);
            ctx->UpdateSubresource(tex.get(), 0, nullptr, pq ? (void*)p010.data() : (void*)nv.data(), pq ? W*2 : W, 0);
        }
        const unsigned char* data = nullptr; int n = 0;
        if (enc.encode(i%12 == 0, &data, &n) <= 0) { puts(enc.err); return 1; }
        if (i%12 == 0 && !enc.gotIDR) { puts("missing restart flag"); return 1; }
        if (!pq) {
            // A real consumer device keeps one or two older slots locked
            // across the decode. The decoder must find the next usable
            // texture without rebuilding the ring, copying back or waiting.
            Cm<IDXGIKeyedMutex> held[2];
            Cm<ID3D11Texture2D> opened[2];
            const UINT busy = contend && i >= 7 && i <= 14 ? 1 + (i % 2) : 0;
            auto* prior = dec.hw.shared.get();
            UINT initial = prior ? prior->index : 0;
            uint64_t expected = 0;
            if (busy) {
                if (!prior) return 1;
                expected = prior->slots[(initial + busy) % 4].id;
                for (UINT j = 0; j < busy; ++j) {
                    HANDLE h = prior->slots[(initial + j) % 4].handle;
                    if (!h || FAILED(consumer->OpenSharedResource1(h, __uuidof(ID3D11Texture2D), (void**)&opened[j])) ||
                        FAILED(opened[j]->QueryInterface(IID_IDXGIKeyedMutex, (void**)&held[j])) ||
                        held[j]->AcquireSync(0, 1000) != S_OK) return 1;
                }
            }
            dec.feed(data,n);
            if (busy) {
                for (UINT j = 0; j < busy; ++j) if (held[j]->ReleaseSync(0) != S_OK) return 1;
                if (dec.hw.shared.get() != prior || prior->index != initial + busy + 1 ||
                    dec.frames.size() != 1 || !expected || dec.frames.front().id != expected) {
                    printf("busy ring failure i=%d busy=%u out=%zu\n", i, busy, dec.frames.size());
                    return 1;
                }
                ++tested;
            }
            while (!dec.frames.empty()) {
                int y = 0;
                auto& frame=dec.frames.front();
                if (shared) {
                    if (!frame.shared || !frame.pixels.empty() || !dec.hw.shared) return 1;
                    auto& ring=*dec.hw.shared;
                    auto& slot=ring.slots[(ring.index-1)%4];
                    D3D11_TEXTURE2D_DESC d{}; slot.tex->GetDesc(&d);
                    d.Width=d.Height=1; d.MiscFlags=d.BindFlags=0; d.Usage=D3D11_USAGE_STAGING; d.CPUAccessFlags=D3D11_CPU_ACCESS_READ;
                    Cm<ID3D11Texture2D> pixel;
                    if (FAILED(dec.hw.device->CreateTexture2D(&d,nullptr,&pixel)) || slot.lock->AcquireSync(0,1000)!=S_OK) return 1;
                    D3D11_BOX box{0,0,0,1,1,1};
                    dec.hw.context->CopySubresourceRegion(pixel.get(),0,0,0,0,slot.tex.get(),0,&box);
                    slot.lock->ReleaseSync(0);
                    D3D11_MAPPED_SUBRESOURCE m{};
                    if (FAILED(dec.hw.context->Map(pixel.get(),0,D3D11_MAP_READ,0,&m))) return 1;
                    y=static_cast<BYTE*>(m.pData)[1];
                    dec.hw.context->Unmap(pixel.get(),0);
                } else y=frame.pixels.at(0);
                 dark |= y < 60; bright |= dark && y > 160;
                dec.frames.pop_front();
            }
        }
#ifdef OGV_LOOPBACK
        if (!i) {
            FILE* first = fopen("idr.bin", "wb");
            if (!first || fwrite(data,1,n,first)!=size_t(n) || fclose(first)) return 1;
        }
#endif
        // Write only to a fresh temporary directory created by the test.
        FILE* f = fopen(i < 12 ? "first.bin" : "restart.bin", i%12 ? "ab" : "wb");
        if (!f || fwrite(data, 1, n, f) != size_t(n) || fclose(f)) return 1;
    }
    if (contend && tested != 8) return 1;
    if (!pq && !bright) { printf("missing pictures: out=%llu errors=%llu\n", dec.outCount,dec.errCount); return 1; }
    enc.destroy(); dec.close(); MFShutdown(); CoUninitialize();
    return 0;
}
