#pragma once

#include <stdint.h>

#ifdef __cplusplus
extern "C" {
#endif

typedef struct ogv_video_backend ogv_video_backend;

enum { OGV_VIDEO_OK, OGV_VIDEO_ERROR, OGV_VIDEO_SHARED, OGV_VIDEO_BUSY, OGV_VIDEO_OCCLUDED };
typedef struct {
    int status;
    uint32_t code;
    const char *operation;
} ogv_video_result;

enum { OGV_CONTAIN, OGV_COVER, OGV_STRETCH, OGV_ORIGINAL };
typedef struct {
    uint32_t width, height, top, scale;
    float dpi;
    int rgba;
    uintptr_t handle;
    uint64_t texture_id, sequence;
} ogv_video_frame;

ogv_video_result ogv_video_open(uintptr_t hwnd, ogv_video_backend **out);
ogv_video_result ogv_video_draw(ogv_video_backend *, ogv_video_frame, const uint8_t *pixels);
ogv_video_result ogv_video_present(ogv_video_backend *);
void ogv_video_close(ogv_video_backend *);

#ifdef __cplusplus
}
#endif
