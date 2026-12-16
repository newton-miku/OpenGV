// Decoder-thread only. NT handles are duplicated for the UI so a decoder
// rebuild cannot invalidate a queued or currently displayed surface.
struct SharedVideo {
    struct Slot {
        Cm<ID3D11Texture2D> tex;
        Cm<ID3D11VideoProcessorOutputView> view;
        Cm<IDXGIKeyedMutex> lock;
        HANDLE handle = nullptr;
        uint64_t id = 0;
        ~Slot() { if (handle) CloseHandle(handle); }
    } slots[4];
    Cm<ID3D11VideoDevice> vd;
    Cm<ID3D11VideoContext> vc;
    Cm<ID3D11VideoProcessorEnumerator> en;
    Cm<ID3D11VideoProcessor> vp;
    UINT w=0,h=0,index=0;
    bool init(ID3D11Device* device, ID3D11DeviceContext* ctx, const NV12Layout& l, UINT tw, UINT th) {
        w=l.width; h=l.height;
        if (FAILED(device->QueryInterface(IID_ID3D11VideoDevice,(void**)&vd)) ||
            FAILED(ctx->QueryInterface(IID_ID3D11VideoContext,(void**)&vc))) return false;
        D3D11_VIDEO_PROCESSOR_CONTENT_DESC cd{};
        cd.InputWidth=tw; cd.InputHeight=th; cd.OutputWidth=w; cd.OutputHeight=h;
        cd.InputFrameRate=cd.OutputFrameRate={60,1}; cd.InputFrameFormat=D3D11_VIDEO_FRAME_FORMAT_PROGRESSIVE;
        if (FAILED(vd->CreateVideoProcessorEnumerator(&cd,&en)) || FAILED(vd->CreateVideoProcessor(en.get(),0,&vp))) return false;
        D3D11_VIDEO_PROCESSOR_COLOR_SPACE cs{};
        cs.YCbCr_Matrix=w>=1280 || h>576;
        cs.Nominal_Range=D3D11_VIDEO_PROCESSOR_NOMINAL_RANGE_16_235;
        vc->VideoProcessorSetStreamColorSpace(vp.get(),0,&cs);
        cs.Nominal_Range=D3D11_VIDEO_PROCESSOR_NOMINAL_RANGE_0_255;
        vc->VideoProcessorSetOutputColorSpace(vp.get(),&cs);
        return true;
    }
    // A busy renderer can still own the oldest slot. Try older alternatives
    // without waiting or rewriting the most recently published picture.
    // A timeout is not a failed device. All other errors retain the normal
    // NV12 fallback; in particular never use an abandoned keyed mutex.
    template <typename Acquire>
    static int chooseSlot(UINT start, Acquire acquire) {
        for (UINT offset = 0; offset < 3; ++offset) {
            const HRESULT hr = acquire((start + offset) % 4);
            if (hr == S_OK) return int(offset);
            if (hr != WAIT_TIMEOUT) break;
        }
        return -1;
    }
    HRESULT acquire(ID3D11Device* dev, Slot& s) {
        if (!s.handle) {
            D3D11_TEXTURE2D_DESC d{};
            d.Width=w; d.Height=h; d.MipLevels=d.ArraySize=d.SampleDesc.Count=1;
            d.Format=DXGI_FORMAT_B8G8R8A8_UNORM;
            d.BindFlags=D3D11_BIND_RENDER_TARGET|D3D11_BIND_SHADER_RESOURCE;
            d.MiscFlags=D3D11_RESOURCE_MISC_SHARED_NTHANDLE|D3D11_RESOURCE_MISC_SHARED_KEYEDMUTEX;
            Cm<IDXGIResource1> res;
            D3D11_VIDEO_PROCESSOR_OUTPUT_VIEW_DESC out{}; out.ViewDimension=D3D11_VPOV_DIMENSION_TEXTURE2D;
            if (FAILED(dev->CreateTexture2D(&d,nullptr,&s.tex)) ||
                FAILED(vd->CreateVideoProcessorOutputView(s.tex.get(),en.get(),&out,&s.view)) ||
                FAILED(s.tex->QueryInterface(IID_IDXGIKeyedMutex,(void**)&s.lock)) ||
                FAILED(s.tex->QueryInterface(IID_IDXGIResource1,(void**)&res)) ||
                FAILED(res->CreateSharedHandle(nullptr,DXGI_SHARED_RESOURCE_READ|DXGI_SHARED_RESOURCE_WRITE,nullptr,&s.handle))) return E_FAIL;
            static uint64_t serial=1ULL<<62;
            s.id=++serial;
        }
        return s.lock->AcquireSync(0,0);
    }
    bool blit(ID3D11Device* dev, ID3D11Texture2D* src, UINT slice, const NV12Layout& l, DecodedNV12& f) {
        D3D11_VIDEO_PROCESSOR_INPUT_VIEW_DESC in{}; in.ViewDimension=D3D11_VPIV_DIMENSION_TEXTURE2D; in.Texture2D.ArraySlice=slice;
        Cm<ID3D11VideoProcessorInputView> iv;
        if (FAILED(vd->CreateVideoProcessorInputView(src,en.get(),&in,&iv))) return false;
        const int offset = chooseSlot(index, [&](UINT slot) { return acquire(dev, slots[slot]); });
        if (offset < 0) return false;
        index += UINT(offset);
        auto& s = slots[index++ % 4];
        RECT crop{LONG(l.left),LONG(l.top),LONG(l.left+w),LONG(l.top+h)};
        vc->VideoProcessorSetStreamSourceRect(vp.get(),0,TRUE,&crop);
        D3D11_VIDEO_PROCESSOR_STREAM stream{}; stream.Enable=TRUE; stream.pInputSurface=iv.get();
        HRESULT hr=vc->VideoProcessorBlt(vp.get(),s.view.get(),0,1,&stream);
        if (FAILED(s.lock->ReleaseSync(0)) || FAILED(hr)) return false;
        HANDLE dup=nullptr;
        if (!DuplicateHandle(GetCurrentProcess(),s.handle,GetCurrentProcess(),&dup,0,FALSE,DUPLICATE_SAME_ACCESS)) return false;
        f.shared.reset(dup); f.id=s.id; f.width=w; f.height=h;
        return true;
    }
};
