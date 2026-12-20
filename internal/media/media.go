// Package media 封装 Windows 原生媒体能力（DXGI 采集 / MF H264 / WASAPI）。
// 具体实现在 native.cc，用 C++ 编写并通过 cgo 暴露 C ABI。
package media

/*
#cgo CXXFLAGS: -std=c++17 -O2
#cgo LDFLAGS: -lstdc++ -lwinpthread -ld3d11 -ldxgi -lmfplat -lmfuuid -lmfreadwrite -lole32 -loleaut32 -luuid -luser32 -lgdi32
#include <stdlib.h>
#include <stdint.h>
#include "media.h"

typedef struct { unsigned int id; int x, y; unsigned int w, h, rot, primary; char name[60], device[128]; } OgvDisplay;

int  ogv_co_init(void);
void ogv_co_uninit(void);
int  ogv_init(void);
int  ogv_start_foundation(void);
void ogv_stop_foundation(void);
void ogv_shutdown(void);
int  ogv_displays(OgvDisplay* out, int max);
int  ogv_cap_open(int index, unsigned int* w, unsigned int* h, char* err, int errLen);
int  ogv_cap_open_device(const char* device, unsigned int* w, unsigned int* h, char* err, int errLen);
int  ogv_cap_set_output_size(int64_t w, int64_t h);
int  ogv_cap_next(unsigned char** bgra, int timeoutMs, int* len);
int  ogv_cap_next_nv12(unsigned char** nv12, int timeoutMs, int* len, int* gpu);
int  ogv_cap_next_damage(unsigned char** data, int timeoutMs, int* len, int* nv12, int* rect);
unsigned int ogv_cap_last_acquire(void);
void ogv_cap_last_frame(unsigned char** data, int* len, int* nv12);
void ogv_cap_close(void);
int  ogv_enc_open(unsigned int w, unsigned int h, unsigned int fps, unsigned int kbps, int browser);
int  ogv_enc_encode(const unsigned char* bgra, unsigned char** out, int* outLen, int* isKey);
int  ogv_enc_encode_nv12(const unsigned char* nv12, int len, unsigned char** out, int* outLen, int* isKey);
int  ogv_enc_bitrate(unsigned int kbps);
int  ogv_enc_hardware(void);
int  ogv_enc_force_key(void);
int  ogv_enc_avcc(unsigned char** buf, int* len);
void ogv_enc_close(void);
int  ogv_aud_open(void);
int  ogv_aud_rate(void);
int  ogv_aud_read(short* pcm, int frames, int waitMs);
void ogv_aud_close(void);
int  ogv_dec_open(unsigned int w, unsigned int h, unsigned int fps);
void ogv_dec_feed(const unsigned char* nal, int len);
void ogv_dec_share(int);
uintptr_t ogv_dec_texture(int*,int*,uint64_t*);
int  ogv_dec_next(unsigned char** nv12, int* w, int* h, int* len);
void ogv_dec_pop(void);
void ogv_dec_close(void);
unsigned int ogv_dec_in_count(void);
unsigned int ogv_dec_out_count(void);
unsigned int ogv_dec_err_count(void);
int  ogv_out_open(void);
int  ogv_out_write(const short* pcm, int frames, int waitMs);
int ogv_aenc_open(int kbps);
int ogv_aenc_encode(const short* pcm, int frames, unsigned char** out, int* len);
void ogv_aenc_close(void);
int ogv_adec_open(void);
int ogv_adec_decode(const unsigned char* adts, int len, short** pcm, int* samples);
void ogv_adec_close(void);
void ogv_out_close(void);
int  ogv_blit(uintptr_t hwnd, const unsigned char* nv12, int sw, int sh);
void ogv_blit_close(void);
int  ogv_gpu_init(uintptr_t hwnd, int topInset);
int  ogv_gpu_draw(const unsigned char* nv12, int w, int h);
void ogv_gpu_close(void);
int  ogv_dec_pending(void);
int  ogv_nvenc_open(unsigned int fps, unsigned int kbps);
int  ogv_nvenc_encode(int forceIdr, unsigned char** out, int* len);
int  ogv_nvenc_ready(void);
int  ogv_nvenc_bitrate(unsigned int kbps);
int  ogv_nvenc_got_idr(void);
int ogv_nvenc_open_format(unsigned int, unsigned int, int);
int ogv_decoder_mask(int requireDevice);
int ogv_dec_format(unsigned int, unsigned int, unsigned int, int, int);
const char* ogv_nvenc_err(void);
void ogv_nvenc_close(void);
*/
import "C"

import (
	"fmt"
	"runtime"
	"unsafe"
)

// Display 描述一块可推流的显示器（物理屏或虚拟屏）。
type Display struct {
	ID                uint32
	X, Y              int32
	Width, Height     uint32
	Rotation, Primary uint32
	Name              string // friendly monitor name, not unique
	DeviceName        string // DXGI output name used to select the capture
}

// CoInit 在当前 OS 线程初始化 COM(MTA)。调用 MF/WASAPI 的 goroutine 必须
// 先 LockOSThread 再调用它，否则线程迁移会丢公寓，MFT 调用可能崩溃。
func CoInit() { C.ogv_co_init() }

// OpenCOM initializes an MTA on the calling OS thread. Lock the goroutine
// to that thread and call the returned cleanup on it before unlocking.
func OpenCOM() (func(), error) {
	hr := int32(C.ogv_co_init())
	if hr < 0 {
		return nil, fmt.Errorf("media: CoInitializeEx failed (0x%08x)", uint32(hr))
	}
	return func() { C.ogv_co_uninit() }, nil
}

func Init() error {
	if C.ogv_init() < 0 {
		return fmt.Errorf("media: init failed (MFStartup)")
	}
	return nil
}

func Shutdown() { C.ogv_shutdown() }

// StartFoundation takes a process-level MF reference without changing COM on
// the caller's thread or taking ownership of other media objects.
func StartFoundation() error {
	if hr := int32(C.ogv_start_foundation()); hr < 0 {
		return fmt.Errorf("media: MFStartup failed (0x%08x)", uint32(hr))
	}
	return nil
}

func StopFoundation() { C.ogv_stop_foundation() }

func Displays() []Display {
	var buf [16]C.OgvDisplay
	n := int(C.ogv_displays(&buf[0], C.int(len(buf))))
	if n > len(buf) {
		n = len(buf)
	}
	out := make([]Display, 0, n)
	for i := 0; i < n; i++ {
		d := buf[i]
		out = append(out, Display{
			ID: uint32(d.id), X: int32(d.x), Y: int32(d.y),
			Width: uint32(d.w), Height: uint32(d.h),
			Rotation: uint32(d.rot), Primary: uint32(d.primary),
			Name: C.GoString(&d.name[0]), DeviceName: C.GoString(&d.device[0]),
		})
	}
	return out
}

// Capture 是一路 Desktop Duplication 采集。
type Capture struct{}

func OpenCapture(index int) (*Capture, int, int, error) {
	var w, h C.uint
	var errbuf [256]C.char
	if C.ogv_cap_open(C.int(index), &w, &h, &errbuf[0], C.int(len(errbuf))) == 0 {
		return nil, 0, 0, fmt.Errorf("media: capture open failed: %s", C.GoString(&errbuf[0]))
	}
	return &Capture{}, int(w), int(h), nil
}

// OpenCaptureDevice selects the named DXGI output. A detached output fails
// instead of silently falling back to another screen at the same index.
func OpenCaptureDevice(device string) (*Capture, int, int, error) {
	var w, h C.uint
	var errbuf [256]C.char
	name := C.CString(device)
	defer C.free(unsafe.Pointer(name))
	if C.ogv_cap_open_device(name, &w, &h, &errbuf[0], C.int(len(errbuf))) == 0 {
		return nil, 0, 0, fmt.Errorf("media: capture open failed: %s", C.GoString(&errbuf[0]))
	}
	return &Capture{}, int(w), int(h), nil
}

// SetOutputSize requests GPU downsampling for NV12 readback and NVENC. Call
// once on the capture thread after OpenCapture or OpenCaptureDevice, before
// any acquisition or NVENC open. Skip it for native resolution. Both edges must
// be even, fit the original surface and preserve aspect (rounded down to even).
// A true result means the processor is ready. Invalid or late requests return false
// without changes. If setup or conversion fails, frames are original-size
// BGRA until reopen, even if a previous frame was downsampled.
func (c *Capture) SetOutputSize(w, h int) bool {
	return c != nil && C.ogv_cap_set_output_size(C.int64_t(w), C.int64_t(h)) == 1
}

// Next 返回原始尺寸的一帧 BGRA，不受 SetOutputSize 影响。timeout=true 表示这一轮没新帧；
// lost=true 表示需要重新打开采集（DXGI ACCESS_LOST）。
func (c *Capture) Next(timeoutMs int) (frame []byte, timeout, lost bool) {
	var p *C.uchar
	var n C.int
	r := int(C.ogv_cap_next(&p, C.int(timeoutMs), &n))
	switch {
	case r == 1:
		return C.GoBytes(unsafe.Pointer(p), n), false, false
	case r == 0:
		return nil, true, false
	case r == -1:
		return nil, false, true
	default:
		return nil, false, false
	}
}

// Frame 指向上一次采集结果的只读内部缓冲（不拷贝）；NV12 为 true 时是 NV12，
// 否则是 BGRA。指针只在下次调用前有效。
type Frame struct {
	P       unsafe.Pointer
	Len     int
	NV12    bool
	Timeout bool
	Lost    bool
}

// NextFrame 取一帧：优先走 GPU（BGRA→NV12 由 D3D11 VideoProcessor 完成），
// GPU 不可用时自动回退到 CPU BGRA 路径。
func (c *Capture) NextFrame(timeoutMs int) Frame { return c.nextFrame(timeoutMs, nil) }

func (c *Capture) nextFrame(timeoutMs int, a *C.OgvActivity) Frame {
	var p *C.uchar
	var n, nv12 C.int
	r := int(C.ogv_cap_next_activity(&p, C.int(timeoutMs), &n, &nv12, a))
	if r == 1 {
		return Frame{P: unsafe.Pointer(p), Len: int(n), NV12: nv12 != 0}
	}
	return Frame{Timeout: r == 0, Lost: r == -1}
}

// FrameActivity describes the original DXGI surface, even after SetOutputSize.
// Bounds is half-open, in unrotated surface pixels, and includes dirty rectangles
// and both ends of moves. Known=false is full priority, not a static frame.
type FrameActivity struct {
	Bounds                            [4]int32
	Width, Height                     int
	Known, NewContent, Pointer, Moved bool
	LocalInput                        bool // recent or indeterminate session input; full priority
	Identical                         bool // all visible bytes match the preceding frame in the same format (NV12 or BGRA)
}

// TinyRect is nonzero only for small, validated, noninteractive content.
func (a FrameActivity) TinyRect() [4]int32 {
	r := a.Bounds
	if !a.Known || !a.NewContent || a.Pointer || a.Moved || a.LocalInput ||
		a.Width <= 0 || a.Height <= 0 || a.Width > 1<<31-1 || a.Height > 1<<31-1 ||
		r[0] < 0 || r[1] < 0 || r[2] <= r[0] || r[3] <= r[1] || int(r[2]) > a.Width || int(r[3]) > a.Height {
		return [4]int32{}
	}
	w, h := int64(r[2]-r[0]), int64(r[3]-r[1])
	if w > C.OGV_TINY_EDGE || h > C.OGV_TINY_EDGE || w*h*C.OGV_TINY_AREA_DIVISOR > int64(a.Width)*int64(a.Height) {
		return [4]int32{}
	}
	return r
}

// NextActivityFrame enables DXGI metadata only for callers that request it.
func (c *Capture) NextActivityFrame(timeoutMs int) (Frame, FrameActivity) {
	var a C.OgvActivity
	fr := c.nextFrame(timeoutMs, &a)
	return fr, FrameActivity{
		Bounds: [4]int32{int32(a.bounds[0]), int32(a.bounds[1]), int32(a.bounds[2]), int32(a.bounds[3])},
		Width:  int(a.width), Height: int(a.height), Known: a.known != 0, NewContent: a.newContent != 0,
		Pointer: a.pointer != 0, Moved: a.moved != 0, LocalInput: a.localInput != 0, Identical: a.identical != 0,
	}
}

// NextDamageFrame reports damage in original DXGI pixels. A zero rectangle
// means full priority (unknown, moving, pointer, coalesced or large damage).
func (c *Capture) NextDamageFrame(timeoutMs int) (Frame, [4]int32) {
	var p *C.uchar
	var n, nv12 C.int
	var rect [4]C.int
	r := int(C.ogv_cap_next_damage(&p, C.int(timeoutMs), &n, &nv12, &rect[0]))
	if r == 1 {
		return Frame{P: unsafe.Pointer(p), Len: int(n), NV12: nv12 != 0}, [4]int32{int32(rect[0]), int32(rect[1]), int32(rect[2]), int32(rect[3])}
	}
	return Frame{Timeout: r == 0, Lost: r == -1}, [4]int32{}
}

// LastFrame borrows the most recent frame from this capture pipeline. Call
// only on the capture thread, after a timeout, and use it before the next
// capture call. It preserves the delivered layout (output-size NV12 or
// original-size BGRA). A new pipeline or a failed acquisition has no cache.
func (c *Capture) LastFrame() Frame {
	var p *C.uchar
	var n, nv12 C.int
	C.ogv_cap_last_frame(&p, &n, &nv12)
	return Frame{P: unsafe.Pointer(p), Len: int(n), NV12: nv12 != 0}
}

func (c *Capture) lastAcquire() uint32 { return uint32(C.ogv_cap_last_acquire()) }

func (c *Capture) Close() { C.ogv_cap_close() }

// Encoder 是 MF H264 编码器。
type Encoder struct {
	w, h, fps int
}

func OpenEncoder(w, h, fps, kbps int) (*Encoder, error) {
	return openH264(w, h, fps, kbps, 0)
}

// OpenBrowserEncoder requests Main profile for the bounded WebRTC invite stream.
func OpenBrowserEncoder(w, h, fps, kbps int) (*Encoder, error) {
	return openH264(w, h, fps, kbps, 1)
}

func openH264(w, h, fps, kbps int, browser C.int) (*Encoder, error) {
	if C.ogv_enc_open(C.uint(w), C.uint(h), C.uint(fps), C.uint(kbps), browser) == 0 {
		return nil, fmt.Errorf("media: encoder open failed (%dx%d)", w, h)
	}
	return &Encoder{w: w, h: h, fps: fps}, nil
}

// HardwareMFT reports the backend selected for this open encoder on its owner thread.
// Dedicated NVENC is a separate path in the host.
func (e *Encoder) HardwareMFT() bool { return C.ogv_enc_hardware() != 0 }

// Encode 编码一帧 BGRA，返回 NAL 数据（AVCC）与是否关键帧。
func (e *Encoder) Encode(bgra []byte) ([]byte, bool) {
	if len(bgra) == 0 {
		return nil, false
	}
	var out *C.uchar
	var n, key C.int
	C.ogv_enc_encode((*C.uchar)(unsafe.Pointer(&bgra[0])), &out, &n, &key)
	if n <= 0 || out == nil {
		return nil, false
	}
	return C.GoBytes(unsafe.Pointer(out), n), key != 0
}

// EncodeTracked submits a complete BGRA or NV12 frame. Re-offers of the same
// frozen content use the same nonzero captureSeq. outputSeq is derived from
// the emitted H.264 sample(s), not this call's argument: 0 means unproven.
// A match proves membership in the returned bytes, not decoder presentation:
// in particular, the software MFT's live receiver can retain reordered frames.
// Use on the one active encoder's owner thread; replace borrowed frames and
// do not reuse capture IDs across sources. Legacy calls keep their bitstream.
func (e *Encoder) EncodeTracked(fr Frame, captureSeq uint64) (nal []byte, key bool, outputSeq uint64) {
	if e == nil || fr.P == nil || fr.Len <= 0 || fr.Len > 1<<31-1 || fr.Timeout || fr.Lost {
		return nil, false, 0
	}
	var p *C.uchar
	var n, k, nv12 C.int
	var seq C.uint64_t
	if fr.NV12 {
		nv12 = 1
	}
	C.ogv_enc_encode_tracked((*C.uchar)(fr.P), C.int(fr.Len), nv12, C.uint64_t(captureSeq), &p, &n, &k, &seq)
	if n <= 0 || p == nil {
		return nil, false, 0
	}
	return C.GoBytes(unsafe.Pointer(p), n), k != 0, uint64(seq)
}

// EncodeNV12 直接编码 NV12 帧（GPU 转换结果），免去 CPU 色彩转换。
func (e *Encoder) EncodeNV12(p unsafe.Pointer, n int) ([]byte, bool) {
	if p == nil || n <= 0 {
		return nil, false
	}
	var out *C.uchar
	var on, key C.int
	C.ogv_enc_encode_nv12((*C.uchar)(p), C.int(n), &out, &on, &key)
	if on <= 0 || out == nil {
		return nil, false
	}
	return C.GoBytes(unsafe.Pointer(out), on), key != 0
}

func (e *Encoder) SetBitrate(kbps int) bool { return C.ogv_enc_bitrate(C.uint(kbps)) != 0 }
func (e *Encoder) ForceKeyFrame() bool      { return C.ogv_enc_force_key() != 0 }

func (e *Encoder) AVCC() []byte {
	var p *C.uchar
	var n C.int
	C.ogv_enc_avcc(&p, &n)
	if n <= 0 || p == nil {
		return nil
	}
	return C.GoBytes(unsafe.Pointer(p), n)
}

func (e *Encoder) Close() { C.ogv_enc_close() }

// Loopback 是系统声音回采（WASAPI loopback），输出 48k 立体声 int16。
type Loopback struct{}

func OpenLoopback() (*Loopback, error) {
	if C.ogv_aud_open() == 0 {
		return nil, fmt.Errorf("media: wasapi loopback open failed")
	}
	return &Loopback{}, nil
}

func (l *Loopback) Rate() int { return int(C.ogv_aud_rate()) }

// Read 读最多 frames 帧（每帧 2 声道）。
func (l *Loopback) Read(frames int) []int16 {
	buf := make([]int16, frames*2)
	n := int(C.ogv_aud_read((*C.short)(unsafe.Pointer(&buf[0])), C.int(frames), 20))
	return buf[:n*2]
}

func (l *Loopback) Close() { C.ogv_aud_close() }

// ---------------- H264 解码 ----------------
type Decoder struct{}

func OpenDecoder(w, h, fps int) (*Decoder, error) {
	if C.ogv_dec_open(C.uint(w), C.uint(h), C.uint(fps)) == 0 {
		return nil, fmt.Errorf("media: decoder open failed (%dx%d)", w, h)
	}
	return &Decoder{}, nil
}

// OpenDecoderPreferred opts into an MF/D3D11 preview only when requested.
// Like OpenDecoder, it replaces the process-wide decoder; use both on the
// same locked worker with COM/MF initialized, not from UI or other workers.
func OpenDecoderPreferred(w, h, fps int, preferD3D11 bool) (*Decoder, error) {
	if !preferD3D11 {
		return OpenDecoder(w, h, fps)
	}
	if C.ogv_dec_open_preferred(C.uint(w), C.uint(h), C.uint(fps), 1) == 0 {
		return nil, fmt.Errorf("media: decoder open failed (%dx%d)", w, h)
	}
	return &Decoder{}, nil
}

// Path reports the active decode path (not the presenter). Device setup
// alone stays pending until a decoder-owned NV12 surface is copied out.
func (d *Decoder) Path() string {
	switch C.ogv_dec_path() {
	case C.OGV_DEC_D3D11:
		return "d3d11"
	case C.OGV_DEC_SYSTEM_MEMORY:
		return "system-memory"
	default:
		return "pending"
	}
}

// TakeRecoveryRequest checks the first-output deadline and drains the
// one-shot IDR request after losing reference pictures in a device fallback.
// Call after Feed and on a worker timer, never while borrowing a frame.
func (d *Decoder) TakeRecoveryRequest() bool { return C.ogv_dec_take_recovery_request() != 0 }

// RecoveryError is non-nil only if rebuilding the system-memory MFT failed.
func (d *Decoder) RecoveryError() error {
	if hr := uint32(C.ogv_dec_recovery_hr()); hr != 0 {
		return fmt.Errorf("media: rebuilding system-memory decoder failed (HRESULT 0x%08x)", hr)
	}
	return nil
}

// Feed submits one compressed H.264 access unit.
func (d *Decoder) Feed(nal []byte) {
	if len(nal) == 0 {
		return
	}
	C.ogv_dec_feed((*C.uchar)(unsafe.Pointer(&nal[0])), C.int(len(nal)))
}

// NextRaw borrows an internal NV12 frame until Pop, Close, reopen or fallback.
func (d *Decoder) NextRaw() (unsafe.Pointer, int, int, bool) {
	p, w, h, _, ok := d.NextRawSized()
	return p, w, h, ok
}

// NextRawSized 另返回实际缓冲区长度。调用方须先验证布局及长度，
// 再读取缓冲，并在 Pop 前复制出需要跨线程或跨帧保留的数据。
func (d *Decoder) NextRawSized() (p unsafe.Pointer, width, height, byteLen int, ok bool) {
	var raw *C.uchar
	var w, h, n C.int
	if C.ogv_dec_next(&raw, &w, &h, &n) != 1 || raw == nil || n <= 0 {
		return nil, 0, 0, 0, false
	}
	return unsafe.Pointer(raw), int(w), int(h), int(n), true
}

func (d *Decoder) Pop()             { C.ogv_dec_pop() }
func (d *Decoder) Close()           { C.ogv_dec_close() }
func (d *Decoder) InCount() uint32  { return uint32(C.ogv_dec_in_count()) }
func (d *Decoder) OutCount() uint32 { return uint32(C.ogv_dec_out_count()) }
func (d *Decoder) ErrCount() uint32 { return uint32(C.ogv_dec_err_count()) }

// ---------------- 音频播放 ----------------
type Renderer struct{}

func OpenRenderer() (*Renderer, error) {
	if C.ogv_out_open() == 0 {
		return nil, fmt.Errorf("media: wasapi render open failed")
	}
	return &Renderer{}, nil
}

// Write 写入 48k 立体声 int16 样本（含双声道），按设备节奏阻塞。
func (r *Renderer) Write(pcm []int16, waitMs int) int {
	if len(pcm) == 0 {
		return 0
	}
	return int(C.ogv_out_write((*C.short)(unsafe.Pointer(&pcm[0])), C.int(len(pcm)/2), C.int(waitMs)))
}

func (r *Renderer) Close() { C.ogv_out_close() }

// ---------------- AAC 音频编解码（ADTS） ----------------

// AudioEncoder 把 48kHz 立体声 PCM16 压成 AAC-ADTS，目标码率由 kbps 指定。
type AudioEncoder struct {
	open bool
	out  []byte
}

func OpenAudioEncoder(kbps int) (*AudioEncoder, error) {
	if C.ogv_aenc_open(C.int(kbps)) == 0 {
		return nil, fmt.Errorf("AAC 编码器不可用")
	}
	return &AudioEncoder{open: true}, nil
}

// Encode 送入一段交错 PCM（每帧 2 个 int16），返回本次可发送的 ADTS 字节（可能为空）。
func (e *AudioEncoder) Encode(pcm []int16) []byte {
	if !e.open || len(pcm) < 2 {
		return nil
	}
	var out *C.uchar
	var n C.int
	C.ogv_aenc_encode((*C.short)(unsafe.Pointer(&pcm[0])), C.int(len(pcm)/2), &out, &n)
	if n <= 0 || out == nil {
		return nil
	}
	src := unsafe.Slice((*byte)(unsafe.Pointer(out)), int(n))
	e.out = append(e.out[:0], src...)
	return e.out
}

func (e *AudioEncoder) Close() {
	if e.open {
		C.ogv_aenc_close()
		e.open = false
	}
}

// AudioDecoder 解码 AAC-ADTS，输出 48kHz 立体声 PCM16。
type AudioDecoder struct {
	open bool
	pcm  []int16
}

func OpenAudioDecoder() (*AudioDecoder, error) {
	if C.ogv_adec_open() == 0 {
		return nil, fmt.Errorf("AAC 解码器不可用")
	}
	return &AudioDecoder{open: true}, nil
}

func (d *AudioDecoder) Decode(adts []byte) []int16 {
	if !d.open || len(adts) == 0 {
		return nil
	}
	var pcm *C.short
	var n C.int
	C.ogv_adec_decode((*C.uchar)(unsafe.Pointer(&adts[0])), C.int(len(adts)), &pcm, &n)
	if n <= 0 || pcm == nil {
		return nil
	}
	src := unsafe.Slice((*int16)(unsafe.Pointer(pcm)), int(n))
	d.pcm = append(d.pcm[:0], src...)
	return d.pcm
}

func (d *AudioDecoder) Close() {
	if d.open {
		C.ogv_adec_close()
		d.open = false
	}
}

// ---------------- NV12 绘制 ----------------
func Blit(hwnd uintptr, p unsafe.Pointer, w, h int) bool {
	return C.ogv_blit(C.uintptr_t(hwnd), (*C.uchar)(p), C.int(w), C.int(h)) != 0
}

func BlitClose() { C.ogv_blit_close() }

// GpuInit 建立 D3D11 交换链（topInset 为顶部工具条高度，视频画在其下方）。
func GpuInit(hwnd uintptr, topInset int) bool {
	return C.ogv_gpu_init(C.uintptr_t(hwnd), C.int(topInset)) != 0
}

// GpuDraw 上传 NV12 双平面并呈现一帧。
func GpuDraw(p unsafe.Pointer, w, h int) bool {
	return C.ogv_gpu_draw((*C.uchar)(p), C.int(w), C.int(h)) != 0
}

func GpuClose() { C.ogv_gpu_close() }

// ---------------- NVENC（零拷贝硬件编码） ----------------
// 与 UU 一致：nvEncodeAPI64.dll 运行期装载，输入是采集侧那块常驻 NV12 纹理，
// 每帧只在显存里 Map/Encode/Unmap，只把码流读回内存。

// NvencOpen 用当前采集的 NV12 纹理初始化 NVENC。调用前必须已经走通 GPU 路径
// （Capture.NextFrame 返回 NV12=true）。
func NvencOpen(fps, kbps int) bool {
	return C.ogv_nvenc_open(C.uint(fps), C.uint(kbps)) == 1
}

func NvencOpenFormat(fps, kbps int, codec byte) bool {
	return C.ogv_nvenc_open_format(C.uint(fps), C.uint(kbps), C.int(codec)) == 1
}
func OpenModernDecoder(w, h, fps int, prefer bool, codec byte) (*Decoder, error) {
	gpu := C.int(0)
	if prefer {
		gpu = 1
	}
	if (codec != 1 && codec != 2) || C.ogv_dec_format(C.uint(w), C.uint(h), C.uint(fps), gpu, C.int(codec)) == 0 {
		return nil, fmt.Errorf("decoder %d unavailable", codec)
	}
	return &Decoder{}, nil
}

// NvencReady 报告 NVENC 会话是否可用。
func NvencReady() bool { return C.ogv_nvenc_ready() == 1 }

// NvencErr 返回最近一次 NVENC 失败原因（用于日志与回退判定）。
func NvencErr() string { return C.GoString(C.ogv_nvenc_err()) }

// NvencBitrate 运行期改码率（对应 NV_ENC_RECONFIGURE_PARAMS）。
func NvencBitrate(kbps int) bool { return C.ogv_nvenc_bitrate(C.uint(kbps)) == 1 }

// NvencEncode returns the existing Annex-B stream, key flag, and status:
// 1=output, 0=need more input, -1=failure (use the existing fallback).
func NvencEncode(forceIDR bool) ([]byte, bool, int) {
	nal, key, status, _ := NvencEncodeTracked(forceIDR, 0)
	return nal, key, status
}

// NvencEncodeTracked submits the current committed NV12 capture texture; on
// timeout LastFrame may be re-offered with its original captureSeq. Unknown,
// evicted and pre-reset output timestamps are returned as zero.
func NvencEncodeTracked(forceIDR bool, captureSeq uint64) (nal []byte, key bool, status int, outputSeq uint64) {
	fi := C.int(0)
	if forceIDR {
		fi = 1
	}
	var p *C.uchar
	var n C.int
	var seq C.uint64_t
	r := int(C.ogv_nvenc_encode_tracked(fi, C.uint64_t(captureSeq), &p, &n, &seq))
	key = C.ogv_nvenc_got_idr() == 1
	if r == 1 && n > 0 && p != nil {
		return C.GoBytes(unsafe.Pointer(p), n), key, r, uint64(seq)
	}
	return nil, key, r, 0
}

// NvencClose 释放编码会话（采集关闭前必须先调用：输入纹理将失效）。
func NvencClose() { C.ogv_nvenc_close() }

// Pending 返回解码器里尚未取走的帧数。
func (d *Decoder) Pending() int { return int(C.ogv_dec_pending()) }

func DesktopDecoderMask() byte {
	return desktopDecoderMask(0)
}

// The public controller only offers a modern codec when a device-backed
// transform opened. This is not proof of output; keep the runtime watchdog.
func PublicDecoderMask() byte {
	return desktopDecoderMask(1)
}

func desktopDecoderMask(requireDevice C.int) byte {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	end, err := OpenCOM()
	if err != nil {
		return 0
	}
	defer end()
	if StartFoundation() != nil {
		return 0
	}
	defer StopFoundation()
	return byte(C.ogv_decoder_mask(requireDevice))
}

func (d *Decoder) ShareFrames(enable bool) {
	if enable {
		C.ogv_dec_share(1)
	} else {
		C.ogv_dec_share(0)
	}
}
func (d *Decoder) TakeTexture() (uintptr, uint64, int, int) {
	var w, h C.int
	var id C.uint64_t
	handle := C.ogv_dec_texture(&w, &h, &id)
	return uintptr(handle), uint64(id), int(w), int(h)
}
