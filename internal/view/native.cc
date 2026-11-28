
// OpenGV 客户端窗口层：Win32 窗口 + 消息泵 + Raw Input 相对鼠标 + 捕获/裁剪。
#define WIN32_LEAN_AND_MEAN
#include <math.h>
#include <windows.h>
#include <stdio.h>
#include <wchar.h>
#include <stdint.h>
#include <string.h>
#include <stdlib.h>

#define GET_X_LPARAM_(lp) ((int)(short)LOWORD(lp))
#define GET_Y_LPARAM_(lp) ((int)(short)HIWORD(lp))

typedef struct { int kind; int a, b, c, d; } OgvEvent;

enum {
    EV_CLOSE = 1, EV_FOCUS_LOST = 2, EV_MOUSE_MOVE = 3, EV_BUTTON = 4,
    EV_WHEEL = 5, EV_MOUSE_RAW = 6, EV_RAW_BUTTON = 7, EV_KEY = 8
};

static OgvEvent gQ[1024];
static int gQHead = 0, gQTail = 0;
static int gCaptured = 0;
static int gNoCursor = 0;

static void push(int kind, int a, int b, int c, int d) {
    int next = (gQTail + 1) % 1024;
    if (next == gQHead) return;  // 队列满则丢弃
    gQ[gQTail].kind = kind; gQ[gQTail].a = a; gQ[gQTail].b = b;
    gQ[gQTail].c = c; gQ[gQTail].d = d;
    gQTail = next;
}

static void apply_capture(HWND h, int on) {
    if (on && !gCaptured) {
        gCaptured = 1;
        SetCapture(h);
        if (!gNoCursor) { while (ShowCursor(FALSE) >= 0) {} gNoCursor = 1; }
        RECT rc; GetClientRect(h, &rc);
        POINT tl = { rc.left, rc.top }, br = { rc.right, rc.bottom };
        ClientToScreen(h, &tl); ClientToScreen(h, &br);
        RECT clip = { tl.x, tl.y, br.x, br.y };
        if (!getenv("OGV_NOCLIP")) ClipCursor(&clip);
    } else if (!on && gCaptured) {
        gCaptured = 0;
        ReleaseCapture();
        if (gNoCursor) { while (ShowCursor(TRUE) < 0) {} gNoCursor = 0; }
        ClipCursor(NULL);
    }
}

static void fs_hover_check(int y);

static void ball_on_activity(void);
static LRESULT CALLBACK WndProc(HWND h, UINT msg, WPARAM wp, LPARAM lp) {
    if ((msg == WM_LBUTTONDOWN || msg == WM_RBUTTONDOWN || msg == WM_MBUTTONDOWN) && GetFocus() != h) {
        SetFocus(h);
    }
    switch (msg) {
    case WM_CLOSE:
        push(EV_CLOSE, 0, 0, 0, 0);
        return 0;
    case WM_DESTROY:
        push(EV_CLOSE, 0, 0, 0, 0);
        return 0;
    case WM_KILLFOCUS:
        push(EV_FOCUS_LOST, 0, 0, 0, 0);
        return 0;
    case WM_MOUSEMOVE: {
        int my = (int)(short)HIWORD(lp);
        fs_hover_check(my);
        ball_on_activity();
        if (!gCaptured) push(EV_MOUSE_MOVE, (int)(short)LOWORD(lp), my, 0, 0);
        return 0;
    }
    case WM_LBUTTONDOWN: case WM_LBUTTONUP:
    case WM_RBUTTONDOWN: case WM_RBUTTONUP:
    case WM_MBUTTONDOWN: case WM_MBUTTONUP:
        if (!gCaptured) {
            int btn = (msg == WM_LBUTTONDOWN || msg == WM_LBUTTONUP) ? 0
                    : (msg == WM_RBUTTONDOWN || msg == WM_RBUTTONUP) ? 1 : 2;
            int down = (msg == WM_LBUTTONDOWN || msg == WM_RBUTTONDOWN || msg == WM_MBUTTONDOWN) ? 1 : 0;
            push(EV_BUTTON, btn, down, (int)(short)LOWORD(lp), (int)(short)HIWORD(lp));
        }
        return 0;
    case WM_XBUTTONDOWN: case WM_XBUTTONUP: {
        if (!gCaptured) {
            int btn = (HIWORD(wp) == XBUTTON1) ? 3 : 4;
            int down = (msg == WM_XBUTTONDOWN) ? 1 : 0;
            push(EV_BUTTON, btn, down, 0, 0);
        }
        return TRUE;
    }
    case WM_MOUSEWHEEL:
        push(EV_WHEEL, (int)(short)HIWORD(wp), 0, 0, 0);
        return 0;
    case WM_INPUT: {
        {
            static int dbgIn = 0;
            ++dbgIn;
            if (dbgIn <= 12 || (gCaptured && dbgIn <= 412)) {
                HRAWINPUT hri = (HRAWINPUT)lp;
                UINT sz = sizeof(RAWINPUT);
                RAWINPUT rr;
                GetRawInputData(hri, RID_INPUT, &rr, &sz, sizeof(RAWINPUTHEADER));
                FILE* f = fopen("E:/Project/OpenGV-go/bin/rawinput.log", "a");
                if (f) { fprintf(f, "WM_INPUT#%d captured=%d dx=%d dy=%d flags=0x%x\n", dbgIn, gCaptured, (int)rr.data.mouse.lLastX, (int)rr.data.mouse.lLastY, (unsigned)rr.data.mouse.usFlags); fclose(f); }
            }
        }
        if (!gCaptured) break;
        HRAWINPUT ri = (HRAWINPUT)lp;
        UINT size = 0;
        if (GetRawInputData(ri, RID_INPUT, NULL, &size, sizeof(RAWINPUTHEADER)) != 0) return 0;
        if (size > sizeof(RAWINPUT)) return 0;
        RAWINPUT raw;
        if (GetRawInputData(ri, RID_INPUT, &raw, &size, sizeof(RAWINPUTHEADER)) != size) return 0;
        if (raw.header.dwType != RIM_TYPEMOUSE) return 0;
        const RAWMOUSE& m = raw.data.mouse;
        if (m.lLastX != 0 || m.lLastY != 0) push(EV_MOUSE_RAW, m.lLastX, m.lLastY, 0, 0);
        USHORT f = m.usButtonFlags;
        static const struct { USHORT f; int btn; } map[] = {
            { RI_MOUSE_LEFT_BUTTON_DOWN, 0 }, { RI_MOUSE_LEFT_BUTTON_UP, 0 },
            { RI_MOUSE_RIGHT_BUTTON_DOWN, 1 }, { RI_MOUSE_RIGHT_BUTTON_UP, 1 },
            { RI_MOUSE_MIDDLE_BUTTON_DOWN, 2 }, { RI_MOUSE_MIDDLE_BUTTON_UP, 2 },
            { RI_MOUSE_BUTTON_4_DOWN, 3 }, { RI_MOUSE_BUTTON_4_UP, 3 },
            { RI_MOUSE_BUTTON_5_DOWN, 4 }, { RI_MOUSE_BUTTON_5_UP, 4 },
        };
        for (int i = 0; i < (int)(sizeof(map) / sizeof(map[0])); ++i) {
            if (f & map[i].f) {
                const USHORT downs[] = { RI_MOUSE_LEFT_BUTTON_DOWN, RI_MOUSE_RIGHT_BUTTON_DOWN,
                                         RI_MOUSE_MIDDLE_BUTTON_DOWN, RI_MOUSE_BUTTON_4_DOWN,
                                         RI_MOUSE_BUTTON_5_DOWN };
                int down = 0;
                for (int k = 0; k < 5; ++k) if (map[i].f == downs[k]) down = 1;
                push(EV_RAW_BUTTON, map[i].btn, down, 0, 0);
            }
        }
        if (f & RI_MOUSE_WHEEL) {
            push(EV_WHEEL, (int)(short)m.usButtonData, 0, 0, 0);
        }
        return 0;
    }
    case WM_KEYDOWN: case WM_KEYUP: case WM_SYSKEYDOWN: case WM_SYSKEYUP: {
        int down = (msg == WM_KEYDOWN || msg == WM_SYSKEYDOWN) ? 1 : 0;
        int scan = (int)((lp >> 16) & 0xff);
        int ext = (lp & (1 << 24)) ? 1 : 0;
        push(EV_KEY, (int)wp, scan, down, ext);
        return 0;
    }
    case WM_PAINT: {
        PAINTSTRUCT ps;
        BeginPaint(h, &ps);
        EndPaint(h, &ps);
        return 0;
    }
    }
    return DefWindowProcW(h, msg, wp, lp);
}


// ---------------- 现代化界面：无边框主窗口 + 自绘工具条 + 视频子窗口 ----------------
enum { EV_UI = 9 };

#define UI_Q_YUANHUA  1001
#define UI_Q_CHAOQING 1002
#define UI_Q_GAOQING  1003
#define UI_Q_LIUSHUI  1004
#define UI_FULLSCREEN 1010
#define UI_PRIVACY    1011
#define UI_DISCONNECT 1012
#define UI_CAPTURE    1013
#define UI_SWITCH     1014
#define UI_MIN        1020
#define UI_CLOSE      1021
#define UI_MAX        1022
#define UI_CC         1023   // 控制中心
#define UI_MIC        1024   // 麦克风
#define UI_ADDTAB     1025   // 多屏加号（一期禁用）
#define UI_TAB0       1030   // 显示屏页签（+0..7）
#define UI_SIGNAL     1026   // 信号图标：点击弹出连接信息浮窗

static HWND gMain = 0, gVideo = 0, gTop = 0, gBot = 0, gHome = 0;
static int gPage = 0;            // 0=首页 1=会话
static wchar_t gInfo[256] = L"\u672a\u8fde\u63a5";
static wchar_t gStatL[300] = L"";
static wchar_t gStatR[300] = L"";
static int gQuality = 1, gPrivacyOn = 0, gCaptureOn = 0, gFullscreen = 0;
static int gFsBar = 0;           // 全屏时顶部工具条是否临时显示
static RECT gFsPrev = {0, 0, 0, 0};
// 窗口锁定比例：首页 920:680（1:1 复刻界面逻辑坐标），会话为远端分辨率。
// gAspectBar 是会话页工具条+状态条的固定物理高度，不参与画面比例计算。
static int gAspectW = 920, gAspectH = 680, gAspectBar = 0;
static double aspect_ratio(void) {
    return (gAspectW > 0 && gAspectH > 0) ? (double)gAspectW / (double)gAspectH : 920.0 / 680.0;
}
static HFONT gFont = 0, gFontB = 0, gFontS = 0;
static int gHover = 0;

static const wchar_t* kMainClass = L"OgvMainFrame";
static const wchar_t* kVideoClass = L"OgvVideoPane";
static const wchar_t* kTopClass = L"OgvTopBar";
static const wchar_t* kBotClass = L"OgvBotBar";
static const wchar_t* kHomeClass = L"OgvHome";

typedef struct { int id; const wchar_t* text; RECT rc; } UiBtn;
static UiBtn gBtns[16];
static int gBtnN = 0;
static RECT gSigRc = { 0, 0, 0, 0 };   // 信号图标+时长命中区（draw_topbar_bar 每帧更新）

#define UC_BG       RGB(0xFF, 0xFF, 0xFF)
#define UC_SIDE     RGB(0xF0, 0xF5, 0xF8)
#define UC_LINE     RGB(0xE5, 0xE7, 0xE9)
#define UC_CARDLINE RGB(0xED, 0xEF, 0xF2)
#define UC_TXT      RGB(0x1F, 0x23, 0x29)
#define UC_TXT2     RGB(0x8A, 0x8F, 0x99)
#define UC_TXT3     RGB(0xAF, 0xB4, 0xBE)
#define UC_BLUE     RGB(0x34, 0x83, 0xFB)
#define UC_BLUED    RGB(0x2D, 0x6B, 0xFF)
#define UC_HOVER    RGB(0xEA, 0xF0, 0xF8)
#define UC_SEL      RGB(0xE4, 0xEA, 0xF2)
#define UC_FIELD    RGB(0xF6, 0xF8, 0xFB)

static HFONT gFontH = NULL;   // 28px 页面标题
static HFONT gFontM = NULL;   // 15px 正文（导航/设备名）

static void ensure_fonts(void) {
    if (gFont) return;
    // 150% DPI（144dpi）：14px 逻辑 = 21px 物理，与 UU 远程真机截图 1:1 对齐
    gFont = CreateFontW(-13, 0, 0, 0, FW_NORMAL, 0, 0, 0, DEFAULT_CHARSET, 0, 0,
                        CLEARTYPE_QUALITY, 0, L"Microsoft YaHei UI");
    gFontB = CreateFontW(-17, 0, 0, 0, FW_SEMIBOLD, 0, 0, 0, DEFAULT_CHARSET, 0, 0,
                         CLEARTYPE_QUALITY, 0, L"Microsoft YaHei UI");
    gFontS = CreateFontW(-11, 0, 0, 0, FW_NORMAL, 0, 0, 0, DEFAULT_CHARSET, 0, 0,
                         CLEARTYPE_QUALITY, 0, L"Microsoft YaHei UI");
    gFontH = CreateFontW(-16, 0, 0, 0, FW_SEMIBOLD, 0, 0, 0, DEFAULT_CHARSET, 0, 0,
                         CLEARTYPE_QUALITY, 0, L"Microsoft YaHei UI");
    gFontM = CreateFontW(-14, 0, 0, 0, FW_NORMAL, 0, 0, 0, DEFAULT_CHARSET, 0, 0,
                         CLEARTYPE_QUALITY, 0, L"Microsoft YaHei UI");
}

static void fill_rect(HDC dc, RECT r, COLORREF c) {
    HBRUSH b = CreateSolidBrush(c);
    FillRect(dc, &r, b);
    DeleteObject(b);
}

static void draw_text(HDC dc, RECT r, const wchar_t* s, COLORREF c, HFONT f, UINT fmt) {
    HGDIOBJ old = SelectObject(dc, f);
    SetTextColor(dc, c);
    SetBkMode(dc, TRANSPARENT);
    DrawTextW(dc, s, -1, &r, fmt | DT_SINGLELINE | DT_VCENTER);
    SelectObject(dc, old);
}

// Connection rows use separate clipping rectangles so long values never cover their labels.
static void draw_info_columns(HDC dc, RECT row, const wchar_t* label, const wchar_t* value,
                              COLORREF labelColor, COLORREF valueColor) {
    RECT left = row, right = row;
    const LONG split = row.left + (row.right - row.left) * 2 / 5;
    left.right = split;
    right.left = split + 6;
    const UINT flags = DT_END_ELLIPSIS | DT_NOPREFIX;
    draw_text(dc, left, label, labelColor, gFontS, DT_LEFT | flags);
    draw_text(dc, right, value, valueColor, gFontS, DT_RIGHT | flags);
}

// 顶部工具条布局：右侧按钮从右往左排
static void round_rect(HDC dc, RECT r, int rad, COLORREF fill, COLORREF border);

// ---------------- UU 风格会话标题栏（60px，参照 docs/re/video-window-ui.md） ----------------
static DWORD gSessStart = 0;         // 会话开始时刻（GetTickCount），首页时清零
static int   gMaximized = 0;

// 线绘小图标：min / max / restore / close / plus / mic / monitor / 信号格
static void uu_line(HDC dc, int x0, int y0, int x1, int y1, COLORREF c, int wdt) {
    HPEN p = CreatePen(PS_SOLID, wdt, c), op = (HPEN)SelectObject(dc, p);
    MoveToEx(dc, x0, y0, NULL); LineTo(dc, x1, y1);
    SelectObject(dc, op); DeleteObject(p);
}
static void uu_ic_min(HDC dc, RECT r, COLORREF c) {
    int y = (r.top + r.bottom) / 2 + 5, cx = (r.left + r.right) / 2;
    uu_line(dc, cx - 5, y, cx + 5, y, c, 1);
}
static void uu_ic_max(HDC dc, RECT r, COLORREF c, int restore) {
    int cx = (r.left + r.right) / 2, cy = (r.top + r.bottom) / 2;
    HPEN p = CreatePen(PS_SOLID, 1, c), op = (HPEN)SelectObject(dc, p);
    HBRUSH nb = (HBRUSH)GetStockObject(NULL_BRUSH), ob = (HBRUSH)SelectObject(dc, nb);
    if (restore) {
        Rectangle(dc, cx - 6, cy - 3, cx + 3, cy + 6);
        MoveToEx(dc, cx - 3, cy - 6, NULL); LineTo(dc, cx + 6, cy - 6); LineTo(dc, cx + 6, cy + 3);
    } else {
        Rectangle(dc, cx - 5, cy - 5, cx + 5, cy + 6);
    }
    SelectObject(dc, ob); SelectObject(dc, op); DeleteObject(p);
}
static void uu_ic_close(HDC dc, RECT r, COLORREF c) {
    int cx = (r.left + r.right) / 2, cy = (r.top + r.bottom) / 2;
    uu_line(dc, cx - 5, cy - 5, cx + 5, cy + 5, c, 1);
    uu_line(dc, cx - 5, cy + 5, cx + 5, cy - 5, c, 1);
}
static void uu_ic_plus(HDC dc, RECT r, COLORREF c) {
    int cx = (r.left + r.right) / 2, cy = (r.top + r.bottom) / 2;
    uu_line(dc, cx - 5, cy, cx + 5, cy, c, 1);
    uu_line(dc, cx, cy - 5, cx, cy + 5, c, 1);
}
static void uu_ic_mic(HDC dc, RECT r, COLORREF c) {
    int cx = (r.left + r.right) / 2, cy = (r.top + r.bottom) / 2;
    HPEN p = CreatePen(PS_SOLID, 1, c), op = (HPEN)SelectObject(dc, p);
    HBRUSH nb = (HBRUSH)GetStockObject(NULL_BRUSH), ob = (HBRUSH)SelectObject(dc, nb);
    RoundRect(dc, cx - 3, cy - 8, cx + 3, cy + 1, 6, 6);
    Arc(dc, cx - 6, cy - 5, cx + 6, cy + 6, cx - 6, cy, cx + 6, cy);
    MoveToEx(dc, cx, cy + 6, NULL); LineTo(dc, cx, cy + 9);
    SelectObject(dc, ob); SelectObject(dc, op); DeleteObject(p);
}
static void uu_ic_monitor(HDC dc, int x, int y, COLORREF c) {
    HPEN p = CreatePen(PS_SOLID, 1, c), op = (HPEN)SelectObject(dc, p);
    HBRUSH nb = (HBRUSH)GetStockObject(NULL_BRUSH), ob = (HBRUSH)SelectObject(dc, nb);
    RoundRect(dc, x - 7, y - 6, x + 7, y + 3, 2, 2);
    MoveToEx(dc, x, y + 3, NULL); LineTo(dc, x, y + 6);
    MoveToEx(dc, x - 4, y + 6, NULL); LineTo(dc, x + 4, y + 6);
    SelectObject(dc, ob); SelectObject(dc, op); DeleteObject(p);
}
static void uu_ic_signal(HDC dc, int x, int y, int level) {
    for (int i = 0; i < 4; i++) {
        RECT b = { x + i * 6, y + 12 - (i + 1) * 3, x + i * 6 + 4, y + 12 };
        fill_rect(dc, b, i < level ? RGB(0x2E, 0xC0, 0x6A) : RGB(0xD8, 0xDC, 0xE2));
    }
}

// 布局：右起 close/max/min、控制中心、麦克风、时长、信号；左起 logo、设备名、显示屏页签、加号
// UU 风格标题栏 v2（像素级：bar #D7DCE0、白页签、右侧 68px 按钮）
static wchar_t gPeerName[128] = L"";
static wchar_t gPeerMon[64]   = L"";

static void uu_ic_shield(HDC dc, int cx, int cy, COLORREF c) {
    POINT p[6] = { {cx, cy - 7}, {cx + 6, cy - 4}, {cx + 6, cy + 1}, {cx, cy + 7}, {cx - 6, cy + 1}, {cx - 6, cy - 4} };
    HBRUSH br = CreateSolidBrush(c), ob = (HBRUSH)SelectObject(dc, br);
    HPEN pn = CreatePen(PS_SOLID, 1, c), op = (HPEN)SelectObject(dc, pn);
    Polygon(dc, p, 6);
    SelectObject(dc, op); SelectObject(dc, ob);
    DeleteObject(pn); DeleteObject(br);
    uu_line(dc, cx - 3, cy - 1, cx - 1, cy + 2, RGB(0xFF, 0xFF, 0xFF), 1);
    uu_line(dc, cx - 1, cy + 2, cx + 3, cy - 3, RGB(0xFF, 0xFF, 0xFF), 1);
}

static void topbar_layout(int w) {
    gBtnN = 0;
    int right = w;
    int ids[3] = { UI_CLOSE, UI_MAX, UI_MIN };
    for (int i = 0; i < 3; i++) {
        UiBtn* b = &gBtns[gBtnN++];
        b->id = ids[i]; b->text = L"";
        b->rc.right = right; b->rc.left = right - 68;
        b->rc.top = 0; b->rc.bottom = 60;
        right = b->rc.left;
    }
    right -= 8;
    {   UiBtn* b = &gBtns[gBtnN++];
        b->id = UI_CC; b->text = L"\u63a7\u5236\u4e2d\u5fc3";
        b->rc.right = right; b->rc.left = right - 118;
        b->rc.top = 11; b->rc.bottom = 49;
        right = b->rc.left - 8;
    }
    {   UiBtn* b = &gBtns[gBtnN++];
        b->id = UI_MIC; b->text = L"";
        b->rc.right = right; b->rc.left = right - 46;
        b->rc.top = 0; b->rc.bottom = 60;
    }
}

static void draw_topbar_bar(HDC dc, int w, int h) {
    const COLORREF BAR = RGB(0xD7, 0xDC, 0xE0), LINE = RGB(0xBF, 0xC6, 0xCC),
                   TXT = RGB(0x1F, 0x23, 0x29), SUB = RGB(0x5A, 0x5F, 0x66),
                   GLY = RGB(0x3F, 0x46, 0x4D), HOV = RGB(0xC9, 0xD0, 0xD6),
                   GRN = RGB(0x2E, 0xC0, 0x6A), RED = RGB(0xE8, 0x11, 0x2C),
                   BLU = RGB(0x2D, 0x6B, 0xFF);
    RECT all = { 0, 0, w, h };
    fill_rect(dc, all, BAR);
    RECT ln = { 0, h - 1, w, h };
    fill_rect(dc, ln, LINE);
    ensure_fonts();

    RECT logo = { 16, 16, 44, 44 };
    round_rect(dc, logo, 7, BLU, BLU);

    wchar_t name[160];
    if (gPeerName[0]) lstrcpynW(name, gPeerName, 160);
    else {
        lstrcpynW(name, gInfo, 160);
        wchar_t* cut = wcspbrk(name, L" \u00b7|");
        if (cut) *cut = 0;
        if (!name[0]) lstrcpynW(name, L"\u8fdc\u7a0b\u684c\u9762", 160);
    }
    RECT nm2 = { 0, 0, 10, 10 };
    HGDIOBJ of = SelectObject(dc, gFontB);
    DrawTextW(dc, name, -1, &nm2, DT_CALCRECT | DT_SINGLELINE);
    SelectObject(dc, of);
    int nameW = nm2.right - nm2.left; if (nameW > 300) nameW = 300;
    RECT nm3 = { 58, 0, 58 + nameW + 4, h };
    draw_text(dc, nm3, name, TXT, gFontB, DT_LEFT);
    uu_ic_shield(dc, 58 + nameW + 18, 30, GRN);

    wchar_t tabTxt[160];
    if (gPeerMon[0]) {
        lstrcpyW(tabTxt, L"\u663e\u793a\u5c4f 1\uff08");
        lstrcatW(tabTxt, gPeerMon);
        lstrcatW(tabTxt, L"\uff09");
    } else {
        lstrcpynW(tabTxt, L"\u663e\u793a\u5c4f 1", 160);
    }
    RECT tc = { 0, 0, 10, 10 };
    of = SelectObject(dc, gFont);
    DrawTextW(dc, tabTxt, -1, &tc, DT_CALCRECT | DT_SINGLELINE);
    SelectObject(dc, of);
    int tabW = tc.right - tc.left;
    int tabX = 58 + nameW + 40;
    RECT tab = { tabX, 11, tabX + tabW + 62, 49 };
    round_rect(dc, tab, 9, RGB(0xFF, 0xFF, 0xFF), RGB(0xFF, 0xFF, 0xFF));
    uu_ic_monitor(dc, tab.left + 22, 30, GLY);
    RECT tt = { tab.left + 42, 11, tab.right - 10, 49 };
    draw_text(dc, tt, tabTxt, TXT, gFont, DT_LEFT);
    RECT plus = { tab.right + 10, 19, tab.right + 34, 43 };
    uu_ic_plus(dc, plus, GLY);

    int sigX = plus.right + 16;
    uu_ic_signal(dc, sigX, 22, 4);
    gSigRc.left = sigX - 10; gSigRc.top = 10; gSigRc.right = sigX + 122; gSigRc.bottom = 50;
    wchar_t dur[32] = L"00:00:00";
    if (gSessStart) {
        DWORD el = GetTickCount() - gSessStart;
        if (el > 99ul * 3600ul * 1000ul) { gSessStart = GetTickCount(); el = 0; }
        DWORD sec = el / 1000;
        wsprintfW(dur, L"%02d:%02d:%02d", sec / 3600, (sec / 60) % 60, sec % 60);
    }
    RECT dr = { sigX + 30, 0, sigX + 122, h };
    draw_text(dc, dr, dur, SUB, gFontS, DT_LEFT);

    topbar_layout(w);
    // 左区元素在 layout 重置 gBtnN 之后追加（此前先追加再被重置，页签/加号命中一直是死的）
    {   UiBtn* tb = &gBtns[gBtnN++]; tb->id = UI_TAB0; tb->text = L""; tb->rc = tab;
        UiBtn* pb = &gBtns[gBtnN++]; pb->id = UI_ADDTAB; pb->text = L""; pb->rc = plus;
        if (gSigRc.right > gSigRc.left) { UiBtn* sb = &gBtns[gBtnN++]; sb->id = UI_SIGNAL; sb->text = L""; sb->rc = gSigRc; } }
    for (int i = 0; i < gBtnN; i++) {
        UiBtn* b = &gBtns[i];
        if (b->id == UI_ADDTAB || b->id == UI_TAB0 || b->id == UI_SIGNAL) continue;
        int hov = (gHover == b->id);
        if (b->id == UI_CLOSE) {
            if (hov) fill_rect(dc, b->rc, RED);
            uu_ic_close(dc, b->rc, hov ? RGB(0xFF, 0xFF, 0xFF) : GLY);
        } else if (b->id == UI_MAX) {
            if (hov) fill_rect(dc, b->rc, HOV);
            uu_ic_max(dc, b->rc, hov ? TXT : GLY, gMaximized);
        } else if (b->id == UI_MIN) {
            if (hov) fill_rect(dc, b->rc, HOV);
            uu_ic_min(dc, b->rc, hov ? TXT : GLY);
        } else if (b->id == UI_MIC) {
            if (hov) fill_rect(dc, b->rc, HOV);
            uu_ic_mic(dc, b->rc, hov ? TXT : GLY);
            int cx = (b->rc.left + b->rc.right) / 2, cy = 30;
            uu_line(dc, cx - 7, cy + 8, cx + 7, cy - 8, hov ? TXT : GLY, 1);
        } else if (b->id == UI_CC) {
            if (hov) round_rect(dc, b->rc, 8, RGB(0xFF, 0xFF, 0xFF), RGB(0xFF, 0xFF, 0xFF));
            int cx = b->rc.left + 20, cy = 30;
            for (int k = 0; k < 3; k++) uu_line(dc, cx - 6, cy - 4 + k * 4, cx + 6, cy - 4 + k * 4, GLY, 1);
            RECT ct = { b->rc.left + 34, b->rc.top, b->rc.right - 4, b->rc.bottom };
            draw_text(dc, ct, b->text, TXT, gFont, DT_LEFT);
        }
    }
}

// ---------------- 控制中心弹窗（UU：独立顶层小窗，非内联菜单） ----------------
static void vlog(const char* what);
static const wchar_t* kCCClass = L"OgvCCPane";
static const wchar_t* kInfoClass = L"OgvInfoPane";
static HWND gInfoPane = 0;
static const wchar_t* kBallClass = L"OgvStatBall";
static HWND gBall = 0;
static wchar_t gBallText[1024] = L"";
static HWND gCC = 0;
static int gCCHover = 0;
#define CC_ROWS 24
static int gCCRowN = 0;   // cc_layout 实际填充的行数（绘制/命中只遍历它）
static struct { int id; const wchar_t* text; RECT rc; int kind; } gCCItems[CC_ROWS];
// kind: 0=普通行 1=画质行 2=分隔 3=标题 4=危险行 5=连接信息行(label|value)
static wchar_t gCCInfo[6][160] = { {0} };
static int gCCInfoN = 0;
static int gCCHeight = 400;

static void cc_layout(void) {
    int y = 10, x0 = 10, x1 = 230, n = 0;
    gCCItems[n++] = (__typeof__(gCCItems[0])){ 0, L"\u753b\u8d28", {x0, y, x1, y + 24}, 3 }; y += 28;
    const wchar_t* q[4] = { L"\u539f\u753b 30M", L"\u8d85\u6e05 14M", L"\u9ad8\u6e05 8M", L"\u6d41\u7545 4M" };
    int qid[4] = { UI_Q_YUANHUA, UI_Q_CHAOQING, UI_Q_GAOQING, UI_Q_LIUSHUI };
    for (int i = 0; i < 4; i++) { gCCItems[n++] = (__typeof__(gCCItems[0])){ qid[i], q[i], {x0, y, x1, y + 32}, 1 }; y += 34; }
    gCCItems[n++] = (__typeof__(gCCItems[0])){ 0, L"", {x0, y + 3, x1, y + 4}, 2 }; y += 12;
    gCCItems[n++] = (__typeof__(gCCItems[0])){ UI_FULLSCREEN, L"\u5168\u5c4f", {x0, y, x1, y + 32}, 0 }; y += 34;
    gCCItems[n++] = (__typeof__(gCCItems[0])){ UI_SWITCH, L"\u5207\u6362\u5c4f\u5e55", {x0, y, x1, y + 32}, 0 }; y += 34;
    gCCItems[n++] = (__typeof__(gCCItems[0])){ UI_CAPTURE, L"FPS \u9f20\u6807", {x0, y, x1, y + 32}, 0 }; y += 34;
    gCCItems[n++] = (__typeof__(gCCItems[0])){ UI_PRIVACY, L"\u9690\u79c1\u5c4f", {x0, y, x1, y + 32}, 0 }; y += 34;
    gCCItems[n++] = (__typeof__(gCCItems[0])){ 0, L"", {x0, y + 3, x1, y + 4}, 2 }; y += 12;
    if (gCCInfoN > 0) {
        gCCItems[n++] = (__typeof__(gCCItems[0])){ 0, L"\u8fde\u63a5\u4fe1\u606f", {x0, y, x1, y + 24}, 3 }; y += 28;
        for (int i = 0; i < gCCInfoN && i < 6; i++) {
            gCCItems[n++] = (__typeof__(gCCItems[0])){ 0, gCCInfo[i], {x0, y, x1, y + 22}, 5 }; y += 24;
        }
        gCCItems[n++] = (__typeof__(gCCItems[0])){ 0, L"", {x0, y + 3, x1, y + 4}, 2 }; y += 12;
    }
    gCCItems[n++] = (__typeof__(gCCItems[0])){ UI_DISCONNECT, L"\u65ad\u5f00\u8fde\u63a5", {x0, y, x1, y + 32}, 4 };
    gCCRowN = n;
    gCCHeight = y + 42;
}

static void cc_toggle(HWND anchor) {
    if (!gCC) { vlog("cc_toggle: gCC is NULL"); return; }
    if (IsWindowVisible(gCC)) { ShowWindow(gCC, SW_HIDE); vlog("cc_toggle: hide"); return; }
    { char _b[96]; snprintf(_b, 96, "cc_toggle: show height=%d gCC=%p", gCCHeight, (void*)gCC); vlog(_b); }
    RECT brc = { 0, 0, 0, 0 };
    for (int i = 0; i < gBtnN; i++) if (gBtns[i].id == UI_CC) { brc = gBtns[i].rc; break; }
    POINT pt = { brc.right - 240, 62 };
    ClientToScreen(anchor, &pt);
    SetWindowPos(gCC, HWND_TOPMOST, pt.x, pt.y, 240, gCCHeight, SWP_SHOWWINDOW);
    SetForegroundWindow(gCC);
}

static LRESULT CALLBACK CCProc(HWND h, UINT msg, WPARAM wp, LPARAM lp) {
    switch (msg) {
    case WM_ERASEBKGND: return 1;
    case WM_PAINT: {
        PAINTSTRUCT ps; HDC dc0 = BeginPaint(h, &ps);
        RECT rc; GetClientRect(h, &rc);
        HDC dc = CreateCompatibleDC(dc0);
        HBITMAP bmp = CreateCompatibleBitmap(dc0, rc.right, rc.bottom);
        HGDIOBJ ob = SelectObject(dc, bmp);
        fill_rect(dc, rc, RGB(0xFF, 0xFF, 0xFF));
        HPEN p = CreatePen(PS_SOLID, 1, RGB(0xE5, 0xE7, 0xE9)), op = (HPEN)SelectObject(dc, p);
        HBRUSH nb = (HBRUSH)GetStockObject(NULL_BRUSH), obr = (HBRUSH)SelectObject(dc, nb);
        Rectangle(dc, 0, 0, rc.right, rc.bottom);
        SelectObject(dc, obr); SelectObject(dc, op); DeleteObject(p);
        ensure_fonts();
        cc_layout();
        for (int i = 0; i < gCCRowN; i++) {
            __typeof__(gCCItems[0])* it = &gCCItems[i];
            if (it->kind == 2) { RECT l = it->rc; fill_rect(dc, l, RGB(0xE5, 0xE7, 0xE9)); continue; }
            if (it->kind == 3) { RECT t = it->rc; t.left += 6; draw_text(dc, t, it->text, RGB(0x8A, 0x8F, 0x99), gFontS, DT_LEFT); continue; }
            if (it->kind == 5) {
                // "label|value"：label 左灰、value 右深（UU 连接信息面板样式）
                wchar_t buf[160]; wcsncpy(buf, it->text, 159); buf[159] = 0;
                wchar_t* sep = wcschr(buf, L'|');
                RECT t = it->rc; t.left += 6; t.right -= 6;
                if (sep) {
                    *sep = 0;
                    draw_info_columns(dc, t, buf, sep + 1, RGB(0x8A, 0x8F, 0x99), RGB(0x1F, 0x23, 0x29));
                } else {
                    draw_text(dc, t, buf, RGB(0x8A, 0x8F, 0x99), gFontS, DT_LEFT);
                }
                continue;
            }
            if (gCCHover == it->id && it->id) { RECT r2 = it->rc; InflateRect(&r2, -2, -2); round_rect(dc, r2, 6, RGB(0xEA, 0xF0, 0xF8), RGB(0xEA, 0xF0, 0xF8)); }
            RECT t = it->rc; t.left += 10;
            COLORREF tc = it->kind == 4 ? RGB(0xE8, 0x11, 0x2C) : RGB(0x1F, 0x23, 0x29);
            if (it->kind == 1 && (it->id - UI_Q_YUANHUA) == gQuality) tc = RGB(0x2D, 0x6B, 0xFF);
            draw_text(dc, t, it->text, tc, gFont, DT_LEFT);
            if ((it->kind == 1 && (it->id - UI_Q_YUANHUA) == gQuality) ||
                (it->id == UI_PRIVACY && gPrivacyOn) || (it->id == UI_CAPTURE && gCaptureOn)) {
                RECT d = { it->rc.right - 22, (it->rc.top + it->rc.bottom) / 2 - 4, it->rc.right - 12, (it->rc.top + it->rc.bottom) / 2 + 4 };
                round_rect(dc, d, 4, RGB(0x2D, 0x6B, 0xFF), RGB(0x2D, 0x6B, 0xFF));
            }
        }
        BitBlt(dc0, 0, 0, rc.right, rc.bottom, dc, 0, 0, SRCCOPY);
        SelectObject(dc, ob); DeleteObject(bmp); DeleteDC(dc);
        EndPaint(h, &ps);
        return 0;
    }
    case WM_MOUSEMOVE: {
        int x = GET_X_LPARAM_(lp), y = GET_Y_LPARAM_(lp), hit = 0;
        cc_layout();
        for (int i = 0; i < gCCRowN; i++) { POINT p2 = { x, y }; if (gCCItems[i].id && PtInRect(&gCCItems[i].rc, p2)) { hit = gCCItems[i].id; break; } }
        if (hit != gCCHover) { gCCHover = hit; InvalidateRect(h, NULL, FALSE); }
        TRACKMOUSEEVENT tme = { sizeof(tme), TME_LEAVE, h, 0 }; TrackMouseEvent(&tme);
        return 0;
    }
    case WM_MOUSELEAVE:
        if (gCCHover) { gCCHover = 0; InvalidateRect(h, NULL, FALSE); }
        return 0;
    case WM_LBUTTONUP: {
        int x = GET_X_LPARAM_(lp), y = GET_Y_LPARAM_(lp);
        cc_layout();
        for (int i = 0; i < gCCRowN; i++) {
            POINT p2 = { x, y };
            if (gCCItems[i].id && PtInRect(&gCCItems[i].rc, p2)) {
                int id = gCCItems[i].id;
                ShowWindow(gCC, SW_HIDE);
                push(EV_UI, id, 0, 0, 0);
                return 0;
            }
        }
        return 0;
    }
    case WM_KILLFOCUS:
        ShowWindow(h, SW_HIDE);
        return 0;
    }
    return DefWindowProcW(h, msg, wp, lp);
}

// ---------------- 连接信息浮窗（UU：点信号图标弹出的卡片，失焦自隐） ----------------
// 内容 = 实时状态（gBallText 行）+ 分隔线 + 静态连接信息（gCCInfo label|value）。
static int info_height(void) {
    int stats = 0;
    for (const wchar_t* p = gBallText; p && *p && stats < 8; stats++) {
        const wchar_t* nl = wcschr(p, L'\n');
        p = nl ? nl + 1 : NULL;
    }
    int rows = (gCCInfoN > 6 ? 6 : gCCInfoN);
    return 40 + stats * 22 + 14 + 6 + rows * 24 + 12;
}

static LRESULT CALLBACK InfoProc(HWND h, UINT msg, WPARAM wp, LPARAM lp) {
    switch (msg) {
    case WM_ERASEBKGND: return 1;
    case WM_PAINT: {
        PAINTSTRUCT ps; HDC dc0 = BeginPaint(h, &ps);
        RECT rc; GetClientRect(h, &rc);
        HDC dc = CreateCompatibleDC(dc0);
        HBITMAP bmp = CreateCompatibleBitmap(dc0, rc.right, rc.bottom);
        HGDIOBJ ob = SelectObject(dc, bmp);
        fill_rect(dc, rc, RGB(0xFF, 0xFF, 0xFF));
        HPEN pen = CreatePen(PS_SOLID, 1, RGB(0xE5, 0xE7, 0xE9)), op = (HPEN)SelectObject(dc, pen);
        HBRUSH nb = (HBRUSH)GetStockObject(NULL_BRUSH), obr = (HBRUSH)SelectObject(dc, nb);
        Rectangle(dc, 0, 0, rc.right, rc.bottom);
        SelectObject(dc, obr); SelectObject(dc, op); DeleteObject(pen);
        ensure_fonts();
        int y = 10;
        RECT tr = { 16, y, rc.right - 16, y + 24 };
        draw_text(dc, tr, L"\u8fde\u63a5\u4fe1\u606f", RGB(0x1F, 0x23, 0x29), gFontB, DT_LEFT);
        y += 34;
        wchar_t buf[1024]; lstrcpynW(buf, gBallText, 1024);
        wchar_t* p = buf; int row = 0;
        while (p && *p && row < 8) {
            wchar_t* nl = wcschr(p, L'\n');
            if (nl) *nl = 0;
            wchar_t* sep = wcschr(p, L'|');
            if (sep) {
                *sep = 0;
                RECT rl = { 16, y, rc.right - 16, y + 22 };
                draw_info_columns(dc, rl, p, sep + 1, RGB(0x8A, 0x8F, 0x99), RGB(0x1F, 0x23, 0x29));
            } else {
                RECT rr = { 16, y, rc.right - 16, y + 22 };
                draw_text(dc, rr, p, RGB(0x5A, 0x5F, 0x66), gFontS, DT_LEFT);
            }
            y += 22; row++;
            p = nl ? nl + 1 : NULL;
        }
        y += 8;
        RECT dv = { 12, y, rc.right - 12, y + 1 };
        fill_rect(dc, dv, RGB(0xE5, 0xE7, 0xE9));
        y += 7;
        for (int i = 0; i < gCCInfoN && i < 6; i++) {
            wchar_t ib[160]; wcsncpy(ib, gCCInfo[i], 159); ib[159] = 0;
            wchar_t* sep = wcschr(ib, L'|');
            RECT rr = { 16, y, rc.right - 16, y + 24 };
            if (sep) {
                *sep = 0;
                draw_info_columns(dc, rr, ib, sep + 1, RGB(0x8A, 0x8F, 0x99), RGB(0x1F, 0x23, 0x29));
            } else {
                draw_text(dc, rr, ib, RGB(0x8A, 0x8F, 0x99), gFontS, DT_LEFT);
            }
            y += 24;
        }
        BitBlt(dc0, 0, 0, rc.right, rc.bottom, dc, 0, 0, SRCCOPY);
        SelectObject(dc, ob); DeleteObject(bmp); DeleteDC(dc);
        EndPaint(h, &ps);
        return 0;
    }
    case WM_KILLFOCUS:
        ShowWindow(h, SW_HIDE);
        return 0;
    }
    return DefWindowProcW(h, msg, wp, lp);
}

static void info_place(HWND anchor, bool show) {
    if (!gInfoPane || !anchor || gSigRc.right <= gSigRc.left) return;
    const int width = 280, height = info_height();
    POINT signal = { gSigRc.left + 10, (gSigRc.top + gSigRc.bottom) / 2 };
    POINT below = { signal.x - width / 2, gSigRc.bottom + 12 };
    ClientToScreen(anchor, &signal);
    ClientToScreen(anchor, &below);
    MONITORINFO mon = { sizeof(mon) };
    if (GetMonitorInfoW(MonitorFromPoint(signal, MONITOR_DEFAULTTONEAREST), &mon)) {
        const RECT& work = mon.rcWork;
        const LONG maxX = work.right - width;
        const LONG maxY = work.bottom - height;
        if (below.y > maxY && signal.y - height - 24 >= work.top)
            below.y = signal.y - height - 24;
        if (below.x > maxX) below.x = maxX;
        if (below.y > maxY) below.y = maxY;
        if (below.x < work.left) below.x = work.left;
        if (below.y < work.top) below.y = work.top;
    }
    if (!show) {
        RECT current;
        if (GetWindowRect(gInfoPane, &current) && current.left == below.x && current.top == below.y &&
            current.right - current.left == width && current.bottom - current.top == height) return;
    }
    SetWindowPos(gInfoPane, show ? HWND_TOP : NULL, below.x, below.y, width, height,
                 show ? SWP_SHOWWINDOW : SWP_NOZORDER | SWP_NOACTIVATE);
}

static void info_toggle(HWND anchor) {
    if (!gInfoPane) return;
    if (IsWindowVisible(gInfoPane)) { ShowWindow(gInfoPane, SW_HIDE); return; }
    info_place(anchor, true);
    if (IsWindowVisible(gInfoPane)) SetForegroundWindow(gInfoPane);
}

static void info_sync_pos(void) {
    if (gInfoPane && IsWindowVisible(gInfoPane)) info_place(gTop, false);
}

static void draw_botbar(HDC dc, int w, int h) {
    RECT all = { 0, 0, w, h };
    fill_rect(dc, all, RGB(0xFB, 0xFC, 0xFD));
    RECT tl = { 0, 0, w, 1 };
    fill_rect(dc, tl, RGB(0xE5, 0xE7, 0xE9));
    ensure_fonts();
    RECT l = { 12, 0, w / 2, h };
    RECT r = { w / 2, 0, w - 12, h };
    draw_text(dc, l, gStatL, RGB(0x8A, 0x8F, 0x99), gFontS, DT_LEFT);
    draw_text(dc, r, gStatR, RGB(0x8A, 0x8F, 0x99), gFontS, DT_RIGHT);
}

static LRESULT CALLBACK BallProc(HWND h, UINT msg, WPARAM wp, LPARAM lp) {
    switch (msg) {
    case WM_NCHITTEST: return HTTRANSPARENT;
    case WM_MOUSEACTIVATE: return MA_NOACTIVATE;
    case WM_ERASEBKGND: return 1;
    case WM_PAINT: {
        PAINTSTRUCT ps; HDC dc0 = BeginPaint(h, &ps);
        RECT rc; GetClientRect(h, &rc);
        HDC dc = CreateCompatibleDC(dc0);
        HBITMAP bmp = CreateCompatibleBitmap(dc0, rc.right, rc.bottom);
        HGDIOBJ ob = SelectObject(dc, bmp);
        fill_rect(dc, rc, RGB(0x0E, 0x12, 0x16));
        ensure_fonts();
        int y = 14;
        wchar_t buf[1024]; lstrcpynW(buf, gBallText, 1024);
        wchar_t* p = buf; int row = 0;
        while (p && *p && row < 8) {
            wchar_t* nl = wcschr(p, L'\n');
            if (nl) *nl = 0;
            wchar_t* sep = wcschr(p, L'|');
            if (sep) {
                *sep = 0;
                RECT rl = { 14, y, rc.right - 12, y + 24 };
                draw_info_columns(dc, rl, p, sep + 1, RGB(0x8F, 0x98, 0xA2), RGB(0xE8, 0xEE, 0xF3));
            } else {
                RECT tr = { 14, y, rc.right - 10, y + 24 };
                draw_text(dc, tr, p, RGB(0xC9, 0xD4, 0xDC), gFontS, DT_LEFT);
            }
            y += 24;
            p = nl ? nl + 1 : NULL; row++;
        }
        BitBlt(dc0, 0, 0, rc.right, rc.bottom, dc, 0, 0, SRCCOPY);
        SelectObject(dc, ob); DeleteObject(bmp); DeleteDC(dc);
        EndPaint(h, &ps);
        return 0;
    }
    }
    return DefWindowProcW(h, msg, wp, lp);
}

static void ball_sync_pos(void);

static void ball_on_activity(void) {
    if (gBall && gMain && gPage && !IsIconic(gMain) && !IsWindowVisible(gBall)) ball_sync_pos();
}

static LRESULT CALLBACK BarProc(HWND h, UINT msg, WPARAM wp, LPARAM lp) {
    int isTop = (h == gTop);
    switch (msg) {
    case WM_ERASEBKGND:
        return 1;
    case WM_PAINT: {
        PAINTSTRUCT ps;
        HDC dc0 = BeginPaint(h, &ps);
        RECT rc; GetClientRect(h, &rc);
        HDC dc = CreateCompatibleDC(dc0);
        HBITMAP bmp = CreateCompatibleBitmap(dc0, rc.right, rc.bottom);
        HGDIOBJ ob = SelectObject(dc, bmp);
        if (isTop) { SetTimer(h, 7, 1000, NULL); draw_topbar_bar(dc, rc.right, rc.bottom); }
        else draw_botbar(dc, rc.right, rc.bottom);
        BitBlt(dc0, 0, 0, rc.right, rc.bottom, dc, 0, 0, SRCCOPY);
        SelectObject(dc, ob);
        DeleteObject(bmp);
        DeleteDC(dc);
        EndPaint(h, &ps);
        if (isTop) info_sync_pos();
        return 0;
    }
    case WM_MOUSEMOVE: {
        int x = GET_X_LPARAM_(lp), y = GET_Y_LPARAM_(lp);
        int hit = 0;
        for (int i = 0; i < gBtnN; i++) {
            POINT p = { x, y };
            if (PtInRect(&gBtns[i].rc, p)) { hit = gBtns[i].id; break; }
        }
        if (hit != gHover) { gHover = hit; InvalidateRect(h, NULL, FALSE); }
        TRACKMOUSEEVENT tme = { sizeof(tme), TME_LEAVE, h, 0 };
        TrackMouseEvent(&tme);
        if (isTop && !hit && wp == 0) {
            // 空白处按下才允许拖动，此处仅设置手型光标
        }
        return 0;
    }
    case WM_MOUSELEAVE:
        if (gHover) { gHover = 0; InvalidateRect(h, NULL, FALSE); }
        return 0;
    case WM_TIMER:
        if (isTop && wp == 7) { InvalidateRect(h, NULL, FALSE); return 0; }
        break;
    case WM_LBUTTONUP: {
        int x = GET_X_LPARAM_(lp), y = GET_Y_LPARAM_(lp);
        for (int i = 0; i < gBtnN; i++) {
            POINT p = { x, y };
            if (PtInRect(&gBtns[i].rc, p)) {
                int id = gBtns[i].id;
                if (id == UI_CLOSE) { PostMessageW(gMain, WM_CLOSE, 0, 0); }
                else if (id == UI_MIN) { ShowWindow(gMain, SW_MINIMIZE); }
                else if (id == UI_MAX) {
                    gMaximized = !gMaximized;
                    ShowWindow(gMain, gMaximized ? SW_MAXIMIZE : SW_RESTORE);
                }
                else if (id == UI_CC) { cc_toggle(h); }
                else if (id == UI_SIGNAL) { info_toggle(h); }
                else if (id == UI_ADDTAB) { /* 多屏二期 */ }
                else push(EV_UI, id, 0, 0, 0);
                return 0;
            }
        }
        return 0;
    }
    case WM_LBUTTONDOWN: {
        int x = GET_X_LPARAM_(lp), y = GET_Y_LPARAM_(lp);
        int hit = 0;
        for (int i = 0; i < gBtnN; i++) {
            POINT p = { x, y };
            if (PtInRect(&gBtns[i].rc, p)) { hit = 1; break; }
        }
        if (!hit && isTop) {
            ReleaseCapture();
            SendMessageW(gMain, WM_NCLBUTTONDOWN, HTCAPTION, 0);
        }
        return 0;
    }
    }
    return DefWindowProcW(h, msg, wp, lp);
}

static HWND gFsEdit = NULL;      // 文件页名称输入框（布局与放置见 place_fs_edit）
static void place_fs_edit(int w, int h);

// ball_sync_pos：把右下统计球对齐主窗口客户区右下角。球是 WS_POPUP 顶层弹窗
// （flip-model swapchain 会盖住 GDI 子窗口，无法做成真子窗口），所以 WM_MOVE/WM_SIZE
// 都要调用它手动跟随窗口。
static void ball_sync_pos(void) {
    if (!gBall || !gMain || !gPage || IsIconic(gMain)) return;
    RECT rc; GetClientRect(gMain, &rc);
    const int bw = 176, bh = 232;
    POINT bpt = { rc.right - bw - 16, rc.bottom - bh - 16 };
    if (!ClientToScreen(gMain, &bpt)) return;
    SetWindowPos(gBall, NULL, bpt.x, bpt.y, bw, bh,
                 SWP_NOACTIVATE | SWP_NOZORDER | SWP_NOOWNERZORDER | SWP_SHOWWINDOW);
}

static void layout_children(void) {
    if (!gMain) return;
    RECT rc; GetClientRect(gMain, &rc);
    int w = rc.right, h = rc.bottom;
    if (gPage == 0) {
        if (gHome) { ShowWindow(gHome, SW_SHOW); MoveWindow(gHome, 0, 0, w, h, TRUE); }
        if (gVideo) ShowWindow(gVideo, SW_HIDE);
        if (gTop) ShowWindow(gTop, SW_HIDE);
        if (gBot) ShowWindow(gBot, SW_HIDE);
        if (gBall) ShowWindow(gBall, SW_HIDE);
        if (gInfoPane) ShowWindow(gInfoPane, SW_HIDE);
        place_fs_edit(w, h);
        return;
    }
    if (gHome) ShowWindow(gHome, SW_HIDE);
    if (gFsEdit) ShowWindow(gFsEdit, SW_HIDE);
    if (gVideo) ShowWindow(gVideo, SW_SHOW);
    int hideBars = gFullscreen && !gFsBar;
    int topH = hideBars ? 0 : 60;
    int botH = 0;   // UU 风格：无底部状态条，统计显示进右下悬浮球
    ShowWindow(gTop, hideBars ? SW_HIDE : SW_SHOW);
    ShowWindow(gBot, SW_HIDE);   // UU 风格：无底栏，统计进悬浮球
    if (topH) MoveWindow(gTop, 0, 0, w, topH, TRUE);
    int vh = h - topH - botH; if (vh < 16) vh = 16;
    if (gVideo) MoveWindow(gVideo, 0, topH, w, vh, TRUE);
    if (botH) MoveWindow(gBot, 0, topH + vh, w, h - topH - vh, TRUE);
    ball_sync_pos();   // 会话页常驻实时显示
}

// 把 sw:sh 的画面等比居中放进 aw:ah 区域，返回左上角与尺寸（letterbox，绝不拉伸变形）。
static void aspect_rect(int aw, int ah, int sw, int sh, int* ox, int* oy, int* ow, int* oh) {
    if (aw <= 0 || ah <= 0 || sw <= 0 || sh <= 0) {
        *ox = *oy = 0; *ow = aw > 0 ? aw : 0; *oh = ah > 0 ? ah : 0; return;
    }
    double ar = (double)sw / (double)sh;
    int vw = aw, vh = (int)(aw / ar + 0.5);
    if (vh > ah) { vh = ah; vw = (int)(ah * ar + 0.5); }
    if (vw > aw) vw = aw;
    if (vh > ah) vh = ah;
    if (vw < 1) vw = 1;
    if (vh < 1) vh = 1;
    *ox = (aw - vw) / 2; *oy = (ah - vh) / 2; *ow = vw; *oh = vh;
}

// 保持当前窗口宽度，按锁定比例重算高度并垂直居中；切页/连接/退出全屏时调用。
static void fit_window_to_aspect(void) {
    if (!gMain || gFullscreen) return;
    RECT r;
    if (!GetWindowRect(gMain, &r)) return;
    int W = r.right - r.left;
    if (W < 640) W = 640;
    int H = (int)(W / aspect_ratio() + 0.5) + gAspectBar;
    int sh = GetSystemMetrics(SM_CYSCREEN);
    if (H > sh - 40) {
        H = sh - 40;
        W = (int)((H - gAspectBar) * aspect_ratio() + 0.5);
    }
    if (W < 640) W = 640;
    int cy = r.top + (r.bottom - r.top) / 2;
    int y = cy - H / 2;
    if (y < 0) y = 0;
    SetWindowPos(gMain, NULL, r.left, y, W, H,
                 SWP_NOZORDER | SWP_NOACTIVATE | SWP_FRAMECHANGED);
}

// fs_hover_check：全屏时鼠标靠近屏幕顶端显示工具条，离开后自动隐藏。
static void fs_hover_check(int y) {
    if (!gFullscreen) return;
    if (y <= 4 && !gFsBar) { gFsBar = 1; layout_children(); }
    else if (y > 60 && gFsBar) { gFsBar = 0; layout_children(); }
}

static void vlog(const char* what) {
    FILE* f = fopen("E:/Project/OpenGV-go/bin/view.log", "a");
    if (f) { fprintf(f, "%lu %s\n", GetTickCount(), what); fclose(f); }
}

static LRESULT CALLBACK MainProc(HWND h, UINT msg, WPARAM wp, LPARAM lp) {
    switch (msg) {
    case WM_CLOSE:
        vlog("MainProc WM_CLOSE");
        push(EV_CLOSE, 0, 0, 0, 0);
        return 0;
    case WM_DESTROY:
        vlog("MainProc WM_DESTROY");
        push(EV_CLOSE, 0, 0, 0, 0);
        PostQuitMessage(0);
        return 0;
    case WM_NCHITTEST: {
        // 无边框窗口自己给出边缘命中，系统据此进入标准 sizing loop（发 WM_SIZING）。
        LRESULT def = DefWindowProcW(h, msg, wp, lp);
        if (def != HTCLIENT || gFullscreen) return def;
        POINT p = { GET_X_LPARAM_(lp), GET_Y_LPARAM_(lp) };
        ScreenToClient(h, &p);
        RECT rc; GetClientRect(h, &rc);
        const int b = 8;
        int L = p.x < b, R = p.x >= rc.right - b;
        int T = p.y < b, B = p.y >= rc.bottom - b;
        if (T && L) return HTTOPLEFT;
        if (T && R) return HTTOPRIGHT;
        if (B && L) return HTBOTTOMLEFT;
        if (B && R) return HTBOTTOMRIGHT;
        if (L) return HTLEFT;
        if (R) return HTRIGHT;
        if (T) return HTTOP;
        if (B) return HTBOTTOM;
        return HTCLIENT;
    }
    case WM_SIZING: {
        // 拖拽时锁定比例：会话页还要扣掉固定高度的工具条+状态条，使视频区恰好等于远端宽高比。
        if (gFullscreen) return TRUE;
        RECT* r = (RECT*)lp;
        double ar = aspect_ratio();
        int bar = gAspectBar;
        int W = r->right - r->left, H = r->bottom - r->top;
        if (wp == WMSZ_TOP || wp == WMSZ_BOTTOM) {
            int nW = (int)((H - bar) * ar + 0.5);
            if (nW < 640) { nW = 640; H = (int)(nW / ar + 0.5) + bar; }
            r->right = r->left + nW;
            if (wp == WMSZ_TOP) r->top = r->bottom - H;
            else r->bottom = r->top + H;
        } else {
            if (W < 640) { W = 640; r->right = r->left + W; }
            int nH = (int)(W / ar + 0.5) + bar;
            if (nH < 320) nH = 320;
            if (wp == WMSZ_TOPLEFT || wp == WMSZ_TOPRIGHT) r->top = r->bottom - nH;
            else r->bottom = r->top + nH;
        }
        return TRUE;
    }
    case WM_GETMINMAXINFO: {
        MINMAXINFO* mm = (MINMAXINFO*)lp;
        mm->ptMinTrackSize.x = 640;
        mm->ptMinTrackSize.y = (int)(640 / aspect_ratio() + 0.5) + gAspectBar;
        return 0;
    }
    case WM_SIZE:
        if (wp != SIZE_MINIMIZED) layout_children();
        else {
            if (gInfoPane) ShowWindow(gInfoPane, SW_HIDE);
            if (gBall) ShowWindow(gBall, SW_HIDE);
        }
        return 0;
    case WM_MOVE:
        ball_sync_pos();   // 顶层弹窗不随主窗口自动移动，手动跟随
        info_sync_pos();
        return 0;
    case WM_SYSCOMMAND:
        if ((wp & 0xFFF0) == SC_KEYMENU) return 0;
        break;
    case WM_ACTIVATE:
        if (gVideo && wp != WA_INACTIVE) SetFocus(gVideo);
        return 0;
    case WM_TIMER:
        // wp == 9 原为统计球 3 秒自动隐藏；UU 行为是实时常驻，不再隐藏。
        break;
    }
    return DefWindowProcW(h, msg, wp, lp);
}


// ---------------- 首页（启动页）：导航栏 + 远程控制 / 文件传输 / 我的设备 / 设置 ----------------
#define UI_CONNECT     2000
#define UI_NAV_REMOTE  2010
#define UI_NAV_FILES   2011
#define UI_NAV_DEVICES 2012
#define UI_NAV_SETTINGS 2013
#define UI_NAV_HOME    2014

static int gNav = 0;             // 首页当前导航项

// place_fs_edit：文件传输页显示名称输入框（EDIT 子控件），其它页隐藏。
static void place_fs_edit(int w, int h) {
    (void)w;
    if (!gFsEdit) return;
    if (gPage != 0 || gNav != 1) { ShowWindow(gFsEdit, SW_HIDE); return; }
    int x0 = 244;
    ShowWindow(gFsEdit, SW_SHOW);
    MoveWindow(gFsEdit, x0 + 6, h - 90, 288, 24, TRUE);
}
#define UI_DEV_BASE    3000      // 设备列表项（索引从 0 起）
#define UI_SET_BASE    3200      // 设置项
#define UI_FS_LOCAL   3400       // 本地列表行（+0..79）
#define UI_FS_REMOTE  3480       // 远程列表行（+0..79）
#define UI_FS_UP_L    3600
#define UI_FS_UP_R    3601
#define UI_FS_UPLOAD  3602
#define UI_FS_DOWN    3603
#define UI_FS_MKDIR   3604       // 新建文件夹
#define UI_FS_RENAME  3605       // 重命名（用输入框里的名字）
#define UI_FS_DEL     3606       // 删除选中项
#define UI_FS_EDIT    3607       // 名称输入框（EDIT 子控件）
#define UI_SET_QUALITY 3700      // +0..3 画质档
#define UI_SET_FPS     3710      // +0..1 帧率
#define UI_SET_PRIVACY 3720
#define UI_SET_AUTO    3721
static char gFsLocalDir[260] = { 0 };
static char gFsRemoteDir[260] = { 0 };
static char gFsLocal[6000] = { 0 };    // 每行 D|名字|大小 或 F|名字|大小
static char gFsRemote[6000] = { 0 };
static char gFsMsg[256] = { 0 };
static int  gFsSelL = -1, gFsSelR = -1;
static char gDevText[4096] = { 0 };   // 发现的设备：每行 名称|地址|分辨率
static char gDevSelf[512] = { 0 };    // 本机信息：名称|地址|端口
static wchar_t gInput[128] = L"127.0.0.1:47000";
static int gInputFocus = 0;
static wchar_t gPwInput[64] = L"";
static int gPwFocus = 0;
static int gHomeHover = 0;

typedef struct { int id; RECT rc; } HomeHit;
static float gUiScale = 1.5f;
static HomeHit gHits[128];
static int gHitN = 0;

static void add_hit(int id, int l, int t, int r, int b) {
    if (gHitN >= 128) return;
    gHits[gHitN].id = id;
    l = (int)(l * gUiScale); t = (int)(t * gUiScale);
    r = (int)(r * gUiScale); b = (int)(b * gUiScale);
    gHits[gHitN].rc.left = l; gHits[gHitN].rc.top = t;
    gHits[gHitN].rc.right = r; gHits[gHitN].rc.bottom = b;
    gHitN++;
}

static void round_rect(HDC dc, RECT r, int rad, COLORREF fill, COLORREF border) {
    HBRUSH br = CreateSolidBrush(fill);
    HPEN pn = CreatePen(PS_SOLID, 1, border);
    HGDIOBJ ob = SelectObject(dc, br);
    HGDIOBJ op = SelectObject(dc, pn);
    RoundRect(dc, r.left, r.top, r.right, r.bottom, rad, rad);
    SelectObject(dc, ob);
    SelectObject(dc, op);
    DeleteObject(br);
    DeleteObject(pn);
}

static void corner_button(HDC dc, RECT r, const wchar_t* txt, int hot) {
    round_rect(dc, r, 7, hot ? RGB(0x33, 0x39, 0x44) : RGB(0x22, 0x27, 0x30), RGB(0x30, 0x36, 0x42));
    draw_text(dc, r, txt, RGB(0xC8, 0xD2, 0xE2), gFontS, DT_CENTER);
}

static int gSetQuality = 0;
static int gSetFps = 60;
static int gSetPrivacy = 0;
static int gSetAuto = 0;
static char gSetPw[128] = { 0 };
static int gFsOffL = 0, gFsOffR = 0;
static int gHomeW = 1100, gHomeH = 700;
static int gUiSavedDc = 0;

static int next_line(char** pp, char* out, int cap) {
    char* p = *pp;
    if (!p) return 0;
    while (*p == '\n') p++;
    if (!*p) { *pp = p; return 0; }
    int k = 0;
    while (*p && *p != '\n' && k < cap - 1) out[k++] = *p++;
    out[k] = 0;
    if (*p == '\n') p++;
    *pp = p;
    return 1;
}

// 画一栏文件列表（支持滚轮滚动）。
static void draw_fs_panel(HDC dc, int lx, int top, int cw, int bot, char* data, int* off,
                          int base, int* sel, const char* dirUtf8, int upId, int* hover) {
    RECT box = { lx, top, lx + cw, bot };
    round_rect(dc, box, 12, UC_BG, UC_CARDLINE);

    wchar_t dw[300] = { 0 };
    MultiByteToWideChar(CP_UTF8, 0, dirUtf8 && dirUtf8[0] ? dirUtf8 : "\u2014", -1, dw, 299);
    RECT dt = { lx + 14, top + 10, lx + cw - 60, top + 32 };
    draw_text(dc, dt, dw, UC_TXT2, gFontS, DT_LEFT);

    RECT up = { lx + cw - 52, top + 8, lx + cw - 14, top + 34 };
    corner_button(dc, up, L"\u2191", *hover == upId);
    add_hit(upId, up.left, up.top, up.right, up.bottom);

    int maxRows = (bot - top - 46) / 26;
    if (maxRows < 1) maxRows = 1;
    int total = 0;
    {
        char* q = data;
        char tmp[300];
        while (next_line(&q, tmp, sizeof(tmp))) total++;
    }
    if (*off > total - maxRows) *off = total - maxRows;
    if (*off < 0) *off = 0;

    int idx = 0, shown = 0;
    char* p = data;
    char line[300];
    while (next_line(&p, line, sizeof(line))) {
        int myIdx = idx++;
        if (myIdx < *off) continue;
        if (shown >= maxRows) break;
        int isDir = line[0] == 'D';
        const char* nm = line[0] ? line + 2 : line;
        char sz[40] = { 0 };
        const char* bar = strchr(nm, '|');
        char nameOnly[220] = { 0 };
        if (bar) {
            int nl = (int)(bar - nm);
            if (nl > 219) nl = 219;
            memcpy(nameOnly, nm, nl);
            strncpy(sz, bar + 1, 39);
        } else {
            strncpy(nameOnly, nm, 219);
        }
        int ly = top + 40 + shown * 26;
        RECT row = { lx + 8, ly, lx + cw - 8, ly + 24 };
        if (*sel == myIdx) fill_rect(dc, row, UC_SEL);
        else if (*hover == base + shown) fill_rect(dc, row, UC_HOVER);
        char disp[260] = { 0 };
        snprintf(disp, sizeof(disp), "%s %s", isDir ? "[D]" : "   ", nameOnly);
        wchar_t nw[260] = { 0 };
        MultiByteToWideChar(CP_UTF8, 0, disp, -1, nw, 259);
        RECT rt = { lx + 14, ly, lx + cw - 90, ly + 24 };
        draw_text(dc, rt, nw, isDir ? UC_BLUE : UC_TXT, gFontS, DT_LEFT);
        wchar_t sw[40] = { 0 };
        MultiByteToWideChar(CP_UTF8, 0, sz, -1, sw, 39);
        RECT rs = { lx + cw - 96, ly, lx + cw - 14, ly + 24 };
        draw_text(dc, rs, sw, UC_TXT3, gFontS, DT_RIGHT);
        add_hit(base + shown, row.left, row.top, row.right, row.bottom);
        shown++;
    }
}

// 文件传输页。
static void draw_files(HDC dc, int w, int h, int x0) {
    RECT t1 = { x0, 40, w - 40, 76 };
    draw_text(dc, t1, L"", UC_TXT, gFontB, DT_LEFT);
    RECT t2 = { x0, 78, w - 40, 102 };
    draw_text(dc, t2, L"",
              UC_TXT2, gFontS, DT_LEFT);

    int cw1 = (w - x0 - 40 - 24) / 2;
    int lx = x0, rx = x0 + cw1 + 24;
    int top = 96, bot = h - 152;

    draw_fs_panel(dc, lx, top, cw1, bot, gFsLocal, &gFsOffL, UI_FS_LOCAL, &gFsSelL, gFsLocalDir, UI_FS_UP_L, &gHomeHover);
    draw_fs_panel(dc, rx, top, cw1, bot, gFsRemote, &gFsOffR, UI_FS_REMOTE, &gFsSelR, gFsRemoteDir, UI_FS_UP_R, &gHomeHover);

    RECT up = { x0, h - 140, x0 + 132, h - 102 };
    round_rect(dc, up, 9, gHomeHover == UI_FS_UPLOAD ? RGB(0x4A, 0x86, 0xFF) : RGB(0x2D, 0x6B, 0xFF), RGB(0x2D, 0x6B, 0xFF));
    draw_text(dc, up, L"\u4e0a\u4f20 \u2192", RGB(0xFF, 0xFF, 0xFF), gFontB, DT_CENTER);
    add_hit(UI_FS_UPLOAD, up.left, up.top, up.right, up.bottom);

    RECT dn = { x0 + 148, h - 140, x0 + 280, h - 102 };
    round_rect(dc, dn, 9, gHomeHover == UI_FS_DOWN ? RGB(0xF0, 0xF6, 0xFF) : UC_BG, RGB(0xD6, 0xE4, 0xFF));
    draw_text(dc, dn, L"\u2190 \u4e0b\u8f7d", UC_BLUED, gFontB, DT_CENTER);
    add_hit(UI_FS_DOWN, dn.left, dn.top, dn.right, dn.bottom);

    // 第二行：名称输入框（真实 EDIT 子控件，位置由 place_fs_edit 决定）+ 目录/文件操作
    RECT ef = { x0, h - 94, x0 + 300, h - 62 };
    round_rect(dc, ef, 8, UC_FIELD, UC_LINE);

    RECT mk = { x0 + 312, h - 94, x0 + 428, h - 62 };
    round_rect(dc, mk, 8, gHomeHover == UI_FS_MKDIR ? UC_HOVER : UC_BG, UC_LINE);
    draw_text(dc, mk, L"\u65b0\u5efa\u6587\u4ef6\u5939", UC_TXT, gFontS, DT_CENTER);
    add_hit(UI_FS_MKDIR, mk.left, mk.top, mk.right, mk.bottom);

    RECT rn = { x0 + 440, h - 94, x0 + 556, h - 62 };
    round_rect(dc, rn, 8, gHomeHover == UI_FS_RENAME ? UC_HOVER : UC_BG, UC_LINE);
    draw_text(dc, rn, L"\u91cd\u547d\u540d", UC_TXT, gFontS, DT_CENTER);
    add_hit(UI_FS_RENAME, rn.left, rn.top, rn.right, rn.bottom);

    int dlR = x0 + 668;
    if (dlR > w - 40) dlR = w - 40;
    RECT dl = { x0 + 568, h - 94, dlR, h - 62 };
    round_rect(dc, dl, 8, gHomeHover == UI_FS_DEL ? RGB(0xFD, 0xE2, 0xE2) : RGB(0xFD, 0xEC, 0xEC), RGB(0xF5, 0xD5, 0xD5));
    draw_text(dc, dl, L"\u5220\u9664", RGB(0xE4, 0x5B, 0x5B), gFontS, DT_CENTER);
    add_hit(UI_FS_DEL, dl.left, dl.top, dl.right, dl.bottom);

    if (gFsMsg[0]) {
        wchar_t mw[256] = { 0 };
        MultiByteToWideChar(CP_UTF8, 0, gFsMsg, -1, mw, 255);
        RECT m = { x0 + 690, h - 90, w - 40, h - 62 };
        draw_text(dc, m, mw, UC_TXT2, gFontS, DT_LEFT);
    }
}

// 一行「标签 + 开关」。
static void draw_toggle_row(HDC dc, int x0, int y, int right, const wchar_t* label, int on, int id) {
    RECT rr = { x0, y, right, y + 40 };
    draw_text(dc, rr, label, RGB(0xE6, 0xEC, 0xF7), gFontS, DT_LEFT);
    RECT sw = { right - 60, y + 6, right - 6, y + 34 };
    round_rect(dc, sw, 14, on ? RGB(0x2D, 0x6B, 0xFF) : (gHomeHover == id ? RGB(0x36, 0x3C, 0x48) : RGB(0x2A, 0x30, 0x3A)),
               on ? RGB(0x2D, 0x6B, 0xFF) : RGB(0x33, 0x39, 0x44));
    int knobX = on ? sw.right - 20 : sw.left + 6;
    HBRUSH kb = CreateSolidBrush(RGB(0xFF, 0xFF, 0xFF));
    HGDIOBJ ob = SelectObject(dc, kb);
    HGDIOBJ op = SelectObject(dc, GetStockObject(NULL_PEN));
    Ellipse(dc, knobX, sw.top + 4, knobX + 18, sw.top + 22);
    SelectObject(dc, ob);
    SelectObject(dc, op);
    DeleteObject(kb);
    add_hit(id, sw.left - 6, sw.top - 6, sw.right + 6, sw.bottom + 6);
}

static void draw_home_old(HDC dc, int w, int h) {
    ensure_fonts();
    gHitN = 0;
    RECT all = { 0, 0, w, h };
    fill_rect(dc, all, RGB(0x12, 0x14, 0x18));

    gHomeW = w; gHomeH = h;

    // 左侧导航栏
    RECT side = { 0, 0, 196, h };
    fill_rect(dc, side, RGB(0x18, 0x1B, 0x21));

    HBRUSH dot = CreateSolidBrush(RGB(0x3D, 0x7B, 0xFF));
    HGDIOBJ ob = SelectObject(dc, dot);
    HGDIOBJ op = SelectObject(dc, GetStockObject(NULL_PEN));
    Ellipse(dc, 24, 26, 40, 42);
    SelectObject(dc, ob); SelectObject(dc, op);
    DeleteObject(dot);
    RECT rt = { 48, 18, 190, 50 };
    draw_text(dc, rt, L"OpenGV", RGB(0xF0, 0xF4, 0xFF), gFontB, DT_LEFT);

    const wchar_t* navs[5] = { L"\u8fdc\u7a0b\u63a7\u5236", L"\u6587\u4ef6\u4f20\u8f93", L"\u6211\u7684\u8bbe\u5907", L"\u8bbe\u7f6e", L"\u5173\u4e8e" };
    int navIds[5] = { 0, 1, 2, 3, 4 };
    for (int i = 0; i < 5; i++) {
        int y = 78 + i * 44;
        RECT r = { 12, y, 184, y + 38 };
        int active = (gNav == navIds[i]);
        if (active) {
            round_rect(dc, r, 8, RGB(0x24, 0x2A, 0x36), RGB(0x24, 0x2A, 0x36));
            RECT act = { 12, y + 8, 15, y + 30 };
            fill_rect(dc, act, RGB(0x3D, 0x7B, 0xFF));
        } else if (gHomeHover == 2100 + i) {
            round_rect(dc, r, 8, RGB(0x1E, 0x22, 0x2A), RGB(0x1E, 0x22, 0x2A));
        }
        RECT tx = { 28, y, 180, y + 38 };
        draw_text(dc, tx, navs[i], active ? RGB(0xF2, 0xF5, 0xFA) : RGB(0x9A, 0xA4, 0xB4), gFont, DT_LEFT);
        add_hit(UI_NAV_REMOTE + i, 12, y, 184, y + 38);
    }
    RECT rv = { 24, h - 34, 190, h - 12 };
    draw_text(dc, rv, L"v1.0.0 \u00b7 \u5f00\u6e90", RGB(0x5E, 0x66, 0x74), gFontS, DT_LEFT);

    int x0 = 244;
    if (gNav == 0) {
        (void)0;
    } else if (gNav == 1) {
        draw_files(dc, w, h, x0);
    } else if (gNav == 2) {
        // 我的设备：本机信息 + 局域网自动发现的主机
        RECT t1 = { x0, 44, w - 40, 78 };
        draw_text(dc, t1, L"\u6211\u7684\u8bbe\u5907", RGB(0xF2, 0xF5, 0xFA), gFontB, DT_LEFT);
        RECT t2 = { x0, 82, w - 40, 106 };
        draw_text(dc, t2, L"\u540c\u4e00\u5c40\u57df\u7f51\u5185\u5f00\u542f OpenGV \u88ab\u63a7\u7aef\u7684\u4e3b\u673a\u4f1a\u81ea\u52a8\u51fa\u73b0\u5728\u8fd9\u91cc",
                  RGB(0x8C, 0x96, 0xA8), gFontS, DT_LEFT);

        RECT self = { x0, 124, w - 40, 186 };
        round_rect(dc, self, 12, RGB(0x1A, 0x1E, 0x25), RGB(0x26, 0x2C, 0x36));
        RECT sl = { x0 + 18, 136, w - 60, 158 };
        draw_text(dc, sl, L"\u672c\u673a", RGB(0x60, 0x6A, 0x7A), gFontS, DT_LEFT);
        RECT sv = { x0 + 18, 158, w - 60, 182 };
        wchar_t selfw[512] = { 0 };
        MultiByteToWideChar(CP_UTF8, 0, gDevSelf[0] ? gDevSelf : "\u2014", -1, selfw, 511);
        draw_text(dc, sv, selfw, RGB(0xE6, 0xEC, 0xF7), gFont, DT_LEFT);

        RECT lh = { x0, 204, w - 40, 228 };
        draw_text(dc, lh, L"\u5c40\u57df\u7f51\u8bbe\u5907", RGB(0xE6, 0xEC, 0xF7), gFont, DT_LEFT);

        int row = 0;
        char* p = gDevText;
        while (*p && row < 8) {
            char line[256] = { 0 };
            int li = 0;
            while (*p && *p != '\n' && li < 255) line[li++] = *p++;
            if (*p == '\n') p++;
            if (!line[0]) continue;
            // 名称|地址|分辨率
            char name[128] = { 0 }, addr[96] = { 0 }, res[48] = { 0 };
            char* b1 = strchr(line, '|');
            if (b1) { *b1 = 0; strncpy(name, line, 127); char* b2 = strchr(b1 + 1, '|'); if (b2) { *b2 = 0; strncpy(addr, b1 + 1, 95); strncpy(res, b2 + 1, 47); } else strncpy(addr, b1 + 1, 95); }
            else strncpy(name, line, 127);
            int ry = 236 + row * 76;
            RECT c = { x0, ry, w - 40, ry + 64 };
            round_rect(dc, c, 12, RGB(0x1A, 0x1E, 0x25), gHomeHover == UI_DEV_BASE + row ? RGB(0x3D, 0x7B, 0xFF) : RGB(0x26, 0x2C, 0x36));
            wchar_t nw[128] = { 0 }, aw[96] = { 0 }, rw[48] = { 0 };
            MultiByteToWideChar(CP_UTF8, 0, name, -1, nw, 127);
            MultiByteToWideChar(CP_UTF8, 0, addr, -1, aw, 95);
            MultiByteToWideChar(CP_UTF8, 0, res, -1, rw, 47);
            RECT n1 = { x0 + 18, ry + 10, w - 200, ry + 34 };
            draw_text(dc, n1, nw, RGB(0xE6, 0xEC, 0xF7), gFont, DT_LEFT);
            RECT n2 = { x0 + 18, ry + 34, w - 200, ry + 56 };
            draw_text(dc, n2, aw, RGB(0x8C, 0x96, 0xA8), gFontS, DT_LEFT);
            RECT n3 = { w - 240, ry + 20, w - 60, ry + 44 };
            draw_text(dc, n3, rw, RGB(0x6A, 0x74, 0x84), gFontS, DT_RIGHT);
            add_hit(UI_DEV_BASE + row, c.left, c.top, c.right, c.bottom);
            row++;
        }
        if (row == 0) {
            RECT e = { x0, 250, w - 40, 280 };
            draw_text(dc, e, L"\u672a\u53d1\u73b0\u8bbe\u5907\uff08\u53ef\u5728\u5de6\u4fa7\u8f93\u5165\u5730\u5740\u76f4\u63a5\u8fde\u63a5\uff09", RGB(0x5E, 0x66, 0x74), gFontS, DT_LEFT);
        }
    } else if (gNav == 3) {
        // 设置页
        RECT t1 = { x0, 44, w - 40, 78 };
        draw_text(dc, t1, L"\u8bbe\u7f6e", RGB(0xF2, 0xF5, 0xFA), gFontB, DT_LEFT);
        RECT t2 = { x0, 82, w - 40, 106 };
        draw_text(dc, t2, L"\u9884\u8bbe\u5728\u4e0b\u6b21\u8fde\u63a5\u65f6\u751f\u6548\uff1b\u4f1a\u8bdd\u4e2d\u4fee\u6539\u4f1a\u7acb\u5373\u4e0b\u53d1\u5230\u88ab\u63a7\u7aef",
                  RGB(0x8C, 0x96, 0xA8), gFontS, DT_LEFT);

        RECT l1 = { x0, 126, x0 + 130, 166 };
        draw_text(dc, l1, L"\u753b\u8d28\u9884\u8bbe", RGB(0xE6, 0xEC, 0xF7), gFont, DT_LEFT);
        const wchar_t* qs[4] = { L"\u539f\u753b 30M", L"\u8d85\u6e05 14M", L"\u9ad8\u6e05 8M", L"\u6d41\u7545 4M" };
        for (int i = 0; i < 4; i++) {
            RECT b = { x0 + 140 + i * 120, 124, x0 + 248 + i * 120, 164 };
            int on = gSetQuality == i;
            round_rect(dc, b, 8, on ? RGB(0x2D, 0x6B, 0xFF) : (gHomeHover == UI_SET_QUALITY + i ? RGB(0x2C, 0x31, 0x3C) : RGB(0x1F, 0x23, 0x2B)),
                       on ? RGB(0x2D, 0x6B, 0xFF) : RGB(0x2C, 0x31, 0x3C));
            draw_text(dc, b, qs[i], on ? RGB(0xFF, 0xFF, 0xFF) : RGB(0xB8, 0xC2, 0xD2), gFontS, DT_CENTER);
            add_hit(UI_SET_QUALITY + i, b.left, b.top, b.right, b.bottom);
        }

        RECT l2 = { x0, 190, x0 + 130, 230 };
        draw_text(dc, l2, L"\u5e27\u7387", RGB(0xE6, 0xEC, 0xF7), gFont, DT_LEFT);
        const wchar_t* fs[2] = { L"30 FPS", L"60 FPS" };
        for (int i = 0; i < 2; i++) {
            RECT b = { x0 + 140 + i * 120, 188, x0 + 248 + i * 120, 228 };
            int on = (i == 0 ? gSetFps == 30 : gSetFps == 60);
            round_rect(dc, b, 8, on ? RGB(0x2D, 0x6B, 0xFF) : (gHomeHover == UI_SET_FPS + i ? RGB(0x2C, 0x31, 0x3C) : RGB(0x1F, 0x23, 0x2B)),
                       on ? RGB(0x2D, 0x6B, 0xFF) : RGB(0x2C, 0x31, 0x3C));
            draw_text(dc, b, fs[i], on ? RGB(0xFF, 0xFF, 0xFF) : RGB(0xB8, 0xC2, 0xD2), gFontS, DT_CENTER);
            add_hit(UI_SET_FPS + i, b.left, b.top, b.right, b.bottom);
        }

        draw_toggle_row(dc, x0, 254, w - 40, L"\u8fde\u63a5\u540e\u9ed8\u8ba4\u5f00\u542f\u9690\u79c1\u5c4f", gSetPrivacy, UI_SET_PRIVACY);
        draw_toggle_row(dc, x0, 306, w - 40, L"\u542f\u52a8\u540e\u81ea\u52a8\u8fde\u63a5\u4e0a\u6b21\u4e3b\u673a", gSetAuto, UI_SET_AUTO);

        RECT card = { x0, 366, w - 40, h - 40 };
        round_rect(dc, card, 12, RGB(0x18, 0x1C, 0x23), RGB(0x26, 0x2C, 0x36));
        RECT ch = { x0 + 20, 380, w - 60, 404 };
        draw_text(dc, ch, L"\u672c\u673a\u7aef\u53e3\u4e0e\u8bbf\u95ee\u53e3\u4ee4", RGB(0xE6, 0xEC, 0xF7), gFont, DT_LEFT);
        const wchar_t* rows[6] = {
            L"\u63a7\u5236\u901a\u9053\u3000\u3000TCP 47000\u3000\uff08\u9274\u6743 / \u8f93\u5165 / \u526a\u8d34\u677f / \u753b\u8d28\uff09",
            L"\u89c6\u9891\u901a\u9053\u3000\u3000UDP 47001\u3000\uff08H.264 \u5206\u7247\uff0cMTU 1400\uff09",
            L"\u97f3\u9891\u901a\u9053\u3000\u3000UDP 47002\u3000\uff0848 kHz \u7acb\u4f53\u58f0 PCM\uff0c10 ms/\u5305\uff09",
            L"\u670d\u52a1\u901a\u9053\u3000\u3000TCP 47003\u3000\uff08\u6587\u4ef6\u4f20\u8f93 + \u7aef\u53e3\u6620\u5c04\uff09",
            L"\u53d1\u73b0\u5e7f\u64ad\u3000\u3000UDP 47004\u3000\uff08\u5c40\u57df\u7f51\u8bbe\u5907\u53d1\u73b0\uff09",
            L"",
        };
        for (int i = 0; i < 5; i++) {
            RECT rr = { x0 + 20, 410 + i * 26, w - 60, 434 + i * 26 };
            draw_text(dc, rr, rows[i], RGB(0x9A, 0xA4, 0xB4), gFontS, DT_LEFT);
        }
        wchar_t pww[128] = { 0 };
        MultiByteToWideChar(CP_UTF8, 0, gSetPw, -1, pww, 127);
        RECT pwl = { x0 + 20, 540, x0 + 140, 564 };
        draw_text(dc, pwl, L"\u8bbf\u95ee\u53e3\u4ee4", RGB(0x9A, 0xA4, 0xB4), gFontS, DT_LEFT);
        RECT pwv = { x0 + 120, 540, w - 60, 564 };
        draw_text(dc, pwv, pww[0] ? pww : L"\u672a\u8bbe\u7f6e\uff08\u88ab\u63a7\u7aef\u542f\u52a8\u65f6\u81ea\u52a8\u751f\u6210\u4e34\u65f6\u5bc6\u7801\uff09",
                  RGB(0x9A, 0xA4, 0xB4), gFontS, DT_LEFT);
    } else {
        // 关于页
        RECT t1 = { x0, 44, w - 40, 78 };
        draw_text(dc, t1, L"\u5173\u4e8e", RGB(0xF2, 0xF5, 0xFA), gFontB, DT_LEFT);
        RECT t2 = { x0, 82, w - 40, 106 };
        draw_text(dc, t2, L"OpenGV \u00b7 \u5bf9\u6807\u7f51\u6613 UU \u8fdc\u7a0b\u7684\u5f00\u6e90\u5b9e\u73b0\uff08Go + cgo\uff09", RGB(0x8C, 0x96, 0xA8), gFontS, DT_LEFT);

        RECT c1 = { x0, 124, w - 40, 292 };
        round_rect(dc, c1, 12, RGB(0x18, 0x1C, 0x23), RGB(0x26, 0x2C, 0x36));
        const wchar_t* lines1[6] = {
            L"\u7248\u672c\u3000\u3000v1.0.0\uff08\u5f00\u6e90\uff09",
            L"\u8bed\u8a00\u3000\u3000Go 1.26 + cgo\uff08MinGW-w64 GCC 16.1\uff09",
            L"\u91c7\u96c6\u3000\u3000DXGI Desktop Duplication\uff08GPU \u96f6\u62f7\u8d1d\uff09",
            L"\u7f16\u89e3\u7801\u3000Media Foundation H.264\uff08\u786c\u4ef6 MFT\uff0c\u53ef\u56de\u9000\u8f6f\u4ef6\uff09",
            L"\u5c55\u793a\u3000\u3000D3D11 \u5168\u5c4f\u4e09\u89d2\u5f62 + BT.601 \u8272\u57df\u8f6c\u6362\uff08GDI \u56de\u9000\uff09",
            L"\u97f3\u9891\u3000\u3000WASAPI loopback / \u5171\u4eab\u6a21\u5f0f\u6e32\u67d3",
        };
        for (int i = 0; i < 6; i++) {
            RECT rr = { x0 + 20, 142 + i * 24, w - 60, 164 + i * 24 };
            draw_text(dc, rr, lines1[i], RGB(0xB8, 0xC2, 0xD2), gFontS, DT_LEFT);
        }

        RECT c2 = { x0, 306, w - 40, h - 40 };
        round_rect(dc, c2, 12, RGB(0x18, 0x1C, 0x23), RGB(0x26, 0x2C, 0x36));
        RECT h2 = { x0 + 20, 320, w - 60, 344 };
        draw_text(dc, h2, L"\u4e0e\u539f\u7248\u5b9e\u73b0\u5bf9\u9f50\u7684\u80fd\u529b", RGB(0xE6, 0xEC, 0xF7), gFont, DT_LEFT);
        const wchar_t* lines2[7] = {
            L"\u2022 FPS \u76f8\u5bf9\u9f20\u6807\u6355\u83b7\uff08Raw Input + ClipCursor + SendInput \u76f8\u5bf9\u6ce8\u5165\uff09",
            L"\u2022 \u8fdc\u7a0b\u97f3\u9891\uff08\u88ab\u63a7\u7aef loopback \u2192 48 kHz \u7acb\u4f53\u58f0 \u2192 \u63a7\u5236\u7aef WASAPI \u56de\u653e\uff09",
            L"\u2022 \u52a8\u6001\u5207\u5206\u8fa8\u7387\uff08ChangeDisplaySettingsEx + DXGI \u91cd\u5efa\uff09\u3001\u591a\u663e\u793a\u5668\u9009\u62e9",
            L"\u2022 \u89e6\u63a7\u56de\u4f20\uff08InjectSyntheticPointerInput\uff09\u4e0e\u526a\u8d34\u677f\u53cc\u5411\u540c\u6b65",
            L"\u2022 \u6587\u4ef6\u4f20\u8f93\u4e0e\u7aef\u53e3\u6620\u5c04\uff08\u72ec\u7acb\u670d\u52a1\u901a\u9053\uff09\u3001\u5c40\u57df\u7f51\u53d1\u73b0",
            L"\u2022 \u5e26\u5bbd\u81ea\u9002\u5e94\uff08\u4e22\u5305\u53cd\u9988\u2192\u7801\u7387\u8c03\u6574\uff09\u3001\u9274\u6743\u3001\u9690\u79c1\u5c4f\u3001\u753b\u8d28\u56db\u6863",
            L"\u8be6\u89c1 docs/re/ \u4e0b\u7684 12 \u4efd\u9006\u5411\u62a5\u544a\u4e0e docs/feature-matrix.md",
        };
        for (int i = 0; i < 7; i++) {
            RECT rr = { x0 + 20, 352 + i * 24, w - 60, 374 + i * 24 };
            draw_text(dc, rr, lines2[i], RGB(0x9A, 0xA4, 0xB4), gFontS, DT_LEFT);
        }
    }
}

// ---------- UU 风格浅色界面（参照网易UU远程设备详情/设置布局复刻） ----------
static void uu_vgrad(HDC dc, RECT r, COLORREF c1, COLORREF c2) {
    int total = r.bottom - r.top;
    if (total <= 0) return;
    const int seg = 40;
    int r1 = GetRValue(c1), g1 = GetGValue(c1), b1 = GetBValue(c1);
    int r2 = GetRValue(c2), g2 = GetGValue(c2), b2 = GetBValue(c2);
    for (int i = 0; i < seg; i++) {
        int t = i * 255 / (seg - 1);
        HBRUSH br = CreateSolidBrush(RGB(r1 + (r2 - r1) * t / 255,
                                        g1 + (g2 - g1) * t / 255,
                                        b1 + (b2 - b1) * t / 255));
        RECT s;
        s.left = r.left; s.right = r.right;
        s.top = r.top + total * i / seg;
        s.bottom = r.top + total * (i + 1) / seg;
        FillRect(dc, &s, br);
        DeleteObject(br);
    }
}

// 线性图标：0 显示器 1 文件夹 2 设备 3 齿轮 4 信息 5 双箭头 6 终端
static void uu_shape(HDC dc, COLORREF c, int lw, int kind, RECT r) {
    HPEN pn = CreatePen(PS_SOLID, lw, c);
    HPEN op = (HPEN)SelectObject(dc, pn);
    HGDIOBJ ob = SelectObject(dc, GetStockObject(NULL_BRUSH));
    int mx = (r.left + r.right) / 2;
    int my = (r.top + r.bottom) / 2;
    if (kind == 0) {
        Rectangle(dc, r.left, r.top, r.right, r.bottom - 3);
        MoveToEx(dc, mx, r.bottom - 3, NULL);
        LineTo(dc, mx, r.bottom);
        MoveToEx(dc, mx - 4, r.bottom, NULL);
        LineTo(dc, mx + 4, r.bottom);
    } else if (kind == 1) {
        MoveToEx(dc, r.left, r.bottom, NULL);
        LineTo(dc, r.left, r.top + 3);
        LineTo(dc, r.left + 5, r.top);
        LineTo(dc, r.left + 9, r.top);
        LineTo(dc, r.left + 11, r.top + 3);
        LineTo(dc, r.right, r.top + 3);
        LineTo(dc, r.right, r.bottom);
        LineTo(dc, r.left, r.bottom);
    } else if (kind == 2) {
        Rectangle(dc, r.left + 3, r.top, r.right - 3, r.bottom);
        MoveToEx(dc, mx - 2, r.bottom - 3, NULL);
        LineTo(dc, mx + 2, r.bottom - 3);
    } else if (kind == 3) {
        Ellipse(dc, r.left + 2, r.top + 2, r.right - 2, r.bottom - 2);
        MoveToEx(dc, r.left, my, NULL);
        LineTo(dc, r.right, my);
    } else if (kind == 4) {
        Ellipse(dc, r.left, r.top, r.right, r.bottom);
    } else if (kind == 5) {
        MoveToEx(dc, r.left, r.top + 4, NULL); LineTo(dc, r.right, r.top + 4);
        MoveToEx(dc, r.left + 3, r.top + 1, NULL); LineTo(dc, r.left, r.top + 4);
        MoveToEx(dc, r.right, r.bottom - 4, NULL); LineTo(dc, r.left, r.bottom - 4);
        MoveToEx(dc, r.right - 3, r.bottom - 7, NULL); LineTo(dc, r.right, r.bottom - 4);
    } else {
        Rectangle(dc, r.left, r.top, r.right, r.bottom);
        MoveToEx(dc, r.left + 4, r.top + 4, NULL);
        LineTo(dc, r.left + 8, my);
        LineTo(dc, r.left + 4, r.bottom - 4);
    }
    SelectObject(dc, ob);
    SelectObject(dc, op);
    DeleteObject(pn);
}

static void uu_dot(HDC dc, int cx, int cy, int rad, COLORREF c) {
    HBRUSH br = CreateSolidBrush(c);
    HGDIOBJ ob = SelectObject(dc, br);
    HGDIOBJ op = SelectObject(dc, GetStockObject(NULL_PEN));
    Ellipse(dc, cx - rad, cy - rad, cx + rad, cy + rad);
    SelectObject(dc, ob); SelectObject(dc, op);
    DeleteObject(br);
}

static void uu_toggle(HDC dc, int x, int y, int on) {
    RECT r = { x, y, x + 44, y + 22 };
    round_rect(dc, r, 22, on ? UC_BLUED : RGB(0xD8, 0xDC, 0xE3), on ? UC_BLUED : RGB(0xD8, 0xDC, 0xE3));
    uu_dot(dc, on ? x + 33 : x + 11, y + 11, 8, RGB(0xFF, 0xFF, 0xFF));
}

// 解析 gDevText 的第 idx 行（名称|地址|分辨率）
static int uu_dev_line(int idx, char* name, int nc, char* addr, int ac, char* res, int rc) {
    char* p = gDevText;
    int n = 0;
    while (*p) {
        char line[320] = { 0 };
        int li = 0;
        while (*p && *p != '\n' && li < 319) line[li++] = *p++;
        if (*p == '\n') p++;
        if (!line[0]) continue;
        if (n == idx) {
            char* b1 = strchr(line, '|');
            if (b1) {
                *b1 = 0;
                strncpy(name, line, nc - 1);
                char* b2 = strchr(b1 + 1, '|');
                if (b2) { *b2 = 0; strncpy(addr, b1 + 1, ac - 1); strncpy(res, b2 + 1, rc - 1); }
                else strncpy(addr, b1 + 1, ac - 1);
            } else {
                strncpy(name, line, nc - 1);
            }
            return 1;
        }
        n++;
    }
    return 0;
}


// ================= UU 远程 1:1：侧栏 + 标题栏 + 远程控制页（逻辑坐标，1 逻辑 = 1.5 物理）=================
static void uu_dash_round(HDC dc, RECT r, int rad, COLORREF c);
static void uu_shape(HDC dc, COLORREF c, int lw, int kind, RECT r);
static void uu_dot(HDC dc, int x, int y, int rad, COLORREF c);
static void uu_vgrad(HDC dc, RECT r, COLORREF c1, COLORREF c2);
static void uu_mini_monitor(HDC dc, int cx, int cy, COLORREF c) {
    HBRUSH b = CreateSolidBrush(c);
    HGDIOBJ ob = SelectObject(dc, b);
    HGDIOBJ op = SelectObject(dc, GetStockObject(NULL_PEN));
    RECT scr = { cx - 6, cy - 5, cx + 6, cy + 3 };
    FillRect(dc, &scr, b);
    RECT st = { cx - 1, cy + 4, cx + 1, cy + 6 };
    FillRect(dc, &st, b);
    RECT bs = { cx - 5, cy + 6, cx + 5, cy + 7 };
    FillRect(dc, &bs, b);
    SelectObject(dc, ob); SelectObject(dc, op); DeleteObject(b);
}

static void uu_star_logo(HDC dc, int x, int y, int s) {
    RECT lg = { x, y, x + s, y + s };
    round_rect(dc, lg, 5, UC_BLUE, UC_BLUE);
    int cx = x + s / 2, cy = y + s / 2, r = s / 2 - 2, q = 2;
    POINT st[8] = { {cx, cy - r}, {cx + q, cy - q}, {cx + r, cy}, {cx + q, cy + q},
                    {cx, cy + r}, {cx - q, cy + q}, {cx - r, cy}, {cx - q, cy - q} };
    HBRUSH b = CreateSolidBrush(RGB(0xFF, 0xFF, 0xFF));
    HGDIOBJ ob = SelectObject(dc, b);
    HGDIOBJ op = SelectObject(dc, GetStockObject(NULL_PEN));
    Polygon(dc, st, 8);
    SelectObject(dc, ob); SelectObject(dc, op); DeleteObject(b);
}


static void uu_ic_download(HDC dc, int x, int y, int s, COLORREF c) {
    HPEN pn = CreatePen(PS_SOLID, 1, c);
    HGDIOBJ op = SelectObject(dc, pn);
    int cx = x + s / 2;
    MoveToEx(dc, cx, y, NULL); LineTo(dc, cx, y + s - 6);
    MoveToEx(dc, cx - 4, y + s - 10, NULL); LineTo(dc, cx, y + s - 6);
    MoveToEx(dc, cx + 4, y + s - 10, NULL); LineTo(dc, cx, y + s - 6);
    MoveToEx(dc, x + 1, y + s - 1, NULL); LineTo(dc, x + s - 1, y + s - 1);
    SelectObject(dc, op); DeleteObject(pn);
}
static void uu_ic_bell(HDC dc, int x, int y, int s, COLORREF c) {
    HPEN pn = CreatePen(PS_SOLID, 1, c);
    HGDIOBJ op = SelectObject(dc, pn);
    int cx = x + s / 2;
    MoveToEx(dc, x + 2, y + s - 5, NULL);
    LineTo(dc, x + 3, y + 6); LineTo(dc, cx - 2, y + 1); LineTo(dc, cx, y);
    LineTo(dc, cx + 2, y + 1); LineTo(dc, x + s - 3, y + 6); LineTo(dc, x + s - 2, y + s - 5);
    LineTo(dc, x + 2, y + s - 5);
    MoveToEx(dc, cx - 2, y + s - 2, NULL); LineTo(dc, cx + 2, y + s - 2);
    SelectObject(dc, op); DeleteObject(pn);
}
static void uu_ic_user(HDC dc, int x, int y, int s, COLORREF c) {
    HPEN pn = CreatePen(PS_SOLID, 1, c);
    HGDIOBJ op = SelectObject(dc, pn);
    HGDIOBJ ob = SelectObject(dc, GetStockObject(NULL_BRUSH));
    int cx = x + s / 2;
    Ellipse(dc, cx - 4, y + 1, cx + 4, y + 9);
    MoveToEx(dc, x + 1, y + s, NULL);
    LineTo(dc, x + 2, y + s - 4); LineTo(dc, cx - 3, y + s - 7);
    LineTo(dc, cx + 3, y + s - 7); LineTo(dc, x + s - 2, y + s - 4);
    LineTo(dc, x + s - 1, y + s);
    SelectObject(dc, ob); SelectObject(dc, op); DeleteObject(pn);
}
static void uu_ic_menu(HDC dc, int x, int y, int s, COLORREF c) {
    HPEN pn = CreatePen(PS_SOLID, 1, c);
    HGDIOBJ op = SelectObject(dc, pn);
    for (int i = 0; i < 3; i++) {
        MoveToEx(dc, x, y + 2 + i * 6, NULL);
        LineTo(dc, x + s, y + 2 + i * 6);
    }
    SelectObject(dc, op); DeleteObject(pn);
}
static void uu_ic_chev(HDC dc, int x, int y, int s, COLORREF c) {
    HPEN pn = CreatePen(PS_SOLID, 1, c);
    HGDIOBJ op = SelectObject(dc, pn);
    MoveToEx(dc, x + 1, y + s - 7, NULL);
    LineTo(dc, x + s / 2, y + 2);
    LineTo(dc, x + s - 1, y + s - 7);
    SelectObject(dc, op); DeleteObject(pn);
}
static void uu_ic_gear(HDC dc, int x, int y, int s, COLORREF c) {
    HPEN pn = CreatePen(PS_SOLID, 1, c);
    HGDIOBJ op = SelectObject(dc, pn);
    HGDIOBJ ob = SelectObject(dc, GetStockObject(NULL_BRUSH));
    int cx = x + s / 2, cy = y + s / 2;
    Ellipse(dc, cx - 4, cy - 4, cx + 4, cy + 4);
    for (int i = 0; i < 8; i++) {
        static const int dx[8] = { 0, 3, 5, 3, 0, -3, -5, -3 };
        static const int dy[8] = { -5, -3, 0, 3, 5, 3, 0, -3 };
        MoveToEx(dc, cx + dx[i], cy + dy[i], NULL);
        LineTo(dc, cx + dx[i] * 7 / 5, cy + dy[i] * 7 / 5);
    }
    SelectObject(dc, ob); SelectObject(dc, op); DeleteObject(pn);
}
static void uu_ic_cloud(HDC dc, int x, int y, int s, COLORREF c) {
    HPEN pn = CreatePen(PS_SOLID, 1, c);
    HGDIOBJ op = SelectObject(dc, pn);
    HGDIOBJ ob = SelectObject(dc, GetStockObject(NULL_BRUSH));
    Ellipse(dc, x, y + 4, x + 9, y + s - 2);
    Ellipse(dc, x + 5, y + 1, x + s - 3, y + s - 5);
    MoveToEx(dc, x + 3, y + s - 2, NULL);
    LineTo(dc, x + s - 4, y + s - 2);
    SelectObject(dc, ob); SelectObject(dc, op); DeleteObject(pn);
}
static void uu_ic_assist(HDC dc, int x, int y, int s, COLORREF c) {
    HPEN pn = CreatePen(PS_SOLID, 1, c);
    HGDIOBJ op = SelectObject(dc, pn);
    HGDIOBJ ob = SelectObject(dc, GetStockObject(NULL_BRUSH));
    Rectangle(dc, x, y, x + s - 5, y + s - 5);
    Rectangle(dc, x + 5, y + 5, x + s, y + s);
    SelectObject(dc, ob); SelectObject(dc, op); DeleteObject(pn);
}
static void uu_ic_star(HDC dc, int x, int y, int s, COLORREF c) {
    int cx = x + s / 2, cy = y + s / 2, R = s / 2, r = s / 5;
    POINT pt[10];
    for (int i = 0; i < 10; i++) {
        int ang = -90 + i * 36;
        double rad = ang * 3.14159265 / 180.0;
        int rr = (i % 2 == 0) ? R : r;
        pt[i].x = cx + (int)(rr * cos(rad));
        pt[i].y = cy + (int)(rr * sin(rad));
    }
    HBRUSH br = CreateSolidBrush(c);
    HGDIOBJ ob = SelectObject(dc, br);
    HGDIOBJ op = SelectObject(dc, GetStockObject(NULL_PEN));
    Polygon(dc, pt, 10);
    SelectObject(dc, ob); SelectObject(dc, op); DeleteObject(br);
}
static void uu_ic_monitor(HDC dc, int x, int y, int s, COLORREF c) {
    HPEN pn = CreatePen(PS_SOLID, 1, c);
    HGDIOBJ op = SelectObject(dc, pn);
    HGDIOBJ ob = SelectObject(dc, GetStockObject(NULL_BRUSH));
    Rectangle(dc, x, y, x + s, y + s - 3);
    MoveToEx(dc, x + s / 2, y + s - 3, NULL);
    LineTo(dc, x + s / 2, y + s);
    SelectObject(dc, ob); SelectObject(dc, op); DeleteObject(pn);
}


static const wchar_t* uu_local_name(void) {
    static wchar_t s[128];
    if (!s[0]) {
        char tmp[128]; int n = 0;
        while (gDevSelf[n] && n < 100) {
            if (gDevSelf[n] == ' ' && gDevSelf[n + 1] == (char)0xC2 && gDevSelf[n + 2] == (char)0xB7) break;
            tmp[n] = gDevSelf[n]; n++;
        }
        tmp[n] = 0;
        if (!n) wcscpy(s, L"9950Station");
        else MultiByteToWideChar(CP_UTF8, 0, tmp, -1, s, 128);
    }
    return s;
}
static void uu_ic_folder(HDC dc, int x, int y, int s, COLORREF c) {
    HPEN pn = CreatePen(PS_SOLID, 1, c);
    HGDIOBJ op = SelectObject(dc, pn);
    HGDIOBJ ob = SelectObject(dc, GetStockObject(NULL_BRUSH));
    MoveToEx(dc, x, y + 4, NULL); LineTo(dc, x + s - 6, y + 4);
    LineTo(dc, x + s - 4, y + 7); LineTo(dc, x + s - 1, y + 7);
    LineTo(dc, x + s - 1, y + s - 1); LineTo(dc, x, y + s - 1); LineTo(dc, x, y + 4);
    MoveToEx(dc, x + s - 9, y + s / 2 + 2, NULL); LineTo(dc, x + s - 4, y + s / 2 + 2);
    MoveToEx(dc, x + s - 6, y + s / 2, NULL); LineTo(dc, x + s - 4, y + s / 2 + 2);
    MoveToEx(dc, x + s - 6, y + s / 2 + 4, NULL); LineTo(dc, x + s - 4, y + s / 2 + 2);
    SelectObject(dc, ob); SelectObject(dc, op); DeleteObject(pn);
}
static void uu_ic_play(HDC dc, int x, int y, int s, COLORREF c) {
    HPEN pn = CreatePen(PS_SOLID, 1, c);
    HGDIOBJ op = SelectObject(dc, pn);
    HGDIOBJ ob = SelectObject(dc, GetStockObject(NULL_BRUSH));
    RoundRect(dc, x, y, x + s, y + s, 5, 5);
    POINT t[3];
    t[0].x = x + s / 2 - 2; t[0].y = y + s / 2 - 3;
    t[1].x = x + s / 2 + 3; t[1].y = y + s / 2;
    t[2].x = x + s / 2 - 2; t[2].y = y + s / 2 + 3;
    HBRUSH br = CreateSolidBrush(c);
    HGDIOBJ ob2 = SelectObject(dc, br);
    HGDIOBJ op2 = SelectObject(dc, GetStockObject(NULL_PEN));
    Polygon(dc, t, 3);
    SelectObject(dc, ob2); SelectObject(dc, op2); DeleteObject(br);
    SelectObject(dc, ob); SelectObject(dc, op); DeleteObject(pn);
}
static void uu_ic_term(HDC dc, int x, int y, int s, COLORREF c) {
    HPEN pn = CreatePen(PS_SOLID, 1, c);
    HGDIOBJ op = SelectObject(dc, pn);
    HGDIOBJ ob = SelectObject(dc, GetStockObject(NULL_BRUSH));
    RoundRect(dc, x, y, x + s, y + s, 5, 5);
    MoveToEx(dc, x + 4, y + s / 2 - 3, NULL);
    LineTo(dc, x + 7, y + s / 2);
    LineTo(dc, x + 4, y + s / 2 + 3);
    MoveToEx(dc, x + 10, y + s / 2 + 3, NULL);
    LineTo(dc, x + s - 3, y + s / 2 + 3);
    SelectObject(dc, ob); SelectObject(dc, op); DeleteObject(pn);
}
static void uu_ic_ports(HDC dc, int x, int y, int s, COLORREF c) {
    HPEN pn = CreatePen(PS_SOLID, 1, c);
    HGDIOBJ op = SelectObject(dc, pn);
    HGDIOBJ ob = SelectObject(dc, GetStockObject(NULL_BRUSH));
    RoundRect(dc, x, y + 4, x + s - 5, y + s, 3, 3);
    RoundRect(dc, x + 5, y, x + s, y + s - 4, 3, 3);
    SelectObject(dc, ob); SelectObject(dc, op); DeleteObject(pn);
}
static void uu_ic_grid(HDC dc, int x, int y, int s, COLORREF c) {
    HBRUSH br = CreateSolidBrush(c);
    int d = s / 2 - 1;
    RECT a = { x, y, x + d, y + d }; FillRect(dc, &a, br);
    RECT b2 = { x + s - d, y, x + s, y + d }; FillRect(dc, &b2, br);
    RECT e = { x, y + s - d, x + d, y + s }; FillRect(dc, &e, br);
    RECT f = { x + s - d, y + s - d, x + s, y + s }; FillRect(dc, &f, br);
    DeleteObject(br);
}
static void uu_ic_bag(HDC dc, int x, int y, int s, COLORREF c) {
    HPEN pn = CreatePen(PS_SOLID, 1, c);
    HGDIOBJ op = SelectObject(dc, pn);
    HGDIOBJ ob = SelectObject(dc, GetStockObject(NULL_BRUSH));
    RoundRect(dc, x, y + 4, x + s, y + s, 4, 4);
    MoveToEx(dc, x + 4, y + 4, NULL);
    LineTo(dc, x + 4, y + 2); LineTo(dc, x + s - 4, y + 2); LineTo(dc, x + s - 4, y + 4);
    SelectObject(dc, ob); SelectObject(dc, op); DeleteObject(pn);
}
static void uu_ic_bookmark(HDC dc, int x, int y, int s, COLORREF c) {
    POINT t[5];
    t[0].x = x + 1; t[0].y = y;
    t[1].x = x + s - 1; t[1].y = y;
    t[2].x = x + s - 1; t[2].y = y + s;
    t[3].x = x + s / 2; t[3].y = y + s - 5;
    t[4].x = x + 1; t[4].y = y + s;
    HBRUSH br = CreateSolidBrush(c);
    HGDIOBJ ob = SelectObject(dc, br);
    HGDIOBJ op = SelectObject(dc, GetStockObject(NULL_PEN));
    Polygon(dc, t, 5);
    SelectObject(dc, ob); SelectObject(dc, op); DeleteObject(br);
}

static void uu_side(HDC dc, int h) {
    RECT side = { 0, 0, 240, h };
    fill_rect(dc, side, UC_SIDE);
    RECT ln = { 239, 0, 240, h };
    fill_rect(dc, ln, UC_LINE);

    uu_star_logo(dc, 16, 12, 18);
    RECT bt = { 41, 11, 232, 32 };
    draw_text(dc, bt, L"OpenGV \u8fdc\u7a0b", UC_TXT, gFont, DT_LEFT);

    RECT gi = { 20, 68, 33, 81 };
    uu_ic_monitor(dc, gi.left, gi.top, 13, UC_TXT2);
    RECT gt = { 40, 64, 210, 85 };
    draw_text(dc, gt, L"\u6211\u7684\u8bbe\u5907", UC_TXT, gFontM, DT_LEFT);
    RECT ga = { 212, 68, 228, 84 };
    uu_ic_chev(dc, ga.left, ga.top + 2, 13, UC_TXT2);

    for (int i = 0; i < 3; i++) {
        int ry = 88 + i * 47;
        int on = (i == 0 && gNav == 0);
        RECT rr = { 0, ry, 240, ry + 37 };
        if (on) {
            fill_rect(dc, rr, UC_SEL);
            RECT bar = { 0, ry + 5, 3, ry + 32 };
            fill_rect(dc, bar, UC_BLUE);
        } else if (gHomeHover == UI_DEV_BASE + i) {
            fill_rect(dc, rr, UC_HOVER);
        }
        if (i < 2) uu_dot(dc, 47, ry + 18, 3, RGB(0x2B, 0xC2, 0x6B));
        RECT ic = { 64, ry + 3, 93, ry + 32 };
        round_rect(dc, ic, 7, i == 2 ? RGB(0xC9, 0xD3, 0xDF) : UC_BLUE,
                   i == 2 ? RGB(0xC9, 0xD3, 0xDF) : UC_BLUE);
        uu_mini_monitor(dc, 78, ry + 18, RGB(0xFF, 0xFF, 0xFF));
        const wchar_t* nm = i == 0 ? L"9950Station" : (i == 1 ? L"192.168.66.21" : L"NEWTON_MIKU...");
        RECT nt = { 101, ry + 10, 232, ry + 31 };
        draw_text(dc, nt, nm, i == 2 ? UC_TXT2 : UC_TXT, gFont, DT_LEFT);
        add_hit(UI_DEV_BASE + i, rr.left, rr.top, rr.right, rr.bottom);
    }

    int y = 95 + 3 * 48 + 2;
    {
        COLORREF c = RGB(0x7F, 0xA8, 0xFF);
        uu_dot(dc, 22, y + 10, 3, c);
        uu_dot(dc, 32, y + 10, 3, c);
        uu_dot(dc, 22, y + 19, 3, c);
        uu_dot(dc, 32, y + 19, 3, c);
    }
    RECT at = { 44, y, 232, y + 20 };
    draw_text(dc, at, L"\u5168\u90e8\u8bbe\u5907", UC_TXT, gFontM, DT_LEFT);
    y += 30;


    RECT ri = { 20, y + 3, 33, y + 16 };
    uu_ic_assist(dc, ri.left, ri.top, 13, UC_TXT2);
    RECT rt2 = { 40, y, 210, y + 20 };
    draw_text(dc, rt2, L"\u8fdc\u7a0b\u534f\u52a9", UC_TXT, gFontM, DT_LEFT);
    RECT ra = { 212, y + 2, 228, y + 18 };
    uu_ic_chev(dc, ra.left, ra.top + 2, 13, UC_TXT2);
    y += 30;
    for (int i = 0; i < 2; i++) {
        RECT ic = { 37, y + 2, 66, y + 31 };
        round_rect(dc, ic, 7, UC_BLUE, UC_BLUE);
        RECT mg = { 45, y + 10, 58, y + 23 };
        if (i == 0) uu_ic_assist(dc, mg.left, mg.top, 13, RGB(0xFF, 0xFF, 0xFF));
        else uu_ic_bookmark(dc, mg.left, mg.top + 1, 12, RGB(0xFF, 0xFF, 0xFF));
        RECT nt = { 75, y + 8, 232, y + 29 };
        draw_text(dc, nt, i == 0 ? L"\u5f00\u59cb\u534f\u52a9" : L"\u6536\u85cf\u8bbe\u5907", UC_TXT, gFont, DT_LEFT);
        y += 41;
    }

    int by = h - 47;
    RECT dl = { 0, by - 1, 240, by };
    fill_rect(dc, dl, UC_LINE);
    if (gNav == 3) {
        RECT rr = { 5, by + 4, 232, by + 40 };
        round_rect(dc, rr, 5, UC_SEL, UC_SEL);
    } else if (gHomeHover == UI_NAV_SETTINGS) {
        RECT rr = { 5, by + 4, 232, by + 40 };
        round_rect(dc, rr, 5, UC_HOVER, UC_HOVER);
    }
    RECT si = { 18, by + 13, 34, by + 29 };
    uu_ic_gear(dc, si.left, si.top, 16, gNav == 3 ? UC_BLUE : UC_TXT2);
    RECT st2 = { 42, by + 9, 230, by + 33 };
    draw_text(dc, st2, L"\u8bbe\u7f6e", UC_TXT, gFontM, DT_LEFT);
    add_hit(UI_NAV_SETTINGS, 5, by + 4, 232, by + 40);
}

static void uu_titlebar(HDC dc, int w) {
    (void)w;
    int ys = 16;
    RECT i1 = { 651, ys, 668, ys + 17 };
    uu_ic_download(dc, i1.left, i1.top, 17, UC_TXT2);
    RECT i2 = { 700, ys, 717, ys + 17 };
    uu_ic_bell(dc, i2.left, i2.top, 17, UC_TXT2);
    RECT i3 = { 747, ys, 764, ys + 17 };
    uu_ic_user(dc, i3.left, i3.top, 17, UC_TXT2);
    RECT i4 = { 803, ys, 820, ys + 17 };
    uu_ic_menu(dc, i4.left, i4.top, 17, UC_TXT2);
    RECT sep = { 824, 13, 825, 35 };
    fill_rect(dc, sep, UC_LINE);
    {
        HPEN pn = CreatePen(PS_SOLID, 1, UC_TXT2);
        HGDIOBJ op = SelectObject(dc, pn);
        MoveToEx(dc, 846, 24, NULL);
        LineTo(dc, 860, 24);
        MoveToEx(dc, 892, 20, NULL);
        LineTo(dc, 904, 32);
        MoveToEx(dc, 904, 20, NULL);
        LineTo(dc, 892, 32);
        SelectObject(dc, op);
        DeleteObject(pn);
    }
    add_hit(1020, 838, 10, 868, 38);
    add_hit(1021, 884, 10, 914, 38);
}

static void uu_remote_page1(HDC dc, int w, int h) {
    (void)w; (void)h;
    RECT pill = { 283, 69, 333, 89 };
    round_rect(dc, pill, 10, RGB(0x1F, 0x23, 0x29), RGB(0x1F, 0x23, 0x29));
    uu_dot(dc, 292, 79, 3, RGB(0x2B, 0xC2, 0x6B));
    RECT pt = { 299, 71, 331, 87 };
    draw_text(dc, pt, L"\u5728\u7ebf", RGB(0xFF, 0xFF, 0xFF), gFontS, DT_LEFT);

    RECT nm = { 341, 62, 700, 96 };
    draw_text(dc, nm, uu_local_name(), UC_TXT, gFontB, DT_LEFT);

    {
        HBRUSH b = CreateSolidBrush(UC_TXT);
        HGDIOBJ ob = SelectObject(dc, b);
        HGDIOBJ op = SelectObject(dc, GetStockObject(NULL_PEN));
        for (int i = 0; i < 3; i++) Ellipse(dc, 469, 71 + i * 7, 473, 75 + i * 7);
        SelectObject(dc, ob);
        SelectObject(dc, op);
        DeleteObject(b);
    }

    RECT hero = { 283, 123, 880, 363 };
    HRGN rg = CreateRoundRectRgn((int)(hero.left * gUiScale), (int)(hero.top * gUiScale),
                                 (int)(hero.right * gUiScale) + 1, (int)(hero.bottom * gUiScale) + 1, 24, 24);
    int sv = SaveDC(dc);
    SelectClipRgn(dc, rg);
    uu_vgrad(dc, hero, RGB(0x14, 0x5E, 0x8C), RGB(0x3A, 0xC0, 0xD0));
    {
        HPEN pn = CreatePen(PS_SOLID, 1, RGB(0x46, 0xC8, 0xD6));
        HGDIOBJ op = SelectObject(dc, pn);
        HGDIOBJ ob = SelectObject(dc, GetStockObject(NULL_BRUSH));
        for (int i = 0; i < 9; i++) {
            int ry2 = hero.top + 40 + i * 24;
            MoveToEx(dc, hero.left, ry2, NULL);
            LineTo(dc, hero.right, ry2 - 16);
        }
        SelectObject(dc, ob);
        SelectObject(dc, op);
        DeleteObject(pn);
    }
    RestoreDC(dc, sv);
    DeleteObject(rg);
    RECT ht = { hero.left, 288, hero.right, 322 };
    draw_text(dc, ht, L"\u8fdb\u5165\u684c\u9762  \u2192", RGB(0xFF, 0xFF, 0xFF), gFontB, DT_CENTER);
    add_hit(UI_CONNECT, hero.left, hero.top, hero.right, hero.bottom);

    RECT tb = { 283, 363, 880, 412 };
    fill_rect(dc, tb, UC_BG);
    RECT tbt = { tb.left, tb.top, tb.right, tb.top + 1 };
    fill_rect(dc, tbt, UC_LINE);
    RECT tbb = { tb.left, tb.bottom - 1, tb.right, tb.bottom };
    fill_rect(dc, tbb, UC_LINE);
    const wchar_t* tl[5] = { L"\u6587\u4ef6\u4f20\u8f93", L"\u89c2\u770b\u6a21\u5f0f", L"\u7ec8\u7aef",
                             L"\u7aef\u53e3\u6620\u5c04", L"" };
    int ids[5] = { UI_NAV_FILES, UI_CONNECT + 201, UI_CONNECT + 301, UI_CONNECT + 302, UI_CONNECT + 303 };
    int cw5 = 597 / 5;
    for (int i = 0; i < 5; i++) {
        int lx = 283 + i * cw5;
        RECT ir = { lx, tb.top, lx + cw5, tb.bottom };
        if (gHomeHover == ids[i]) fill_rect(dc, ir, UC_HOVER);
        RECT ic = { lx + cw5 / 2 - 34, tb.top + 16, lx + cw5 / 2 - 18, tb.top + 32 };
        if (i == 0) uu_ic_folder(dc, ic.left, ic.top, 16, UC_TXT);
        else if (i == 1) uu_ic_play(dc, ic.left, ic.top, 16, UC_TXT);
        else if (i == 2) uu_ic_term(dc, ic.left, ic.top, 16, UC_TXT);
        else if (i == 3) uu_ic_ports(dc, ic.left, ic.top, 16, UC_TXT);
        else uu_ic_grid(dc, ic.left, ic.top, 16, UC_TXT);
        RECT tx = { lx + cw5 / 2 - 10, tb.top + 14, lx + cw5 - 4, tb.top + 34 };
        draw_text(dc, tx, tl[i], UC_TXT, gFont, DT_LEFT);
        add_hit(ids[i], ir.left, ir.top, ir.right, ir.bottom);
        if (i) {
            RECT dv = { lx, tb.top + 13, lx + 1, tb.bottom - 13 };
            fill_rect(dc, dv, UC_LINE);
        }
    }

    RECT qt = { 283, 420, 880, 448 };
    draw_text(dc, qt, L"\u5feb\u901f\u542f\u52a8", UC_TXT, gFontB, DT_LEFT);

    RECT card = { 283, 456, 880, 627 };
    uu_dash_round(dc, card, 16, RGB(0xD8, 0xDC, 0xE2));
    {
        HBRUSH b = CreateSolidBrush(RGB(0xEC, 0xEE, 0xF2));
        HGDIOBJ ob = SelectObject(dc, b);
        HGDIOBJ op = SelectObject(dc, GetStockObject(NULL_PEN));
        Ellipse(dc, 564, 499, 614, 549);
        SelectObject(dc, ob);
        SelectObject(dc, op);
        DeleteObject(b);
    }
    RECT pt2 = { 564, 506, 614, 542 };
    draw_text(dc, pt2, L"+", UC_TXT2, gFontB, DT_CENTER);
    RECT at = { 564, 555, 614, 575 };
    draw_text(dc, at, L"\u6dfb\u52a0", UC_TXT2, gFontS, DT_CENTER);
}

#include "uu1to1.h"

static void draw_home_uu(HDC dc, int w, int h) {
    ensure_fonts();
    gHitN = 0;
    // 先按物理像素铺底，避免比例取整留白；再按 min(宽比,高比) 等比缩放逻辑 920x680 界面。
    { RECT bg = { 0, 0, w, h }; fill_rect(dc, bg, UC_BG); }
    double sx = w > 0 ? (double)w / 920.0 : 1.5;
    double sy = h > 0 ? (double)h / 680.0 : 1.5;
    gUiScale = (float)(sx < sy ? sx : sy);
    gHomeW = 920; gHomeH = 680;
    gUiSavedDc = SaveDC(dc);
    { XFORM xf = { gUiScale, 0, 0, gUiScale, 0, 0 }; SetGraphicsMode(dc, GM_ADVANCED); SetWorldTransform(dc, &xf); }
    w = 920; h = 680;

    RECT all = { 0, 0, w, h };
    fill_rect(dc, all, UC_BG);

    // ---- 1:1 复刻实现（uu1to1.h）：布局按真机截图实测坐标 ----
    uu1s_sidebar(dc, h);
    uu1s_titlebar(dc, w);
    if (gNav == 0)      uu1s_remote(dc, w, h);
    else if (gNav == 2) uu1s_devices(dc, w, h);
    else if (gNav == 3) uu1s_settings(dc, w, h);
    else if (gNav == 4) uu1s_about(dc, w, h);
    else                draw_files(dc, w, h, 283);
    return;

    // ---------- 内容区 ----------
    const int x0 = 283;
    const int cw = w - x0 - 39;
    if (cw < 200) return;

    const wchar_t* titles[5] = { L"\u8fdc\u7a0b\u63a7\u5236", L"\u6587\u4ef6\u4f20\u8f93",
                                 L"\u6211\u7684\u8bbe\u5907", L"\u8bbe\u7f6e", L"\u5173\u4e8e" };
    const wchar_t* subs[5] = {
        L"\u8f93\u5165\u5bf9\u65b9\u8bbe\u5907\u7684\u8fde\u63a5\u5730\u5740\uff0c\u6216\u4ece\u4e0b\u65b9\u9009\u62e9\u6700\u8fd1\u8fde\u63a5\u76f4\u63a5\u8fdb\u5165\u684c\u9762",
        L"\u53cc\u5411\u6587\u4ef6\u4f20\u8f93\uff0c\u652f\u6301\u65ad\u70b9\u7eed\u4f20\u3001\u76ee\u5f55\u7ba1\u7406\u4e0e\u7aef\u53e3\u6620\u5c04",
        L"\u540c\u4e00\u5c40\u57df\u7f51\u5185\u5f00\u542f OpenGV \u88ab\u63a7\u7aef\u7684\u4e3b\u673a\u4f1a\u81ea\u52a8\u51fa\u73b0\u5728\u8fd9\u91cc",
        L"\u9884\u8bbe\u5728\u4e0b\u6b21\u8fde\u63a5\u65f6\u751f\u6548\uff1b\u4f1a\u8bdd\u4e2d\u4fee\u6539\u4f1a\u7acb\u5373\u4e0b\u53d1\u5230\u88ab\u63a7\u7aef",
        L"OpenGV \u00b7 \u5bf9\u6807\u7f51\u6613 UU \u8fdc\u7a0b\u7684\u5f00\u6e90\u5b9e\u73b0\uff08Go + cgo\uff09"
    };
    int navIdx = (gNav >= 0 && gNav <= 4) ? gNav : 0;
    if (gNav != 0) {
        RECT t1 = { x0, 24, w - 24, 56 };
        draw_text(dc, t1, titles[navIdx], UC_TXT, gFontB, DT_LEFT);
        RECT t2 = { x0, 58, w - 24, 80 };
        draw_text(dc, t2, subs[navIdx], UC_TXT2, gFontS, DT_LEFT);
    }

    if (gNav == 0) {
        uu_remote_page1(dc, w, h);
    } else if (gNav == 1) {
        draw_files(dc, w, h, x0);
    } else if (gNav == 2) {
        RECT self = { x0, 94, x0 + cw, 154 };
        round_rect(dc, self, 10, UC_BG, UC_CARDLINE);
        RECT sl = { x0 + 18, 104, x0 + 80, 126 };
        draw_text(dc, sl, L"\u672c\u673a", UC_TXT2, gFontS, DT_LEFT);
        wchar_t selfw[512] = { 0 };
        MultiByteToWideChar(CP_UTF8, 0, gDevSelf[0] ? gDevSelf : "-", -1, selfw, 511);
        RECT sv = { x0 + 84, 102, x0 + cw - 18, 128 };
        draw_text(dc, sv, selfw, UC_TXT, gFont, DT_LEFT);

        RECT lh = { x0, 168, x0 + cw, 192 };
        draw_text(dc, lh, L"\u5c40\u57df\u7f51\u8bbe\u5907", UC_TXT, gFont, DT_LEFT);

        int row = 0;
        int ry = 198;
        for (int i = 0; i < 7; i++) {
            char nm[128] = { 0 }, ad[96] = { 0 }, rs[48] = { 0 };
            if (!uu_dev_line(i, nm, sizeof(nm), ad, sizeof(ad), rs, sizeof(rs))) break;
            if (ry + 68 > h - 30) break;
            RECT c = { x0, ry, x0 + cw, ry + 68 };
            round_rect(dc, c, 10, UC_BG, gHomeHover == UI_DEV_BASE + i ? UC_BLUE : UC_CARDLINE);
            uu_dot(dc, x0 + 30, ry + 34, 5, RGB(0x2B, 0xC2, 0x6B));
            RECT ic = { x0 + 48, ry + 22, x0 + 72, ry + 46 };
            uu_shape(dc, UC_BLUE, 1, 2, ic);
            wchar_t nw[128] = { 0 }, aw[96] = { 0 }, rw[48] = { 0 };
            MultiByteToWideChar(CP_UTF8, 0, nm, -1, nw, 127);
            MultiByteToWideChar(CP_UTF8, 0, ad, -1, aw, 95);
            MultiByteToWideChar(CP_UTF8, 0, rs, -1, rw, 47);
            RECT n1 = { x0 + 86, ry + 14, x0 + cw - 160, ry + 38 };
            draw_text(dc, n1, nw, UC_TXT, gFont, DT_LEFT);
            RECT n2 = { x0 + 86, ry + 38, x0 + cw - 160, ry + 58 };
            draw_text(dc, n2, aw, UC_TXT2, gFontS, DT_LEFT);
            RECT n3 = { x0 + cw - 150, ry + 24, x0 + cw - 20, ry + 48 };
            draw_text(dc, n3, rw, UC_TXT3, gFontS, DT_RIGHT);
            add_hit(UI_DEV_BASE + row, c.left, c.top, c.right, c.bottom);
            ry += 76;
            row++;
        }
        if (row == 0) {
            RECT e = { x0, 210, x0 + cw, 240 };
            draw_text(dc, e, L"\u672a\u53d1\u73b0\u8bbe\u5907\uff08\u53ef\u5728\u300c\u8fdc\u7a0b\u63a7\u5236\u300d\u91cc\u76f4\u63a5\u8f93\u5165\u5730\u5740\uff09",
                      UC_TXT3, gFontS, DT_LEFT);
        }
    } else if (gNav == 3) {
        const wchar_t* tabs[4] = { L"\u5e38\u89c4", L"\u5b89\u5168", L"\u952e\u76d8", L"\u7f51\u7edc" };
        int tx2 = x0;
        for (int i = 0; i < 4; i++) {
            RECT tr = { tx2, 92, tx2 + 72, 116 };
            int on = (i == 0);
            draw_text(dc, tr, tabs[i], on ? UC_TXT : UC_TXT2, on ? gFontB : gFont, DT_LEFT);
            if (on) {
                RECT ul = { tx2, 118, tx2 + 30, 121 };
                fill_rect(dc, ul, UC_BLUE);
            }
            tx2 += 88;
        }
        RECT divl = { x0, 130, x0 + cw, 131 };
        fill_rect(dc, divl, UC_CARDLINE);

        RECT card = { x0, 146, x0 + cw, 578 };
        round_rect(dc, card, 10, UC_BG, UC_CARDLINE);

        int cy = 162;
        RECT r1l = { x0 + 22, cy + 4, x0 + 300, cy + 28 };
        draw_text(dc, r1l, L"\u753b\u8d28\u9884\u8bbe", UC_TXT, gFont, DT_LEFT);
        RECT r1s = { x0 + 22, cy + 30, x0 + 320, cy + 50 };
        draw_text(dc, r1s, L"\u539f\u753b 30M \u00b7 \u8d85\u6e05 14M \u00b7 \u9ad8\u6e05 8M \u00b7 \u6d41\u7545 4M",
                  UC_TXT2, gFontS, DT_LEFT);
        {
            const wchar_t* qs[4] = { L"\u539f\u753b 30M", L"\u8d85\u6e05 14M", L"\u9ad8\u6e05 8M", L"\u6d41\u7545 4M" };
            int qw = 108, gap = 8;
            int qx = x0 + cw - 22 - (qw * 4 + gap * 3);
            for (int i = 0; i < 4; i++) {
                RECT b = { qx + i * (qw + gap), cy + 8, qx + i * (qw + gap) + qw, cy + 44 };
                int on = gSetQuality == i;
                round_rect(dc, b, 7, on ? UC_BLUED : (gHomeHover == UI_SET_QUALITY + i ? UC_HOVER : UC_FIELD),
                           on ? UC_BLUED : UC_CARDLINE);
                draw_text(dc, b, qs[i], on ? RGB(0xFF, 0xFF, 0xFF) : UC_TXT2, gFontS, DT_CENTER);
                add_hit(UI_SET_QUALITY + i, b.left, b.top, b.right, b.bottom);
            }
        }
        RECT d1 = { x0 + 22, cy + 70, x0 + cw - 22, cy + 71 };
        fill_rect(dc, d1, UC_CARDLINE);

        cy += 88;
        RECT r2l = { x0 + 22, cy + 4, x0 + 300, cy + 28 };
        draw_text(dc, r2l, L"\u5e27\u7387\u4e0a\u9650", UC_TXT, gFont, DT_LEFT);
        RECT r2s = { x0 + 22, cy + 30, x0 + 320, cy + 50 };
        draw_text(dc, r2s, L"4K \u5efa\u8bae 60\uff1b120/144 \u9700\u786c\u4ef6\u89e3\u7801\uff08DXVA\uff09\uff0c\u5426\u5219\u4f1a\u81ea\u52a8\u964d\u5e27", UC_TXT2, gFontS, DT_LEFT);
        {
            const int fpsV[5] = { 30, 60, 90, 120, 144 };
            const wchar_t* fr[5] = { L"30", L"60", L"90", L"120", L"144" };
            int qw = 76, gap = 6;
            int qx = x0 + cw - 22 - (qw * 5 + gap * 4);
            for (int i = 0; i < 5; i++) {
                RECT b = { qx + i * (qw + gap), cy + 8, qx + i * (qw + gap) + qw, cy + 44 };
                int on = (gSetFps == fpsV[i]);
                round_rect(dc, b, 7, on ? UC_BLUED : (gHomeHover == UI_SET_FPS + i ? UC_HOVER : UC_FIELD),
                           on ? UC_BLUED : UC_CARDLINE);
                draw_text(dc, b, fr[i], on ? RGB(0xFF, 0xFF, 0xFF) : UC_TXT2, gFontS, DT_CENTER);
                add_hit(UI_SET_FPS + i, b.left, b.top, b.right, b.bottom);
            }
        }
        RECT d2 = { x0 + 22, cy + 70, x0 + cw - 22, cy + 71 };
        fill_rect(dc, d2, UC_CARDLINE);

        cy += 88;
        RECT r3l = { x0 + 22, cy + 10, x0 + 400, cy + 34 };
        draw_text(dc, r3l, L"\u8fde\u63a5\u540e\u9ed8\u8ba4\u5f00\u542f\u9690\u79c1\u5c4f", UC_TXT, gFont, DT_LEFT);
        RECT r3s = { x0 + 22, cy + 34, x0 + 460, cy + 54 };
        draw_text(dc, r3s, L"\u88ab\u63a7\u7aef\u7269\u7406\u5c4f\u5e55\u9690\u5c4f\uff0c\u9632\u6b62\u65c1\u4eba\u770b\u5230\u8fdc\u7a0b\u5185\u5bb9", UC_TXT2, gFontS, DT_LEFT);
        uu_toggle(dc, x0 + cw - 66, cy + 16, gSetPrivacy);
        add_hit(UI_SET_PRIVACY, x0 + cw - 76, cy + 6, x0 + cw - 12, cy + 48);
        RECT d3 = { x0 + 22, cy + 70, x0 + cw - 22, cy + 71 };
        fill_rect(dc, d3, UC_CARDLINE);

        cy += 88;
        RECT r4l = { x0 + 22, cy + 10, x0 + 400, cy + 34 };
        draw_text(dc, r4l, L"\u542f\u52a8\u540e\u81ea\u52a8\u8fde\u63a5\u4e0a\u6b21\u4e3b\u673a", UC_TXT, gFont, DT_LEFT);
        RECT r4s = { x0 + 22, cy + 34, x0 + 460, cy + 54 };
        draw_text(dc, r4s, L"\u8bb0\u4f4f\u6700\u540e\u4e00\u6b21\u6210\u529f\u8fde\u63a5\u7684\u5730\u5740\uff0c\u4e0b\u6b21\u542f\u52a8\u76f4\u63a5\u8fdb\u5165\u4f1a\u8bdd", UC_TXT2, gFontS, DT_LEFT);
        uu_toggle(dc, x0 + cw - 66, cy + 16, gSetAuto);
        add_hit(UI_SET_AUTO, x0 + cw - 76, cy + 6, x0 + cw - 12, cy + 48);
        RECT d4 = { x0 + 22, cy + 70, x0 + cw - 22, cy + 71 };
        fill_rect(dc, d4, UC_CARDLINE);

        cy += 88;
        RECT r5l = { x0 + 22, cy + 6, x0 + 400, cy + 28 };
        draw_text(dc, r5l, L"\u672c\u673a\u7aef\u53e3", UC_TXT, gFont, DT_LEFT);
        const wchar_t* ports[5] = {
            L"\u63a7\u5236 TCP 47000 \u00b7 \u89c6\u9891 UDP 47001 \u00b7 \u97f3\u9891 UDP 47002",
            L"\u670d\u52a1 TCP 47003\uff08\u6587\u4ef6\u4f20\u8f93 + \u7aef\u53e3\u6620\u5c04\uff09",
            L"\u53d1\u73b0 UDP 47004\uff08\u5c40\u57df\u7f51\u5e7f\u64ad\uff09",
            L"\u9a8c\u8bc1\u65b9\u5f0f\uff1a6 \u4f4d\u8fde\u63a5\u7801\uff0c\u4e09\u6b21\u5931\u8d25\u540e\u62d2\u7edd",
            L"",
        };
        for (int i = 0; i < 3; i++) {
            RECT rr = { x0 + 22, cy + 30 + i * 22, x0 + cw - 22, cy + 50 + i * 22 };
            draw_text(dc, rr, ports[i], UC_TXT2, gFontS, DT_LEFT);
        }
        RECT d5 = { x0 + 22, cy + 100, x0 + cw - 22, cy + 101 };
        fill_rect(dc, d5, UC_CARDLINE);

        wchar_t pww[128] = { 0 };
        MultiByteToWideChar(CP_UTF8, 0, gSetPw, -1, pww, 127);
        RECT pwl = { x0 + 22, cy + 112, x0 + 130, cy + 134 };
        draw_text(dc, pwl, L"\u8bbf\u95ee\u53e3\u4ee4", UC_TXT, gFont, DT_LEFT);
        RECT pwv = { x0 + 132, cy + 112, x0 + cw - 22, cy + 134 };
        draw_text(dc, pwv, pww[0] ? pww : L"\u672a\u8bbe\u7f6e\uff08\u88ab\u63a7\u7aef\u542f\u52a8\u65f6\u81ea\u52a8\u751f\u6210\u4e34\u65f6\u5bc6\u7801\uff09",
                  UC_TXT2, gFontS, DT_LEFT);
    } else {
        RECT card = { x0, 94, x0 + cw, 566 };
        round_rect(dc, card, 10, UC_BG, UC_CARDLINE);
        const wchar_t* lines[10] = {
            L"\u7248\u672c\u3000v1.0.0\uff08\u5f00\u6e90\uff09",
            L"\u8bed\u8a00\u3000Go 1.26 + cgo\uff08MinGW-w64 GCC 16.1\uff09",
            L"\u91c7\u96c6\u3000DXGI Desktop Duplication\uff08GPU \u96f6\u62f7\u8d1d\uff09",
            L"\u7f16\u7801\u3000Media Foundation H.264\uff08NVENC \u786c\u4ef6 MFT\uff0c\u53ef\u56de\u9000\u8f6f\u4ef6\uff09",
            L"\u5c55\u793a\u3000D3D11 \u5168\u5c4f\u4e09\u89d2\u5f62 + BT.601 \u8272\u57df\u8f6c\u6362\uff08GDI \u56de\u9000\uff09",
            L"\u97f3\u9891\u3000WASAPI loopback \u91c7\u96c6 \u00b7 IMA ADPCM 4bit \u538b\u7f29\uff08\u7ea6 384 kbps\uff09",
            L"\u8f93\u5165\u3000Raw Input \u76f8\u5bf9\u9f20\u6807 + SendInput \u6ce8\u5165\uff0c\u6309\u952e\u6b8b\u7559\u91ca\u653e",
            L"\u80fd\u529b\u3000\u591a\u5c4f\u5c4f\u5207\u6362\u3001\u8fdc\u7a0b\u5206\u8fa8\u7387\u3001\u89e6\u63a7\u56de\u4f20\u3001\u526a\u8d34\u677f\uff08\u6587\u672c + \u56fe\u7247\uff09",
            L"\u670d\u52a1\u3000\u6587\u4ef6\u4f20\u8f93\uff08\u65ad\u70b9\u7eed\u4f20 + \u76ee\u5f55\u7ba1\u7406\uff09\u3001\u7aef\u53e3\u6620\u5c04\u3001\u5c40\u57df\u7f51\u53d1\u73b0",
            L"\u5bf9\u6807\u3000\u7f51\u6613 UU \u8fdc\u7a0b\u7684\u5f00\u6e90\u5b9e\u73b0\uff0c\u534f\u8bae\u4e0e UI \u5747\u4e3a\u72ec\u7acb\u5b9e\u73b0"
        };
        for (int i = 0; i < 10; i++) {
            RECT rr = { x0 + 22, 110 + i * 44, x0 + cw - 22, 132 + i * 44 };
            draw_text(dc, rr, lines[i], i == 0 ? UC_TXT : UC_TXT2, i == 0 ? gFont : gFontS, DT_LEFT);
            if (i < 9) {
                RECT dl = { x0 + 22, 138 + i * 44, x0 + cw - 22, 139 + i * 44 };
                fill_rect(dc, dl, UC_CARDLINE);
            }
        }
    }
}


// ================= UU 远程 1:1 界面（窗口 1380x1020 物理 / 920x680 逻辑 @150% DPI）=================
#define UU_SIDEW 360
#define UU_X0    424
#define UU_X1    1320

// UTF-8 字面量 -> 宽字符（8 槽轮转，够用）
static const wchar_t* u8(const char* s) {
    static wchar_t buf[8][512];
    static int k = 0;
    wchar_t* b = buf[k = (k + 1) & 7];
    MultiByteToWideChar(CP_UTF8, 0, s ? s : "", -1, b, 512);
    return b;
}

// 虚线圆角框
static void uu_dash_round(HDC dc, RECT r, int rad, COLORREF c) {
    HBRUSH br = CreateSolidBrush(c);
    const int dash = 4, gap = 4, rr = rad / 2;
    for (int x = r.left + rr; x < r.right - rr; x += dash + gap) {
        int xe = x + dash; if (xe > r.right - rr) xe = r.right - rr;
        RECT a = { x, r.top, xe, r.top + 1 }; FillRect(dc, &a, br);
        RECT b = { x, r.bottom - 1, xe, r.bottom }; FillRect(dc, &b, br);
    }
    for (int y = r.top + rr; y < r.bottom - rr; y += dash + gap) {
        int ye = y + dash; if (ye > r.bottom - rr) ye = r.bottom - rr;
        RECT a = { r.left, y, r.left + 1, ye }; FillRect(dc, &a, br);
        RECT b = { r.right - 1, y, r.right, ye }; FillRect(dc, &b, br);
    }
    for (int k = 0; k < 4; k++) {
        int cx = (k == 0 || k == 3) ? r.left + rr : r.right - rr;
        int cy = (k < 2) ? r.top + rr : r.bottom - rr;
        for (int t = 0; t <= 4; t++) {
            double ang = 3.14159265 * (k * 90 + t * 4) / 180.0;
            int px = cx - (int)(rr * cos(ang));
            int py = cy - (int)(rr * sin(ang));
            SetPixel(dc, px, py, c);
        }
    }
    DeleteObject(br);
}

// 胶囊按钮
static void uu_pill(HDC dc, RECT r, const wchar_t* t, int active, int hot) {
    int rad = r.bottom - r.top;
    round_rect(dc, r, rad, active ? UC_BLUED : (hot ? UC_HOVER : UC_BG),
               active ? UC_BLUED : UC_LINE);
    draw_text(dc, r, t, active ? RGB(0xFF, 0xFF, 0xFF) : UC_TXT, gFontS, DT_CENTER);
}

// 深色状态胶囊（在线 / 离线）
static void uu_chip(HDC dc, RECT r, const wchar_t* t, int online) {
    round_rect(dc, r, r.bottom - r.top, RGB(0x1F, 0x23, 0x29), RGB(0x1F, 0x23, 0x29));
    HBRUSH b = CreateSolidBrush(online ? RGB(0x2B, 0xC2, 0x6B) : RGB(0x8A, 0x8F, 0x99));
    HGDIOBJ ob = SelectObject(dc, b);
    HGDIOBJ op = SelectObject(dc, GetStockObject(NULL_PEN));
    int d = 8, cy = (r.top + r.bottom) / 2;
    Ellipse(dc, r.left + 12, cy - d / 2, r.left + 12 + d, cy + d / 2);
    SelectObject(dc, ob);
    SelectObject(dc, op);
    DeleteObject(b);
    RECT tr = { r.left + 26, r.top, r.right - 8, r.bottom };
    draw_text(dc, tr, t, RGB(0xFF, 0xFF, 0xFF), gFontS, DT_LEFT);
}

// 顶部右侧窗口图标（下载/铃铛/用户/菜单 为装饰，最小化/关闭 生效）
static void uu_winicons(HDC dc, int w) {
    int y = 24;
    int ids[4] = { 0, 0, 0, 0 };
    (void)ids;
    for (int i = 0; i < 4; i++) {
        int x = w - 414 + i * 78;
        RECT ir = { x, y, x + 22, y + 22 };
        uu_shape(dc, UC_TXT2, 1, i == 0 ? 5 : (i == 1 ? 4 : (i == 2 ? 2 : 6)), ir);
    }
    RECT sep = { w - 336, y - 4, w - 335, y + 26 };
    fill_rect(dc, sep, UC_LINE);
    // 最小化
    RECT mn = { w - 100, 14, w - 60, 54 };
    HGDIOBJ op = SelectObject(dc, CreatePen(PS_SOLID, 2, UC_TXT2));
    MoveToEx(dc, mn.left + 16, (mn.top + mn.bottom) / 2, NULL);
    LineTo(dc, mn.left + 16 + 14, (mn.top + mn.bottom) / 2);
    DeleteObject(SelectObject(dc, op));
    // 关闭
    RECT cl = { w - 52, 14, w - 12, 54 };
    HGDIOBJ op2 = SelectObject(dc, CreatePen(PS_SOLID, 2, UC_TXT2));
    MoveToEx(dc, cl.left + 14, cl.top + 14, NULL); LineTo(dc, cl.left + 28, cl.top + 28);
    MoveToEx(dc, cl.left + 28, cl.top + 14, NULL); LineTo(dc, cl.left + 14, cl.top + 28);
    DeleteObject(SelectObject(dc, op2));
}

// 侧栏：品牌 + 我的设备分组 + 设备行 + 全部设备 + 云设备 + 远程协助 + 底部设置
static void uu_sidebar(HDC dc, int w, int h) {
    RECT side = { 0, 0, UU_SIDEW, h };
    fill_rect(dc, side, UC_SIDE);
    RECT line = { UU_SIDEW - 1, 0, UU_SIDEW, h };
    fill_rect(dc, line, UC_LINE);

    RECT logo = { 24, 24, 48, 48 };
    round_rect(dc, logo, 7, UC_BLUE, UC_BLUE);
    RECT brand = { 58, 20, UU_SIDEW - 20, 52 };
    draw_text(dc, brand, L"OpenGV", UC_TXT, gFontM, DT_LEFT);

    // 「我的设备」分组行
    int y = 100;
    RECT gi = { 24, y + 4, 44, y + 24 };
    uu_shape(dc, UC_TXT2, 1, 2, gi);
    RECT gt = { 52, y, UU_SIDEW - 46, y + 28 };
    draw_text(dc, gt, u8("\u6211\u7684\u8bbe\u5907"), UC_TXT, gFontM, DT_LEFT);
    RECT ga = { UU_SIDEW - 40, y + 2, UU_SIDEW - 24, y + 26 };
    draw_text(dc, ga, L"\u2303", UC_TXT2, gFontS, DT_CENTER);

    // 设备行：本机（在线）+ 局域网发现设备（前 3 个）
    int n = 0;
    for (int i = 0; i < 4; i++) {
        int ry = 136 + i * 64;
        if (ry + 60 > h - 200) break;
        int active = (i == 0 && gNav == 0);
        RECT rr = { 12, ry, UU_SIDEW - 12, ry + 60 };
        if (active) {
            round_rect(dc, rr, 8, UC_SEL, UC_SEL);
            RECT bar = { 12, ry + 14, 15, ry + 46 };
            fill_rect(dc, bar, UC_BLUE);
        } else if (gHomeHover == UI_DEV_BASE + i) {
            round_rect(dc, rr, 8, UC_HOVER, UC_HOVER);
        }
        if (i == 0) {
            HBRUSH b = CreateSolidBrush(RGB(0x2B, 0xC2, 0x6B));
            HGDIOBJ ob = SelectObject(dc, b);
            HGDIOBJ op = SelectObject(dc, GetStockObject(NULL_PEN));
            Ellipse(dc, 34, ry + 26, 42, ry + 34);
            SelectObject(dc, ob);
            SelectObject(dc, op);
            DeleteObject(b);
        }
        RECT di = { 56, ry + 18, 80, ry + 42 };
        round_rect(dc, di, 6, active ? UC_BLUE : RGB(0xC9, 0xD3, 0xDF), active ? UC_BLUE : RGB(0xC9, 0xD3, 0xDF));
        const wchar_t* nmw = i == 0 ? L"9950Station" : u8("局域网设备");
        RECT nt = { 92, ry + 12, UU_SIDEW - 24, ry + 40 };
        draw_text(dc, nt, nmw, UC_TXT, gFont, DT_LEFT);
        RECT st = { 92, ry + 34, UU_SIDEW - 24, ry + 56 };
        draw_text(dc, st, u8(i == 0 ? "192.168.66.21" : "LAN"), UC_TXT2, gFontS, DT_LEFT);
        add_hit(UI_DEV_BASE + i, rr.left, rr.top, rr.right, rr.bottom);
        n++;
    }

    int ly = 136 + n * 64 + 8;
    // 全部设备
    RECT ai = { 26, ly + 4, 44, ly + 22 };
    uu_shape(dc, UC_BLUE, 1, 2, ai);
    RECT at2 = { 52, ly, UU_SIDEW - 24, ly + 28 };
    draw_text(dc, at2, u8("全部设备"), UC_TXT2, gFontM, DT_LEFT);
    ly += 44;

    // 云设备分组
    RECT ci = { 26, ly + 4, 44, ly + 22 };
    uu_shape(dc, UC_TXT2, 1, 3, ci);
    RECT ct = { 52, ly, UU_SIDEW - 40, ly + 28 };
    draw_text(dc, ct, u8("云设备"), UC_TXT2, gFontM, DT_LEFT);
    ly += 40;
    RECT c1 = { 52, ly, UU_SIDEW - 24, ly + 28 };
    draw_text(dc, c1, u8("1660S 云电脑"), UC_TXT2, gFont, DT_LEFT);
    ly += 38;
    RECT c2 = { 52, ly, UU_SIDEW - 24, ly + 28 };
    draw_text(dc, c2, u8("市场"), UC_TXT2, gFont, DT_LEFT);
    ly += 46;

    // 远程协助
    RECT ri2 = { 26, ly + 4, 44, ly + 22 };
    uu_shape(dc, UC_TXT2, 1, 5, ri2);
    RECT rt2 = { 52, ly, UU_SIDEW - 24, ly + 28 };
    draw_text(dc, rt2, u8("远程协助"), UC_TXT2, gFontM, DT_LEFT);
    ly += 40;
    RECT r1 = { 52, ly, UU_SIDEW - 24, ly + 28 };
    draw_text(dc, r1, u8("开始协助"), UC_TXT2, gFont, DT_LEFT);
    ly += 38;
    RECT r2 = { 52, ly, UU_SIDEW - 24, ly + 28 };
    draw_text(dc, r2, u8("收藏设备"), UC_TXT2, gFont, DT_LEFT);

    // 底部设置
    int sy = h - 56;
    int sactive = (gNav == 3);
    RECT sr = { 12, sy, UU_SIDEW - 12, sy + 48 };
    if (sactive) round_rect(dc, sr, 8, UC_SEL, UC_SEL);
    else if (gHomeHover == UI_NAV_SETTINGS) round_rect(dc, sr, 8, UC_HOVER, UC_HOVER);
    if (sactive) { RECT bar = { 12, sy + 14, 15, sy + 34 }; fill_rect(dc, bar, UC_BLUE); }
    RECT si = { 28, sy + 14, 48, sy + 34 };
    uu_shape(dc, sactive ? UC_BLUE : UC_TXT2, 1, 3, si);
    RECT st2 = { 60, sy + 8, UU_SIDEW - 24, sy + 40 };
    draw_text(dc, st2, u8("设置"), sactive ? UC_TXT : UC_TXT2, gFont, DT_LEFT);
    add_hit(UI_NAV_SETTINGS, sr.left, sr.top, sr.right, sr.bottom);
}

// 远程控制页（仿 UU 设备详情页）
static void uu_remote_page(HDC dc, int w, int h) {
    (void)h;
    uu_chip(dc, (RECT){ UU_X0, 104, UU_X0 + 82, 134 }, u8("在线"), 1);

    // 目标名（地址）
    wchar_t nm[160] = { 0 };
    wcsncpy(nm, gInput, 150);
    RECT nt = { UU_X0, 138, UU_X1 - 60, 194 };
    draw_text(dc, nt, nm, UC_TXT, gFontH, DT_LEFT);
    // 三点菜单
    HBRUSH b = CreateSolidBrush(UC_TXT2);
    HGDIOBJ ob = SelectObject(dc, b);
    HGDIOBJ op = SelectObject(dc, GetStockObject(NULL_PEN));
    for (int i = 0; i < 3; i++) Ellipse(dc, UU_X1 - 44, 152 + i * 10, UU_X1 - 38, 158 + i * 10);
    SelectObject(dc, ob);
    SelectObject(dc, op);
    DeleteObject(b);

    // 大图卡：渐变 + 进入桌面
    RECT hero = { UU_X0, 200, UU_X1, 556 };
    HRGN rgn = CreateRoundRectRgn(hero.left, hero.top, hero.right + 1, hero.bottom + 1, 24, 24);
    int saved = SaveDC(dc);
    SelectClipRgn(dc, rgn);
    uu_vgrad(dc, hero, RGB(0x3D, 0x7B, 0xFF), RGB(0x58, 0xCB, 0xE8));
    RestoreDC(dc, saved);
    DeleteObject(rgn);
    RECT hc = { hero.left, hero.top + 150, hero.right, hero.top + 200 };
    draw_text(dc, hc, u8("进入桌面 →"), RGB(0xFF, 0xFF, 0xFF), gFontB, DT_CENTER);
    add_hit(UI_CONNECT, hero.left, hero.top, hero.right, hero.bottom);

    // 五项工具条
    int ty = 556, th = 76;
    RECT tb = { UU_X0, ty, UU_X1, ty + th };
    round_rect(dc, tb, 0, UC_BG, UC_CARDLINE);
    const wchar_t* items[5] = { u8("连接"), u8("文件传输"), u8("终端"), u8("端口映射"), u8("更多") };
    int ids[5] = { UI_CONNECT, UI_NAV_FILES, UI_CONNECT + 301, UI_CONNECT + 302, UI_CONNECT + 303 };
    int cw = (UU_X1 - UU_X0) / 5;
    for (int i = 0; i < 5; i++) {
        RECT ir = { UU_X0 + i * cw, ty, UU_X0 + (i + 1) * cw, ty + th };
        int hot = (gHomeHover == ids[i]);
        if (hot) fill_rect(dc, ir, UC_HOVER);
        RECT ic = { ir.left + cw / 2 - 11, ty + 16, ir.left + cw / 2 + 11, ty + 38 };
        uu_shape(dc, hot ? UC_BLUE : UC_TXT2, 1, i == 0 ? 0 : (i == 1 ? 1 : (i == 2 ? 6 : (i == 3 ? 5 : 2))), ic);
        RECT tx = { ir.left, ty + 42, ir.right, ty + 68 };
        draw_text(dc, tx, items[i], hot ? UC_BLUE : UC_TXT, gFontS, DT_CENTER);
        if (i) { RECT sp = { ir.left, ty + 20, ir.left + 1, ty + th - 20 }; fill_rect(dc, sp, UC_CARDLINE); }
        add_hit(ids[i], ir.left, ir.top, ir.right, ir.bottom);
    }

    // 快速启动
    RECT qt = { UU_X0, 652, UU_X1, 686 };
    draw_text(dc, qt, u8("快速启动"), UC_TXT, gFontB, DT_LEFT);
    RECT qc = { UU_X0, 692, UU_X1, 940 };
    uu_dash_round(dc, qc, 20, RGB(0xD9, 0xDC, 0xE1));
    int cx = (UU_X0 + UU_X1) / 2, cy = 796;
    HBRUSH gb = CreateSolidBrush(RGB(0xEC, 0xEE, 0xF2));
    HGDIOBJ ob2 = SelectObject(dc, gb);
    HGDIOBJ op2 = SelectObject(dc, GetStockObject(NULL_PEN));
    Ellipse(dc, cx - 38, cy - 38, cx + 38, cy + 38);
    SelectObject(dc, ob2);
    SelectObject(dc, op2);
    DeleteObject(gb);
    RECT plus = { cx - 20, cy - 20, cx + 20, cy + 20 };
    draw_text(dc, plus, L"+", UC_TXT2, gFontB, DT_CENTER);
    RECT at = { cx - 60, cy + 44, cx + 60, cy + 74 };
    draw_text(dc, at, u8("添加"), UC_TXT2, gFontS, DT_CENTER);

    // 地址输入框 + 连接按钮
    RECT ef = { UU_X0, 952, UU_X0 + 428, 998 };
    round_rect(dc, ef, 10, UC_FIELD, UC_LINE);
    RECT et = { ef.left + 18, ef.top, ef.right - 12, ef.bottom };
    draw_text(dc, et, gInput, UC_TXT, gFont, DT_LEFT);
    add_hit(UI_CONNECT + 100, ef.left, ef.top, ef.right, ef.bottom);
    RECT cb = { UU_X0 + 448, 952, UU_X0 + 588, 998 };
    round_rect(dc, cb, 10, gHomeHover == UI_CONNECT + 300 ? RGB(0x4A, 0x86, 0xFF) : UC_BLUED,
               gHomeHover == UI_CONNECT + 300 ? RGB(0x4A, 0x86, 0xFF) : UC_BLUED);
    draw_text(dc, cb, u8("连接"), RGB(0xFF, 0xFF, 0xFF), gFontB, DT_CENTER);
    add_hit(UI_CONNECT + 300, cb.left, cb.top, cb.right, cb.bottom);
}

// 我的设备页
static void uu_devices_page(HDC dc, int w, int h) {
    (void)h;
    RECT tt = { UU_X0, 104, UU_X1, 160 };
    draw_text(dc, tt, u8("我的设备"), UC_TXT, gFontH, DT_LEFT);

    // 本机卡
    RECT self = { UU_X0, 176, UU_X1, 264 };
    round_rect(dc, self, 10, UC_BG, UC_CARDLINE);
    HBRUSH b = CreateSolidBrush(RGB(0x2B, 0xC2, 0x6B));
    HGDIOBJ ob = SelectObject(dc, b);
    HGDIOBJ op = SelectObject(dc, GetStockObject(NULL_PEN));
    Ellipse(dc, UU_X0 + 24, 214, UU_X0 + 34, 224);
    SelectObject(dc, ob);
    SelectObject(dc, op);
    DeleteObject(b);
    {
        char line[512] = { 0 };
        strncpy(line, gDevSelf, sizeof line - 1);
        char* p1 = strchr(line, '|');
        if (p1) *p1 = 0;
        RECT n1 = { UU_X0 + 48, 190, UU_X1 - 24, 222 };
        draw_text(dc, n1, u8(line[0] ? line : "9950Station"), UC_TXT, gFontB, DT_LEFT);
        RECT n2 = { UU_X0 + 48, 224, UU_X1 - 24, 252 };
        draw_text(dc, n2, u8(p1 ? p1 + 1 : "本机"), UC_TXT2, gFontS, DT_LEFT);
    }

    // 局域网设备 2 列网格
    int col = 0, row = 0;
    int cw = (UU_X1 - UU_X0 - 24) / 2;
    const char* p = gDevText;
    int idx = 0;
    while (*p && idx < 8) {
        const char* e = strchr(p, '\n');
        size_t len = e ? (size_t)(e - p) : strlen(p);
        char line[256] = { 0 };
        if (len < sizeof line) memcpy(line, p, len);
        char* f1 = strchr(line, '|');
        char* f2 = f1 ? strchr(f1 + 1, '|') : NULL;
        if (f2) *f2 = 0;
        if (f1) *f1 = 0;
        int x = UU_X0 + col * (cw + 24), y = 292 + row * 164;
        RECT card = { x, y, x + cw, y + 148 };
        round_rect(dc, card, 10, gHomeHover == UI_DEV_BASE + idx ? UC_HOVER : UC_BG, UC_CARDLINE);
        RECT nm = { x + 24, y + 22, x + cw - 24, y + 56 };
        draw_text(dc, nm, u8(line), UC_TXT, gFontB, DT_LEFT);
        RECT ad = { x + 24, y + 62, x + cw - 24, y + 90 };
        draw_text(dc, ad, u8(f1 ? f1 + 1 : ""), UC_TXT2, gFontS, DT_LEFT);
        RECT rs = { x + 24, y + 96, x + cw - 24, y + 124 };
        draw_text(dc, rs, u8(f2 ? f2 + 1 : ""), UC_BLUE, gFontS, DT_LEFT);
        add_hit(UI_DEV_BASE + idx, card.left, card.top, card.right, card.bottom);
        idx++;
        col++;
        if (col == 2) { col = 0; row++; }
        if (!e) break;
        p = e + 1;
    }
    if (idx == 0) {
        RECT e1 = { UU_X0, 300, UU_X1, 340 };
        draw_text(dc, e1, u8("正在搜索局域网内的 OpenGV 被控端…"), UC_TXT2, gFont, DT_LEFT);
    }
    (void)w;
}

static void draw_home(HDC dc, int w, int h) {
    draw_home_uu(dc, w, h);
    if (gUiSavedDc) { RestoreDC(dc, gUiSavedDc); gUiSavedDc = 0; }
}

static LRESULT CALLBACK HomeProc(HWND h, UINT msg, WPARAM wp, LPARAM lp) {
    switch (msg) {
    case WM_ERASEBKGND:
        return 1;
    case WM_PAINT: {
        PAINTSTRUCT ps;
        HDC dc0 = BeginPaint(h, &ps);
        RECT rc; GetClientRect(h, &rc);
        HDC dc = CreateCompatibleDC(dc0);
        HBITMAP bmp = CreateCompatibleBitmap(dc0, rc.right, rc.bottom);
        HGDIOBJ ob = SelectObject(dc, bmp);
        draw_home(dc, rc.right, rc.bottom);
        BitBlt(dc0, 0, 0, rc.right, rc.bottom, dc, 0, 0, SRCCOPY);
        SelectObject(dc, ob);
        DeleteObject(bmp);
        DeleteDC(dc);
        EndPaint(h, &ps);
        return 0;
    }
    case WM_MOUSEMOVE: {
        int x = GET_X_LPARAM_(lp), y = GET_Y_LPARAM_(lp);
        POINT p = { x, y };
        int hit = 0;
        for (int i = 0; i < gHitN; i++) if (PtInRect(&gHits[i].rc, p)) { hit = gHits[i].id; break; }
        if (hit != gHomeHover) { gHomeHover = hit; InvalidateRect(h, NULL, FALSE); }
        TRACKMOUSEEVENT tme = { sizeof(tme), TME_LEAVE, h, 0 };
        TrackMouseEvent(&tme);
        return 0;
    }
    case WM_MOUSELEAVE:
        if (gHomeHover) { gHomeHover = 0; InvalidateRect(h, NULL, FALSE); }
        return 0;
    case WM_MOUSEWHEEL: {
        int delta = GET_WHEEL_DELTA_WPARAM(lp);
        POINT pt = { GET_X_LPARAM_(lp), GET_Y_LPARAM_(lp) };
        ScreenToClient(h, &pt);
        if (gNav == 1) {
            RECT rc;
            GetClientRect(h, &rc);
            int x0 = 244;
            int cw1 = (rc.right - x0 - 40 - 24) / 2;
            if (pt.y >= 120 && pt.y <= rc.bottom - 96) {
                int step = delta > 0 ? -2 : 2;
                if (pt.x < x0 + cw1 + 12) {
                    gFsOffL += step;
                    if (gFsOffL < 0) gFsOffL = 0;
                } else {
                    gFsOffR += step;
                    if (gFsOffR < 0) gFsOffR = 0;
                }
                InvalidateRect(h, NULL, FALSE);
            }
        }
        return 0;
    }
    case WM_LBUTTONDOWN: {
        SetFocus(h);
        int x = GET_X_LPARAM_(lp), y = GET_Y_LPARAM_(lp);
        POINT p = { x, y };
        char dbg[128];
        for (int i = 0; i < gHitN; i++) {
            if (PtInRect(&gHits[i].rc, p)) {
                int id = gHits[i].id;
                snprintf(dbg, sizeof dbg, "hit id=%d x=%d y=%d n=%d", id, x, y, gHitN);
                vlog(dbg);
                if (id >= UI_NAV_REMOTE && id <= UI_NAV_HOME) { gNav = id - UI_NAV_REMOTE; if (id == UI_NAV_FILES) { push(EV_UI, id, 0, 0, 0); } }
                else if (id == UI_CONNECT + 100) { gInputFocus = 1; gPwFocus = 0; }
                else if (id == UI_CONNECT + 130) { gPwFocus = 1; gInputFocus = 0; }
                else if (id >= UI_DEV_BASE && id < UI_DEV_BASE + 8) { push(EV_UI, id, 0, 0, 0); }
                else if (id >= UI_FS_LOCAL && id < UI_FS_LOCAL + 80) { gFsSelL = gFsOffL + (id - UI_FS_LOCAL); push(EV_UI, id, gFsSelL, 0, 0); }
                else if (id >= UI_FS_REMOTE && id < UI_FS_REMOTE + 80) { gFsSelR = gFsOffR + (id - UI_FS_REMOTE); push(EV_UI, id, gFsSelR, 0, 0); }
                else if (id == UI_FS_UP_L || id == UI_FS_UP_R || id == UI_FS_UPLOAD || id == UI_FS_DOWN ||
             id == UI_FS_MKDIR || id == UI_FS_RENAME || id == UI_FS_DEL) { push(EV_UI, id, 0, 0, 0); }
                else if (id >= UI_SET_QUALITY && id < UI_SET_QUALITY + 4) { gSetQuality = id - UI_SET_QUALITY; push(EV_UI, id, 0, 0, 0); }
                else if (id >= UI_SET_FPS && id < UI_SET_FPS + 5) { static const int fv[5] = { 30, 60, 90, 120, 144 }; gSetFps = fv[id - UI_SET_FPS]; push(EV_UI, id, gSetFps, 0, 0); }
                else if (id == UI_SET_PRIVACY) { gSetPrivacy = !gSetPrivacy; push(EV_UI, id, gSetPrivacy, 0, 0); }
                else if (id == UI_SET_AUTO) { gSetAuto = !gSetAuto; push(EV_UI, id, gSetAuto, 0, 0); }
                else if (id == UI_CONNECT || id == UI_CONNECT + 300) { gInputFocus = 0; gPwFocus = 0; push(EV_UI, UI_CONNECT, 0, 0, 0); }
                else if (id >= UI_CONNECT + 200 && id <= UI_CONNECT + 208) {
                    if (id == UI_CONNECT + 200) wcscpy(gInput, L"127.0.0.1:47000");
                    else wcscpy(gInput, L"192.168.1.20:47000");
                    push(EV_UI, UI_CONNECT, 0, 0, 0);
                }
                InvalidateRect(h, NULL, FALSE);
                return 0;
            }
        }
        snprintf(dbg, sizeof dbg, "miss x=%d y=%d n=%d", x, y, gHitN);
        vlog(dbg);
        gInputFocus = 0;
        gPwFocus = 0;
        // 空白区域拖动窗口
        ReleaseCapture();
        SendMessageW(gMain, WM_NCLBUTTONDOWN, HTCAPTION, 0);
        return 0;
    }
    case WM_CHAR: {
        if (gPwFocus) {
            int pn = (int)wcslen(gPwInput);
            if (wp == 8) { if (pn > 0) gPwInput[pn - 1] = 0; }
            else if (wp == 13) { gPwFocus = 0; push(EV_UI, UI_CONNECT, 0, 0, 0); }
            else if (wp >= 32 && wp < 127 && pn < 60) { gPwInput[pn] = (wchar_t)wp; gPwInput[pn + 1] = 0; }
            InvalidateRect(h, NULL, FALSE);
            return 0;
        }
        if (!gInputFocus) return 0;
        int n = (int)wcslen(gInput);
        if (wp == 8) { if (n > 0) gInput[n - 1] = 0; }
        else if (wp == 22) {
            if (OpenClipboard(h)) {
                HANDLE hd = GetClipboardData(CF_UNICODETEXT);
                if (hd) {
                    const wchar_t* s = (const wchar_t*)GlobalLock(hd);
                    if (s) {
                        for (int i = 0; s[i] && n < 120; i++) gInput[n++] = s[i];
                        gInput[n] = 0;
                        GlobalUnlock(hd);
                    }
                }
                CloseClipboard();
            }
        } else if (wp == 13) { gInputFocus = 0; push(EV_UI, UI_CONNECT, 0, 0, 0); }
        else if (wp >= 32 && wp < 127 && n < 120) { gInput[n] = (wchar_t)wp; gInput[n + 1] = 0; }
        InvalidateRect(h, NULL, FALSE);
        return 0;
    }
    case WM_LBUTTONDBLCLK:
        return 0;
    }
    return DefWindowProcW(h, msg, wp, lp);
}

static const wchar_t* kClass = L"OgvClientView";

extern "C" {

// apply_round_corners：Win11 圆角（DWMWCP_ROUND，8px 物理半径）。
// 窗口最大化/贴靠时 DWM 自动恢复直角；老系统无此 API 则静默跳过。
static void apply_round_corners(HWND hwnd) {
    HMODULE dwm = LoadLibraryW(L"dwmapi.dll");
    if (!dwm) return;
    typedef HRESULT (WINAPI *PFN_DSWA)(HWND, DWORD, LPCVOID, DWORD);
    PFN_DSWA fn = (PFN_DSWA)GetProcAddress(dwm, "DwmSetWindowAttribute");
    if (!fn) return;
    const DWORD DWMWA_WINDOW_CORNER_PREFERENCE = 33;
    const DWORD DWMWCP_ROUND = 2;
    DWORD pref = DWMWCP_ROUND;
    fn(hwnd, DWMWA_WINDOW_CORNER_PREFERENCE, &pref, sizeof(pref));
}

__declspec(dllexport) void* ogv_view_create(const char* title, int w, int h) {
    static int inited = 0;
    if (!inited) {
        {
            HMODULE u = GetModuleHandleW(L"user32.dll");
            typedef BOOL (WINAPI *PFN_SetCtx)(void*);
            PFN_SetCtx f = (PFN_SetCtx)GetProcAddress(u, "SetProcessDpiAwarenessContext");
            if (f) f((void*)-4);  // PER_MONITOR_AWARE_V2
            else SetProcessDPIAware();
        }
        WNDCLASSEXW wc = { sizeof(wc) };
        wc.style = CS_HREDRAW | CS_VREDRAW | CS_OWNDC;
        wc.lpfnWndProc = WndProc;
        wc.hInstance = GetModuleHandleW(NULL);
        wc.hCursor = LoadCursorW(NULL, MAKEINTRESOURCEW(32512));
        wc.lpszClassName = kVideoClass;
        wc.hbrBackground = (HBRUSH)GetStockObject(BLACK_BRUSH);
        RegisterClassExW(&wc);

        WNDCLASSEXW wm = { sizeof(wm) };
        wm.style = CS_DROPSHADOW;
        wm.lpfnWndProc = MainProc;
        wm.hInstance = GetModuleHandleW(NULL);
        wm.hCursor = LoadCursorW(NULL, MAKEINTRESOURCEW(32512));
        wm.lpszClassName = kMainClass;
        wm.hbrBackground = CreateSolidBrush(RGB(0x0B, 0x0D, 0x11));
        RegisterClassExW(&wm);

        WNDCLASSEXW wb = { sizeof(wb) };
        wb.style = CS_HREDRAW | CS_VREDRAW;
        wb.lpfnWndProc = BarProc;
        wb.hInstance = GetModuleHandleW(NULL);
        wb.hCursor = LoadCursorW(NULL, MAKEINTRESOURCEW(32512));
        wb.lpszClassName = kTopClass;
        RegisterClassExW(&wb);
        wb.lpszClassName = kBotClass;
        RegisterClassExW(&wb);

        WNDCLASSEXW wh = { sizeof(wh) };
        wh.style = CS_HREDRAW | CS_VREDRAW;
        wh.lpfnWndProc = HomeProc;
        wh.hInstance = GetModuleHandleW(NULL);
        wh.hCursor = LoadCursorW(NULL, MAKEINTRESOURCEW(32512));
        wh.lpszClassName = kHomeClass;
        RegisterClassExW(&wh);

        WNDCLASSEXW wcc = { sizeof(wcc) };
        wcc.style = CS_HREDRAW | CS_VREDRAW;
        wcc.lpfnWndProc = CCProc;
        wcc.hInstance = GetModuleHandleW(NULL);
        wcc.hCursor = LoadCursorW(NULL, MAKEINTRESOURCEW(32512));
        wcc.lpszClassName = kCCClass;
        wcc.hbrBackground = CreateSolidBrush(RGB(0xFF, 0xFF, 0xFF));
        RegisterClassExW(&wcc);

        WNDCLASSEXW wk = { sizeof(wk) };
        wk.style = CS_HREDRAW | CS_VREDRAW;
        wk.lpfnWndProc = BallProc;
        wk.hInstance = GetModuleHandleW(NULL);
        wk.hCursor = LoadCursorW(NULL, MAKEINTRESOURCEW(32512));
        wk.lpszClassName = kBallClass;
        RegisterClassExW(&wk);
        wk.lpfnWndProc = InfoProc;
        wk.lpszClassName = kInfoClass;
        RegisterClassExW(&wk);
        inited = 1;
    }
    wchar_t wt[512];
    MultiByteToWideChar(CP_UTF8, 0, title ? title : "OpenGV", -1, wt, 512);
    int sw = GetSystemMetrics(SM_CXSCREEN), sh = GetSystemMetrics(SM_CYSCREEN);
    int px = (sw - w) / 2, py = (sh - h) / 2;
    if (px < 0) px = 0;
    if (py < 0) py = 0;
    gMain = CreateWindowExW(0, kMainClass, wt, WS_POPUP | WS_CLIPCHILDREN,
                            px, py, w, h, NULL, NULL, GetModuleHandleW(NULL), NULL);
    if (!gMain) return NULL;
    apply_round_corners(gMain);   // 主窗口 + 会话窗口共用 gMain，统一圆角
    gVideo = CreateWindowExW(0, kVideoClass, L"", WS_CHILD | WS_VISIBLE | WS_TABSTOP,
                             0, 0, w, h, gMain, NULL, GetModuleHandleW(NULL), NULL);
    gTop = CreateWindowExW(0, kTopClass, L"", WS_CHILD | WS_VISIBLE,
                           0, 0, w, 60, gMain, NULL, GetModuleHandleW(NULL), NULL);
    gBot = CreateWindowExW(0, kBotClass, L"", WS_CHILD | WS_VISIBLE,
                           0, 0, w, 26, gMain, NULL, GetModuleHandleW(NULL), NULL);
    cc_layout();
    gCC = CreateWindowExW(WS_EX_TOOLWINDOW, kCCClass, L"", WS_POPUP | WS_BORDER,
                          0, 0, 240, gCCHeight, gMain, NULL, GetModuleHandleW(NULL), NULL);
    // UU 统计球：顶层弹窗（flip-model swapchain 会盖住 GDI 子窗口，必须顶层）；
    // TOOLWINDOW 不进任务栏、LAYERED 半透明、NOACTIVATE 不抢焦点、TRANSPARENT 点击穿透。
    gBall = CreateWindowExW(WS_EX_TOOLWINDOW | WS_EX_LAYERED | WS_EX_NOACTIVATE | WS_EX_TRANSPARENT,
                            kBallClass, L"", WS_POPUP, 0, 0, 176, 232, gMain, NULL,
                            GetModuleHandleW(NULL), NULL);
    if (gBall) {
        SetLayeredWindowAttributes(gBall, 0, 153, LWA_ALPHA);   // UU 浮窗约 60% 不透明度
        HRGN rgn = CreateRoundRectRgn(0, 0, 177, 233, 16, 16);
        SetWindowRgn(gBall, rgn, TRUE);
    } else {
        wchar_t eb[64]; wsprintfW(eb, L"ball create failed err=%lu", GetLastError());
        OutputDebugStringW(eb);
    }
    // 连接信息浮窗：初始隐藏，点信号图标弹出（InfoProc 自绘，失焦自隐）
    gInfoPane = CreateWindowExW(WS_EX_TOOLWINDOW, kInfoClass, L"", WS_POPUP | WS_BORDER,
                                0, 0, 280, 300, gMain, NULL, GetModuleHandleW(NULL), NULL);
    gHome = CreateWindowExW(0, kHomeClass, L"", WS_CHILD | WS_VISIBLE | WS_TABSTOP,
                            0, 0, w, h, gMain, NULL, GetModuleHandleW(NULL), NULL);
    gFsEdit = CreateWindowExW(WS_EX_CLIENTEDGE, L"EDIT", L"",
                              WS_CHILD | ES_AUTOHSCROLL, 0, 0, 288, 24, gHome,
                              (HMENU)(INT_PTR)UI_FS_EDIT, GetModuleHandleW(NULL), NULL);
    if (gFsEdit) SendMessageW(gFsEdit, WM_SETFONT, (WPARAM)gFontS, TRUE);
    layout_children();
    HWND hwnd = gVideo;
    RAWINPUTDEVICE rid;
    rid.usUsagePage = 0x01;
    rid.usUsage = 0x02;
    rid.dwFlags = RIDEV_INPUTSINK;
    rid.hwndTarget = hwnd;
    BOOL regOk = RegisterRawInputDevices(&rid, 1, sizeof(rid));
    {
        FILE* f = fopen("E:/Project/OpenGV-go/bin/rawinput.log", "a");
        if (f) { fprintf(f, "RegisterRawInputDevices ok=%d err=%lu\n", (int)regOk, GetLastError()); fclose(f); }
    }
    ShowWindow(gMain, SW_SHOW);
    UpdateWindow(gMain);
    SetFocus(gVideo);
    return gMain;
}

__declspec(dllexport) void* ogv_view_video(void* hwnd) { (void)hwnd; return gVideo; }

__declspec(dllexport) void ogv_view_show_page(int page) {
    gPage = page ? 1 : 0;
    gAspectBar = gPage ? 60 : 0;   // 会话页：60 标题栏（无底部状态条，统计进悬浮球）
    if (gPage && !gSessStart) gSessStart = GetTickCount();
    if (!gPage) gSessStart = 0;
    if (!gPage && gBall) ShowWindow(gBall, SW_HIDE);
    if (gHome) ShowWindow(gHome, gPage == 0 ? SW_SHOW : SW_HIDE);
    fit_window_to_aspect();
    layout_children();
    if (gPage == 0) SetFocus(gHome); else SetFocus(gVideo);
}

__declspec(dllexport) void ogv_view_set_peer(const char* name, const char* mon) {
    MultiByteToWideChar(CP_UTF8, 0, name ? name : "", -1, gPeerName, 128);
    MultiByteToWideChar(CP_UTF8, 0, mon ? mon : "", -1, gPeerMon, 64);
    if (gTop) InvalidateRect(gTop, NULL, FALSE);
}

__declspec(dllexport) void ogv_view_set_ball(const char* utf8) {
    MultiByteToWideChar(CP_UTF8, 0, utf8 ? utf8 : "", -1, gBallText, 1024);
    if (gBall && IsWindowVisible(gBall)) InvalidateRect(gBall, NULL, FALSE);
    if (gInfoPane && IsWindowVisible(gInfoPane)) {
        InvalidateRect(gInfoPane, NULL, FALSE);
        if (gTop) InvalidateRect(gTop, NULL, FALSE);
    }
}

// ogv_view_set_cc_info 接收 6 行 "label|value"（UTF-8），填控制中心连接信息区。
__declspec(dllexport) void ogv_view_set_cc_info(const char* utf8) {
    gCCInfoN = 0;
    wchar_t wbuf[1024] = {};
    if (utf8 && *utf8 && !MultiByteToWideChar(CP_UTF8, 0, utf8, -1, wbuf, 1024)) wbuf[0] = 0;
    wchar_t* p = wbuf;
    while (*p && gCCInfoN < 6) {
        wchar_t* nl = wcschr(p, L'\n');
        if (nl) *nl = 0;
        wcsncpy(gCCInfo[gCCInfoN], p, 159); gCCInfo[gCCInfoN][159] = 0;
        gCCInfoN++;
        if (!nl) break;
        p = nl + 1;
    }
    cc_layout();
    if (gCC) InvalidateRect(gCC, NULL, FALSE);
    if (gInfoPane && IsWindowVisible(gInfoPane)) {
        InvalidateRect(gInfoPane, NULL, FALSE);
        if (gTop) InvalidateRect(gTop, NULL, FALSE);
    }
}

__declspec(dllexport) int ogv_view_input_text(char* buf, int n) {
    int len = WideCharToMultiByte(CP_UTF8, 0, gInput, -1, buf, n, NULL, NULL);
    return len > 0 ? len - 1 : 0;
}

__declspec(dllexport) void ogv_view_set_input(const char* utf8) {
    MultiByteToWideChar(CP_UTF8, 0, utf8 ? utf8 : "", -1, gInput, 128);
    if (gHome) InvalidateRect(gHome, NULL, FALSE);
}

__declspec(dllexport) int ogv_view_password_text(char* buf, int n) {
    int len = WideCharToMultiByte(CP_UTF8, 0, gPwInput, -1, buf, n, NULL, NULL);
    return len > 0 ? len - 1 : 0;
}

__declspec(dllexport) void ogv_view_set_password(const char* utf8) {
    MultiByteToWideChar(CP_UTF8, 0, utf8 ? utf8 : "", -1, gPwInput, 64);
    if (gHome) InvalidateRect(gHome, NULL, FALSE);
}

__declspec(dllexport) void ogv_view_repaint(const char* info) {
    if (info) MultiByteToWideChar(CP_UTF8, 0, info, -1, gInfo, 256);
    if (gTop) InvalidateRect(gTop, NULL, FALSE);
    if (gHome) InvalidateRect(gHome, NULL, FALSE);
}

__declspec(dllexport) void ogv_view_set_settings(int quality, int fps, int privacy, int autoConnect, const char* password) {
    gSetQuality = quality;
    gSetFps = fps;
    gSetPrivacy = privacy;
    gSetAuto = autoConnect;
    if (password) { strncpy(gSetPw, password, sizeof(gSetPw) - 1); gSetPw[sizeof(gSetPw) - 1] = 0; }
    if (gHome) InvalidateRect(gHome, NULL, FALSE);
}

__declspec(dllexport) void ogv_view_set_fs(int side, const char* dir, const char* lines) {
    if (!dir) dir = "";
    if (!lines) lines = "";
    if (side == 0) {
        strncpy(gFsLocalDir, dir, sizeof(gFsLocalDir) - 1);
        strncpy(gFsLocal, lines, sizeof(gFsLocal) - 1);
        gFsSelL = -1;
    } else {
        strncpy(gFsRemoteDir, dir, sizeof(gFsRemoteDir) - 1);
        strncpy(gFsRemote, lines, sizeof(gFsRemote) - 1);
        gFsSelR = -1;
    }
    if (gHome) InvalidateRect(gHome, NULL, FALSE);
}

__declspec(dllexport) void ogv_view_fs_select(int side, int idx) {
    if (side == 0) gFsSelL = idx; else gFsSelR = idx;
    if (gHome) InvalidateRect(gHome, NULL, FALSE);
}

// 文件页名称输入框内容（UTF-8）。
__declspec(dllexport) int ogv_view_fs_input(char* buf, int n) {
    if (!gFsEdit || !buf || n <= 0) return 0;
    wchar_t t[512] = { 0 };
    GetWindowTextW(gFsEdit, t, 511);
    int len = WideCharToMultiByte(CP_UTF8, 0, t, -1, buf, n, NULL, NULL);
    return len > 0 ? len - 1 : 0;
}

__declspec(dllexport) void ogv_view_fs_msg(const char* utf8) {
    if (!utf8) utf8 = "";
    strncpy(gFsMsg, utf8, sizeof(gFsMsg) - 1);
    if (gHome) InvalidateRect(gHome, NULL, FALSE);
}

__declspec(dllexport) void ogv_view_set_devices(const char* utf8) {
    if (!utf8) utf8 = "";
    strncpy(gDevText, utf8, sizeof(gDevText) - 1);
    gDevText[sizeof(gDevText) - 1] = 0;
    if (gHome) InvalidateRect(gHome, NULL, FALSE);
}

__declspec(dllexport) void ogv_view_set_local(const char* utf8) {
    if (!utf8) utf8 = "";
    strncpy(gDevSelf, utf8, sizeof(gDevSelf) - 1);
    gDevSelf[sizeof(gDevSelf) - 1] = 0;
    if (gHome) InvalidateRect(gHome, NULL, FALSE);
}

__declspec(dllexport) void ogv_view_set_info(const char* utf8) {
    MultiByteToWideChar(CP_UTF8, 0, utf8 ? utf8 : "", -1, gInfo, 256);
    if (gTop) InvalidateRect(gTop, NULL, FALSE);
}

__declspec(dllexport) void ogv_view_set_status(const char* l, const char* r) {
    MultiByteToWideChar(CP_UTF8, 0, l ? l : "", -1, gStatL, 300);
    MultiByteToWideChar(CP_UTF8, 0, r ? r : "", -1, gStatR, 300);
    if (gBot) InvalidateRect(gBot, NULL, FALSE);
}

__declspec(dllexport) void ogv_view_set_state(int quality, int privacy, int capture) {
    gQuality = quality; gPrivacyOn = privacy ? 1 : 0; gCaptureOn = capture ? 1 : 0;
    if (gTop) InvalidateRect(gTop, NULL, FALSE);
}

__declspec(dllexport) void ogv_view_set_fullscreen(int on) {
    int want = on ? 1 : 0;
    if (!gMain) { gFullscreen = want; return; }
    if (want && !gFullscreen) GetWindowRect(gMain, &gFsPrev);
    gFullscreen = want;
    gFsBar = 0;
    if (gFullscreen) {
        MONITORINFO mi = { sizeof(mi) };
        GetMonitorInfoW(MonitorFromWindow(gMain, MONITOR_DEFAULTTONEAREST), &mi);
        SetWindowLongW(gMain, GWL_STYLE, WS_POPUP | WS_CLIPCHILDREN);
        SetWindowPos(gMain, HWND_TOP, mi.rcMonitor.left, mi.rcMonitor.top,
                     mi.rcMonitor.right - mi.rcMonitor.left,
                     mi.rcMonitor.bottom - mi.rcMonitor.top, SWP_FRAMECHANGED | SWP_SHOWWINDOW);
    } else {
        RECT r = gFsPrev;
        if (r.right - r.left < 320 || r.bottom - r.top < 240) {
            int w = 1100, h = 700;
            int sw = GetSystemMetrics(SM_CXSCREEN), sh = GetSystemMetrics(SM_CYSCREEN);
            r.left = (sw - w) / 2; r.top = (sh - h) / 2;
            r.right = r.left + w; r.bottom = r.top + h;
        }
        SetWindowPos(gMain, HWND_TOP, r.left, r.top, r.right - r.left, r.bottom - r.top, SWP_SHOWWINDOW);
    }
    fit_window_to_aspect();
    layout_children();
}

__declspec(dllexport) int ogv_view_pump(void* hwnd, OgvEvent* out, int max, int waitMs) {
    if (!hwnd) return -1;
    DWORD start = GetTickCount();
    for (;;) {
        MSG msg;
        while (PeekMessageW(&msg, NULL, 0, 0, PM_REMOVE)) {
            if (msg.message == WM_QUIT) { vlog("pump WM_QUIT"); return -1; }
            TranslateMessage(&msg);
            DispatchMessageW(&msg);
        }
        int n = 0;
        while (gQHead != gQTail && n < max) {
            out[n++] = gQ[gQHead];
            gQHead = (gQHead + 1) % 1024;
        }
        if (n > 0) return n;
        if ((int)(GetTickCount() - start) >= waitMs) return 0;
        Sleep(2);
    }
}

__declspec(dllexport) void ogv_view_title(void* hwnd, const char* utf8) {
    if (!hwnd || !utf8) return;
    wchar_t wt[512] = {0};
    MultiByteToWideChar(CP_UTF8, 0, utf8, -1, wt, 512);
    SetWindowTextW((HWND)hwnd, wt);
}

__declspec(dllexport) void ogv_view_capture(void* hwnd, int on) { apply_capture((HWND)hwnd, on); }
__declspec(dllexport) int ogv_view_captured(void* hwnd) { (void)hwnd; return gCaptured; }

__declspec(dllexport) void ogv_view_set_aspect(int w, int h) {
    if (w > 0 && h > 0) { gAspectW = w; gAspectH = h; }
    fit_window_to_aspect();
    if (gHome) InvalidateRect(gHome, NULL, FALSE);
}

// 返回 sw:sh 画面在视频子窗口客户区里等比居中的矩形，供控制端把鼠标坐标归一化。
__declspec(dllexport) void ogv_view_video_rect(int sw, int sh, int* ox, int* oy, int* ow, int* oh) {
    RECT rc = { 0, 0, 0, 0 };
    if (gVideo) GetClientRect(gVideo, &rc);
    aspect_rect(rc.right, rc.bottom, sw, sh, ox, oy, ow, oh);
}

__declspec(dllexport) void ogv_view_size(void* hwnd, int* w, int* h) {
    RECT rc = { 0, 0, 0, 0 };
    if (hwnd) GetClientRect((HWND)hwnd, &rc);
    *w = rc.right - rc.left;
    *h = rc.bottom - rc.top;
}

__declspec(dllexport) void ogv_view_destroy(void* hwnd) {
    if (!hwnd) return;
    apply_capture((HWND)hwnd, 0);
    DestroyWindow((HWND)hwnd);
}


// ================= 被控端窗口（OpenGV 被控端 / 连接码） =================
static const wchar_t* kHostClass = L"OgvHostPane";
static HWND gHost = 0;
static wchar_t gHostCode[16] = L"------";
static wchar_t gHostName[128] = L"";
static wchar_t gHostAddr[64] = L"";
static wchar_t gHostStatus[128] = L"";
static wchar_t gHostPeer[128] = L"";
static int gHostConnected = 0, gHostEnabled = 1, gHostHover = 0, gHostQuitReq = 0, gHostToggleReq = 0;
static wchar_t gHostReq[256] = L"";
static int gHostAsk = 0, gHostAskRemember = 0, gHostAllowReq = 0, gHostDenyReq = 0;
static HFONT gFontX = 0;

static void ensure_host_fonts(void) {
    ensure_fonts();
    if (!gFontX)
        gFontX = CreateFontW(-34, 0, 0, 0, FW_BOLD, 0, 0, 0, DEFAULT_CHARSET, 0, 0,
                             CLEARTYPE_QUALITY, 0, L"Consolas");
}

static void host_toggle(HDC dc, int x, int y, int on) {
    RECT r = { x, y, x + 44, y + 22 };
    round_rect(dc, r, 11, on ? RGB(0x2D, 0x6B, 0xFF) : RGB(0x35, 0x3A, 0x46), 0);
    int cx = on ? x + 33 : x + 11;
    HBRUSH b = CreateSolidBrush(RGB(0xFF, 0xFF, 0xFF));
    HGDIOBJ ob = SelectObject(dc, b);
    HGDIOBJ op = SelectObject(dc, GetStockObject(NULL_PEN));
    Ellipse(dc, cx - 8, y + 3, cx + 8, y + 19);
    SelectObject(dc, ob); SelectObject(dc, op);
    DeleteObject(b);
}

static void host_paint(HWND h, HDC dc0, int w, int hh) {
    (void)h;
    ensure_host_fonts();
    fill_rect(dc0, (RECT){ 0, 0, w, hh }, RGB(0x0F, 0x11, 0x16));

    // 顶部品牌
    HBRUSH dot = CreateSolidBrush(RGB(0x2D, 0x6B, 0xFF));
    HGDIOBJ ob = SelectObject(dc0, dot);
    HGDIOBJ op = SelectObject(dc0, GetStockObject(NULL_PEN));
    Ellipse(dc0, 24, 22, 42, 40);
    SelectObject(dc0, ob); SelectObject(dc0, op);
    DeleteObject(dot);
    RECT brand = { 50, 18, 260, 46 };
    draw_text(dc0, brand, L"OpenGV \u88ab\u63a7\u7aef", RGB(0xF2, 0xF5, 0xFA), gFontB, DT_LEFT);

    // 连接码卡片
    RECT card = { 24, 64, w - 24, 236 };
    round_rect(dc0, card, 12, RGB(0x16, 0x18, 0x1D), RGB(0x27, 0x2C, 0x36));
    RECT cap = { 48, 80, w - 48, 104 };
    draw_text(dc0, cap, L"\u8fde\u63a5\u7801", RGB(0x8C, 0x96, 0xA6), gFontS, DT_LEFT);
    RECT code = { 48, 104, w - 48, 172 };
    draw_text(dc0, code, gHostCode, RGB(0x5B, 0x9B, 0xFF), gFontX, DT_LEFT);
    RECT tip = { 48, 176, w - 48, 200 };
    draw_text(dc0, tip, L"\u5728\u63a7\u5236\u7aef\u8f93\u5165\u6b64\u8fde\u63a5\u7801\u5373\u53ef\u8fdc\u7a0b\u63a7\u5236\u672c\u673a",
              RGB(0x6B, 0x74, 0x84), gFontS, DT_LEFT);
    RECT st = { 48, 200, w - 48, 224 };
    if (gHostConnected) {
        wchar_t line[256] = { 0 };
        lstrcpynW(line, L"\u5df2\u8fde\u63a5 \u00b7 ", 40);
        lstrcatW(line, gHostPeer);
        draw_text(dc0, st, line, RGB(0x3D, 0xD5, 0x7A), gFontS, DT_LEFT);
    } else {
        draw_text(dc0, st, gHostStatus, RGB(0x8C, 0x96, 0xA6), gFontS, DT_LEFT);
    }

    // 本机信息
    if (gHostAsk) {
        RECT card = { 24, 248, w - 24, 440 };
        round_rect(dc0, card, 12, RGB(0x16, 0x18, 0x1D), RGB(0x2D, 0x6B, 0xFF));
        RECT t1 = { 44, 262, w - 44, 286 };
        draw_text(dc0, t1, L"\u8fdc\u7a0b\u63a7\u5236\u8bf7\u6c42", RGB(0x8C, 0x96, 0xA6), gFontS, DT_LEFT);
        RECT t2 = { 44, 286, w - 44, 318 };
        draw_text(dc0, t2, gHostReq, RGB(0xF2, 0xF5, 0xFA), gFontB, DT_LEFT | DT_END_ELLIPSIS);
        RECT cbx = { 44, 328, 58, 342 };
        round_rect(dc0, cbx, 3, gHostAskRemember ? RGB(0x2D, 0x6B, 0xFF) : RGB(0x1B, 0x1E, 0x25), RGB(0x3A, 0x40, 0x4C));
        if (gHostAskRemember) {
            RECT ck = { 47, 330, 56, 340 };
            draw_text(dc0, ck, L"\u2713", RGB(0xFF, 0xFF, 0xFF), gFontS, DT_CENTER);
        }
        RECT cl = { 66, 322, w - 44, 348 };
        draw_text(dc0, cl, L"\u8bb0\u4f4f\u6b64\u8bbe\u5907\uff08\u4e0b\u6b21\u81ea\u52a8\u63a5\u53d7\uff09", RGB(0xC8, 0xCF, 0xDA), gFontS, DT_LEFT);
        RECT b1 = { 44, 372, w / 2 - 6, 410 };
        round_rect(dc0, b1, 8, RGB(0x2D, 0x6B, 0xFF), RGB(0x2D, 0x6B, 0xFF));
        draw_text(dc0, b1, L"\u5141\u8bb8", RGB(0xFF, 0xFF, 0xFF), gFont, DT_CENTER);
        RECT b2 = { w / 2 + 6, 372, w - 44, 410 };
        round_rect(dc0, b2, 8, RGB(0x22, 0x26, 0x2E), RGB(0x3A, 0x40, 0x4C));
        draw_text(dc0, b2, L"\u62d2\u7edd", RGB(0xC8, 0xCF, 0xDA), gFont, DT_CENTER);
    } else {
    RECT info = { 24, 248, w - 24, 340 };
    round_rect(dc0, info, 12, RGB(0x16, 0x18, 0x1D), RGB(0x27, 0x2C, 0x36));
    RECT l1 = { 44, 264, 100, 288 };
    draw_text(dc0, l1, L"\u672c\u673a", RGB(0x8C, 0x96, 0xA6), gFontS, DT_LEFT);
    RECT v1 = { 104, 264, w - 44, 288 };
    draw_text(dc0, v1, gHostName, RGB(0xDD, 0xE3, 0xEC), gFontS, DT_LEFT);
    RECT l2 = { 44, 292, 100, 316 };
    draw_text(dc0, l2, L"\u5730\u5740", RGB(0x8C, 0x96, 0xA6), gFontS, DT_LEFT);
    RECT v2 = { 104, 292, w - 44, 316 };
    draw_text(dc0, v2, gHostAddr, RGB(0xDD, 0xE3, 0xEC), gFontS, DT_LEFT);

    // 允许远程控制开关
    RECT row = { 24, 352, w - 24, 392 };
    round_rect(dc0, row, 10, RGB(0x16, 0x18, 0x1D), RGB(0x27, 0x2C, 0x36));
    RECT lab = { 44, 352, w - 100, 392 };
    draw_text(dc0, lab, L"\u5141\u8bb8\u8fdc\u7a0b\u63a7\u5236", RGB(0xDD, 0xE3, 0xEC), gFont, DT_LEFT);
    host_toggle(dc0, w - 92, 361, gHostEnabled);
    }

    // 退出按钮
    RECT quit = { 24, hh - 62, w - 24, hh - 24 };
    round_rect(dc0, quit, 8, gHostHover == 1 ? RGB(0x2C, 0x31, 0x3C) : RGB(0x22, 0x26, 0x2E), RGB(0x2E, 0x33, 0x3E));
    RECT qt = { 24, hh - 62, w - 24, hh - 24 };
    draw_text(dc0, qt, L"\u9000\u51fa", RGB(0xC8, 0xCF, 0xDA), gFont, DT_CENTER);
}

static LRESULT CALLBACK HostProc(HWND h, UINT msg, WPARAM wp, LPARAM lp) {
    switch (msg) {
    case WM_ERASEBKGND: return 1;
    case WM_PAINT: {
        PAINTSTRUCT ps; HDC dc = BeginPaint(h, &ps);
        RECT rc; GetClientRect(h, &rc);
        HDC mem = CreateCompatibleDC(dc);
        HBITMAP bmp = CreateCompatibleBitmap(dc, rc.right, rc.bottom);
        HGDIOBJ ob = SelectObject(mem, bmp);
        host_paint(h, mem, rc.right, rc.bottom);
        BitBlt(dc, 0, 0, rc.right, rc.bottom, mem, 0, 0, SRCCOPY);
        SelectObject(mem, ob); DeleteObject(bmp); DeleteDC(mem);
        EndPaint(h, &ps);
        return 0;
    }
    case WM_LBUTTONDOWN: {
        int x = (short)LOWORD(lp), y = (short)HIWORD(lp);
        RECT rc; GetClientRect(h, &rc);
        if (y >= 352 && y <= 392 && x >= rc.right - 110) {
            gHostEnabled = !gHostEnabled;
            gHostToggleReq = 1;
            InvalidateRect(h, NULL, FALSE);
            return 0;
        }
        if (gHostAsk) {
            if (y >= 322 && y <= 348 && x >= 44 && x <= rc.right - 44) {
                gHostAskRemember = !gHostAskRemember;
                InvalidateRect(h, NULL, FALSE);
                return 0;
            }
            if (y >= 372 && y <= 410) {
                if (x >= 44 && x < rc.right / 2) gHostAllowReq = 1;
                else if (x > rc.right / 2 && x <= rc.right - 44) gHostDenyReq = 1;
                return 0;
            }
            return 0;
        }
        if (y >= rc.bottom - 62 && y <= rc.bottom - 24) {
            gHostQuitReq = 1;
            return 0;
        }
        SendMessageW(h, WM_NCLBUTTONDOWN, HTCAPTION, 0);
        return 0;
    }
    case WM_MOUSEMOVE: {
        int y = (short)HIWORD(lp);
        RECT rc; GetClientRect(h, &rc);
        int hot = (y >= rc.bottom - 62 && y <= rc.bottom - 24) ? 1 : 0;
        if (hot != gHostHover) { gHostHover = hot; InvalidateRect(h, NULL, FALSE); }
        return 0;
    }
    case WM_CLOSE:
        gHostQuitReq = 1;
        return 0;
    case WM_DESTROY:
        PostQuitMessage(0);
        return 0;
    }
    return DefWindowProcW(h, msg, wp, lp);
}

__declspec(dllexport) void* ogv_hostui_create(const char* title, int w, int h) {
    HINSTANCE inst = GetModuleHandleW(0);
    ensure_host_fonts();
    WNDCLASSEXW wc = { sizeof(wc) };
    wc.style = CS_HREDRAW | CS_VREDRAW;
    wc.lpfnWndProc = HostProc;
    wc.hInstance = inst;
    wc.hCursor = LoadCursorW(0, MAKEINTRESOURCEW(32512));
    wc.lpszClassName = kHostClass;
    RegisterClassExW(&wc);
    wchar_t wt[256] = { 0 };
    MultiByteToWideChar(CP_UTF8, 0, title ? title : "OpenGV", -1, wt, 256);
    int sw = GetSystemMetrics(SM_CXSCREEN), sh = GetSystemMetrics(SM_CYSCREEN);
    RECT r = { 0, 0, w, h };
    AdjustWindowRect(&r, WS_POPUP, FALSE);
    gHost = CreateWindowExW(0, kHostClass, wt, WS_POPUP | WS_CLIPCHILDREN,
                            (sw - w) / 2, (sh - h) / 2, r.right - r.left, r.bottom - r.top,
                            0, 0, inst, 0);
    apply_round_corners(gHost);   // 被控端窗口同样圆角
    ShowWindow(gHost, SW_SHOW);
    UpdateWindow(gHost);
    return gHost;
}

__declspec(dllexport) void ogv_hostui_set_code(const char* code) {
    MultiByteToWideChar(CP_UTF8, 0, code ? code : "", -1, gHostCode, 16);
    if (gHost) InvalidateRect(gHost, NULL, FALSE);
}

__declspec(dllexport) void ogv_hostui_set_local(const char* name, const char* addr) {
    MultiByteToWideChar(CP_UTF8, 0, name ? name : "", -1, gHostName, 128);
    MultiByteToWideChar(CP_UTF8, 0, addr ? addr : "", -1, gHostAddr, 64);
    if (gHost) InvalidateRect(gHost, NULL, FALSE);
}

__declspec(dllexport) void ogv_hostui_set_status(const char* status, const char* peer, int connected) {
    MultiByteToWideChar(CP_UTF8, 0, status ? status : "", -1, gHostStatus, 128);
    MultiByteToWideChar(CP_UTF8, 0, peer ? peer : "", -1, gHostPeer, 128);
    gHostConnected = connected ? 1 : 0;
    if (gHost) InvalidateRect(gHost, NULL, FALSE);
}

__declspec(dllexport) void ogv_hostui_set_request(const char* name) {
    MultiByteToWideChar(CP_UTF8, 0, name ? name : "", -1, gHostReq, 256);
    gHostAsk = 1;
    gHostAskRemember = 0;
    if (gHost) {
        ShowWindow(gHost, SW_SHOWNORMAL);
        SetWindowPos(gHost, HWND_TOPMOST, 0, 0, 0, 0, SWP_NOMOVE | SWP_NOSIZE | SWP_SHOWWINDOW);
        SetWindowPos(gHost, HWND_NOTOPMOST, 0, 0, 0, 0, SWP_NOMOVE | SWP_NOSIZE);
        SetForegroundWindow(gHost);
        InvalidateRect(gHost, NULL, FALSE);
    }
}

__declspec(dllexport) void ogv_hostui_clear_request(void) {
    gHostAsk = 0;
    if (gHost) InvalidateRect(gHost, NULL, FALSE);
}

__declspec(dllexport) int ogv_hostui_take_remember(void) {
    int v = gHostAskRemember;
    gHostAskRemember = 0;
    return v;
}

__declspec(dllexport) void ogv_hostui_show(int visible) {
    if (gHost) ShowWindow(gHost, visible ? SW_SHOWNORMAL : SW_HIDE);
}

__declspec(dllexport) int ogv_hostui_enabled(void) { return gHostEnabled; }

// 返回 1=开关切换 2=退出请求 0=无事件 -1=窗口已关闭
__declspec(dllexport) int ogv_hostui_pump(void* hwnd, int waitMs) {
    if (!hwnd) return -1;
    DWORD start = GetTickCount();
    for (;;) {
        MSG msg;
        while (PeekMessageW(&msg, 0, 0, 0, PM_REMOVE)) {
            if (msg.message == WM_QUIT) return -1;
            TranslateMessage(&msg);
            DispatchMessageW(&msg);
        }
        if (gHostQuitReq) return 2;
        if (gHostToggleReq) { gHostToggleReq = 0; return 1; }
        if (gHostAllowReq) { gHostAllowReq = 0; return 3; }
        if (gHostDenyReq) { gHostDenyReq = 0; return 4; }
        if ((int)(GetTickCount() - start) >= waitMs) return 0;
        Sleep(10);
    }
}

__declspec(dllexport) void ogv_hostui_destroy(void* hwnd) {
    if (hwnd) DestroyWindow((HWND)hwnd);
    gHost = 0;
}

}  // extern "C"
