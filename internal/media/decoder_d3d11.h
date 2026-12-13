// Private to native.cc, after Cm and NV12Layout. This is a decoder device,
// not the presenter/capture device. Neither a device nor an MFT name proves
// a decoded picture: readPicture accepts only decoder-owned DXGI samples.
struct DecoderDevice {
    bool share=false;
    std::unique_ptr<SharedVideo> shared;
    Cm<ID3D11Device> device;
    Cm<ID3D11DeviceContext> context;
    Cm<IMFDXGIDeviceManager> manager;
    Cm<ID3D11Texture2D> staging;
    UINT stageWidth = 0, stageHeight = 0;
    struct { UINT bind, slice, slices, pitch; } lastSurface{};

    HRESULT createHardwareDevice() {
        Cm<IDXGIFactory1> factory;
        HRESULT hr = CreateDXGIFactory1(IID_IDXGIFactory1, (void**)&factory);
        if (FAILED(hr)) return hr;
        for (UINT i = 0; i < 32; ++i) {
            Cm<IDXGIAdapter1> adapter;
            hr = factory->EnumAdapters1(i, &adapter);
            if (hr == DXGI_ERROR_NOT_FOUND) break;
            if (FAILED(hr)) return hr;
            DXGI_ADAPTER_DESC1 desc{};
            if (FAILED(adapter->GetDesc1(&desc)) || (desc.Flags & DXGI_ADAPTER_FLAG_SOFTWARE)) continue;
            Cm<ID3D11Device> dev;
            Cm<ID3D11DeviceContext> ctx;
            if (FAILED(D3D11CreateDevice(adapter.get(), D3D_DRIVER_TYPE_UNKNOWN, nullptr,
                    D3D11_CREATE_DEVICE_VIDEO_SUPPORT | D3D11_CREATE_DEVICE_BGRA_SUPPORT,
                    nullptr, 0, D3D11_SDK_VERSION, &dev, nullptr, &ctx))) continue;
            Cm<ID3D11VideoDevice> video;
            BOOL nv12 = FALSE;
            if (FAILED(dev->QueryInterface(IID_ID3D11VideoDevice, (void**)&video)) ||
                FAILED(video->CheckVideoDecoderFormat(&D3D11_DECODER_PROFILE_H264_VLD_NOFGT, DXGI_FORMAT_NV12, &nv12)) || !nv12) continue;
            // The MF decoder may submit commands on its own threads; protect
            // the same immediate context used for the staging copy.
            Cm<ID3D10Multithread> mt;
            if (FAILED(ctx->QueryInterface(IID_ID3D10Multithread, (void**)&mt)) &&
                FAILED(dev->QueryInterface(IID_ID3D10Multithread, (void**)&mt))) continue;
            mt->SetMultithreadProtected(TRUE);
            if (!mt->GetMultithreadProtected()) continue;
            std::swap(device.p, dev.p);
            std::swap(context.p, ctx.p);
            return S_OK;
        }
        return DXGI_ERROR_UNSUPPORTED;
    }

    HRESULT attach(IMFTransform* decoder) {
        Cm<IMFAttributes> attributes;
        UINT32 aware = 0;
        if (FAILED(decoder->GetAttributes(&attributes)) || !attributes ||
            FAILED(attributes->GetUINT32(MF_SA_D3D11_AWARE, &aware)) || !aware ||
            MFGetAttributeUINT32(attributes.get(), MF_TRANSFORM_ASYNC, FALSE)) return DXGI_ERROR_UNSUPPORTED;
        HRESULT hr = createHardwareDevice();
        if (FAILED(hr)) return hr;
        UINT token = 0;
        if (FAILED(hr = MFCreateDXGIDeviceManager(&token, &manager)) ||
            FAILED(hr = manager->ResetDevice(device.get(), token))) return hr;
        // Modern versions of the inbox H.264 decoder enable DXVA by
        // default. Older versions may expose a writable CODECAPI property.
        Cm<ICodecAPI> codec;
        if (SUCCEEDED(decoder->QueryInterface(IID_ICodecAPI, (void**)&codec)) &&
            codec->IsModifiable(&CODECAPI_AVDecVideoAcceleration_H264) == S_OK) {
            VARIANT enable{}; enable.vt = VT_BOOL; enable.boolVal = VARIANT_TRUE;
            codec->SetValue(&CODECAPI_AVDecVideoAcceleration_H264, &enable);
        }
        attributes->SetUINT32(MF_LOW_LATENCY, TRUE);
        return decoder->ProcessMessage(MFT_MESSAGE_SET_D3D_MANAGER, (ULONG_PTR)manager.get());
    }

    void dropStaging() { staging.reset(); stageWidth = stageHeight = 0; lastSurface = {}; }
    void close() { share=false; shared.reset(); dropStaging(); manager.reset(); context.reset(); device.reset(); }

    HRESULT prepareStaging(UINT width, UINT height) {
        if (staging && stageWidth == width && stageHeight == height) return S_OK;
        dropStaging();
        D3D11_TEXTURE2D_DESC td{};
        td.Width = width; td.Height = height;
        td.MipLevels = td.ArraySize = td.SampleDesc.Count = 1;
        td.Format = DXGI_FORMAT_NV12; td.Usage = D3D11_USAGE_STAGING;
        td.CPUAccessFlags = D3D11_CPU_ACCESS_READ;
        HRESULT hr = device->CreateTexture2D(&td, nullptr, &staging);
        if (SUCCEEDED(hr)) { stageWidth = width; stageHeight = height; }
        return hr;
    }

    HRESULT readPicture(IMFTransform* decoder, IMFSample* output, DecodedNV12& frame) {
        DWORD buffers = 0;
        Cm<IMFMediaBuffer> buf;
        Cm<IMFDXGIBuffer> dxgi;
        Cm<ID3D11Texture2D> texture;
        UINT subresource = 0;
        HRESULT hr = output->GetBufferCount(&buffers);
        if (FAILED(hr) || buffers != 1) return MF_E_INVALIDMEDIATYPE;
        if (FAILED(hr = output->GetBufferByIndex(0, &buf)) ||
            FAILED(hr = buf->QueryInterface(IID_IMFDXGIBuffer, (void**)&dxgi)) ||
            FAILED(hr = dxgi->GetResource(IID_ID3D11Texture2D, (void**)&texture)) ||
            FAILED(hr = dxgi->GetSubresourceIndex(&subresource))) return hr;
        D3D11_TEXTURE2D_DESC td{};
        texture->GetDesc(&td);
        Cm<ID3D11Device> owner;
        texture->GetDevice(&owner);
        // Do not assume external shared/keyed ownership or read protected
        // content. A private staging Map is proof only for an ordinary,
        // unprotected texture from this transform on this device.
        constexpr UINT unsuitable = D3D11_RESOURCE_MISC_SHARED | D3D11_RESOURCE_MISC_SHARED_KEYEDMUTEX |
            D3D11_RESOURCE_MISC_SHARED_NTHANDLE | D3D11_RESOURCE_MISC_RESTRICTED_CONTENT |
            D3D11_RESOURCE_MISC_RESTRICT_SHARED_RESOURCE | D3D11_RESOURCE_MISC_RESTRICT_SHARED_RESOURCE_DRIVER |
            D3D11_RESOURCE_MISC_HW_PROTECTED;
        if (!device || !context || owner.get() != device.get() || td.Format != DXGI_FORMAT_NV12 ||
            td.Usage != D3D11_USAGE_DEFAULT || td.CPUAccessFlags || (td.MiscFlags & unsuitable) ||
            !(td.BindFlags & D3D11_BIND_DECODER) || td.MipLevels != 1 || subresource >= td.ArraySize ||
            td.SampleDesc.Count != 1 || td.SampleDesc.Quality != 0) return MF_E_INVALIDMEDIATYPE;
        Cm<IMFMediaType> type;
        NV12Layout layout;
        if (FAILED(hr = decoder->GetOutputCurrentType(0, &type))) return hr;
        if (!layout.readSurface(type.get(), td.Width, td.Height)) return MF_E_INVALIDMEDIATYPE;
        if (share) {
            if (!shared || shared->w!=layout.width || shared->h!=layout.height) {
                shared.reset(new(std::nothrow) SharedVideo);
                if (!shared || !shared->init(device.get(),context.get(),layout,td.Width,td.Height)) shared.reset();
            }
            if (shared && shared->blit(device.get(),texture.get(),subresource,layout,frame)) return S_OK;
            share=false; shared.reset();
        }
        if (FAILED(hr = device->GetDeviceRemovedReason()) ||
            FAILED(hr = prepareStaging(td.Width, td.Height))) return hr;
        // Hold the output sample and texture until the exact array slice has
        // completed its copy. Never map the previous contents on a bad slice.
        context->CopySubresourceRegion(staging.get(), 0, 0, 0, 0, texture.get(), subresource, nullptr);
        D3D11_MAPPED_SUBRESOURCE map{};
        const ULONGLONG started = GetTickCount64();
        bool flushed = false;
        while ((hr = context->Map(staging.get(), 0, D3D11_MAP_READ, D3D11_MAP_FLAG_DO_NOT_WAIT, &map)) == DXGI_ERROR_WAS_STILL_DRAWING) {
            if (GetTickCount64() - started >= 80) return HRESULT_FROM_WIN32(WAIT_TIMEOUT);
            if (FAILED(hr = device->GetDeviceRemovedReason())) return hr;
            if (!flushed) { context->Flush(); flushed = true; }
            Sleep(1);
        }
        if (FAILED(hr)) return hr;
        if (map.pData && map.RowPitch >= td.Width && map.RowPitch <= 65536 && !(map.RowPitch & 1)) {
            // The UV plane follows ALL texture rows, not just the visible or
            // negotiated coded height. Default system-memory stride is irrelevant.
            layout.stride = map.RowPitch;
            try { frame = layout.copy(static_cast<const BYTE*>(map.pData), std::move(frame.pixels)); }
            catch (const std::bad_alloc&) { hr = E_OUTOFMEMORY; }
        } else hr = MF_E_INVALIDMEDIATYPE;
        context->Unmap(staging.get(), 0);
        if (FAILED(hr) || FAILED(hr = device->GetDeviceRemovedReason())) return hr;
        lastSurface = {td.BindFlags, subresource, td.ArraySize, map.RowPitch};
        return S_OK;
    }
};
