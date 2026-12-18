//go:build windows && cgo

#define WIN32_LEAN_AND_MEAN
#define NOMINMAX
#include <windows.h>
#include <d3d11_1.h>
#include <d3dcompiler.h>
#include <dcomp.h>
#include <dxgi1_2.h>
#include <wrl/client.h>
#include <algorithm>
#include <cmath>
#include <new>
#include <utility>
#include "backend_windows.h"

using Microsoft::WRL::ComPtr;
using Result = ogv_video_result;
using Frame = ogv_video_frame;

namespace {

Result failure(HRESULT hr, const char* op) {
    return {OGV_VIDEO_ERROR, static_cast<uint32_t>(hr), op};
}

#define CHECK(call) do { const HRESULT hr_ = (call); if (FAILED(hr_)) return failure(hr_, #call); } while (0)

// The viewport is the entire area below the title. Clip-space extents > 1
// automatically crop the corresponding pair of edges, including on FL 10.
struct Constants {
    float x, y, kr, kb;
};

Constants projection(const Frame& f, UINT w, UINT h) {
    const float sx = float(w) / float(f.width), sy = float(h) / float(f.height);
    float scale = std::min(sx, sy);
    if (f.scale == OGV_COVER) scale = std::max(sx, sy);
    if (f.scale == OGV_ORIGINAL) scale = f.dpi > 0 && std::isfinite(f.dpi) ? f.dpi : 1;
    const bool hd = f.width >= 1280 || f.height > 576;
    return {f.scale == OGV_STRETCH ? 1 : scale / sx,
            f.scale == OGV_STRETCH ? 1 : scale / sy,
            hd ? 0.2126f : 0.299f, hd ? 0.0722f : 0.114f};
}

constexpr char shaders[] = R"(
cbuffer Params : register(b0) { float2 extent; float kr; float kb; };
Texture2D<float4> image : register(t0);
Texture2D<float2> chroma : register(t1);
SamplerState linearClamp : register(s0);
struct Vertex { float4 pos : SV_Position; float2 uv : TEXCOORD0; };

Vertex quad(uint id : SV_VertexID) {
    Vertex v;
    v.uv = float2(id & 1, id >> 1);
    v.pos = float4((v.uv * float2(2, -2) + float2(-1, 1)) * extent, 0, 1);
    return v;
}
float4 rgb(Vertex v) : SV_Target {
    return float4(image.Sample(linearClamp, v.uv).rgb, 1);
}
float4 nv12(Vertex v) : SV_Target {
    float y = (image.Sample(linearClamp, v.uv).r * 255 - 16) / 219;
    float2 uv = (chroma.Sample(linearClamp, v.uv) * 255 - 128) / 224;
    float r = y + 2 * (1 - kr) * uv.y;
    float b = y + 2 * (1 - kb) * uv.x;
    float g = (y - kr * r - kb * b) / (1 - kr - kb);
    return float4(saturate(float3(r, g, b)), 1);
}
)";

struct Plane {
    ComPtr<ID3D11Texture2D> texture;
    ComPtr<ID3D11ShaderResourceView> view;

    HRESULT create(ID3D11Device* device, UINT w, UINT h, DXGI_FORMAT format) {
        D3D11_TEXTURE2D_DESC d{};
        d.Width = w;
        d.Height = h;
        d.MipLevels = d.ArraySize = d.SampleDesc.Count = 1;
        d.Format = format;
        d.BindFlags = D3D11_BIND_SHADER_RESOURCE;
        HRESULT hr = device->CreateTexture2D(&d, nullptr, &texture);
        if (FAILED(hr)) return hr;
        return device->CreateShaderResourceView(texture.Get(), nullptr, &view);
    }
};

struct Shared {
    uint64_t id = 0;
    UINT width = 0, height = 0;
    ComPtr<ID3D11Texture2D> texture;
    ComPtr<ID3D11ShaderResourceView> view;
    ComPtr<IDXGIKeyedMutex> mutex;

    HRESULT open(ID3D11Device1* device, const Frame& f) {
        HRESULT hr = device->OpenSharedResource1(reinterpret_cast<HANDLE>(f.handle),
                                                 IID_PPV_ARGS(texture.GetAddressOf()));
        if (FAILED(hr)) return hr;
        D3D11_TEXTURE2D_DESC desc{};
        texture->GetDesc(&desc);
        if (desc.Width != f.width || desc.Height != f.height ||
            desc.Format != DXGI_FORMAT_B8G8R8A8_UNORM || desc.ArraySize != 1 ||
            desc.MipLevels != 1 || desc.SampleDesc.Count != 1) return E_INVALIDARG;
        hr = texture.As(&mutex);
        if (FAILED(hr)) return hr;
        hr = device->CreateShaderResourceView(texture.Get(), nullptr, &view);
        if (FAILED(hr)) return hr;
        id = f.texture_id;
        width = desc.Width;
        height = desc.Height;
        return S_OK;
    }
};

// A decoder slot can be rewritten after ReleaseSync and Windows can recycle
// its duplicated handle while an old snapshot still exists. Only the worker's
// sequence identifies a particular picture across retries and redraws.
struct Snapshot : Plane {
    uint64_t id = 0, sequence = 0;
    UINT width = 0, height = 0;

    bool matches(const Frame& f) const {
        return sequence != 0 && sequence == f.sequence && id == f.texture_id &&
               width == f.width && height == f.height;
    }
};

struct Apartment {
    HRESULT hr = CoInitializeEx(nullptr, COINIT_MULTITHREADED);
    ~Apartment() { if (SUCCEEDED(hr)) CoUninitialize(); }
};

} // namespace

struct ogv_video_backend {
    Apartment apartment; // released last, after all COM pointers
    HWND hwnd = nullptr;
    ComPtr<ID3D11Device> device;
    ComPtr<ID3D11DeviceContext> ctx;
    ComPtr<ID3D11Device1> importer;
    ComPtr<IDCompositionDevice> composition;
    ComPtr<IDCompositionTarget> target;
    ComPtr<IDCompositionVisual> visual;
    ComPtr<IDXGISwapChain1> chain;
    ComPtr<ID3D11RenderTargetView> rtv;
    UINT width = 0, height = 0, top = 0;
    UINT flags = DXGI_PRESENT_DO_NOT_WAIT;
    bool commit = true;

    ComPtr<ID3D11VertexShader> vs;
    ComPtr<ID3D11PixelShader> rgb, nv12;
    ComPtr<ID3D11SamplerState> sampler;
    ComPtr<ID3D11Buffer> constants;
    Plane color, chroma;
    UINT cpuWidth = 0, cpuHeight = 0;
    bool cpuRGBA = false;

    // Keep imports bounded across decoder rebuilds. The two local copies
    // isolate the displayed frame from a busy Present of its successor.
    Shared cache[4];
    UINT next = 0;
    Snapshot displayed, staging;
    Snapshot* pending = nullptr;

    ~ogv_video_backend() {
        if (target) {
            target->SetRoot(nullptr);
            composition->Commit();
        }
        if (ctx) ctx->ClearState();
    }

    Result init(HWND window, D3D_DRIVER_TYPE driver) {
        if (FAILED(apartment.hr) && apartment.hr != RPC_E_CHANGED_MODE)
            return failure(apartment.hr, "CoInitializeEx");
        hwnd = window;
        const D3D_FEATURE_LEVEL levels[] = {
            D3D_FEATURE_LEVEL_11_0, D3D_FEATURE_LEVEL_10_1, D3D_FEATURE_LEVEL_10_0
        };
        CHECK(D3D11CreateDevice(nullptr, driver, nullptr, D3D11_CREATE_DEVICE_BGRA_SUPPORT,
                                levels, ARRAYSIZE(levels), D3D11_SDK_VERSION, &device, nullptr, &ctx));
        ComPtr<IDXGIDevice1> dxgi;
        ComPtr<IDXGIAdapter> adapter;
        ComPtr<IDXGIFactory2> factory;
        CHECK(device.As(&dxgi));
        CHECK(dxgi->SetMaximumFrameLatency(1));
        CHECK(dxgi->GetAdapter(&adapter));
        CHECK(adapter->GetParent(IID_PPV_ARGS(factory.GetAddressOf())));
        DXGI_SWAP_CHAIN_DESC1 desc{};
        desc.Width = desc.Height = 1; // actual content size comes with the first draw
        desc.Format = DXGI_FORMAT_B8G8R8A8_UNORM;
        desc.SampleDesc.Count = 1;
        desc.BufferUsage = DXGI_USAGE_RENDER_TARGET_OUTPUT;
        desc.BufferCount = 2;
        desc.Scaling = DXGI_SCALING_STRETCH;
        desc.SwapEffect = DXGI_SWAP_EFFECT_FLIP_SEQUENTIAL;
        desc.AlphaMode = DXGI_ALPHA_MODE_IGNORE;
        CHECK(factory->CreateSwapChainForComposition(device.Get(), &desc, nullptr, &chain));
        CHECK(DCompositionCreateDevice(dxgi.Get(), IID_PPV_ARGS(composition.GetAddressOf())));
        // The transparent UI owns the upper target of the same HWND.
        CHECK(composition->CreateTargetForHwnd(hwnd, FALSE, &target));
        CHECK(composition->CreateVisual(&visual));
        CHECK(visual->SetContent(chain.Get()));
        CHECK(target->SetRoot(visual.Get()));
        return pipeline();
    }

    Result pipeline() {
        ComPtr<ID3DBlob> code;
        auto compile = [&](const char* entry, const char* model) {
            return D3DCompile(shaders, sizeof(shaders) - 1, "nativevideo", nullptr, nullptr,
                              entry, model, D3DCOMPILE_OPTIMIZATION_LEVEL3, 0, &code, nullptr);
        };
        CHECK(compile("quad", "vs_4_0"));
        CHECK(device->CreateVertexShader(code->GetBufferPointer(), code->GetBufferSize(), nullptr, &vs));
        CHECK(compile("rgb", "ps_4_0"));
        CHECK(device->CreatePixelShader(code->GetBufferPointer(), code->GetBufferSize(), nullptr, &rgb));
        CHECK(compile("nv12", "ps_4_0"));
        CHECK(device->CreatePixelShader(code->GetBufferPointer(), code->GetBufferSize(), nullptr, &nv12));

        D3D11_SAMPLER_DESC s{};
        s.Filter = D3D11_FILTER_MIN_MAG_MIP_LINEAR;
        s.AddressU = s.AddressV = s.AddressW = D3D11_TEXTURE_ADDRESS_CLAMP;
        s.ComparisonFunc = D3D11_COMPARISON_NEVER;
        CHECK(device->CreateSamplerState(&s, &sampler));
        D3D11_BUFFER_DESC d{};
        d.ByteWidth = sizeof(Constants);
        d.BindFlags = D3D11_BIND_CONSTANT_BUFFER;
        CHECK(device->CreateBuffer(&d, nullptr, &constants));
        ctx->IASetPrimitiveTopology(D3D11_PRIMITIVE_TOPOLOGY_TRIANGLESTRIP);
        ctx->VSSetShader(vs.Get(), nullptr, 0);
        ctx->VSSetConstantBuffers(0, 1, constants.GetAddressOf());
        ctx->PSSetConstantBuffers(0, 1, constants.GetAddressOf());
        ctx->PSSetSamplers(0, 1, sampler.GetAddressOf());
        return {};
    }

    Result resize(UINT inset) {
        RECT rect{};
        if (!GetClientRect(hwnd, &rect)) return failure(HRESULT_FROM_WIN32(GetLastError()), "GetClientRect");
        if (rect.right <= 0 || rect.bottom <= 0 || IsIconic(GetAncestor(hwnd, GA_ROOT)))
            return {OGV_VIDEO_OCCLUDED, 0, nullptr};
        if (inset != top) {
            CHECK(visual->SetOffsetY(float(inset)));
            top = inset;
            commit = true;
        }
        if (inset >= UINT(rect.bottom)) {
            // Do not leave the previously flipped picture under an expanded
            // title even when no new buffer can be presented at this size.
            if (rtv && commit) {
                CHECK(composition->Commit());
                commit = false;
            }
            return {OGV_VIDEO_OCCLUDED, 0, nullptr};
        }
        const UINT w = rect.right, h = UINT(rect.bottom) - inset;
        if (!rtv || w != width || h != height) {
            ctx->OMSetRenderTargets(0, nullptr, nullptr);
            rtv.Reset();
            CHECK(chain->ResizeBuffers(0, w, h, DXGI_FORMAT_UNKNOWN, 0));
            ComPtr<ID3D11Texture2D> back;
            CHECK(chain->GetBuffer(0, IID_PPV_ARGS(back.GetAddressOf())));
            CHECK(device->CreateRenderTargetView(back.Get(), nullptr, &rtv));
            width = w;
            height = h;
            D3D11_VIEWPORT vp{0, 0, float(w), float(h), 0, 1};
            ctx->RSSetViewports(1, &vp);
        }
        return {};
    }

    Result upload(const Frame& f, const uint8_t* pixels) {
        if (cpuWidth != f.width || cpuHeight != f.height || cpuRGBA != bool(f.rgba)) {
            cpuWidth = 0;
            chroma = {};
            CHECK(color.create(device.Get(), f.width, f.height,
                               f.rgba ? DXGI_FORMAT_R8G8B8A8_UNORM : DXGI_FORMAT_R8_UNORM));
            if (!f.rgba)
                CHECK(chroma.create(device.Get(), f.width / 2, f.height / 2, DXGI_FORMAT_R8G8_UNORM));
            cpuWidth = f.width;
            cpuHeight = f.height;
            cpuRGBA = f.rgba;
        }
        ctx->UpdateSubresource(color.texture.Get(), 0, nullptr, pixels, f.width * (f.rgba ? 4 : 1), 0);
        if (!f.rgba)
            ctx->UpdateSubresource(chroma.texture.Get(), 0, nullptr, pixels + size_t(f.width) * f.height, f.width, 0);
        return {};
    }

    Result sharedError(HRESULT hr, const char* op) {
        // A removed rendering device requires the worker's normal recovery.
        const HRESULT reason = device->GetDeviceRemovedReason();
        if (FAILED(reason)) return failure(reason, "GetDeviceRemovedReason");
        return {OGV_VIDEO_SHARED, static_cast<uint32_t>(hr), op};
    }

    Result acquire(const Frame& f, Shared*& src) {
        if (displayed.matches(f)) {
            pending = &displayed;
            return {};
        }
        if (staging.matches(f)) {
            pending = &staging;
            return {};
        }
        if (!importer) {
            const HRESULT hr = device.As(&importer);
            if (FAILED(hr)) return sharedError(hr, "ID3D11Device1");
        }
        for (auto& entry : cache) {
            if (entry.id == f.texture_id) src = &entry;
        }
        if (!src) {
            Shared imported;
            const HRESULT hr = imported.open(importer.Get(), f);
            if (FAILED(hr)) return sharedError(hr, "OpenSharedResource1/BGRA view");
            src = &cache[next++ % ARRAYSIZE(cache)];
            *src = std::move(imported);
        }
        if (src->width != f.width || src->height != f.height)
            return sharedError(E_INVALIDARG, "shared texture dimensions");

        if (staging.width != f.width || staging.height != f.height) {
            staging = {};
            CHECK(staging.create(device.Get(), f.width, f.height, DXGI_FORMAT_B8G8R8A8_UNORM));
            staging.width = f.width;
            staging.height = f.height;
        }
        // internal/media/shared_video.h publishes and re-acquires with key 0.
        // WAIT_ABANDONED and WAIT_TIMEOUT are non-negative HRESULTs.
        const HRESULT hr = src->mutex->AcquireSync(0, 0);
        if (hr == WAIT_TIMEOUT) return {OGV_VIDEO_BUSY, 0, nullptr};
        if (hr != S_OK) {
            *src = {};
            return sharedError(hr, "AcquireSync");
        }
        staging.sequence = 0;
        ctx->CopyResource(staging.texture.Get(), src->texture.Get());
        pending = &staging;
        return {};
    }

    Result draw(const Frame& f, const uint8_t* pixels) {
        pending = nullptr;
        Result r = resize(f.top);
        if (r.status) return r;
        Shared* src = nullptr;
        r = f.handle ? acquire(f, src) : upload(f, pixels);
        if (r.status) return r;

        const Constants params = projection(f, width, height);
        ctx->UpdateSubresource(constants.Get(), 0, nullptr, &params, 0, 0);
        const float black[] = {0, 0, 0, 1};
        ctx->OMSetRenderTargets(1, rtv.GetAddressOf(), nullptr);
        ctx->ClearRenderTargetView(rtv.Get(), black);
        ID3D11ShaderResourceView* views[] = {
            src ? src->view.Get() : pending ? pending->view.Get() : color.view.Get(),
            f.handle ? nullptr : chroma.view.Get()
        };
        ctx->PSSetShaderResources(0, 2, views);
        ctx->PSSetShader(f.handle || f.rgba ? rgb.Get() : nv12.Get(), nullptr, 0);
        ctx->Draw(4, 0);
        ID3D11ShaderResourceView* empty[2]{};
        ctx->PSSetShaderResources(0, 2, empty);
        if (src) {
            const HRESULT hr = src->mutex->ReleaseSync(0);
            if (hr != S_OK) {
                *src = {};
                return sharedError(hr, "ReleaseSync");
            }
            staging.id = f.texture_id;
            staging.sequence = f.sequence;
        }
        return {};
    }

    Result present() {
        HRESULT hr = chain->Present(0, flags);
        if (hr == DXGI_ERROR_INVALID_CALL && flags) {
            flags = 0; // Some older presentation paths reject DO_NOT_WAIT.
            hr = chain->Present(0, 0);
        }
        if (hr == DXGI_ERROR_WAS_STILL_DRAWING) return {OGV_VIDEO_BUSY, 0, nullptr};
        if (hr == DXGI_STATUS_OCCLUDED) return {OGV_VIDEO_OCCLUDED, 0, nullptr};
        if (FAILED(hr)) return failure(hr, "Present");
        if (commit) {
            CHECK(composition->Commit());
            commit = false;
        }
        // Only retire the previous source after a successful flip. A switch
        // to CPU readback must not pin a dead decoder's 4K ring indefinitely.
        if (pending) {
            if (pending == &staging) std::swap(displayed, staging);
            staging.sequence = 0;
            if (cpuWidth) {
                color = {};
                chroma = {};
                cpuWidth = 0;
            }
        } else if (importer) {
            for (auto& entry : cache) entry = {};
            importer.Reset();
            displayed = {};
            staging = {};
            next = 0;
        }
        pending = nullptr;
        return {};
    }
};

extern "C" Result ogv_video_open(uintptr_t hwnd, ogv_video_backend** out) {
    const HWND window = reinterpret_cast<HWND>(hwnd);
    if (!IsWindow(window)) return failure(E_HANDLE, "invalid HWND");
    Result result{};
    for (auto driver : {D3D_DRIVER_TYPE_HARDWARE, D3D_DRIVER_TYPE_WARP}) {
        auto* b = new (std::nothrow) ogv_video_backend;
        if (!b) return failure(E_OUTOFMEMORY, "creating backend");
        result = b->init(window, driver);
        if (!result.status) {
            *out = b;
            return {};
        }
        delete b;
    }
    return result;
}

extern "C" Result ogv_video_draw(ogv_video_backend* b, Frame f, const uint8_t* pixels) {
    return b->draw(f, pixels);
}

extern "C" Result ogv_video_present(ogv_video_backend* b) {
    return b->present();
}

extern "C" void ogv_video_close(ogv_video_backend* b) {
    delete b;
}
