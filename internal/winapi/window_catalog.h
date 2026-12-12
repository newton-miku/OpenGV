#pragma once
#include <stdint.h>
#ifdef __cplusplus
extern "C" {
#endif
typedef struct {
    uintptr_t hwnd;
    uint32_t pid, tid;
    int32_t left, top, right, bottom;
    uint32_t flags;
    uint16_t title[256];
} OgvWindow;
int ogv_enum_shareable_windows(OgvWindow* out, int max);
#ifdef __cplusplus
}
#endif
