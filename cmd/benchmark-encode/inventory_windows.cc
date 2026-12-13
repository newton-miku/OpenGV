//go:build windows && cgo

// Diagnostic only. No ActivateObject, encoder/decoder session, desktop duplication,
// window, or video commands. A registered name/profile is not proof of output.
#define WIN32_LEAN_AND_MEAN
#include <windows.h>
#include <dxgi1_2.h>
#include <d3d11.h>
#include <mfapi.h>
#include <mftransform.h>
#include <mfidl.h>
#include <wrl/client.h>
#if __has_include(<d3d12video.h>)
#include <d3d12video.h>
#endif
#include <cstdio>
#include <string>

using Microsoft::WRL::ComPtr;

namespace {
std::string utf8(const wchar_t* s) {
    if (!s) return "?";
    const int n = WideCharToMultiByte(CP_UTF8, 0, s, -1, nullptr, 0, nullptr, nullptr);
    if (n <= 0) return "?";
    std::string out(n, '\0');
    WideCharToMultiByte(CP_UTF8, 0, s, -1, out.data(), n, nullptr, nullptr);
    out.resize(n - 1);
    return out;
}

std::string unknown(HRESULT hr) {
    char b[32];
    std::snprintf(b, sizeof b, "unknown(0x%08lx)", static_cast<unsigned long>(hr));
    return b;
}

bool mfts(const GUID& type, const char* codec, bool encode, bool hardware) {
    const MFT_REGISTER_TYPE_INFO compressed{MFMediaType_Video, type};
    const UINT32 flags = hardware ? MFT_ENUM_FLAG_HARDWARE : MFT_ENUM_FLAG_SYNCMFT | MFT_ENUM_FLAG_ASYNCMFT;
    IMFActivate** list = nullptr;
    UINT32 n = 0;
    const HRESULT hr = MFTEnumEx(encode ? MFT_CATEGORY_VIDEO_ENCODER : MFT_CATEGORY_VIDEO_DECODER, flags,
                                 encode ? nullptr : &compressed, encode ? &compressed : nullptr, &list, &n);
    std::printf("MFT_CANDIDATES codec=%s direction=%s query=%s ", codec, encode ? "encode" : "decode", hardware ? "hardware" : "sync+async");
    if (FAILED(hr)) {
        std::printf("result=%s\n", unknown(hr).c_str());
        return false;
    }
    std::printf("count=%u\n", n);
    for (UINT32 i = 0; i < n; ++i) {
        wchar_t* name = nullptr;
        UINT32 len = 0, attr = 0;
        list[i]->GetAllocatedString(MFT_FRIENDLY_NAME_Attribute, &name, &len);
        const HRESULT attrHR = list[i]->GetUINT32(MF_TRANSFORM_FLAGS_Attribute, &attr);
        GUID clsid{};
        wchar_t cls[40] = L"?";
        if (SUCCEEDED(list[i]->GetGUID(MFT_TRANSFORM_CLSID_Attribute, &clsid))) StringFromGUID2(clsid, cls, 40);
        std::printf("  name=%s clsid=%s", utf8(name).c_str(), utf8(cls).c_str());
        if (SUCCEEDED(attrHR)) std::printf(" flags=0x%x\n", attr);
        else std::printf(" flags=%s\n", unknown(attrHR).c_str());
        CoTaskMemFree(name);
        list[i]->Release();
    }
    CoTaskMemFree(list);
    return true;
}

std::string decodeProfile(ID3D11VideoDevice* video, const GUID& profile, DXGI_FORMAT format = DXGI_FORMAT_NV12) {
    // Absence in the successfully enumerated profile list means no *for this query*.
    HRESULT firstError = S_OK;
    for (UINT i = 0, n = video->GetVideoDecoderProfileCount(); i < n; ++i) {
        GUID id{};
        const HRESULT hr = video->GetVideoDecoderProfile(i, &id);
        if (FAILED(hr)) {
            if (SUCCEEDED(firstError)) firstError = hr;
            continue;
        }
        if (id == profile) {
            BOOL yes = FALSE;
            const HRESULT formatHR = video->CheckVideoDecoderFormat(&id, format, &yes);
            return FAILED(formatHR) ? unknown(formatHR) : (yes ? "yes" : "no");
        }
    }
    return FAILED(firstError) ? unknown(firstError) : "no";
}

void decodeCaps(IDXGIAdapter1* adapter) {
    ComPtr<ID3D11Device> d;
    ComPtr<ID3D11VideoDevice> v;
    HRESULT hr = D3D11CreateDevice(adapter, D3D_DRIVER_TYPE_UNKNOWN, nullptr, D3D11_CREATE_DEVICE_VIDEO_SUPPORT,
                                    nullptr, 0, D3D11_SDK_VERSION, d.GetAddressOf(), nullptr, nullptr);
    if (SUCCEEDED(hr)) hr = d.As(&v);
    if (FAILED(hr)) {
        std::printf("  D3D11_DECODE_CAPS result=%s\n", unknown(hr).c_str());
        return;
    }
    // DXVA_ModeAV1_VLD_Profile0 from dxva.h (also works with older MinGW headers).
    const GUID av1{0xb8be4ccb, 0xcf53, 0x46ba, {0x8d, 0x59, 0xd6, 0xb8, 0xa6, 0xda, 0x5d, 0x2a}};
    const GUID hevc{0x5b11d51b,0x2f4c,0x4452,{0xbc,0xc3,0x09,0xf2,0xa1,0x16,0x0c,0xc0}};
    const GUID main10{0x107af0e0,0xef1a,0x4d19,{0xab,0xa8,0x67,0xa1,0x63,0x07,0x3d,0x13}};
    std::printf("  D3D11_DECODE_CAPS hevc_nv12=%s hevc_main10_p010=%s av1_profile0_p010=%s\n",
                decodeProfile(v.Get(), hevc).c_str(), decodeProfile(v.Get(), main10, DXGI_FORMAT_P010).c_str(),
                decodeProfile(v.Get(), av1, DXGI_FORMAT_P010).c_str());
    std::printf("  D3D11_DECODE_CAPS h264_vld_nofgt_nv12=%s av1_profile0_nv12=%s\n",
                decodeProfile(v.Get(), D3D11_DECODER_PROFILE_H264_VLD_NOFGT).c_str(), decodeProfile(v.Get(), av1).c_str());
}

#ifdef __ID3D12VideoEncoder_INTERFACE_DEFINED__
std::string cbr(ID3D12VideoDevice* video, D3D12_VIDEO_ENCODER_CODEC codec) {
    D3D12_FEATURE_DATA_VIDEO_ENCODER_RATE_CONTROL_MODE q{0, codec, D3D12_VIDEO_ENCODER_RATE_CONTROL_MODE_CBR, FALSE};
    const HRESULT hr = video->CheckFeatureSupport(D3D12_FEATURE_VIDEO_ENCODER_RATE_CONTROL_MODE, &q, sizeof q);
    return FAILED(hr) ? unknown(hr) : (q.IsSupported ? "yes" : "no");
}
#endif

void encodeCaps(IDXGIAdapter1* adapter) {
#ifdef __ID3D12VideoEncoder_INTERFACE_DEFINED__
    // Optional: lack of this DLL/device/API must not strand the production H.264 check.
    HMODULE lib = LoadLibraryExW(L"d3d12.dll", nullptr, LOAD_LIBRARY_SEARCH_SYSTEM32);
    if (!lib) { std::puts("  D3D12_CBR_ENCODE_CAPS result=unknown(no-runtime)"); return; }
    {
        const auto create = reinterpret_cast<PFN_D3D12_CREATE_DEVICE>(GetProcAddress(lib, "D3D12CreateDevice"));
        ComPtr<ID3D12Device> d;
        ComPtr<ID3D12VideoDevice> v;
        HRESULT hr = create ? create(adapter, D3D_FEATURE_LEVEL_11_0, IID_PPV_ARGS(d.GetAddressOf())) : E_NOINTERFACE;
        if (SUCCEEDED(hr)) hr = d.As(&v);
        if (FAILED(hr)) std::printf("  D3D12_CBR_ENCODE_CAPS result=%s\n", unknown(hr).c_str());
        else {
            // D3D12_VIDEO_ENCODER_CODEC_AV1 = 2; older SDKs name H264/HEVC only.
            std::printf("  D3D12_CBR_ENCODE_CAPS node=0 h264=%s av1=%s\n", cbr(v.Get(), D3D12_VIDEO_ENCODER_CODEC_H264).c_str(),
                        cbr(v.Get(), static_cast<D3D12_VIDEO_ENCODER_CODEC>(2)).c_str());
        }
    } // Release devices before unloading the optional runtime.
    FreeLibrary(lib);
#else
    std::puts("  D3D12_CBR_ENCODE_CAPS result=unknown(build-sdk)");
#endif
}

bool adapters() {
    ComPtr<IDXGIFactory1> f;
    HRESULT hr = CreateDXGIFactory1(IID_PPV_ARGS(f.GetAddressOf()));
    if (FAILED(hr)) { std::printf("ADAPTER_ENUM result=%s\n", unknown(hr).c_str()); return false; }
    for (UINT i = 0;; ++i) {
        ComPtr<IDXGIAdapter1> a;
        hr = f->EnumAdapters1(i, a.GetAddressOf());
        if (hr == DXGI_ERROR_NOT_FOUND) return true;
        DXGI_ADAPTER_DESC1 desc{};
        if (SUCCEEDED(hr)) hr = a->GetDesc1(&desc);
        if (FAILED(hr)) { std::printf("ADAPTER_ENUM result=%s\n", unknown(hr).c_str()); return false; }
        const bool sw = (desc.Flags & DXGI_ADAPTER_FLAG_SOFTWARE) != 0;
        std::printf("ADAPTER name=%s vendor=%04x device=%04x luid=%08lx:%08lx software=%s\n", utf8(desc.Description).c_str(),
                    desc.VendorId, desc.DeviceId, static_cast<unsigned long>(desc.AdapterLuid.HighPart), desc.AdapterLuid.LowPart, sw ? "yes" : "no");
        if (!sw) { decodeCaps(a.Get()); encodeCaps(a.Get()); }
    }
}
} // namespace

extern "C" int ogv_probe_inventory(void) {
    bool ok = adapters();
    // MFVideoFormat_AV1 uses FourCC 'AV01' with the standard MF subtype suffix.
    GUID av1 = MFVideoFormat_H264;
    av1.Data1 = 0x31305641; // 'A' | 'V' << 8 | '0' << 16 | '1' << 24
    for (const bool encode : {true, false}) {
        for (const bool hw : {true, false}) {
            if (!mfts(MFVideoFormat_H264, "H264", encode, hw)) ok = false;
            if (!mfts(MFVideoFormat_HEVC, "HEVC", encode, hw)) ok = false;
            if (!mfts(av1, "AV1", encode, hw)) ok = false;
        }
    }
    std::puts("INVENTORY_ONLY no codec activated; no bitstream or pictures tested");
    std::fflush(stdout);
    return ok ? 0 : 1;
}
