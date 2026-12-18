package desktopui

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// chromeIcon uses one 24-unit grid throughout the two window title bars and
// the device toolbar. Set TextColor explicitly: MyGo tints template icons.
func chromeIcon(icon *ui.SVG, size float32, color s.Color) ui.Element {
	return ui.Icon(icon).Style(s.Width(size), s.Height(size), s.NoShrink(true), s.TextColor(color)).PassThrough(true)
}

func brandMark(size float32) {
	// Image preserves the two-color OpenGV mark, unlike the tinted Icon API.
	ui.Image(iconBrand).Fit(ui.Contain).Style(s.Width(size), s.Height(size), s.NoShrink(true)).PassThrough(true)
}

func lineIcon(shape string) *ui.SVG {
	return ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" width="24" height="24" viewBox="0 0 24 24"><g fill="none" stroke="#17212a" stroke-width="1.65" stroke-linecap="round" stroke-linejoin="round">` + shape + `</g></svg>`))
}

var (
	iconBrand       = ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" width="24" height="24" viewBox="0 0 24 24"><path fill="#2C73F3" d="M3.5 5A2 2 0 0 1 5.5 3h13A2 2 0 0 1 20.5 5v10h-2V6a1 1 0 0 0-1-1h-11a1 1 0 0 0-1 1v7.5h-2z"/><path fill="#198DDC" d="M2 15.5h6.5l2 2H18l2.5-2H22v1.25A3.25 3.25 0 0 1 18.75 20h-13.5A3.25 3.25 0 0 1 2 16.75z"/><path fill="#35CEF3" d="M10 7h4l-1.35 3H16l-5.3 5 .95-3.6H9z"/></svg>`))
	iconDeviceGroup = lineIcon(`<path d="M10 5H5a2 2 0 0 0-2 2v6h7M2 16h7"/><rect x="12" y="9" width="10" height="9" rx="1.5"/>`)
	iconDeviceTile  = ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" width="24" height="24" viewBox="0 0 24 24" fill="#fff"><rect x="3" y="3" width="8" height="8" rx=".75"/><rect x="13" y="3" width="8" height="8" rx=".75"/><rect x="3" y="13" width="8" height="8" rx=".75"/><rect x="13" y="13" width="8" height="8" rx=".75"/></svg>`))
	iconDevices     = ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" width="24" height="24" viewBox="0 0 24 24"><circle cx="6.5" cy="6.5" r="4.5" fill="#2b7ff7"/><circle cx="17.5" cy="6.5" r="4.5" fill="#81b4fa"/><circle cx="6.5" cy="17.5" r="4.5" fill="#81b4fa"/><circle cx="17.5" cy="17.5" r="4.5" fill="#2b7ff7"/></svg>`))
	iconAssist      = lineIcon(`<path d="M10 4H6a2 2 0 0 0-2 2v4m10 10h4a2 2 0 0 0 2-2v-4"/><rect x="12.5" y="4" width="7.5" height="6" rx="1.5"/><rect x="4" y="14" width="7.5" height="6" rx="1.5"/>`)
	iconSettings    = lineIcon(`<path d="M10 3h4l.7 2.7 2 .9 2.4-1.2 2.1 3.5-1.9 1.8v2.6l1.9 1.8-2.1 3.5-2.4-1.2-2 .9L14 21h-4l-.7-2.7-2-.9-2.4 1.2-2.1-3.5 1.9-1.8v-2.6L2.8 8.9l2.1-3.5 2.4 1.2 2-.9z"/><circle cx="12" cy="12" r="3"/>`)
	iconInfo        = lineIcon(`<circle cx="12" cy="12" r="8.5"/><path d="M12 11v5m0-8v.2"/>`)
	iconWindows     = lineIcon(`<rect x="3" y="7" width="15" height="13" rx="2"/><path d="M7 5c.4-1 1-1.5 2.3-1.5h10.2a2 2 0 0 1 2 2V15M12 10h3v3"/>`)
	iconBell        = lineIcon(`<path d="M5 9a7 7 0 0 1 14 0v4l1.5 3a1 1 0 0 1-.9 1.5H4.4a1 1 0 0 1-.9-1.5L5 13zm4 9a3 3 0 0 0 6 0"/>`)
	iconAccount     = lineIcon(`<circle cx="12" cy="7" r="3.5"/><path d="M4 14.5a1 1 0 0 1 1-1h14a1 1 0 0 1 1 1 8 8 0 0 1-16 0z"/>`)
	iconMenu        = lineIcon(`<path d="M3 5.5h18M3 12h18M3 18.5h18"/>`)
	iconDots        = ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" width="24" height="24" viewBox="0 0 24 24" fill="#17212a"><circle cx="12" cy="5" r="1.55"/><circle cx="12" cy="12" r="1.55"/><circle cx="12" cy="19" r="1.55"/></svg>`))
	iconChevronDown = lineIcon(`<path d="m7 10 5 5 5-5"/>`)
	iconChevronUp   = lineIcon(`<path d="m7 14 5-5 5 5"/>`)
	iconPlus        = lineIcon(`<path d="M5 12h14m-7-7v14"/>`)
	iconArrow       = lineIcon(`<path d="M3.5 12H21m-6-6 6 6-6 6"/>`)
	iconFiles       = lineIcon(`<path d="M11 19H5a2 2 0 0 1-2-2V6a2 2 0 0 1 2-2h4l2 2h7a2 2 0 0 1 2 2v4M3 8h6m6 6h7m-2-2 2 2-2 2m.5 3h-7m2-2-2 2 2 2"/>`)
	iconWatch       = lineIcon(`<rect x="2.5" y="5" width="19" height="14" rx="2.6"/><path d="m10 8.5 6 3.5-6 3.5z"/>`)
	iconTerminal    = lineIcon(`<rect x="3" y="4.5" width="18" height="15" rx="2.4"/><path d="m7 9 3 2.5L7 14m6 0h4"/>`)
	iconPorts       = lineIcon(`<rect x="3" y="4" width="6.5" height="16" rx="2"/><rect x="14.5" y="4" width="6.5" height="16" rx="2"/><path d="M6.25 8v1m11.5 6v1M10 12h4"/>`)
	iconMore        = lineIcon(`<rect x="3" y="3" width="7.5" height="7.5" rx="1.4"/><circle cx="17.3" cy="6.7" r="3.8"/><rect x="3" y="13.5" width="7.5" height="7.5" rx="1.4"/><rect x="13.5" y="13.5" width="7.5" height="7.5" rx="1.4"/>`)
	iconMonitor     = lineIcon(`<rect x="3" y="4" width="18" height="14" rx="2"/><path d="M9 21h6m-3-3v3"/>`)
	iconControl     = lineIcon(`<rect x="3" y="3" width="18" height="7" rx="3.5"/><rect x="3" y="14" width="18" height="7" rx="3.5"/><path d="M7.5 6.5h.2m8.6 11h.2"/>`)
	iconMin         = lineIcon(`<path d="M4 12h16"/>`)
	iconMax         = lineIcon(`<rect x="4" y="4" width="16" height="16" rx="1.3"/>`)
	iconRestore     = lineIcon(`<path d="M8 7V4h12v12h-3"/><rect x="4" y="8" width="12" height="12" rx="1"/>`)
	iconClose       = lineIcon(`<path d="m4 4 16 16M20 4 4 20"/>`)
	iconCheck       = lineIcon(`<path d="m5 12 4.5 4.5L19 7"/>`)
	iconExitFull    = lineIcon(`<path d="M4 9h5V4m6 0v5h5M4 15h5v5m6 0v-5h5"/>`)
	iconFullScreen  = lineIcon(`<path d="M9 4H4v5m11-5h5v5M4 15v5h5m11-5v5h-5"/>`)
	iconStats       = lineIcon(`<path d="M4 19h16M6 15v-3m4 3V8m4 7v-5m4 5V5"/>`)
	iconDisconnect  = lineIcon(`<path d="M12.5 4H5.5A1.5 1.5 0 0 0 4 5.5v13A1.5 1.5 0 0 0 5.5 20h7m-3-8H21m-4.5-4.5L21 12l-4.5 4.5"/>`)
	iconPower       = lineIcon(`<path d="M12 3v9m-5.7-6a8 8 0 1 0 11.4 0"/>`)
	iconSleep       = lineIcon(`<path d="M4 17h16M6 17v3m12-3v3M7 14h10l1.5 3h-13z"/><path d="M8 10h.2m4 0h.2m4 0h.2"/>`)
	iconRefresh     = lineIcon(`<path d="M20 7v5h-5"/><path d="M20 12a8 8 0 1 0 2 5"/>`)
	iconClipboard   = lineIcon(`<rect x="6" y="5" width="13" height="16" rx="2"/><path d="M9 5V3h7v2M9 11h7m-7 4h5"/>`)
	iconFolder      = lineIcon(`<path d="M3 7a2 2 0 0 1 2-2h5l2 2h7a2 2 0 0 1 2 2v9a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2z"/>`)
	iconCopy        = lineIcon(`<rect x="8" y="8" width="12" height="12" rx="2"/><path d="M16 8V6a2 2 0 0 0-2-2H6a2 2 0 0 0-2 2v8a2 2 0 0 0 2 2h2"/>`)
	iconShare       = lineIcon(`<circle cx="18" cy="5" r="2.5"/><circle cx="6" cy="12" r="2.5"/><circle cx="18" cy="19" r="2.5"/><path d="m8.2 10.8 7.6-4.6m-7.6 7 7.6 4.6"/>`)
	iconEye         = lineIcon(`<path d="M3 12s3.5-5 9-5 9 5 9 5-3.5 5-9 5-9-5-9-5z"/><circle cx="12" cy="12" r="2"/>`)
	iconEdit        = lineIcon(`<path d="m4 16-.8 4 4-.8L19 7.4a2 2 0 0 0-2.8-2.8z"/><path d="m14.5 6.5 3 3"/>`)
	iconLock        = lineIcon(`<rect x="5" y="10" width="14" height="10" rx="2"/><path d="M8 10V7a4 4 0 0 1 8 0v3m-4 4v2"/>`)
	iconProxy       = lineIcon(`<rect x="7" y="3" width="10" height="18" rx="2"/><path d="M10 7h4m-4 4h4m-4 4h2M5 8H3m2 4H3m2 4H3"/>`)
	iconKeyboard    = lineIcon(`<rect x="3" y="6" width="18" height="12" rx="2"/><path d="M6 10h.2m3 0h.2m3 0h.2m3 0h.2M6 14h.2m3 0h.2m3 0h.2m3 0h.2"/>`)
)
