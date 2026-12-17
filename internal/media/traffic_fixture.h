// Included only by the opt-in ogv_traffic_test build of native.cc.
// Scripted source, private D3D11 texture, no duplication interface or display.
// Simulate a completed IDR from the pump and four failed attempts to
// submit the next picture. No output may be replayed on another failure.
int ogv_test_async_drain() {
    Enc e;
    e.out = {0,0,0,1,0x65,0x11};
    e.batch.append(37);
    int key = 0, len = 0;
    if (e.finishAsync(false, &key, &len) != 6 || !key || len != 6 || !e.gotIDR ||
        e.batch.tag != 37 || e.outCount != 1 || e.pinOkStat != 0 || e.inCount != 0) return 0;
    e.async = true;
    if (e.encodeRaw(nullptr, 0, &key, &len, 38) || key || len || e.batch.have || e.outCount != 1) return 0;
    e.out = {0,0,1,0x41,0x22};
    e.batch.append(39);
    e.batch.append(40);
    return e.finishAsync(true, &key, &len) == 5 && !key && len == 5 && !e.batch.tag &&
        e.pinOkStat == 1 && e.outCount == 2;
}

// A fixed mosaic with tile edges, gradients, fine texture and per-tile chroma.
// All three scenes start with exactly this picture, including the first IDR.
static std::vector<BYTE> backdrop(UINT w, UINT h) {
    std::vector<BYTE> pic(w*h*3/2);
    for (UINT y = 0; y < h; ++y) {
        for (UINT x = 0; x < w; ++x) {
            const UINT tile = (x/96 + 43*(y/60)) * 2654435761u;
            const UINT grain = ((x*y + 37*x + 11*y) >> 2) & 15;
            pic[y*w+x] = x%96 < 3 || y%60 < 3 ? 32 :
                48 + (tile >> 26) + ((x + 2*y) & 63) + ((x^y) & 32) + grain;
            if (!((x|y) & 1)) {
                const UINT uv = w*h + (y/2)*w + x;
                pic[uv] = 96 + ((tile >> 8) & 63);
                pic[uv+1] = 96 + ((tile >> 16) & 63);
            }
        }
    }
    return pic;
}

static void animate(const BYTE* base, BYTE* pic, UINT w, UINT h, UINT i) {
    // Wrap the same background on both axes, keeping NV12 chroma pairs aligned.
    const UINT dx = (8*i)%w, dy = (4*i)%h;
    for (UINT y = 0; y < h+h/2; ++y) {
        const UINT sy = y < h ? (y+dy)%h : h + (y-h+dy/2)%(h/2);
        const BYTE* row = base + sy*w;
        memcpy(pic + y*w, row + dx, w-dx);
        memcpy(pic + y*w + w-dx, row, dx);
    }
    // Independently animated equalizer bars over the pan.
    for (UINT k = 0; k < w/64; ++k) {
        const UINT phase = (37*k + i*(3 + k%5))%128;
        const UINT height = h*(12 + (phase < 64 ? phase : 128-phase))/320;
        for (UINT y = 0; y < height; ++y)
            memset(pic + (h-1-y)*w + k*64 + 16, y%12 < 2 ? 40 : 220, 32);
    }
}


int ogv_test_repaint(int uhd, unsigned scene, unsigned i, int compare) {
    static std::vector<BYTE> base, pic;
    const UINT w = uhd ? 3840 : 1920, h = uhd ? 2160 : 1080;
    const UINT fps = uhd ? 144 : 60;
    if (i > (scene == 0 ? 32u : 4u)*fps || scene > 2) return -1;
    if (i == 0) {
        if (gDup.dev || gDup.dupl || gNvenc.inited) return -1;
        if (FAILED(D3D11CreateDevice(nullptr, D3D_DRIVER_TYPE_HARDWARE, nullptr, D3D11_CREATE_DEVICE_VIDEO_SUPPORT,
                nullptr, 0, D3D11_SDK_VERSION, &gDup.dev, nullptr, &gDup.ctx))) return -1;
        gDup.w = gDup.conv.w = w; gDup.h = gDup.conv.h = h;
        D3D11_TEXTURE2D_DESC d{};
        d.Width = w; d.Height = h; d.MipLevels = d.ArraySize = d.SampleDesc.Count = 1;
        d.Format = DXGI_FORMAT_NV12; d.BindFlags = D3D11_BIND_RENDER_TARGET;
        if (FAILED(gDup.dev->CreateTexture2D(&d, nullptr, &gDup.conv.nv12Tex))) return -1;
        d.BindFlags = 0; d.Usage = D3D11_USAGE_STAGING; d.CPUAccessFlags = D3D11_CPU_ACCESS_READ;
        if (FAILED(gDup.dev->CreateTexture2D(&d, nullptr, &gDup.conv.nv12Stage))) return -1;
        base = backdrop(w, h);
        pic = base;
        gDup.useConv = true;
    } else {
        if (!gDup.useConv || gDup.dupl || gDup.w != w || gDup.h != h || gDup.last != Dup::NV12) return -1;
        if (scene == 1) {
            for (UINT y = h/2-12; y < h/2+12; ++y)
                memset(pic.data() + y*w + w/2-32, i == 4*fps ? 32 : (i&1 ? 220 : 140), 64);
        }
        if (scene == 2) animate(base.data(), pic.data(), w, h, i);
    }
    gDup.last = Dup::Empty;
    if (gNvenc.tags.live) gNvenc.tags.clear();
    auto* tex = gDup.conv.nv12Tex.get();
    gDup.ctx->UpdateSubresource(tex, 0, nullptr, pic.data(), w, 0);
    gDup.ctx->CopyResource(gDup.conv.nv12Stage.get(), tex);
    const BYTE* data = nullptr;
    int bytes = 0, same = 0;
    if (!gDup.conv.readback(gDup.ctx.get(), &data, &bytes, i && compare ? &same : nullptr) ||
        size_t(bytes) != pic.size() || memcmp(pic.data(), data, bytes)) return -1;
    gDup.last = Dup::NV12;
    return same;
}
