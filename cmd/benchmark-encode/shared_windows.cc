//go:build windows && cgo

// A second D3D11 device consumes the decoder's shared BGRA output. It never
// opens a window or a desktop. Read a single pixel on state changes only.
#define WIN32_LEAN_AND_MEAN
#include <windows.h>
#include <d3d11_1.h>
#include <wrl/client.h>
#include <cstdint>
#include <new>

using Microsoft::WRL::ComPtr;

namespace {
struct Reader {
    struct Slot {
        uint64_t id = 0;
        ComPtr<ID3D11Texture2D> texture;
        ComPtr<IDXGIKeyedMutex> sync;
    } slots[4];
    ComPtr<ID3D11Device1> device;
    ComPtr<ID3D11DeviceContext> ctx;
    ComPtr<ID3D11Texture2D> pixel;

    HRESULT init() {
        ComPtr<ID3D11Device> base;
        HRESULT hr = D3D11CreateDevice(nullptr, D3D_DRIVER_TYPE_HARDWARE, nullptr,
            D3D11_CREATE_DEVICE_BGRA_SUPPORT, nullptr, 0, D3D11_SDK_VERSION, &base, nullptr, &ctx);
        if (FAILED(hr)) return hr;
        if (FAILED(hr = base.As(&device))) return hr;
        D3D11_TEXTURE2D_DESC desc{};
        desc.Width = desc.Height = desc.ArraySize = desc.MipLevels = desc.SampleDesc.Count = 1;
        desc.Format = DXGI_FORMAT_B8G8R8A8_UNORM;
        desc.Usage = D3D11_USAGE_STAGING;
        desc.CPUAccessFlags = D3D11_CPU_ACCESS_READ;
        return device->CreateTexture2D(&desc, nullptr, &pixel);
    }

    HRESULT consume(HANDLE handle, uint64_t id, UINT w, UINT h, int* gray) {
        auto& s = slots[id % 4];
        HRESULT hr;
        if (s.id != id) {
            Slot fresh;
            hr = device->OpenSharedResource1(handle, __uuidof(ID3D11Texture2D),
                reinterpret_cast<void**>(fresh.texture.GetAddressOf()));
            if (FAILED(hr)) return hr;
            D3D11_TEXTURE2D_DESC desc{};
            fresh.texture->GetDesc(&desc);
            if (desc.Width != w || desc.Height != h || desc.Format != DXGI_FORMAT_B8G8R8A8_UNORM ||
                !(desc.BindFlags & D3D11_BIND_SHADER_RESOURCE)) return E_INVALIDARG;
            if (FAILED(hr = fresh.texture.As(&fresh.sync))) return hr;
            fresh.id = id;
            s = fresh;
        }
        // WAIT_TIMEOUT/WAIT_ABANDONED are positive, not successful locks.
        hr = s.sync->AcquireSync(0, 250);
        if (hr != S_OK) return hr;
        if (gray) {
            D3D11_BOX box{w/2, h/2, 0, w/2 + 1, h/2 + 1, 1};
            ctx->CopySubresourceRegion(pixel.Get(), 0, 0, 0, 0, s.texture.Get(), 0, &box);
        }
        if ((hr = s.sync->ReleaseSync(0)) != S_OK || !gray) return hr;
        D3D11_MAPPED_SUBRESOURCE data{};
        if (FAILED(hr = ctx->Map(pixel.Get(), 0, D3D11_MAP_READ, 0, &data))) return hr;
        const BYTE* p = static_cast<const BYTE*>(data.pData);
        *gray = (int(p[0]) + p[1] + p[2]) / 3;
        ctx->Unmap(pixel.Get(), 0);
        return S_OK;
    }
};
}

extern "C" void* ogv_shared_reader() {
    auto* reader = new(std::nothrow) Reader;
    if (reader && FAILED(reader->init())) { delete reader; return nullptr; }
    return reader;
}
extern "C" void ogv_shared_close(void* p) { delete static_cast<Reader*>(p); }
extern "C" uint32_t ogv_shared_take(void* p, uintptr_t handle, uint64_t id, UINT w, UINT h, int* gray) {
    return static_cast<Reader*>(p)->consume(reinterpret_cast<HANDLE>(handle), id, w, h, gray);
}
