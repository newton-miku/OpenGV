// OpenGV 客户端 · UU 远程 1:1 界面（逻辑坐标 920x680 @150% → 物理 1380x1020）
// 由 draw_home_uu 在 SetWorldTransform(1.5) 之后调用，所有坐标均为逻辑像素。
// 视觉规格来自真机截图实测（E:/Project/OpenGV-go/uu3.png）：
//   侧栏 240 逻辑宽 / 内容面板从 (240,48) 起 / 面板底 #F8FBFD / 分隔线 #E5E7E9
#pragma once

#define U1_TXT    RGB(0x18, 0x18, 0x18)
#define U1_TXT2   RGB(0x5F, 0x61, 0x62)
#define U1_TXT3   RGB(0x9A, 0xA0, 0xA6)
#define U1_LINE   RGB(0xE5, 0xE7, 0xE9)
#define U1_SIDE   RGB(0xF0, 0xF5, 0xF8)
#define U1_PANEL  RGB(0xF8, 0xFB, 0xFD)
#define U1_SEL    RGB(0xE4, 0xE9, 0xEB)
#define U1_BLUE   RGB(0x34, 0x83, 0xFB)
#define U1_BLUED  RGB(0x2D, 0x6B, 0xFF)
#define U1_GREEN  RGB(0x33, 0xDD, 0x36)
#define U1_FIELD  RGB(0xF1, 0xF6, 0xF7)
#define U1_DARK   RGB(0x18, 0x18, 0x18)

static const wchar_t* u1s(const char* s) {
    static wchar_t buf[8][512];
    static int k = 0;
    wchar_t* b = buf[k = (k + 1) & 7];
    MultiByteToWideChar(CP_UTF8, 0, s ? s : "", -1, b, 512);
    return b;
}

// 把界面里出现的 UTF-8 名字转成宽字符
static const wchar_t* u1w(const char* s, wchar_t* out, int n) {
    MultiByteToWideChar(CP_UTF8, 0, s && s[0] ? s : "-", -1, out, n - 1);
    out[n - 1] = 0;
    return out;
}

// 1px 竖/横线
static void u1_hline(HDC dc, int x0, int x1, int y, COLORREF c) {
    RECT r = { x0, y, x1, y + 1 };
    fill_rect(dc, r, c);
}
static void u1_vline(HDC dc, int x, int y0, int y1, COLORREF c) {
    RECT r = { x, y0, x + 1, y1 };
    fill_rect(dc, r, c);
}

// 设备名截断点（遇到 | 或 · 或 • 停止）
static int u1_cut(const char* s) {
    for (int i = 0; s[i]; i++) {
        unsigned char c = (unsigned char)s[i];
        if (c == '|') return i;
        if (c == 0xC2 && (unsigned char)s[i + 1] == 0xB7) return i;
        if (c == 0xE2 && (unsigned char)s[i + 1] == 0x80) return i;
    }
    return (int)strlen(s);
}

// 右向 chevron
static void u1_chev_r(HDC dc, int x, int y, int s, COLORREF c) {
    HPEN pen = CreatePen(PS_SOLID, 1, c);
    HGDIOBJ op = SelectObject(dc, pen);
    MoveToEx(dc, x, y, NULL); LineTo(dc, x + s / 2, y + s / 2);
    LineTo(dc, x, y + s);
    SelectObject(dc, op);
    DeleteObject(pen);
}

// 当前世界变换的缩放系数（逻辑→设备）
static double u1_scale(HDC dc) {
    XFORM xf;
    if (GetWorldTransform(dc, &xf) && xf.eM11 > 0.01) return xf.eM11;
    return 1.0;
}

static COLORREF u1_lerp(COLORREF a, COLORREF b, int t, int n) {
    if (n <= 0) return a;
    int ar = GetRValue(a), ag = GetGValue(a), ab = GetBValue(a);
    int br = GetRValue(b), bg = GetGValue(b), bb = GetBValue(b);
    return RGB(ar + (br - ar) * t / n, ag + (bg - ag) * t / n, ab + (bb - ab) * t / n);
}

// 柔和光斑：12 层同心椭圆，颜色从底色向光色渐变
static void u1_glow(HDC dc, int cx, int cy, int rx, int ry, COLORREF base, COLORREF glow, int strength) {
    HGDIOBJ op = SelectObject(dc, GetStockObject(NULL_PEN));
    for (int k = 0; k < 12; k++) {
        int sx = rx - rx * k / 12, sy = ry - ry * k / 12;
        if (sx < 2 || sy < 2) break;
        HBRUSH b = CreateSolidBrush(u1_lerp(base, glow, strength * (k + 1) / 12, 100));
        HGDIOBJ ob = SelectObject(dc, b);
        Ellipse(dc, cx - sx, cy - sy, cx + sx, cy + sy);
        SelectObject(dc, ob);
        DeleteObject(b);
    }
    SelectObject(dc, op);
}

// 主视觉背景：小尺寸 DIB 计算渐变 + 光斑，再 HALFTONE 放大（避免 GDI 同心圆硬边）
static void u1_hero_photo(HDC dc, RECT hero) {
    const int SW = 128, SH = 52;
    BITMAPINFO bi;
    ZeroMemory(&bi, sizeof bi);
    bi.bmiHeader.biSize = sizeof(BITMAPINFOHEADER);
    bi.bmiHeader.biWidth = SW;
    bi.bmiHeader.biHeight = -SH;
    bi.bmiHeader.biPlanes = 1;
    bi.bmiHeader.biBitCount = 32;
    bi.bmiHeader.biCompression = BI_RGB;
    void* bits = NULL;
    HDC mem = CreateCompatibleDC(dc);
    HBITMAP dib = CreateDIBSection(mem, &bi, DIB_RGB_COLORS, &bits, NULL, 0);
    if (!dib || !bits) { if (mem) DeleteDC(mem); return; }
    unsigned char* px = (unsigned char*)bits;
    struct Blob { double x, y, rx, ry, r, g, b; };
    const Blob blobs[4] = {
        { 0.30, 0.26, 0.30, 0.42, 0x8C, 0xE6, 0xF5 },
        { 0.72, 0.16, 0.26, 0.34, 0x6F, 0xD2, 0xEC },
        { 0.56, 0.74, 0.42, 0.50, 0xA8, 0xEC, 0xF8 },
        { 0.08, 0.62, 0.24, 0.36, 0x50, 0xC4, 0xE0 },
    };
    for (int y = 0; y < SH; y++) {
        double fy = (double)y / (SH - 1);
        for (int x = 0; x < SW; x++) {
            double fx = (double)x / (SW - 1);
            double r = 0x06 + (0x0C - 0x06) * fy;
            double g = 0x44 + (0x74 - 0x44) * fy;
            double b = 0x5C + (0x94 - 0x5C) * fy;
            for (int i = 0; i < 4; i++) {
                double dx = (fx - blobs[i].x) / blobs[i].rx;
                double dy = (fy - blobs[i].y) / blobs[i].ry;
                double w = exp(-(dx * dx + dy * dy) * 1.9) * 0.20;
                r += blobs[i].r * w;
                g += blobs[i].g * w;
                b += blobs[i].b * w;
            }
            if (r > 255) r = 255; if (g > 255) g = 255; if (b > 255) b = 255;
            unsigned char* p = px + (y * SW + x) * 4;
            p[0] = (unsigned char)b; p[1] = (unsigned char)g; p[2] = (unsigned char)r; p[3] = 255;
        }
    }
    HGDIOBJ ob = SelectObject(mem, dib);
    int om = SetStretchBltMode(dc, HALFTONE);
    SetBrushOrgEx(dc, 0, 0, NULL);
    StretchBlt(dc, hero.left, hero.top, hero.right - hero.left, hero.bottom - hero.top,
               mem, 0, 0, SW, SH, SRCCOPY);
    SetStretchBltMode(dc, om);
    SelectObject(mem, ob);
    DeleteObject(dib);
    DeleteDC(mem);
}

// 自绘虚线圆角框（4 段直线 + 4 段点弧）
static void u1_dash_round(HDC dc, RECT r, int rad, COLORREF c) {
    HBRUSH br = CreateSolidBrush(c);
    const int dash = 5, gap = 4, rr = rad;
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
    DeleteObject(br);
    // 圆角处画四个 1/4 弧（用 Arc + 实心笔）
    HPEN pen = CreatePen(PS_SOLID, 1, c);
    HGDIOBJ op = SelectObject(dc, pen);
    HGDIOBJ ob = SelectObject(dc, GetStockObject(NULL_BRUSH));
    Arc(dc, r.left, r.top, r.left + 2 * rr, r.top + 2 * rr, r.left + rr, r.top, r.left, r.top + rr);
    Arc(dc, r.right - 2 * rr, r.top, r.right, r.top + 2 * rr, r.right, r.top + rr, r.right - rr, r.top);
    Arc(dc, r.right - 2 * rr, r.bottom - 2 * rr, r.right, r.bottom, r.right - rr, r.bottom, r.right, r.bottom - rr);
    Arc(dc, r.left, r.bottom - 2 * rr, r.left + 2 * rr, r.bottom, r.left, r.bottom - rr, r.left + rr, r.bottom);
    SelectObject(dc, op);
    SelectObject(dc, ob);
    DeleteObject(pen);
}

// 蓝色圆角方块 + 白色四格窗（设备图标）
static void u1_ic_dev(HDC dc, int x, int y, int s, COLORREF fill, int online) {
    RECT r = { x, y, x + s, y + s };
    round_rect(dc, r, s < 24 ? 4 : 6, fill, fill);
    int p = s / 5;
    HBRUSH b = CreateSolidBrush(RGB(0xFF, 0xFF, 0xFF));
    HGDIOBJ ob = SelectObject(dc, b);
    HGDIOBJ op = SelectObject(dc, GetStockObject(NULL_PEN));
    int g = (s - 2 * p) / 3;
    int bx = x + p, by = y + p;
    RECT q1 = { bx, by, bx + g, by + g };
    RECT q2 = { bx + g + 2, by, bx + 2 * g + 2, by + g };
    RECT q3 = { bx, by + g + 2, bx + g, by + 2 * g + 2 };
    RECT q4 = { bx + g + 2, by + g + 2, bx + 2 * g + 2, by + 2 * g + 2 };
    FillRect(dc, &q1, b); FillRect(dc, &q2, b); FillRect(dc, &q3, b); FillRect(dc, &q4, b);
    SelectObject(dc, ob);
    SelectObject(dc, op);
    DeleteObject(b);
    (void)online;
}

// 「全部设备」图标：四个圆点（两深两浅）
static void u1_ic_dots(HDC dc, int x, int y, int s) {
    int d = s / 2 - 1;
    HBRUSH b1 = CreateSolidBrush(U1_BLUE);
    HBRUSH b2 = CreateSolidBrush(RGB(0x7F, 0xB2, 0xFF));
    HGDIOBJ op = SelectObject(dc, GetStockObject(NULL_PEN));
    HGDIOBJ ob = SelectObject(dc, b1);
    Ellipse(dc, x, y, x + d, y + d);
    Ellipse(dc, x + d + 2, y + d + 2, x + 2 * d + 2, y + 2 * d + 2);
    SelectObject(dc, b2);
    Ellipse(dc, x + d + 2, y, x + 2 * d + 2, y + d);
    Ellipse(dc, x, y + d + 2, x + d, y + 2 * d + 2);
    SelectObject(dc, ob);
    SelectObject(dc, op);
    DeleteObject(b1);
    DeleteObject(b2);
}

// 圆角方块容器 + 内部线性图标
static void u1_ic_box(HDC dc, int x, int y, int s, int kind) {
    RECT r = { x, y, x + s, y + s };
    round_rect(dc, r, 6, U1_BLUE, U1_BLUE);
    int c = x + s / 2, cy = y + s / 2;
    if (kind == 0) {            // 云
        HBRUSH b = CreateSolidBrush(RGB(0xFF, 0xFF, 0xFF));
        HGDIOBJ ob = SelectObject(dc, b);
        HGDIOBJ op = SelectObject(dc, GetStockObject(NULL_PEN));
        Ellipse(dc, c - 7, cy - 3, c - 1, cy + 3);
        Ellipse(dc, c - 2, cy - 5, c + 4, cy + 1);
        Ellipse(dc, c + 1, cy - 1, c + 7, cy + 5);
        RECT bar = { c - 7, cy, c + 7, cy + 5 };
        FillRect(dc, &bar, b);
        SelectObject(dc, ob);
        SelectObject(dc, op);
        DeleteObject(b);
    } else {                    // 微笑
        HPEN pen = CreatePen(PS_SOLID, 2, RGB(0xFF, 0xFF, 0xFF));
        HGDIOBJ op = SelectObject(dc, pen);
        HGDIOBJ ob = SelectObject(dc, GetStockObject(NULL_BRUSH));
        Arc(dc, c - 6, cy - 4, c + 6, cy + 8, c - 6, cy + 2, c + 6, cy + 2);
        SelectObject(dc, op);
        SelectObject(dc, ob);
        DeleteObject(pen);
    }
}

// 顶部窗口图标（装饰：显示器/铃铛/用户/菜单）+ 分隔线 + 最小化/关闭
static void uu1s_titlebar(HDC dc, int w) {
    int cy = 24, s = 15;
    int xs[4] = { w - 420, w - 345, w - 275, w - 202 };
    (void)cy;
    RECT r0 = { xs[0], 16, xs[0] + 22, 32 };
    round_rect(dc, r0, 3, RGB(0, 0, 0), RGB(0, 0, 0));
    RECT r0i = { xs[0] + 2, 18, xs[0] + 20, 26 };
    fill_rect(dc, r0i, U1_SIDE);
    uu_ic_bell(dc, xs[1], 16, s, U1_TXT2);
    uu_ic_user(dc, xs[2], 16, s, U1_TXT2);
    uu_ic_menu(dc, xs[3], 16, s, U1_TXT2);
    u1_vline(dc, w - 149, 16, 40, RGB(0xDA, 0xDF, 0xE2));
    // 最小化
    u1_hline(dc, w - 92, w - 68, 24, U1_TXT2);
    // 关闭
    HPEN pen = CreatePen(PS_SOLID, 1, U1_TXT2);
    HGDIOBJ op = SelectObject(dc, pen);
    MoveToEx(dc, w - 40, 17, NULL); LineTo(dc, w - 24, 33);
    MoveToEx(dc, w - 24, 17, NULL); LineTo(dc, w - 40, 33);
    SelectObject(dc, op);
    DeleteObject(pen);
}

// 本机名（从 gDevSelf 截到第一个分隔符）
static const char* u1_selfname(void) {
    static char nm[96];
    int cut = u1_cut(gDevSelf);
    if (cut > 95) cut = 95;
    memcpy(nm, gDevSelf, cut);
    nm[cut] = 0;
    int k = 0;
    while (nm[k] == ' ') k++;
    if (!nm[k]) return "9950Station";
    return nm + k;
}

// 侧栏设备行
static void uu1s_devrow(HDC dc, int i, int ry, int h, const wchar_t* name, int online, int selected) {
    RECT rr = { 4, ry, 236, ry + 36 };
    if (selected) round_rect(dc, rr, 5, U1_SEL, U1_SEL);
    else if (gHomeHover == UI_DEV_BASE + i) round_rect(dc, rr, 5, RGB(0xE8, 0xEE, 0xF3), RGB(0xE8, 0xEE, 0xF3));
    if (selected) {
        RECT bar = { 4, ry + 5, 8, ry + 31 };
        round_rect(dc, bar, 2, U1_BLUED, U1_BLUED);
    }
    if (online) uu_dot(dc, 29, ry + 18, 3, U1_GREEN);
    u1_ic_dev(dc, 42, ry + 8, 20, online ? U1_BLUE : RGB(0xBE, 0xC3, 0xC8), online);
    RECT nt = { 75, ry + 2, 232, ry + 34 };
    draw_text(dc, nt, name, online ? U1_TXT : U1_TXT3, gFontM, DT_LEFT | DT_END_ELLIPSIS);
    add_hit(UI_DEV_BASE + i, rr.left, rr.top, rr.right, rr.bottom);
    (void)h;
}

static void uu1s_sidebar(HDC dc, int h) {
    fill_rect(dc, (RECT){ 0, 0, 240, h }, U1_SIDE);
    u1_vline(dc, 239, 0, h, U1_LINE);

    // 品牌
    uu_star_logo(dc, 18, 15, 18);
    RECT brand = { 45, 8, 232, 40 };
    draw_text(dc, brand, L"OpenGV 远程", U1_TXT, gFontM, DT_LEFT);

    // 我的设备
    int y = 62;
    uu_ic_monitor(dc, 18, y + 2, 14, U1_TXT);
    RECT gt = { 45, y - 4, 200, y + 24 };
    draw_text(dc, gt, u1s("我的设备"), U1_TXT, gFontM, DT_LEFT);
    uu_ic_chev(dc, 212, y + 4, 12, U1_TXT2);

    // 设备行：本机 + 局域网（最多 3）
    wchar_t selfw[128] = { 0 };
    {
        u1w(u1_selfname(), selfw, 128);
    }
    int ry = 96;
    uu1s_devrow(dc, 0, ry, h, selfw, 1, gNav == 0);
    ry += 40;

    // 局域网设备（gDevText 每行 名称|地址|分辨率）
    int idx = 1;
    const char* p = gDevText;
    while (p && *p && idx < 4) {
        const char* e = strchr(p, '\n');
        size_t len = e ? (size_t)(e - p) : strlen(p);
        if (len == 0) break;
        char line[256] = { 0 };
        if (len >= sizeof line) len = sizeof line - 1;
        memcpy(line, p, len);
        char* f1 = strchr(line, '|');
        if (f1) *f1 = 0;
        if (line[0] && strcmp(line, u1_selfname()) != 0) {
            wchar_t nw[128] = { 0 };
            u1w(line, nw, 128);
            uu1s_devrow(dc, idx, ry, h, nw, 1, 0);
            ry += 40;
            idx++;
        }
        if (!e) break;
        p = e + 1;
    }

    // 全部设备
    {
        RECT rr = { 4, ry, 236, ry + 36 };
        if (gHomeHover == UI_NAV_REMOTE + 2) round_rect(dc, rr, 5, RGB(0xE8, 0xEE, 0xF3), RGB(0xE8, 0xEE, 0xF3));
        u1_ic_dots(dc, 42, ry + 8, 20);
        RECT nt = { 75, ry + 2, 232, ry + 34 };
        draw_text(dc, nt, u1s("全部设备"), U1_TXT, gFontM, DT_LEFT);
        add_hit(UI_NAV_REMOTE + 2, rr.left, rr.top, rr.right, rr.bottom);
        ry += 40;
    }

    // 远程协助
    y = ry + 12;
    uu_ic_assist(dc, 18, y + 2, 14, U1_TXT);
    RECT rt = { 45, y - 4, 200, y + 24 };
    draw_text(dc, rt, u1s("远程协助"), U1_TXT, gFontM, DT_LEFT);
    uu_ic_chev(dc, 212, y + 4, 12, U1_TXT2);
    y += 33;
    RECT a1 = { 4, y, 236, y + 36 };
    if (gHomeHover == UI_DEV_BASE + 5) round_rect(dc, a1, 5, RGB(0xE8, 0xEE, 0xF3), RGB(0xE8, 0xEE, 0xF3));
    uu_ic_star(dc, 44, y + 11, 16, U1_BLUE);
    RECT at1 = { 75, y + 2, 232, y + 34 };
    draw_text(dc, at1, u1s("开始协助"), U1_TXT, gFontM, DT_LEFT);
    add_hit(UI_DEV_BASE + 5, a1.left, a1.top, a1.right, a1.bottom);
    y += 40;
    RECT a2 = { 4, y, 236, y + 36 };
    if (gHomeHover == UI_DEV_BASE + 6) round_rect(dc, a2, 5, RGB(0xE8, 0xEE, 0xF3), RGB(0xE8, 0xEE, 0xF3));
    uu_ic_bookmark(dc, 44, y + 11, 16, U1_BLUE);
    RECT at2 = { 75, y + 2, 232, y + 34 };
    draw_text(dc, at2, u1s("收藏设备"), U1_TXT, gFontM, DT_LEFT);
    add_hit(UI_DEV_BASE + 6, a2.left, a2.top, a2.right, a2.bottom);

    // 底部设置
    int sy = h - 50;
    u1_hline(dc, 12, 228, h - 56, RGB(0xDE, 0xE3, 0xE6));
    RECT sr = { 4, sy, 236, sy + 36 };
    if (gNav == 3) round_rect(dc, sr, 5, U1_SEL, U1_SEL);
    else if (gHomeHover == UI_NAV_SETTINGS) round_rect(dc, sr, 5, RGB(0xE8, 0xEE, 0xF3), RGB(0xE8, 0xEE, 0xF3));
    if (gNav == 3) { RECT bar = { 4, sy + 5, 8, sy + 31 }; round_rect(dc, bar, 2, U1_BLUED, U1_BLUED); }
    uu_ic_gear(dc, 20, sy + 11, 15, gNav == 3 ? U1_BLUED : U1_TXT2);
    RECT st2 = { 45, sy + 2, 232, sy + 34 };
    draw_text(dc, st2, u1s("设置"), U1_TXT, gFontM, DT_LEFT);
    add_hit(UI_NAV_SETTINGS, sr.left, sr.top, sr.right, sr.bottom);
}

// 内容面板底板
static void uu1s_panel(HDC dc, int w, int h) {
    fill_rect(dc, (RECT){ 240, 48, w, h }, U1_PANEL);
    u1_hline(dc, 240, w, 48, U1_LINE);
    u1_vline(dc, w - 1, 48, h, U1_LINE);
}

// 顶部「在线 + 设备名 + 三点」
static void uu1s_head(HDC dc, const wchar_t* name) {
    RECT pill = { 278, 69, 321, 93 };
    round_rect(dc, pill, 12, U1_DARK, U1_DARK);
    uu_dot(dc, 288, 81, 3, U1_GREEN);
    RECT pt = { 296, 69, 319, 93 };
    draw_text(dc, pt, u1s("在线"), RGB(0xFF, 0xFF, 0xFF), gFontS, DT_LEFT);
    RECT nt = { 337, 63, 640, 99 };
    draw_text(dc, nt, name, U1_TXT, gFontB, DT_LEFT | DT_END_ELLIPSIS);
    HBRUSH b = CreateSolidBrush(U1_TXT2);
    HGDIOBJ ob = SelectObject(dc, b);
    HGDIOBJ op = SelectObject(dc, GetStockObject(NULL_PEN));
    for (int i = 0; i < 3; i++) Ellipse(dc, 480, 74 + i * 6, 483, 77 + i * 6);
    SelectObject(dc, ob);
    SelectObject(dc, op);
    DeleteObject(b);
}

// 工具条一格
static void uu1s_tool(HDC dc, RECT cell, int icon, const wchar_t* label, int id, int divider) {
    int hot = (gHomeHover == id);
    if (hot) round_rect(dc, cell, 4, RGB(0xE6, 0xEE, 0xF3), RGB(0xE6, 0xEE, 0xF3));
    SIZE sz = { 0, 0 };
    HGDIOBJ of = SelectObject(dc, gFontS);
    GetTextExtentPoint32W(dc, label, (int)wcslen(label), &sz);
    SelectObject(dc, of);
    const int ic = 14, gap = 6, cellH = cell.bottom - cell.top;
    int total = ic + gap + sz.cx;
    int x0 = (cell.left + cell.right - total) / 2;
    int iy = cell.top + (cellH - ic) / 2;
    COLORREF ic_c = hot ? U1_BLUED : U1_TXT2;
    if (icon == 0) uu_ic_folder(dc, x0, iy, ic, ic_c);
    else if (icon == 1) uu_ic_play(dc, x0, iy, ic, ic_c);
    else if (icon == 2) uu_ic_term(dc, x0, iy, ic, ic_c);
    else if (icon == 3) uu_ic_ports(dc, x0, iy, ic, ic_c);
    else uu_ic_grid(dc, x0, iy, ic, ic_c);
    RECT lt = { x0 + ic + gap, cell.top, x0 + total + 2, cell.bottom };
    draw_text(dc, lt, label, hot ? U1_BLUED : U1_TXT, gFontS, DT_LEFT | DT_VCENTER);
    if (divider) u1_vline(dc, cell.left, cell.top + 9, cell.bottom - 9, RGB(0xE0, 0xE6, 0xE9));
    add_hit(id, cell.left, cell.top, cell.right, cell.bottom);
}

// 远程控制页（真机首页）
static void uu1s_remote(HDC dc, int w, int h) {
    uu1s_panel(dc, w, h);

    wchar_t nm[160] = { 0 };
    wcsncpy(nm, gInput, 150);
    uu1s_head(dc, nm);

    // 主视觉卡
    RECT hero = { 280, 124, 880, 364 };
    double sc = u1_scale(dc);
    HRGN rgn = CreateRoundRectRgn((int)(hero.left * sc), (int)(hero.top * sc),
                                  (int)(hero.right * sc) + 1, (int)(hero.bottom * sc) + 1,
                                  (int)(12 * sc), (int)(12 * sc));
    int saved = SaveDC(dc);
    SelectClipRgn(dc, rgn);
    u1_hero_photo(dc, hero);
    RestoreDC(dc, saved);
    DeleteObject(rgn);

    RECT hc = { hero.left + 30, hero.bottom - 44, hero.right - 30, hero.bottom - 16 };
    draw_text(dc, hc, u1s("点击进入桌面"), RGB(0xEA, 0xF7, 0xFB), gFontS, DT_LEFT);
    add_hit(UI_CONNECT, hero.left, hero.top, hero.right, hero.bottom);

    // 五格工具条
    RECT tb = { 280, 371, 880, 413 };
    round_rect(dc, tb, 7, U1_FIELD, U1_FIELD);
    const wchar_t* labels[5] = { u1s("文件传输"), u1s("观看模式"), u1s("终端"), u1s("端口映射"), u1s("更多") };
    int ids[5] = { UI_NAV_FILES, UI_CONNECT + 301, UI_CONNECT + 302, UI_CONNECT + 303, UI_CONNECT + 304 };
    for (int i = 0; i < 5; i++) {
        RECT cell = { tb.left + i * 120, tb.top, tb.left + (i + 1) * 120, tb.bottom };
        uu1s_tool(dc, cell, i, labels[i], ids[i], i > 0);
    }

    // 快速启动
    RECT qt = { 280, 422, 420, 446 };
    draw_text(dc, qt, u1s("快速启动"), U1_TXT, gFontM, DT_LEFT);

    // 虚线添加卡
    RECT add = { 280, 448, 880, 629 };
    u1_dash_round(dc, add, 8, RGB(0xDD, 0xE2, 0xE5));
    {
        int cx = (add.left + add.right) / 2, cy = 526;
        HBRUSH b = CreateSolidBrush(RGB(0xE9, 0xEC, 0xEE));
        HGDIOBJ ob2 = SelectObject(dc, b);
        HGDIOBJ op2 = SelectObject(dc, GetStockObject(NULL_PEN));
        Ellipse(dc, cx - 25, cy - 25, cx + 25, cy + 25);
        SelectObject(dc, ob2);
        SelectObject(dc, op2);
        DeleteObject(b);
        RECT plus = { cx - 16, cy - 16, cx + 16, cy + 16 };
        draw_text(dc, plus, L"+", U1_TXT2, gFontB, DT_CENTER);
        RECT at = { cx - 40, cy + 32, cx + 40, cy + 56 };
        draw_text(dc, at, u1s("添加"), U1_TXT2, gFontS, DT_CENTER);
        add_hit(UI_CONNECT + 100, add.left, add.top, add.right, add.bottom);
    }

    // 底部地址行（真机无此行；此处保留最小的连接入口，其余布局与真机一致）
    RECT ef = { 280, 636, 596, 660 };
    round_rect(dc, ef, 6, RGB(0xFF, 0xFF, 0xFF), U1_LINE);
    RECT et = { ef.left + 12, ef.top, ef.right - 8, ef.bottom };
    draw_text(dc, et, gInput, U1_TXT, gFontS, DT_LEFT | DT_END_ELLIPSIS);
    if (gInputFocus) {
        SIZE sz = { 0, 0 };
        HGDIOBJ of = SelectObject(dc, gFontS);
        GetTextExtentPoint32W(dc, gInput, (int)wcslen(gInput), &sz);
        SelectObject(dc, of);
        int cx = ef.left + 12 + sz.cx + 1;
        u1_vline(dc, cx, ef.top + 5, ef.bottom - 5, U1_TXT);
    }
    add_hit(UI_CONNECT + 100, ef.left, ef.top, ef.right, ef.bottom);

    // 访问密码框
    RECT pf = { 608, 636, 764, 660 };
    round_rect(dc, pf, 6, RGB(0xFF, 0xFF, 0xFF), gPwFocus ? U1_BLUE : U1_LINE);
    {
        int pn = (int)wcslen(gPwInput);
        RECT pt = { pf.left + 12, pf.top, pf.right - 8, pf.bottom };
        if (pn == 0) {
            draw_text(dc, pt, u1s("访问密码"), U1_TXT3, gFontS, DT_LEFT);
        } else {
            wchar_t dots[80] = { 0 };
            for (int i = 0; i < pn && i < 60; i++) dots[i] = (wchar_t)0x25CF;
            draw_text(dc, pt, dots, U1_TXT, gFontS, DT_LEFT);
        }
        if (gPwFocus) {
            SIZE sz = { 0, 0 };
            HGDIOBJ of = SelectObject(dc, gFontS);
            GetTextExtentPoint32W(dc, L"\u25CF", 1, &sz);
            SelectObject(dc, of);
            int cx = pf.left + 12 + sz.cx * pn + 1;
            u1_vline(dc, cx, pf.top + 5, pf.bottom - 5, U1_TXT);
        }
    }
    add_hit(UI_CONNECT + 130, pf.left, pf.top, pf.right, pf.bottom);

    RECT cb = { 776, 636, 876, 660 };
    round_rect(dc, cb, 6, gHomeHover == UI_CONNECT + 300 ? RGB(0x4A, 0x86, 0xFF) : U1_BLUED,
               gHomeHover == UI_CONNECT + 300 ? RGB(0x4A, 0x86, 0xFF) : U1_BLUED);
    draw_text(dc, cb, u1s("连接"), RGB(0xFF, 0xFF, 0xFF), gFontS, DT_CENTER);
    add_hit(UI_CONNECT + 300, cb.left, cb.top, cb.right, cb.bottom);
}

// 我的设备页
static void uu1s_devices(HDC dc, int w, int h) {
    uu1s_panel(dc, w, h);
    RECT tt = { 280, 62, 700, 102 };
    draw_text(dc, tt, u1s("我的设备"), U1_TXT, gFontH, DT_LEFT);

    // 本机卡
    RECT self = { 280, 118, 880, 178 };
    round_rect(dc, self, 8, RGB(0xFF, 0xFF, 0xFF), U1_LINE);
    uu_dot(dc, 300, 148, 3, U1_GREEN);
    u1_ic_dev(dc, 314, 133, 30, U1_BLUE, 1);
    {
        int cut = u1_cut(gDevSelf);
        char nm[256] = { 0 };
        memcpy(nm, gDevSelf, cut > 255 ? 255 : cut);
        int m = (int)strlen(nm);
        while (m > 0 && nm[m - 1] == ' ') nm[--m] = 0;
        const char* rest = gDevSelf + cut;
        if (*rest == '|') rest++;
        else if ((unsigned char)rest[0] == 0xC2) rest += 2;
        else if ((unsigned char)rest[0] == 0xE2) rest += 3;
        while (*rest == ' ') rest++;
        wchar_t n1w[128] = { 0 }, n2w[256] = { 0 };
        u1w(nm[0] ? nm : gDevSelf, n1w, 128);
        u1w(rest[0] ? rest : "本机", n2w, 256);
        RECT n1 = { 356, 128, 700, 152 };
        draw_text(dc, n1, n1w, U1_TXT, gFontM, DT_LEFT | DT_END_ELLIPSIS);
        RECT n2 = { 356, 152, 860, 172 };
        draw_text(dc, n2, n2w, U1_TXT2, gFontS, DT_LEFT | DT_END_ELLIPSIS);
    }

    RECT lh = { 280, 194, 600, 218 };
    draw_text(dc, lh, u1s("局域网设备"), U1_TXT, gFontM, DT_LEFT);

    int col = 0, row = 0, idx = 0;
    int cw = (880 - 280 - 16) / 2;
    const char* p = gDevText;
    while (p && *p && idx < 8) {
        const char* e = strchr(p, '\n');
        size_t len = e ? (size_t)(e - p) : strlen(p);
        char line[256] = { 0 };
        if (len >= sizeof line) len = sizeof line - 1;
        memcpy(line, p, len);
        char* f1 = strchr(line, '|');
        char* f2 = f1 ? strchr(f1 + 1, '|') : NULL;
        if (f2) *f2 = 0;
        if (f1) *f1 = 0;
        if (strcmp(line, u1_selfname()) == 0) { if (!e) break; p = e + 1; continue; }
        int x = 280 + col * (cw + 16), y = 226 + row * 84;
        RECT card = { x, y, x + cw, y + 72 };
        round_rect(dc, card, 8, gHomeHover == UI_DEV_BASE + idx ? RGB(0xEF, 0xF5, 0xF9) : RGB(0xFF, 0xFF, 0xFF), U1_LINE);
        uu_dot(dc, x + 18, y + 26, 3, U1_GREEN);
        u1_ic_dev(dc, x + 30, y + 12, 26, U1_BLUE, 1);
        wchar_t nw[128] = { 0 }, aw[128] = { 0 }, rw[64] = { 0 };
        u1w(line, nw, 128);
        u1w(f1 ? f1 + 1 : "", aw, 128);
        RECT n1 = { x + 66, y + 12, x + cw - 12, y + 34 };
        draw_text(dc, n1, nw, U1_TXT, gFontM, DT_LEFT | DT_END_ELLIPSIS);
        RECT n2 = { x + 66, y + 36, x + cw - 12, y + 56 };
        draw_text(dc, n2, aw, U1_TXT2, gFontS, DT_LEFT | DT_END_ELLIPSIS);
        if (f2) {
            u1w(f2 + 1, rw, 64);
            RECT n3 = { x + 66, y + 54, x + cw - 12, y + 70 };
            draw_text(dc, n3, rw, U1_TXT3, gFontS, DT_LEFT);
        }
        add_hit(UI_DEV_BASE + idx, card.left, card.top, card.right, card.bottom);
        idx++;
        col++;
        if (col == 2) { col = 0; row++; }
        if (!e) break;
        p = e + 1;
    }
    if (idx == 0) {
        RECT e1 = { 280, 236, 880, 266 };
        draw_text(dc, e1, u1s("正在搜索局域网内的 OpenGV 被控端…"), U1_TXT3, gFontS, DT_LEFT);
    }
}

// 开关
static void uu1s_switch(HDC dc, int x, int y, int on, int id) {
    RECT r = { x, y, x + 34, y + 18 };
    round_rect(dc, r, 9, on ? U1_BLUED : RGB(0xD4, 0xD8, 0xDD), on ? U1_BLUED : RGB(0xD4, 0xD8, 0xDD));
    int cx = on ? x + 25 : x + 9;
    HBRUSH b = CreateSolidBrush(RGB(0xFF, 0xFF, 0xFF));
    HGDIOBJ ob = SelectObject(dc, b);
    HGDIOBJ op = SelectObject(dc, GetStockObject(NULL_PEN));
    Ellipse(dc, cx - 7, y + 2, cx + 7, y + 16);
    SelectObject(dc, ob);
    SelectObject(dc, op);
    DeleteObject(b);
    add_hit(id, r.left, r.top, r.right, r.bottom);
}

// 设置页（对齐真机：标题 + Tab + 卡片行）
static void uu1s_settings(HDC dc, int w, int h) {
    uu1s_panel(dc, w, h);
    RECT tt = { 280, 62, 600, 102 };
    draw_text(dc, tt, u1s("设置"), U1_TXT, gFontH, DT_LEFT);

    const wchar_t* tabs[4] = { u1s("常规"), u1s("安全"), u1s("键盘"), u1s("网络") };
    int tx = 280;
    for (int i = 0; i < 4; i++) {
        RECT tr = { tx, 118, tx + 56, 140 };
        int on = (i == 0);
        draw_text(dc, tr, tabs[i], on ? U1_TXT : U1_TXT2, on ? gFontM : gFontS, DT_LEFT);
        if (on) u1_hline(dc, tx, tx + 28, 144, U1_BLUED);
        tx += 72;
    }

    // 卡片：一行一卡（与真机「允许同账号控制本设备」同构）
    int y = 160, cw = 600;
    RECT c1 = { 280, y, 280 + cw, y + 56 };
    round_rect(dc, c1, 8, RGB(0xFF, 0xFF, 0xFF), U1_LINE);
    uu_ic_monitor(dc, 300, y + 20, 16, U1_TXT);
    RECT l1 = { 332, y + 12, 280 + cw - 80, y + 44 };
    draw_text(dc, l1, u1s("允许同账号控制本设备"), U1_TXT, gFontM, DT_LEFT);
    uu1s_switch(dc, 280 + cw - 56, y + 19, 1, UI_SET_PRIVACY + 100);

    y += 64;
    RECT c2 = { 280, y, 280 + cw, y + 56 };
    round_rect(dc, c2, 8, RGB(0xFF, 0xFF, 0xFF), U1_LINE);
    uu_ic_assist(dc, 300, y + 20, 16, U1_TXT);
    RECT l2 = { 332, y + 12, 280 + cw - 80, y + 44 };
    draw_text(dc, l2, u1s("允许他人远程协助"), U1_TXT, gFontM, DT_LEFT);
    uu1s_switch(dc, 280 + cw - 56, y + 19, 0, UI_SET_AUTO + 100);

    y += 64;
    RECT c3 = { 280, y, 280 + cw, y + 84 };
    round_rect(dc, c3, 8, RGB(0xFF, 0xFF, 0xFF), U1_LINE);
    uu_ic_term(dc, 300, y + 20, 16, U1_TXT);
    RECT l3 = { 332, y + 12, 280 + cw - 20, y + 40 };
    draw_text(dc, l3, u1s("远程协助连接本设备的方式"), U1_TXT, gFontM, DT_LEFT);
    RECT l3b = { 332, y + 40, 280 + cw - 20, y + 70 };
    draw_text(dc, l3b, u1s("通过本机【设备 ID】和【设备验证码】即可发起远程"), U1_TXT2, gFontS, DT_LEFT);

    // 画质 / 帧率（OpenGV 自有设置，沿用真机卡片样式）
    y += 92;
    RECT c4 = { 280, y, 280 + cw, y + 120 };
    round_rect(dc, c4, 8, RGB(0xFF, 0xFF, 0xFF), U1_LINE);
    RECT l4 = { 300, y + 12, 500, y + 36 };
    draw_text(dc, l4, u1s("画质与帧率"), U1_TXT, gFontM, DT_LEFT);
    const wchar_t* qs[4] = { u1s("原画 30M"), u1s("超清 14M"), u1s("高清 8M"), u1s("流畅 4M") };
    int qx = 300;
    for (int i = 0; i < 4; i++) {
        RECT b = { qx, y + 42, qx + 96, y + 70 };
        int on = (gSetQuality == i);
        round_rect(dc, b, 6, on ? RGB(0xE8, 0xF1, 0xFF) : RGB(0xF6, 0xF8, 0xFB), on ? U1_BLUED : U1_LINE);
        draw_text(dc, b, qs[i], on ? U1_BLUED : U1_TXT2, gFontS, DT_CENTER);
        add_hit(UI_SET_QUALITY + i, b.left, b.top, b.right, b.bottom);
        qx += 104;
    }
    const wchar_t* fs[2] = { L"30 FPS", L"60 FPS" };
    int fx = 300;
    for (int i = 0; i < 2; i++) {
        RECT b = { fx, y + 74, fx + 76, y + 98 };
        int on = ((i == 0 && gSetFps == 30) || (i == 1 && gSetFps == 60));
        round_rect(dc, b, 6, on ? RGB(0xE8, 0xF1, 0xFF) : RGB(0xF6, 0xF8, 0xFB), on ? U1_BLUED : U1_LINE);
        draw_text(dc, b, fs[i], on ? U1_BLUED : U1_TXT2, gFontS, DT_CENTER);
        add_hit(UI_SET_FPS + i, b.left, b.top, b.right, b.bottom);
        fx += 84;
    }

    // 端口表 + 口令
    y += 128;
    RECT l5 = { 280, y, 500, y + 24 };
    draw_text(dc, l5, u1s("端口"), U1_TXT, gFontM, DT_LEFT);
    RECT l6 = { 280, y + 24, 880, y + 46 };
    draw_text(dc, l6, u1s("TCP 47000 控制 · UDP 47001 视频 · UDP 47002 音频 · TCP 47003 文件 · UDP 47004 发现"),
              U1_TXT2, gFontS, DT_LEFT);
    RECT l7 = { 280, y + 50, 880, y + 72 };
    draw_text(dc, l7, u1s("访问口令在启动参数中设置（--password），当前会话口令不回显。"),
              U1_TXT3, gFontS, DT_LEFT);

    // 关于入口
    y += 84;
    RECT ab = { 280, y, 880, y + 44 };
    round_rect(dc, ab, 8, gHomeHover == UI_NAV_HOME ? RGB(0xEF, 0xF5, 0xF9) : RGB(0xFF, 0xFF, 0xFF), U1_LINE);
    uu_ic_grid(dc, 300, y + 14, 16, U1_TXT2);
    RECT al = { 332, y + 10, 860, y + 36 };
    draw_text(dc, al, u1s("关于 OpenGV · 版本与技术栈"), U1_TXT, gFontM, DT_LEFT);
    u1_chev_r(dc, 848, y + 16, 12, U1_TXT2);
    add_hit(UI_NAV_HOME, ab.left, ab.top, ab.right, ab.bottom);
}

// 关于页
static void uu1s_about(HDC dc, int w, int h) {
    uu1s_panel(dc, w, h);
    RECT tt = { 280, 62, 600, 102 };
    draw_text(dc, tt, u1s("关于"), U1_TXT, gFontH, DT_LEFT);
    RECT v = { 280, 118, 880, 146 };
    draw_text(dc, v, u1s("OpenGV v1.0.0 · 开源远程桌面（对标网易 UU 远程）"), U1_TXT, gFontM, DT_LEFT);
    const char* lines[] = {
        "渲染：DXGI Desktop Duplication + D3D11 色彩转换 + NVENC/MF H.264",
        "音频：WASAPI 环回采集 + ADPCM 4bit 编码",
        "传输：TCP 47000 控制 · UDP 47001 视频 · UDP 47002 音频 · UDP 47004 局域网发现",
        "输入：SendInput 键鼠注入 · 相对鼠标（FPS）",
        "安全：口令握手（AUTH）+ 会话级校验",
        "界面：GDI 自绘 1:1 复刻（1380x1020 @150% DPI）"
    };
    int y = 156;
    for (int i = 0; i < 6; i++) {
        uu_dot(dc, 285, y + 8, 2, U1_BLUE);
        RECT r = { 296, y, 880, y + 22 };
        draw_text(dc, r, u1s(lines[i]), U1_TXT2, gFontS, DT_LEFT);
        y += 26;
    }
}
