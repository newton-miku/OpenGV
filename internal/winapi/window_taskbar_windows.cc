// Give each local proxy a separate taskbar group before showing it. This is
// best-effort shell integration: a missing taskbar must not break the stream.
#define WIN32_LEAN_AND_MEAN
#include <windows.h>
#include <shellapi.h>
#include <propsys.h>
#include <initguid.h>
#include <propkey.h>
#include <cstdint>
#include <cwchar>

extern "C" int ogv_proxy_taskbar(uintptr_t handle, uint32_t stream) {
    HWND hwnd = (HWND)handle;
    DWORD pid = 0;
    if (!hwnd || !GetWindowThreadProcessId(hwnd,&pid) || pid != GetCurrentProcessId()) return 0;
    IPropertyStore* store = nullptr;
    if (FAILED(SHGetPropertyStoreForWindow(hwnd, IID_PPV_ARGS(&store)))) return 0;
    PROPVARIANT id{}, noPin{};
    wchar_t value[96]{};
    if (stream) {
        swprintf(value, 96, L"OpenGV.RemoteApp.%lu.%u", pid, stream);
        id.vt = VT_LPWSTR;
        id.pwszVal = value;
        noPin.vt = VT_BOOL;
        noPin.boolVal = VARIANT_TRUE;
    }
    store->SetValue(PKEY_AppUserModel_PreventPinning, noPin);
    HRESULT hr = store->SetValue(PKEY_AppUserModel_ID, id);
    store->Release();
    return SUCCEEDED(hr);
}
