<div align="center">
  <img src="cmd/opengv/opengv-preview.png" width="96" height="96" alt="OpenGV logo" />
  <h1>OpenGV</h1>
  <p>A remote assistance tool for Windows desktops with a browser viewer — no install required on the viewer side.</p>
  <p>
    <a href="docs/hosted-web-quickstart.md">Self-host guide</a> ·
    <a href="docs/desktop-oneclick-share.md">Share & connect</a> ·
    <a href="../../releases">Download</a> ·
    <a href="README_ZH.md">中文</a>
  </p>
</div>

<div align="center">

[![Platform](https://img.shields.io/badge/host-Windows%2010%2F11%20x64-blue?style=flat)](#download)
[![Viewer](https://img.shields.io/badge/viewer-Any%20modern%20browser-2ea44f?style=flat)](#download)
[![Language](https://img.shields.io/badge/language-Go-00ADD8?style=flat)](go.mod)
[![License](https://img.shields.io/badge/license-MIT-blue?style=flat)](LICENSE)

</div>

---

## Overview

OpenGV connects a Windows desktop to a browser viewer over a one-time invite link or a 9-digit device ID.
The host side uses Win32, DXGI, Media Foundation, and WASAPI for capture, codec, and audio.
The viewer runs in any modern browser with no install.
An optional account server handles device IDs, identity, and password recovery.
Everything can be self-hosted.

[Features](#features) · [Download](#download) · [Build](#build) · [Quick start](#quick-start) · [Self-hosting](#self-hosting) · [Documentation](#documentation) · [License](#license)

---

<a id="features"></a>

## Features

| Feature | Details |
|---------|---------|
| **Browser viewer** | Host shares a one-time invite link; viewer joins in any modern browser — no install |
| **Device ID** | The broker assigns a 9-digit address. On the desktop, enter your partner’s ID, then enter a code or request their approval in a separate window. |
| **Guest receive** | The host needs no account. Its ID stays visible in gray while receiving is off; a verification code is available only while receiving. The 8-character alphanumeric code ignores case and rotates every 10 minutes. |
| **LAN mode** | Direct LAN assistance with a temporary code — no account or internet |
| **High-quality video** | Native sessions: H.264 targets up to 4K 240 fps / 200 Mbps (actual throughput depends on both endpoints and network); browser viewer: up to 1920×1080 60 fps (H.264 Level 4.2 browser limit) |
| **Desktop keyboard settings** | Customize fullscreen, next display, control bar and disconnect under Settings → Keyboard. Saved bindings and local key echo preferences apply to new sessions. |
| **File transfer** | Bidirectional file transfer with a dedicated window |
| **Clipboard sync** | Text clipboard forwarded both ways during a session |
| **Floating toolbar** | In-session controls accessible in both windowed and fullscreen mode |
| **Compact invites** | Optional short invite URLs (46-char fragment) alongside the classic format |
| **Cast preview** | Read-only LAN screen mirror — no keyboard or mouse access |
| **Web-ID connection** | Browser enters a device ID and receives a live invite without installing anything |
| **Desktop protocol** | Windows registry integration: `opengv://open` focuses a running instance |
| **Self-hosted** | Account server, signal server, and web viewer are all independently self-hostable |

---

<a id="download"></a>

## Download

Pre-built Windows x64 desktop packages are on the [Releases](../../releases) page.

Self-host the browser viewer and account server: see [docs/hosted-web-quickstart.md](docs/hosted-web-quickstart.md).

| Component | Platform | Notes |
|-----------|----------|-------|
| `OpenGV.exe` | Windows 10/11 x64 | Desktop host + controller |
| Browser viewer | Any modern browser | No install; open the invite link |
| `opengv-server` | Linux (amd64 / arm64) | Unified server (recommended) |
| `ogv-accountd` | Linux (amd64) | Account, device ID, password recovery |
| `ogv-invitesignal` | Linux (amd64) | WebSocket signal server |

---

<a id="build"></a>

## Build

**Requirements:** Go 1.27.3+, MinGW-w64 GCC (for cgo), Windows 10/11.

```bash
# Desktop client (with account server URL baked in)
OGV_PUBLIC_STRIP=1 OGV_ACCOUNT_URL=https://your-account-server.example.com \
  bash tools/build_public_preview.sh

# Individual binaries
go build -o bin/OpenGV.exe        ./cmd/opengv
go build -o bin/ogv-host.exe      ./cmd/ogv-host
go build -o bin/ogv-accountd.exe  ./cmd/ogv-accountd

# Browser viewer package
python tools/build-web-zip.py

# Signal server + account server packages
python tools/build-hosted-invite.py
```

Run the full test suite:

```bash
go test ./...
```

---

<a id="quick-start"></a>

## Quick start

**LAN remote assistance (no account)**

1. Run `OpenGV.exe` on the host PC.
2. In **Settings → Security**, enable LAN receive. Share the displayed address and verification code.
3. On the viewer PC, open `OpenGV.exe` → enter the address and code → **Connect**.

**Full desktop · smart mouse (Windows)**

Update both PCs and click the picture. The desktop sends physical keys and uses the **remote IME**. Smart mode uses absolute pointing for menus and switches to raw relative movement when the host detects a hidden, confined or re-centered game pointer. A visible system cursor restores desktop pointing automatically.

Press **Shift + Esc** to release the mouse, then click to resume. Plain Esc still reaches the remote app. For older hosts or games with custom cursors, override the default under **远控选项 → 高级设置 → 交互**. [Detection, limitations and checks (Chinese)](docs/smart-desktop-input.md)

**Independent app windows (Windows LAN preview)**

After the host accepts desktop assistance, choose **独立窗口** and request the additional permission. Open up to three remote apps as separate Windows tasks. Hover at the top center to move the local window or return to the desktop. Dragging a border asks a resizable app to reflow on the host; disable this in the floating settings menu for local scaling only.

Click a field in the remote app to use your local input method. Only committed text is sent. Uncheck **使用本机输入法** in the floating settings menu to use physical keys instead. Older hosts stay in physical key mode. Click again after switching apps or restoring a window.

Use the desktop tabs or the full-screen toolbar to switch monitors. **The full desktop remains shared**; app windows are not a privacy boundary. [Controls, usage and limitations (Chinese)](docs/independent-window-remote.md)

**Browser viewer (share by link)**

1. Click **Copy & Share** in the desktop app.
3. Send the copied message to the person assisting you. They open the link in a browser.
4. The viewer requests access; you approve or decline from the desktop.

**Connect by device ID**

1. Register an account on the account server.
2. Your 9-digit device ID appears in the **Assist** panel.
3. The other person enters the ID in the browser or desktop app, then enters the temporary code you share.

---

<a id="self-hosting"></a>

## Self-hosting

[Unified Linux service](docs/unified-server.md): accounts, optional hosted signaling and rate-limited UDP TURN in one process. The split deployment below is still supported.

Deploy the account server and signal server on a Linux VPS, then upload the web viewer to any static host or CDN.

```bash
# Account server
ogv-accountd serve \
  --data-dir /var/lib/opengv/account \
  --listen 127.0.0.1:18443 \
  --admin-user admin \
  --admin-password-file /etc/opengv/admin-password \
  --allow-registration

# Signal server
ogv-invitesignal \
  -listen 127.0.0.1:8943 \
  -signal-host your-domain.example.com \
  -viewer-origin https://your-web-viewer.example.com
```

Example nginx, coturn, systemd, and EdgeOne CDN configs are in [`deploy/`](deploy/).
Full guide: [docs/hosted-web-quickstart.md](docs/hosted-web-quickstart.md).

---

<a id="documentation"></a>

## Documentation

| Doc | Description |
|-----|-------------|
| [Simple experience](docs/simple-experience.md) | First-use guide for end users |
| [Desktop share](docs/desktop-oneclick-share.md) | One-click invite link, device ID connection, explicit paste |
| [Web quickstart](docs/hosted-web-quickstart.md) | Self-host the browser viewer, account server, and signal server |
| [Invite wire protocol](docs/hosted-invite-wire.md) | Signal and invite format specification |
| [Cast quickstart](docs/cast-quickstart.md) | Read-only LAN screen cast |
| [Project structure](docs/project-structure.md) | Package layout and architecture |
| [P2P roadmap](docs/p2p-roadmap.md) | Direct connection implementation notes |
| [Web controller](docs/web-controller.md) | Web-based controller setup |

---

<a id="license"></a>

## License

MIT
