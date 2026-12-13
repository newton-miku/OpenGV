//go:build ignore

// A separate opt-in test executable. Include the actual implementation to
// exercise each backend without adding a Go-visible driver-selection switch,
// opening any desktop, or affecting another process's codec state.
#include "native.cc"
#include <cassert>

struct FakeRects {
    std::vector<DXGI_OUTDUPL_MOVE_RECT> moves; std::vector<RECT> dirty;
    HRESULT moveHR = S_OK, dirtyHR = S_OK; unsigned extra = 0;
    HRESULT GetFrameMoveRects(UINT cap, DXGI_OUTDUPL_MOVE_RECT* p, UINT* used) {
        *used = (UINT)(moves.size() * sizeof(*p));
        if (cap < *used) return DXGI_ERROR_MORE_DATA;
        if (*used) memcpy(p, moves.data(), *used);
        return moveHR;
    }
    HRESULT GetFrameDirtyRects(UINT cap, RECT* p, UINT* used) {
        const UINT bytes = (UINT)(dirty.size() * sizeof(*p)); *used = bytes + extra;
        if (cap < *used) return DXGI_ERROR_MORE_DATA;
        if (bytes) memcpy(p, dirty.data(), bytes);
        return dirtyHR;
    }
    UINT bytes() const { return (UINT)(moves.size()*sizeof(moves[0]) + dirty.size()*sizeof(dirty[0])); }
};

static int evidence() {
    using namespace ogv_media;
    PendingTags ledger;
    ledger.remember(19, 114); ledger.remember(35, 225);
    assert(ledger.take(35) == 225 && ledger.take(27) == 0 && ledger.take(19) == 114);
    assert(ledger.take(35) == 0 && ledger.take(0) == 0);
    ledger.remember(41, 15); ledger.remember(41, 16); assert(!ledger.take(41) && !ledger.live);
    ledger.remember(55, 22); ledger.remember(55, 0); assert(!ledger.take(55) && !ledger.live);
    for (unsigned i = 1; i <= PendingTags::capacity + 1; ++i) ledger.remember(i, i + 100);
    assert(!ledger.take(1) && ledger.take(2) == 102); ledger.clear(); assert(!ledger.take(5));
    BatchTag batch; batch.append(80); batch.append(80); assert(batch.tag == 80);
    batch.append(81); batch.append(80); assert(!batch.tag);
    batch = {}; batch.append(0); batch.append(20); assert(!batch.tag);
    const uint8_t annex[] = {0,0,0,1,0x67,42,0,0,1,0x65,1,2};
    const uint8_t avcc[] = {0,0,0,2,0x67,42,0,0,0,2,0x41,5};
    assert(hasPicture(annex, sizeof(annex)) && hasPicture(avcc, sizeof(avcc)));
    assert(!hasPicture(annex, 6) && !hasPicture(avcc, 6) && !hasPicture(avcc, sizeof(avcc)-1));
    const uint8_t noSlice[] = {0,0,1,0x65,0,0,1,0x67,42};
    const uint8_t trailingEmpty[] = {0,0,1,0x41,0x80,0,0,1};
    assert(!hasPicture(noSlice,sizeof(noSlice)) && !hasPicture(trailingEmpty,sizeof(trailingEmpty)));

    FakeRects f; f.dirty = {{140,70,148,76},{146,75,150,80}};
    DXGI_OUTDUPL_FRAME_INFO fi{}; fi.AccumulatedFrames = 1; fi.LastPresentTime.QuadPart = 12;
    fi.TotalMetadataBufferSize = f.bytes();
    auto activity = [&](bool recent = false) {
        OgvActivity a{};
        Dup::describe(&f, 320, 192, fi, a, recent ? +[] { return true; } : +[] { return false; });
        return a;
    };
    auto a = activity(); assert(a.known && a.newContent && !a.pointer && !a.moved && !a.localInput && a.dirtyCount == 2);
    assert(a.width == 320 && a.height == 192 && a.bounds[0] == 140 && a.bounds[1] == 70 && a.bounds[2] == 150 && a.bounds[3] == 80);
    assert(activity(true).localInput);
    DXGI_OUTDUPL_MOVE_RECT m{}; m.SourcePoint = {110,50}; m.DestinationRect = {170,90,180,100};
    f.moves = {m}; fi.TotalMetadataBufferSize = f.bytes(); a = activity();
    assert(a.known && a.moved && a.bounds[0] == 110 && a.bounds[1] == 50 && a.bounds[2] == 180 && a.bounds[3] == 100);
    f.moves[0].SourcePoint.x = INT32_MAX; assert(!activity().known); f.moves[0] = m;
    ++fi.TotalMetadataBufferSize; assert(!activity().known); --fi.TotalMetadataBufferSize;
    f.extra = 1; assert(!activity().known); f.extra = 0;
    f.moveHR = DXGI_ERROR_MORE_DATA; assert(!activity().known); f.moveHR = S_OK;
    f.dirtyHR = E_FAIL; assert(!activity().known); f.dirtyHR = S_OK;
    f.dirty[0].bottom = 200; assert(!activity().known); f.dirty[0].bottom = 76;
    fi.RectsCoalesced = TRUE; assert(!activity().known); fi.RectsCoalesced = FALSE;
    fi.ProtectedContentMaskedOut = TRUE; assert(!activity().known); fi.ProtectedContentMaskedOut = FALSE;
    fi.AccumulatedFrames = 2; assert(!activity().known); fi.AccumulatedFrames = 1;
    fi.PointerShapeBufferSize = 17; assert(activity().pointer); fi.PointerShapeBufferSize = 0;
    f.moves.clear(); f.dirty.resize(maxRects + 1); fi.TotalMetadataBufferSize = f.bytes(); assert(!activity().known);
    fi.TotalMetadataBufferSize = 0; assert(!activity().known);
    fi = {}; fi.LastMouseUpdateTime.QuadPart = 333; a = activity();
    assert(a.known && a.pointer && !a.newContent); fi = {}; assert(!activity().known);
    assert(Dup::inputPriority(false, 1000, 2000) && Dup::inputPriority(true, 0, 2000));
    assert(Dup::inputPriority(true, 1000,1250) && !Dup::inputPriority(true,1000,1251));
    assert(Dup::inputPriority(true,1001,1000) && Dup::inputPriority(true,0xfffffff9,5));
    puts("NATIVE_EVIDENCE=PASS exact/stale/evicted/reset/batched tags, AnnexB+AVCC VCL, dirty+move union, pointer, malformed/oversize/failure metadata, local input/tick wrap");
    return 0;
}

#ifdef OGV_TEST_UHD
static constexpr UINT W = 3840, H = 2160, Fps = 144;
#else
static constexpr UINT W = 320, H = 192, Fps = 30;
#endif
// Script only the DXGI frame source. All textures, copy, video conversion,
// Map and the production cache are real D3D11, independent of a desktop.
struct TextureSource : FakeRects {
    Cm<ID3D11Texture2D> tex; ID3D11DeviceContext* ctx = nullptr;
    std::vector<BYTE> poison; int acquisitions = 0, releases = 0; bool held = false;
    HRESULT nextHR = S_OK, releaseHR = S_OK;
    HRESULT AcquireNextFrame(UINT, DXGI_OUTDUPL_FRAME_INFO* fi, IDXGIResource** res) {
        assert(!held); ++acquisitions; if (FAILED(nextHR)) return nextHR;
        *fi = {}; fi->AccumulatedFrames=1; fi->LastPresentTime.QuadPart=1000 + acquisitions; fi->TotalMetadataBufferSize=bytes();
        const HRESULT hr = tex->QueryInterface(IID_IDXGIResource, (void**)res); held=SUCCEEDED(hr); return hr;
    }
    HRESULT ReleaseFrame() {
        assert(held); ++releases; held=false;
        // Changing the SOURCE immediately on release exposes a late copy.
        ctx->UpdateSubresource(tex.get(), 0, nullptr, poison.data(), W*4, 0);
        return releaseHR;
    }
};
static int captureFallback() {
    gDup.w=W; gDup.h=H;
    if (FAILED(D3D11CreateDevice(nullptr,D3D_DRIVER_TYPE_HARDWARE,nullptr,
            D3D11_CREATE_DEVICE_BGRA_SUPPORT | D3D11_CREATE_DEVICE_VIDEO_SUPPORT,nullptr,0,
            D3D11_SDK_VERSION,&gDup.dev,nullptr,&gDup.ctx))) { puts("D3D11 device unavailable"); return 77; }
    TextureSource src; src.ctx=gDup.ctx.get(); src.dirty={{160,96,168,102}}; src.poison.assign(W*H*4,0xd7);
    D3D11_TEXTURE2D_DESC d{}; d.Width=W; d.Height=H; d.MipLevels=1; d.ArraySize=1;
    d.Format=DXGI_FORMAT_B8G8R8A8_UNORM; d.SampleDesc.Count=1; d.Usage=D3D11_USAGE_DEFAULT;
    d.BindFlags=D3D11_BIND_RENDER_TARGET;
    if (FAILED(gDup.dev->CreateTexture2D(&d,nullptr,&src.tex))) return 1;
    d.Usage=D3D11_USAGE_STAGING; d.BindFlags=0; d.CPUAccessFlags=D3D11_CPU_ACCESS_READ;
    if (FAILED(gDup.dev->CreateTexture2D(&d,nullptr,&gDup.staging))) return 1;
    std::vector<BYTE> pixels(W*H*4);
    auto upload = [&](BYTE shade) {
        for (size_t i=0; i<pixels.size(); ++i) pixels[i]=(BYTE)(shade + i % 37);
        src.ctx->UpdateSubresource(src.tex.get(),0,nullptr,pixels.data(),W*4,0);
    };
    unsigned char* p=nullptr; int n=0, fmt=0; OgvActivity a{};
    auto next = [&] { return gDup.nextFrom(&src,1,true,&p,&n,&fmt,&a); };
    auto requireCached = [&] {
        unsigned char* saved=nullptr; int bytes=0,format=0; ogv_cap_last_frame(&saved,&bytes,&format);
        assert(saved && bytes==(int)pixels.size() && !format && !memcmp(saved,pixels.data(),bytes));
    };
    const bool realBlt=gDup.conv.init(gDup.dev.get(),src.ctx,W,H);
    if (realBlt) {
        gDup.useConv=true; upload(10);
        assert(next()==1 && p && fmt==1 && n==(int)(W*H*3/2) && a.known);
        // Give readback a copy-compatible GPU-only destination: Blt succeeds,
        // but D3D11 READ Map fails, so only the private ORIGINAL BGRA can win.
        D3D11_TEXTURE2D_DESC gpuOnly{}; gDup.conv.nv12Tex->GetDesc(&gpuOnly);
        if (FAILED(gDup.dev->CreateTexture2D(&gpuOnly,nullptr,&gDup.conv.nv12Stage))) return 1;
        upload(71); const BYTE* notMapped=nullptr; int noBytes=0;
        assert(gDup.conv.blt(src.ctx,src.tex.get()) && !gDup.conv.readback(src.ctx,&notMapped,&noBytes));
        int before=src.acquisitions; assert(next()==1 && src.acquisitions==before+1 && src.releases==src.acquisitions);
        assert(p && n==(int)pixels.size() && !fmt && !a.known && !gDup.useConv); requireCached();
    }
    gDup.conv.ok=false; gDup.useConv=true; upload(117);
    int before=src.acquisitions; assert(next()==1 && src.acquisitions==before+1 && src.releases==src.acquisitions);
    assert(p && !fmt && !a.known && !memcmp(p,pixels.data(),pixels.size())); requireCached();
    src.nextHR=DXGI_ERROR_WAIT_TIMEOUT; assert(next()==0 && !p && !n && !a.known); requireCached();
    src.nextHR=E_FAIL; assert(next()==-2 && !p && !n && !a.known && gDup.last==Dup::Empty);
    src.nextHR=S_OK; src.releaseHR=E_FAIL; upload(80); assert(next()==-1 && !p && !n && gDup.last==Dup::Empty);
    src.releaseHR=S_OK; gDup.w=W+2; upload(30); assert(next()==-1 && !p && !n && gDup.last==Dup::Empty);
    gDup.w=W; src.nextHR=DXGI_ERROR_ACCESS_LOST; assert(next()==-1 && !p && !n && gDup.last==Dup::Empty);
    ogv_cap_close(); ogv_cap_last_frame(&p,&n,&fmt); assert(!p && !n && !fmt);
    printf("SAME_DXGI_SURFACE=PASS private_D3D11=1 blt_failure=1 real_NV12_map_failure=%d source_poisoned_after_release=1 timeout_cached=1 errors_and_resize_clear=1\n",int(realBlt));
    return 0;
}

static bool openSyntheticNV() {
    gDup.w = W; gDup.h = H; gDup.conv.w = W; gDup.conv.h = H;
    HRESULT hr = D3D11CreateDevice(nullptr, D3D_DRIVER_TYPE_HARDWARE, nullptr,
                D3D11_CREATE_DEVICE_BGRA_SUPPORT | D3D11_CREATE_DEVICE_VIDEO_SUPPORT, nullptr, 0,
                D3D11_SDK_VERSION, &gDup.dev, nullptr, &gDup.ctx);
    if (FAILED(hr)) { printf("D3D11 device hr=0x%lx\n", (unsigned long)hr); return false; }
    D3D11_TEXTURE2D_DESC d{}; d.Width=W; d.Height=H; d.MipLevels=1; d.ArraySize=1;
    d.Format=DXGI_FORMAT_NV12; d.SampleDesc.Count=1; d.Usage=D3D11_USAGE_DEFAULT; d.BindFlags=D3D11_BIND_RENDER_TARGET;
    if (FAILED(gDup.dev->CreateTexture2D(&d, nullptr, &gDup.conv.nv12Tex))) return false;
    d.Usage=D3D11_USAGE_STAGING; d.BindFlags=0; d.CPUAccessFlags=D3D11_CPU_ACCESS_READ;
    if (FAILED(gDup.dev->CreateTexture2D(&d, nullptr, &gDup.conv.nv12Stage))) return false;
    gDup.useConv = true;
    if (!ogv_nvenc_open(Fps, 900)) { puts(ogv_nvenc_err()); return false; }
    return true;
}
static bool uploadNV(const std::vector<BYTE>& pic) {
    gNvenc.tags.clear(); // one committed capture, as in Dup::next; retries leave it frozen
    gDup.ctx->UpdateSubresource(gDup.conv.nv12Tex.get(), 0, nullptr, pic.data(), W, 0);
    gDup.ctx->CopyResource(gDup.conv.nv12Stage.get(), gDup.conv.nv12Tex.get());
    const BYTE* got = nullptr; int len = 0;
    if (!gDup.conv.readback(gDup.ctx.get(), &got, &len) || len != (int)pic.size() || memcmp(pic.data(), got, len)) return false;
    gDup.last = Dup::NV12; return true;
}

static bool annexIDR(const BYTE* data, size_t n) {
    for (size_t i = 2; i + 1 < n; ++i)
        if (!data[i-2] && !data[i-1] && data[i] == 1 && (data[i+1] & 31) == 5) return true;
    return false;
}
// Offline oracle: submit exactly this prefix to a fresh decoder then signal
// EOS. This distinguishes bytes carrying the final pixels from the LIVE
// decoder retaining the last picture for H.264 presentation reordering.
static bool prefixPicture(const std::vector<std::vector<BYTE>>& units, size_t count, bool expected) {
    Dec proof; if (!count || !proof.open(W,H,Fps)) return false;
    for (size_t i=0; i<count; ++i) proof.feed(units[i].data(), (int)units[i].size());
    if (FAILED(proof.mft->ProcessMessage(MFT_MESSAGE_NOTIFY_END_OF_STREAM,0)) ||
        FAILED(proof.mft->ProcessMessage(MFT_MESSAGE_COMMAND_DRAIN,0))) return false;
    proof.drain(); if (proof.errCount || proof.frames.empty()) return false;
    const auto& frame = proof.frames.back();
    if (frame.width != W || frame.height != H || frame.pixels.size()!=W*H*3/2) return false;
    int sum=0; for (int y=97; y<101; ++y) for (int x=161; x<167; ++x) sum += frame.pixels[y*W+x];
    return frame.pixels[96*W+144]<80 && (expected ? sum/24>165 : sum/24<80);
}
static int runCodec(bool nv) {
    const char* name = nv ? "NVENC" : "MF-SW";
    if (nv) { if (!openSyntheticNV()) { printf("%s unavailable on default D3D11 adapter\n",name); return 77; } }
    else {
        gEnc.w=W; gEnc.h=H; gEnc.fps=Fps;
        if (!gEnc.openSW(900)) { puts("Microsoft H.264 software MFT unavailable"); return 77; }
        assert(!ogv_enc_hardware());
    }
    if (!ogv_dec_open(W,H,Fps)) { puts("MS H264 decoder unavailable"); return 77; }
    std::vector<BYTE> pic(W*H*3/2, 128); memset(pic.data(), 40, W*H);
    const uint64_t dark = 0x10000000fULL, final = 0x200000061ULL;
    bool started = false, bright = false; int outputs = 0, decoded = 0, oldAfter = 0, unknown = 0, darkReceipts = 0;
    if (nv && !uploadNV(pic)) { puts("bad synthetic NV12 readback"); return 1; }
    int firstMatch=0, decodedAtMatch=0; bool brightAtMatch=false;
    std::vector<std::vector<BYTE>> prefix;
    auto offer = [&](uint64_t tag, uint64_t& receipt) {
        BYTE* au = nullptr; int n = 0, key = 0; receipt = 0;
        if (nv) { if (ogv_nvenc_encode_tracked(!started,tag,&au,&n,&receipt) < 0) { puts(ogv_nvenc_err()); return false; } }
        else {
            if (!started) ogv_enc_force_key();
            ogv_enc_encode_tracked(pic.data(),(int)pic.size(),1,tag,&au,&n,&key,&receipt);
        }
        if (!au || n <= 0) return receipt == 0;
        if (!started && !annexIDR(au,n)) { receipt = 0; return true; }
        started = true; ++outputs;
        if (!receipt) ++unknown;
        else if (receipt == dark) { ++darkReceipts; if (tag == final) ++oldAfter; }
        else if (receipt != final || tag != final) return false;
        if (!firstMatch) prefix.emplace_back(au, au+n);
        ogv_dec_feed(au,n);
        BYTE* p = nullptr; int dw=0, dh=0, bytes=0;
        while (ogv_dec_next(&p,&dw,&dh,&bytes)) {
            if (!p || dw != W || dh != H || bytes != (int)(W*H*3/2)) return false;
            int sum = 0; for (int dy=1; dy<5; ++dy) for (int dx=1; dx<7; ++dx) sum += p[(96+dy)*W+160+dx];
            bool b = sum/24 > 165; int outside = p[96*W+144]; ogv_dec_pop(); ++decoded;
            if (outside >= 80 || (!b && sum/24 >= 80) || (b && tag == dark) || (bright && !b)) return false;
            bright = b;
        }
        return true;
    };
    uint64_t result = 0;
    for (int i=0; i<100 && decoded<5; ++i) { if (!offer(dark,result)) return 1; Sleep(34); }
    if (decoded < 5) { printf("%s no decoded baseline outputs=%d decoded=%d\n",name,outputs,decoded); return 1; }
    for (int dy=0; dy<6; ++dy) for (int dx=0; dx<8; ++dx) pic[(96+dy)*W+160+dx]=210;
    if (nv && !uploadNV(pic)) return 1;
    for (int tries=1; tries<=32; ++tries) {
        if (!offer(final,result)) return 1;
        if (result==final && !firstMatch) {
            firstMatch=tries; decodedAtMatch=decoded; brightAtMatch=bright;
            if (prefix.size()<2 || !prefixPicture(prefix,prefix.size()-1,false) || !prefixPicture(prefix,prefix.size(),true)) {
                printf("TAGGED_PREFIX=FAIL backend=%s frozen_offers=%d units=%zu\n",name,tries,prefix.size()); return 1;
            }
        }
        if (firstMatch && result==final && bright) {
            printf("NATIVE_H264_TRACKED=%s backend=%s first_final_offer=%d live_bright_offer=%d old_after_change=%d unknown=%d dark_receipts=%d outputs=%d decoded=%d at_match_outputs=%zu at_match_decoded=%d at_match_bright=%d tagged_prefix_decodes=1 decoder_errors=%u\n",
                   !ogv_dec_err_count() ? "PASS" : "FAIL",name,firstMatch,tries,oldAfter,unknown,darkReceipts,outputs,decoded,prefix.size(),decodedAtMatch,int(brightAtMatch),ogv_dec_err_count());
            return !ogv_dec_err_count() ? 0 : 1;
        }
        Sleep(32);
    }
    printf("%s final receipt unproven: bright=%d unknown=%d old=%d\n",name,int(bright),unknown,oldAfter);
    return !firstMatch && bright && !ogv_dec_err_count() ? 77 : 1;
}

// Real MF sample and buffers, controlled timing/flags. This tests the actual
// appendOutput path without relying on a particular driver to misbehave.
static int mfOutputFaults() {
    Enc enc; const std::vector<BYTE> pic{0,0,0,1,0x65,0x80}, config{0,0,1,0x67,0x42};
    auto append = [&](LONGLONG time, DWORD status, const std::vector<BYTE>& bytes) {
        Cm<IMFSample> sample; Cm<IMFMediaBuffer> buf;
        assert(SUCCEEDED(MFCreateSample(&sample)) && SUCCEEDED(MFCreateMemoryBuffer((DWORD)bytes.size(),&buf)));
        BYTE* dst=nullptr; DWORD mx=0,len=0; assert(SUCCEEDED(buf->Lock(&dst,&mx,&len)) && mx>=bytes.size());
        memcpy(dst,bytes.data(),bytes.size()); buf->Unlock();
        assert(SUCCEEDED(buf->SetCurrentLength((DWORD)bytes.size())) && SUCCEEDED(sample->AddBuffer(buf.get())));
        if (time>=0) assert(SUCCEEDED(sample->SetSampleTime(time)));
        size_t old = enc.out.size(); enc.appendOutput(sample.get(),status);
        assert(enc.out.size()==old+bytes.size() && !memcmp(enc.out.data()+old,bytes.data(),bytes.size()));
    };
    auto fresh = [&] { enc.out.clear(); enc.batch={}; enc.tags.clear(); };
    constexpr uint64_t A=0x100000007ULL, B=0x200000091ULL;
    for (auto bad : {-1,0,16,18}) { fresh(); enc.tags.remember(17,A); append(bad,0,pic); assert(!enc.batch.tag); }
    for (DWORD status : {DWORD(MFT_OUTPUT_DATA_BUFFER_INCOMPLETE),DWORD(MFT_OUTPUT_DATA_BUFFER_NO_SAMPLE),DWORD(MFT_OUTPUT_DATA_BUFFER_FORMAT_CHANGE)}) {
        fresh(); enc.tags.remember(17,A); append(17,status,pic); assert(!enc.batch.tag);
    }
    fresh(); enc.tags.remember(17,A); append(17,0,config); assert(!enc.batch.tag);
    fresh(); enc.tags.remember(17,A); append(17,0,pic); assert(enc.batch.tag==A); append(17,0,pic); assert(!enc.batch.tag);
    fresh(); enc.tags.remember(17,A); enc.tags.remember(31,B); append(31,0,pic); assert(enc.batch.tag==B); append(17,0,pic); assert(!enc.batch.tag);
    fresh(); enc.tags.remember(17,A); enc.tags.remember(31,A); append(31,0,pic); append(17,0,pic); assert(enc.batch.tag==A);
    puts("MF_OUTPUT_FAULTS=PASS missing/zero/wrong/duplicate timestamp, config-only, incomplete/no-sample/stream-change, mixed/same-tag multi-sample; bytes preserved");
    return 0;
}

// Private NV12 data only. Reopen on each profile, check real negotiated types,
// 100-ns timing and clean H.264 decoder boundaries, not desktop refresh speed.
static int profileEvidence(bool nv) {
    if (nv && !openSyntheticNV()) { puts("NVENC unavailable for private profile fixture"); return 77; }
    constexpr UINT rates[] = {4000, 8000, 12500, 12500}, hz[] = {30, 60, 90, 144};
    std::vector<BYTE> pic(W*H*3/2, 128); memset(pic.data(), 64, W*H);
    for (int j=0; j<4; ++j) {
        unsigned fps=hz[j], kbps=rates[j]; int gopRead=-1;
        if (nv) {
            if (!ogv_nvenc_open(fps,kbps)) { printf("NVENC %u Hz not supported: %s\n",fps,ogv_nvenc_err()); return 77; }
            assert(gNvenc.ip.frameRateNum==fps && gNvenc.ip.frameRateDen==1 && gNvenc.cfg.gopLength==10*fps &&
                   gNvenc.cfg.encodeCodecConfig.h264Config.idrPeriod==10*fps && gNvenc.cfg.rcParams.averageBitRate==kbps*1000);
            gopRead=(int)gNvenc.cfg.gopLength;
        } else {
            gEnc.close(); gEnc.w=W; gEnc.h=H; gEnc.fps=fps;
            if (!gEnc.openSW(kbps)) { printf("SW MFT %u Hz profile unavailable\n",fps); return 77; }
            if (!gEnc.negotiatedProfile(gEnc.mft.get(),kbps)) return 1;
            Cm<ICodecAPI> api; VARIANT v; VariantInit(&v);
            if (SUCCEEDED(gEnc.mft->QueryInterface(IID_ICodecAPI,(void**)&api)) &&
                SUCCEEDED(api->GetValue(&CODECAPI_AVEncMPVGOPSize,&v)) && v.vt==VT_UI4) gopRead=(int)v.ulVal;
            VariantClear(&v);
        }
        auto& clock=nv ? gNvenc.clock : gEnc.clock;
        const uint64_t begin=clock.next; unsigned pics=0, keys=0; std::vector<BYTE> first;
        for (unsigned i=0; i<3*fps; ++i) {
            BYTE* au=nullptr; int n=0,k=0; uint64_t receipt=0, before=clock.next;
            // Force only the profile boundary and the host two-second backup.
            const bool idr=i==0 || i==2*fps;
            for (unsigned y=56;y<64;++y) memset(pic.data()+y*W+64, 96+(i%70), 16);
            if (nv) {
                if (!uploadNV(pic) || ogv_nvenc_encode_tracked(idr,1+i,&au,&n,&receipt)<0) return 1;
            } else {
                if (idr) ogv_enc_force_key();
                ogv_enc_encode_tracked(pic.data(),(int)pic.size(),1,1+i,&au,&n,&k,&receipt);
            }
            uint64_t delta=clock.next-before; if (delta<10000000/fps || delta>(10000000+fps-1)/fps) return 1;
            if (!au || n<=0 || !ogv_media::hasPicture(au,n)) continue;
            bool key=annexIDR(au,n);
            if (!pics++ && !key) { printf("first %uHz AU lacks IDR\n",fps); return 1; }
            if (key) { ++keys; if (first.empty()) first.assign(au,au+n); }
        }
        if (first.empty() || keys<2 || clock.next-begin!=30000000) {
            printf("profile evidence failed: Hz=%u pictures=%u idrs=%u ticks=%llu\n",fps,pics,keys,(unsigned long long)(clock.next-begin)); return 1;
        }
        Dec proof; if (!proof.open(W,H,fps)) return 77;
        proof.feed(first.data(),(int)first.size());
        if (FAILED(proof.mft->ProcessMessage(MFT_MESSAGE_NOTIFY_END_OF_STREAM,0)) ||
            FAILED(proof.mft->ProcessMessage(MFT_MESSAGE_COMMAND_DRAIN,0))) return 1;
        proof.drain();
        if (proof.errCount || proof.frames.empty()) return 1;
        const auto& frame=proof.frames.front();
        if (frame.width!=W || frame.height!=H || frame.pixels.size()!=W*H*3/2 || frame.pixels[8*W+8]<52 || frame.pixels[8*W+8]>76) return 1;
        printf("ENCODER_PROFILE=PASS backend=%s fps=%u kbps=%u gop_read=%d offered=%u pictures=%u idrs=%u ticks=30000000 first_idr_decodes=1\n",
               nv?"NVENC":"MF-SW",fps,kbps,gopRead,3*fps,pics,keys);
    }
    return 0;
}

#include "decoder_evidence_fixture.h"

#ifdef OGV_TEST_UHD
// Measure private GPU texture submission and synchronous bitstream output only.
static int uhdThroughput() {
    if (!openSyntheticNV()) return 77;
    std::vector<BYTE> pic(W*H*3/2, 128);
    for (UINT i = 0; i < W*H; ++i) pic[i] = 16 + ((i/W + i%W) % 220);
    if (!uploadNV(pic)) return 1;
    for (UINT fps : {144u, 165u, 240u}) {
        ogv_nvenc_close();
        if (!ogv_nvenc_open(fps, fps == 240 ? 100000 : 60000)) {
            puts(ogv_nvenc_err()); return 77;
        }
        LARGE_INTEGER start, end, freq;
        QueryPerformanceFrequency(&freq);
        QueryPerformanceCounter(&start);
        UINT count = 0;
        for (UINT i = 0; i < 2*fps; ++i) {
            D3D11_BOX stripe{0, 0, 0, W, 128, 1};
            gDup.ctx->UpdateSubresource(gDup.conv.nv12Tex.get(), 0, &stripe, pic.data() + W*(i%256), W, 0);
            unsigned char* au = nullptr; int n = 0; uint64_t seq = 0;
            if (ogv_nvenc_encode_tracked(i == 0, i+1, &au, &n, &seq) < 0) {
                puts(ogv_nvenc_err()); return 1;
            }
            if (n > 0 && au && seq) ++count;
        }
        QueryPerformanceCounter(&end);
        printf("NVENC 3840x2160 target=%u output=%u throughput=%.1f fps (unpaced, encode only)\n",
               fps, count, double(count)*freq.QuadPart/(end.QuadPart-start.QuadPart));
        if (count+2 < 2*fps) return 1;
    }
    return 0;
}
#endif

int main(int argc, char** argv) {
    if (argc != 2) return 2;
#ifdef OGV_TEST_UHD
    if (strcmp(argv[1], "uhd")) return 2;
    int status = uhdThroughput();
    ogv_nvenc_close(); ogv_cap_close(); return status;
#endif
    if (!strcmp(argv[1], "metadata")) return evidence();
    if (!strcmp(argv[1], "capture")) return captureFallback();
    bool nv = !strcmp(argv[1], "nvenc");
    bool profiles=!strcmp(argv[1], "mf-profiles") || !strcmp(argv[1], "nvenc-profiles");
    bool faults=!strcmp(argv[1], "mf-output-faults");
    bool modes = !strcmp(argv[1], "decoder-modes"), gpu = !strcmp(argv[1], "decoder-d3d11");
    bool decodeFault = !strcmp(argv[1], "decoder-faults");
    if (!profiles && !nv && !faults && !modes && !gpu && !decodeFault && strcmp(argv[1], "software")) return 2;
    if (FAILED(CoInitializeEx(nullptr, COINIT_MULTITHREADED))) return 1;
    if (FAILED(MFStartup(MF_VERSION))) { CoUninitialize(); return 77; }
    int code;
    if (profiles) code = profileEvidence(!strcmp(argv[1], "nvenc-profiles"));
    else if (modes || gpu) code = decoderModes(gpu);
    else if (decodeFault) code = decoderFaults();
    else code = faults ? mfOutputFaults() : runCodec(nv);
    ogv_dec_close(); ogv_enc_close(); ogv_cap_close(); MFShutdown(); CoUninitialize(); return code;
}
