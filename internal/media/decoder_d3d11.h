// Private to native.cc, after Cm and NV12Layout. This is a decoder device,
// not the presenter/capture device. Neither a device nor an MFT name proves
// a decoded picture: readPicture accepts only decoder-owned DXGI samples.

// Evidence for one synchronous ProcessInput and its entire output drain.
// Queue depth alone cannot distinguish this AU from a delayed picture.
struct ReadbackStep {
    enum Request { Normal, Defer, Finish };
    enum Result { Plain, Held, Replaced, Tail, Both, Aborted }; // Go ReadbackResult
    UINT width, height;
    bool finishing, safe;
    bool seen = false, streamChanged = false;
    LONGLONG expected = -1;

    ReadbackStep(Request request, bool held, bool sharing, UINT w, UINT h)
        : width(w), height(h), finishing(held), safe(!sharing && request == (held ? Finish : Defer)) {}

    // Only the first attempt can prove the AU. A NOTACCEPTING drain
    // precedes acceptance, even if the retry later succeeds.
    void submitted(HRESULT first, LONGLONG stamp, LONGLONG duration, LONGLONG previous) {
        if (first != S_OK || stamp < 0 || duration <= 0 ||
            (finishing && (stamp < duration || previous != stamp - duration))) safe = false;
        else expected = stamp;
    }

    void observe(LONGLONG stamp, bool ordinary) {
        safe = safe && !seen && ordinary && stamp >= 0 && stamp == expected;
        seen = true;
    }

    bool canHold() const { return safe && seen && !finishing; }

    // Both pictures must match the last proven visible size. On the second
    // also require the same underlying (possibly padded) texture dimensions.
    bool matches(const NV12Layout& layout, const D3D11_TEXTURE2D_DESC& td,
                 const D3D11_TEXTURE2D_DESC& previous) const {
        return width == layout.width && height == layout.height && !layout.left && !layout.top &&
            (!finishing || (td.Width == previous.Width && td.Height == previous.Height));
    }

    Result decide(bool held, size_t outputs, HRESULT hr) const {
        if (FAILED(hr) || streamChanged || (finishing && !held)) return Aborted;
        if (!held) return Plain;
        if (safe && seen) {
            if (!finishing && !outputs) return Held;
            if (finishing && outputs == 1) return Replaced;
        }
        return outputs ? Both : Tail; // restore the older picture first
    }
};

// Decoder-owned, never shared with presentation. A driver may execute
// the staging copy faster than the scheduler wakes a Sleep(1) poller.
// The DXGI signal is only a hint to try Map again, not proof of pixels.
struct StagingSignal {
    Cm<IDXGIDevice2> queue;
    HANDLE ready = nullptr;
    bool outstanding = false, disabled = false;

    ~StagingSignal() { close(); }
    void close() {
        queue.reset();
        if (ready) CloseHandle(ready);
        ready = nullptr;
        outstanding = disabled = false;
    }

    bool wait(ID3D11Device* device, DWORD budget) {
        if (disabled || !budget) return false;
        if (!ready) {
            if (FAILED(device->QueryInterface(__uuidof(IDXGIDevice2), (void**)&queue)) ||
                !(ready = CreateEventW(nullptr, FALSE, FALSE, nullptr))) {
                disabled = true;
                return false;
            }
        }
        // A timeout is not a device failure. Never reuse the auto-reset
        // event for another submission while a late signal is pending.
        if (outstanding && WaitForSingleObject(ready, 0) != WAIT_OBJECT_0) return false;
        outstanding = false;
        if (FAILED(queue->EnqueueSetEvent(ready))) {
            disabled = true;
            return false;
        }
        const DWORD status = WaitForSingleObject(ready, budget);
        outstanding = status == WAIT_TIMEOUT;
        disabled = !outstanding && status != WAIT_OBJECT_0;
        return status == WAIT_OBJECT_0;
    }
};

struct DecoderDevice {
    // Non-null only during a timed feed on the decoder's owning worker.
    OgvReadbackTiming* timing = nullptr;
    bool share=false;
    std::unique_ptr<SharedVideo> shared;
    Cm<ID3D11Device> device;
    Cm<ID3D11DeviceContext> context;
    Cm<IMFDXGIDeviceManager> manager;
    Cm<ID3D11Texture2D> staging;
    StagingSignal signal;
    UINT stageWidth = 0, stageHeight = 0;
    struct { UINT bind, slice, slices, pitch; } lastSurface{};

    // Only a private, single-slice GPU copy can outlive the output sample.
    // A negative timestamp denotes reusable storage, not a pending picture.
    struct {
        Cm<ID3D11Texture2D> texture;
        D3D11_TEXTURE2D_DESC source{};
        NV12Layout layout{};
        UINT slice = 0;
        LONGLONG stamp = -1;

        bool held() const { return stamp >= 0; }
        void clear() { stamp = -1; texture.reset(); source = {}; layout = {}; slice = 0; }
    } readback;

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
        // A negotiated first key can inherit the provisional decoder's
        // unused device. Always give the new transform a fresh manager.
        HRESULT hr = S_OK;
        if ((!device || !context) && FAILED(hr = createHardwareDevice())) return hr;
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
    void close() {
        share = false; shared.reset(); readback.clear(); dropStaging();
        manager.reset(); context.reset(); device.reset(); signal.close();
    }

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

    bool holdPicture(ID3D11Texture2D* texture, UINT slice, const D3D11_TEXTURE2D_DESC& td,
                     const NV12Layout& layout, LONGLONG stamp) {
        auto& slot = readback;
        if (slot.held()) return false;
        if (slot.texture && (slot.source.Width != td.Width || slot.source.Height != td.Height)) slot.clear();
        if (!slot.texture) {
            D3D11_TEXTURE2D_DESC dst{};
            dst.Width = td.Width; dst.Height = td.Height; dst.Format = DXGI_FORMAT_NV12;
            dst.MipLevels = dst.ArraySize = dst.SampleDesc.Count = 1;
            dst.Usage = D3D11_USAGE_DEFAULT;
            if (FAILED(device->CreateTexture2D(&dst, nullptr, &slot.texture)) || !slot.texture) return false;
        }
        // Enqueue while we own the exact MFT slice, on the decoder's
        // protected immediate context. Never retain the slice or Map the slot.
        context->CopySubresourceRegion(slot.texture.get(), 0, 0, 0, 0, texture, slice, nullptr);
        slot.source = td; slot.slice = slice; slot.layout = layout; slot.stamp = stamp;
        return true;
    }

    HRESULT readPicture(IMFTransform* decoder, IMFSample* output, DecodedNV12& frame,
                        ReadbackStep* step = nullptr, NV12Target* target = nullptr) {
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
        if (step && step->safe) {
            step->safe = step->matches(layout, td, readback.source);
            // An optional allocation failure falls through to the normal Map.
            if (step->canHold() &&
                holdPicture(texture.get(), subresource, td, layout, step->expected)) return S_FALSE;
        }
        if (step && !step->safe) target = nullptr;
        // Hold the output sample and texture until the exact array slice has
        // completed its copy. Never map the previous contents on a bad slice.
        context->CopySubresourceRegion(staging.get(), 0, 0, 0, 0, texture.get(), subresource, nullptr);
        return mapStaging(td, subresource, layout, frame, target);
    }

    HRESULT restorePicture(DecodedNV12& frame, bool latest) {
        const auto& slot = readback;
        if (!slot.held() || !slot.texture || !device || !context) return E_UNEXPECTED;
        const auto newest = lastSurface;
        HRESULT hr = device->GetDeviceRemovedReason();
        if (FAILED(hr) || FAILED(hr = prepareStaging(slot.source.Width, slot.source.Height))) return hr;
        context->CopySubresourceRegion(staging.get(), 0, 0, 0, 0, slot.texture.get(), 0, nullptr);
        hr = mapStaging(slot.source, slot.slice, slot.layout, frame);
        if (!latest) lastSurface = newest;
        return hr;
    }

    HRESULT mapStaging(const D3D11_TEXTURE2D_DESC& td, UINT subresource, NV12Layout layout,
                       DecodedNV12& frame, NV12Target* target = nullptr) {
        HRESULT hr;
        D3D11_MAPPED_SUBRESOURCE map{};
        LARGE_INTEGER before{}, mapped{}, copied{};
        if (timing) QueryPerformanceCounter(&before);
        const ULONGLONG started = GetTickCount64();
        bool flushed = false, recheck = false;
        while ((hr = context->Map(staging.get(), 0, D3D11_MAP_READ, D3D11_MAP_FLAG_DO_NOT_WAIT, &map)) == DXGI_ERROR_WAS_STILL_DRAWING) {
            const ULONGLONG elapsed = GetTickCount64() - started;
            if (elapsed >= 80) return HRESULT_FROM_WIN32(WAIT_TIMEOUT);
            if (FAILED(hr = device->GetDeviceRemovedReason())) return hr;
            if (!flushed) {
                flushed = true;
                // EnqueueSetEvent flushes pending work. One bounded wait
                // per copy; keep the original nonblocking fallback.
                if (signal.wait(device.get(), elapsed < 72 ? 8 : DWORD(80 - elapsed))) {
                    recheck = true;
                    continue;
                }
                context->Flush();
            } else if (recheck) {
                // Some drivers still report BUSY once after signaling.
                // Retry exactly once without an extra scheduler tick.
                recheck = false;
                continue;
            }
            Sleep(1);
        }
        if (FAILED(hr)) return hr;
        if (timing) {
            QueryPerformanceCounter(&mapped);
            timing->waitTicks += mapped.QuadPart - before.QuadPart;
            ++timing->maps;
            timing->busy += flushed;
        }
        if (map.pData && map.RowPitch >= td.Width && map.RowPitch <= 65536 && !(map.RowPitch & 1)) {
            // The UV plane follows ALL texture rows, not just the visible or
            // negotiated coded height. Default system-memory stride is irrelevant.
            layout.stride = map.RowPitch;
            auto src = static_cast<const BYTE*>(map.pData);
            if (!target || !target->write(layout, src)) {
                try { frame = layout.copy(src, std::move(frame.pixels)); }
                catch (const std::bad_alloc&) { hr = E_OUTOFMEMORY; }
            }
        } else hr = MF_E_INVALIDMEDIATYPE;
        if (timing) QueryPerformanceCounter(&copied);
        context->Unmap(staging.get(), 0);
        if (timing) {
            LARGE_INTEGER unmapped{};
            QueryPerformanceCounter(&unmapped);
            timing->copyTicks += copied.QuadPart - mapped.QuadPart;
            timing->unmapTicks += unmapped.QuadPart - copied.QuadPart;
        }
        if (FAILED(hr) || FAILED(hr = device->GetDeviceRemovedReason())) return hr;
        lastSurface = {td.BindFlags, subresource, td.ArraySize, map.RowPitch};
        return S_OK;
    }
};
