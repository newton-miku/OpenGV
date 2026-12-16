// Included only by the standalone opt-in test, never by the shipping CGO build.
using Clip = std::vector<std::vector<BYTE>>;

static Clip generatedClip(UINT w, UINT h) {
    // Same dark -> light Annex-B recipe as the round-trip test, plus two
    // different UV row bands. Force the independent inbox *encoder* here.
    gEnc.w = w; gEnc.h = h; gEnc.fps = Fps;
    if (!gEnc.openSW(900)) return {};
    Clip clip; std::vector<BYTE> nv12(w*h*3/2);
    for (UINT y = 0; y < h/2; ++y) for (UINT x = 0; x < w; x += 2) {
        size_t uv = w*h + y*w + x;
        nv12[uv] = y < h/4 ? 72 : 104; nv12[uv+1] = y < h/4 ? 186 : 151;
    }
    for (unsigned i = 0; i < 100; ++i) {
        memset(nv12.data(), i < 40 ? 40 : 205, w*h);
        if (clip.empty() || i%16 == 0) ogv_enc_force_key();
        BYTE* au = nullptr; int n = 0, key = 0;
        ogv_enc_encode_nv12(nv12.data(), (int)nv12.size(), &au, &n, &key);
        if (au && n > 0 && (!clip.empty() || annexIDR(au,n))) clip.emplace_back(au, au+n);
    }
    ogv_enc_close();
    return clip;
}

struct DecodeProof { int path = OGV_DEC_PENDING, pictures = 0, requests = 0, reordered = 0; bool dark = false, light = false; };
static DecodeProof replay(const Clip& clip, int w, int h, int oldW = 0, int oldH = 0) {
    assert(!clip.empty() && annexIDR(clip.front().data(), clip.front().size()));
    DecodeProof proof;
    for (unsigned attempt = 0; attempt < 2; ++attempt) {
        bool restart = false;
        for (const auto& au : clip) {
            ogv_dec_feed(au.data(), (int)au.size());
            if (ogv_dec_take_recovery_request()) {
                assert(!proof.requests && gDec.frames.empty() && ogv_dec_path() == OGV_DEC_SYSTEM_MEMORY);
                proof = {}; proof.requests = 1; restart = true; break; // replay from a real IDR
            }
            assert(!ogv_dec_recovery_hr());
            BYTE* p = nullptr; int dw = 0, dh = 0, n = 0;
            while (ogv_dec_next(&p,&dw,&dh,&n)) {
                assert(p && n == dw*dh*3/2);
                if (dw == oldW && dh == oldH) {
                    // A live MFT may first present its old, already decoded
                    // tail. No such frame is valid after the first new SPS picture.
                    assert(!proof.pictures && ++proof.reordered <= 32); ogv_dec_pop(); continue;
                }
                assert(dw == w && dh == h);
                int path = ogv_dec_path();
                assert(path == OGV_DEC_SYSTEM_MEMORY || path == OGV_DEC_D3D11);
                assert(!proof.pictures || proof.path == path);
                const int upper = p[16*w+16], lower = p[(h-16)*w+w-18];
                const int firstUV = w*h+8*w+16, lastUV = w*h+(h/2-8)*w+w-18;
                assert(abs(int(p[firstUV])-72) < 12 && abs(int(p[firstUV+1])-186) < 12);
                assert(abs(int(p[lastUV])-104) < 12 && abs(int(p[lastUV+1])-151) < 12);
                bool dark = upper < 80 && lower < 80, light = upper > 165 && lower > 165;
                assert(dark || light); assert(!light || proof.dark); assert(!dark || !proof.light);
                proof.dark |= dark; proof.light |= light; proof.path = path; ++proof.pictures;
                ogv_dec_pop();
            }
        }
        if (!restart) break;
    }
    assert(proof.dark && proof.light && proof.pictures > 3 && !ogv_dec_recovery_hr());
    return proof;
}

static void expectEmpty() {
    BYTE* p = nullptr; int w = 0, h = 0, n = 0;
    assert(!ogv_dec_next(&p,&w,&h,&n) && !p && !n);
}

// The first negotiated modern AU can replace an unused AVC decoder.
// Keep references just for pointer comparisons: COM allocator reuse must
// not be able to make a newly allocated device appear to match.
static void decoderBootstrap() {
    for (auto fmt : {VideoFormat::HEVC, VideoFormat::AV1}) {
        Dec d;
        assert(d.open(W,H,Fps,true));
        if (!d.onDevice) { d.close(); continue; }
        assert(d.canReuseBootstrap(W,H,Fps,fmt));
        assert(!d.canReuseBootstrap(W,H,Fps,VideoFormat::AVC));
        assert(!d.canReuseBootstrap(W+2,H,Fps,fmt) && !d.canReuseBootstrap(W,H,Fps+1,fmt));
        Cm<ID3D11Device> device; device.p=d.hw.device.get(); device->AddRef();
        Cm<IMFDXGIDeviceManager> manager; manager.p=d.hw.manager.get(); manager->AddRef();
        if (d.open(W,H,Fps,true,fmt) && d.onDevice) {
            assert(d.hw.device.get()==device.get() && d.hw.manager && d.hw.manager.get()!=manager.get());
            assert(!d.inCount && !d.outCount && d.path==OGV_DEC_PENDING &&
                   !d.hw.shared && !d.hw.staging && !d.hw.readback.held() && d.frames.empty());
            printf("DECODER_BOOTSTRAP=PASS codec=%s device_reused=1 fresh_manager=1\n",
                   fmt==VideoFormat::HEVC ? "hevc" : "av1");
        }
        d.close();
        assert(!d.hw.device && !d.hw.context && !d.hw.manager && !d.mft);
    }
}

static int decoderModes(bool requireHardware) {
    auto clip = generatedClip(W,H);
    if (clip.empty()) { puts("SW-generated IDR unavailable"); return 77; }
    if (!ogv_dec_open(W,H,Fps)) { puts("MS H264 decoder unavailable"); return 77; }
    assert(ogv_dec_path() == OGV_DEC_SYSTEM_MEMORY && !gDec.hw.device);
    auto baseline = replay(clip,W,H);
    assert(baseline.path == OGV_DEC_SYSTEM_MEMORY && !baseline.requests && !ogv_dec_err_count());
    // Leave a real prior-epoch frame queued deliberately: reopen must drop it.
    for (const auto& au : clip) { ogv_dec_feed(au.data(), (int)au.size()); if (!gDec.frames.empty()) break; }
    assert(!gDec.frames.empty() && ogv_dec_open_preferred(W,H,Fps,1)); expectEmpty();
    bool attached = gDec.onDevice && gDec.hw.manager;
    assert(ogv_dec_path() == (attached ? OGV_DEC_PENDING : OGV_DEC_SYSTEM_MEMORY));
    assert(!ogv_dec_take_recovery_request() && !ogv_dec_in_count() && !ogv_dec_out_count());
    auto preferred = replay(clip,W,H);
    if (preferred.path == OGV_DEC_D3D11) {
        assert(attached && !preferred.requests && !ogv_dec_err_count());
        assert(!gDec.canReuseBootstrap(W,H,Fps,VideoFormat::HEVC));
        if (!requireHardware) decoderBootstrap();
        Cm<IDXGIDevice> dx; Cm<IDXGIAdapter> a; Cm<IDXGIAdapter1> a1; DXGI_ADAPTER_DESC1 desc{};
        assert(SUCCEEDED(gDec.hw.device->QueryInterface(IID_IDXGIDevice,(void**)&dx)) && SUCCEEDED(dx->GetAdapter(&a)));
        assert(SUCCEEDED(a->QueryInterface(IID_IDXGIAdapter1,(void**)&a1)) && SUCCEEDED(a1->GetDesc1(&desc)));
        // Simulate a signal that arrived *after* the caller's wait.
        // Do not enqueue new work until the previous event is consumed.
        StagingSignal late;
        assert(!late.wait(gDec.hw.device.get(), 0) && !late.ready && !late.queue);
        if (SUCCEEDED(gDec.hw.device->QueryInterface(__uuidof(IDXGIDevice2), (void**)&late.queue))) {
            late.ready = CreateEventW(nullptr, FALSE, FALSE, nullptr);
            assert(late.ready);
            late.outstanding = true;
            assert(!late.wait(gDec.hw.device.get(), 8) && late.outstanding && !late.disabled);
            assert(SetEvent(late.ready));
            assert(late.wait(gDec.hw.device.get(), 1000) && !late.outstanding && !late.disabled);
        }
        late.disabled = true;
        assert(!late.wait(gDec.hw.device.get(), 8));
        late.close(); late.close();
        assert(!late.ready && !late.queue);
        auto surface = gDec.hw.lastSurface;
        assert(!(desc.Flags & DXGI_ADAPTER_FLAG_SOFTWARE) && (surface.bind & D3D11_BIND_DECODER));
        assert(surface.slice < surface.slices && surface.pitch >= gDec.hw.stageWidth);
        printf("D3D11_DECODE=PASS manager=1 adapter_vendor=%04x device=%04x nonsoftware=1 h264_vld=1 decoder_DXGI=NV12 bind=0x%x slice=%u/%u pitch=%u texture=%ux%u pictures=%d Y_dark_light=1 UV_bands=1\n",
               desc.VendorId,desc.DeviceId,surface.bind,surface.slice,surface.slices,surface.pitch,gDec.hw.stageWidth,gDec.hw.stageHeight,preferred.pictures);
        if (requireHardware) {
            // Poison only the private test staging destination, not a driver:
            // Copy remains compatible but READ Map fails on this GPU-only texture.
            D3D11_TEXTURE2D_DESC td{}; gDec.hw.staging->GetDesc(&td);
            td.Usage = D3D11_USAGE_DEFAULT; td.CPUAccessFlags = 0;
            assert(SUCCEEDED(gDec.hw.device->CreateTexture2D(&td,nullptr,&gDec.hw.staging)));
            for (const auto& au : clip) { ogv_dec_feed(au.data(),(int)au.size()); if (!gDec.onDevice) break; }
            assert(!gDec.onDevice && !gDec.hw.manager && !gDec.hw.staging && FAILED(gDec.lastDeviceHR));
            assert(!gDec.hw.signal.ready && !gDec.hw.signal.queue && !gDec.hw.signal.outstanding);
            assert(ogv_dec_take_recovery_request() && !ogv_dec_take_recovery_request()); expectEmpty();
            auto sw = replay(clip,W,H); assert(sw.path == OGV_DEC_SYSTEM_MEMORY && !sw.requests);
            printf("REAL_DECODER_MAP_FAILURE=PASS hr=0x%08lx one_IDR=1 recovered_SW_pictures=%d\n",(unsigned long)gDec.lastDeviceHR,sw.pictures);
            return 0;
        }
    } else {
        printf("D3D11_DECODE=UNVERIFIED manager=%d system_memory=1 recovery_requests=%d hr=0x%08lx Y_dark_light=1 UV_bands=1\n",int(attached),preferred.requests,(unsigned long)gDec.lastDeviceHR);
        if (requireHardware) return 77; // portable fallback is not a hardware pass
    }
    constexpr UINT W2 = 350, H2 = 198; // even visible size, deliberately not macroblock-aligned
    auto resized = generatedClip(W2,H2); assert(!resized.empty());
    auto adaptive = replay(resized,W2,H2,W,H); // new SPS+IDR, NO close/reopen
    printf("DECODER_INBAND_SPS=PASS visible=%ux%u path=%s new_pictures=%d prior_tail=%d fresh_IDR_requests=%d\n",
           W2,H2,adaptive.path==OGV_DEC_D3D11 ? "d3d11" : "system-memory",adaptive.pictures,adaptive.reordered,adaptive.requests);
    assert(ogv_dec_open_preferred(W2,H2,Fps,0)); expectEmpty();
    assert(!gDec.hw.device && ogv_dec_path() == OGV_DEC_SYSTEM_MEMORY && !ogv_dec_take_recovery_request());
    auto off = replay(resized,W2,H2); assert(off.path == OGV_DEC_SYSTEM_MEMORY && !off.requests);
    assert(ogv_dec_open_preferred(W2,H2,Fps,1)); expectEmpty();
    auto resizedPreferred = replay(resized,W2,H2);
    ogv_dec_close(); ogv_dec_close(); expectEmpty();
    assert(!gDec.mft && !gDec.hw.staging && !gDec.hw.manager && !gDec.hw.device && !gDec.hw.context);
    assert(!gDec.hw.signal.ready && !gDec.hw.signal.queue && !gDec.hw.signal.outstanding);
    assert(!ogv_dec_take_recovery_request() && !ogv_dec_recovery_hr() && !ogv_dec_in_count() && ogv_dec_path() == OGV_DEC_PENDING);
    printf("DECODER_MODES=PASS sw=%d preferred=%d resize_SW=%d resize_preferred=%d resize_path=%s visible=350x198 epochs_clear=1 close_twice=1\n",
           baseline.pictures,preferred.pictures,off.pictures,resizedPreferred.pictures,resizedPreferred.path==OGV_DEC_D3D11 ? "d3d11" : "system-memory");
    return 0;
}

static void paddedLayout() {
    Cm<IMFMediaType> t; assert(SUCCEEDED(MFCreateMediaType(&t)));
    t->SetGUID(MF_MT_SUBTYPE, MFVideoFormat_NV12); MFSetAttributeSize(t.get(),MF_MT_FRAME_SIZE,8,6);
    t->SetUINT32(MF_MT_DEFAULT_STRIDE, 14); // not the physical texture pitch
    MFVideoArea a{}; a.OffsetX.value=2; a.OffsetY.value=2; a.Area.cx=4; a.Area.cy=2;
    t->SetBlob(MF_MT_GEOMETRIC_APERTURE,(const BYTE*)&a,sizeof(a));
    NV12Layout layout; assert(layout.readSurface(t.get(),12,8)); layout.stride=16;
    std::vector<BYTE> bytes(16*12,0xee);
    for (unsigned y=0; y<6; ++y) for (unsigned x=0; x<8; ++x) bytes[16*y+x]=BYTE(y*8+x);
    for (unsigned y=0; y<3; ++y) for (unsigned x=0; x<8; ++x) bytes[16*(8+y)+x]=BYTE(128+y*8+x);
    auto frame=layout.copy(bytes.data());
    assert(frame.width==4 && frame.height==2 && frame.pixels==std::vector<BYTE>({18,19,20,21,26,27,28,29,138,139,140,141}));
    assert(!layout.readSurface(t.get(),4,8) && !layout.readSurface(t.get(),12,7));
    a.OffsetY.fract=1; t->SetBlob(MF_MT_GEOMETRIC_APERTURE,(const BYTE*)&a,sizeof(a));
    assert(!layout.readSurface(t.get(),12,8));
}

static int decoderFaults() {
    paddedLayout();
    auto clip = generatedClip(W,H);
    if (clip.empty() || !ogv_dec_open(W,H,Fps)) { puts("inbox software codec unavailable"); return 77; }
    // Get a real non-DXGI MF buffer. A candidate transform handing this out
    // never qualifies as hardware, even if manager negotiation had succeeded.
    Cm<IMFSample> cpu; Cm<IMFMediaBuffer> memory; DecodedNV12 rejected{};
    assert(SUCCEEDED(MFCreateSample(&cpu)) && SUCCEEDED(MFCreateMemoryBuffer(128,&memory)) && SUCCEEDED(cpu->AddBuffer(memory.get())));
    HRESULT notDXGI = gDec.hw.readPicture(gDec.mft.get(),cpu.get(),rejected);
    assert(notDXGI == E_NOINTERFACE && rejected.pixels.empty());
    for (int fault=0; fault<4; ++fault) {
        assert(ogv_dec_open(W,H,Fps));
        for (const auto& au : clip) { ogv_dec_feed(au.data(),(int)au.size()); if (!gDec.frames.empty()) break; }
        assert(!gDec.frames.empty());
        // Model ONLY the candidate state / external failure signal, in this
        // child. Queue clearing, transform rebuild, IDR and replay are real.
        Cm<IMFTransform> original; original.p = gDec.mft.get(); original->AddRef();
        gDec.onDevice = gDec.deviceInputSeen = true; gDec.path = OGV_DEC_PENDING;
        gDec.waitingSince = 123; gDec.inputsWithoutSurface = 1;
        gDec.checkProgress(S_OK,122+Dec::maxFirstFrameMs); assert(gDec.onDevice && !gDec.recoveryPending);
        if (fault==0) gDec.checkProgress(notDXGI,124);
        if (fault==1) gDec.checkProgress(DXGI_ERROR_DEVICE_REMOVED,124);
        if (fault==2) gDec.checkProgress(S_OK,123+Dec::maxFirstFrameMs); // no new AU arrives
        if (fault==3) { gDec.inputsWithoutSurface=Dec::maxProbeInputs; gDec.checkProgress(S_OK,124); }
        assert(gDec.mft && gDec.mft.get()!=original.get() && !gDec.onDevice && ogv_dec_path()==OGV_DEC_SYSTEM_MEMORY);
        expectEmpty(); assert(ogv_dec_take_recovery_request() && !ogv_dec_take_recovery_request() && !ogv_dec_recovery_hr());
        assert(FAILED(gDec.lastDeviceHR) && ogv_dec_err_count()==1);
        auto sw=replay(clip,W,H); assert(sw.path==OGV_DEC_SYSTEM_MEMORY && !sw.requests);
        gDec.checkProgress(DXGI_ERROR_DEVICE_REMOVED,124); assert(ogv_dec_err_count()==1);
    }
    puts("DECODER_FAULTS=PASS CPU_sample_rejected=1 simulated_device_loss=1 first_output_timeout=1500ms no_output=32_AUs one_shot_IDR=1 real_SW_rebuild=1 stale_cleared=1 padded_Y_UV_crop=1");
    return 0;
}
