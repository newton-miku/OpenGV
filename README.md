<div align="center">
  <img src="cmd/opengv/opengv-preview.png" width="96" height="96" alt="OpenGV logo" />
  <h1>OpenGV</h1>
  <p>Connect to Windows desktops from Windows, Android or a browser. Use a LAN or self-host the services.</p>
  <p>
    <a href="docs/hosted-web-quickstart.md">Self-host guide</a> ·
    <a href="docs/desktop-oneclick-share.md">Share & connect</a> ·
    <a href="../../releases">Download</a> ·
    <a href="README_ZH.md">中文</a>
  </p>
</div>

<div align="center">

[![Platform](https://img.shields.io/badge/host-Windows%2010%2F11%20x64-blue?style=flat)](#download)
[![Viewer](https://img.shields.io/badge/viewer-WebRTC%20%2B%20Android-2ea44f?style=flat)](#download)
[![Language](https://img.shields.io/badge/language-Go-00ADD8?style=flat)](go.mod)
[![License](https://img.shields.io/badge/license-MIT-blue?style=flat)](#license)

</div>

---

## Overview

OpenGV connects a Windows desktop to a browser viewer over a one-time invite link or a 9-digit device ID.
The host side uses Win32, DXGI, Media Foundation, and WASAPI for capture, codec, and audio.
The browser viewer requires no installation. A [native Android controller](mobile/android-compose/README.md) is available in preview.
An optional account server handles device IDs, identity, and password recovery.
Everything can be self-hosted.

[Features](#features) · [Download](#download) · [Build](#build) · [Quick start](#quick-start) · [Self-hosting](#self-hosting) · [Documentation](#documentation) · [License](#license)

---

## Choose a client

| Use case | Client | What to expect |
|---|---|---|
| One-time help | [Browser](docs/hosted-web-quickstart.md) | Open an invitation and enable input only after seeing the desktop. Use the side tab to release control. |
| Desktop work | [Windows](docs/independent-window-remote.md) | LAN assistance and internet control can open app windows with separate approval. Full desktop typing uses the remote IME by default. |
| Phone or tablet | [Android 10+ ARM64](mobile/android-compose/README.md) | LAN and same-account connections, gestures, physical keyboards and per-game touch layouts. |
| Mac, iPhone, iPad and HarmonyOS | [Porting status](mobile/native/README.md) | Try a compatible WebRTC browser. Native apps have not shipped. No host support. |

If fullscreen is unavailable or denied, expand the session to fill the browser window. Browser chrome may remain visible. A positive 1080p60 capability check is not a guarantee of delivered frame rate.

<a id="features"></a>

## Features

| Feature | Details |
|---------|---------|
| **Browser viewer** | Host shares a one-time invite link; viewer joins in any modern browser — no install |
| **Device ID** | The broker assigns a 9-digit address. On the desktop, enter your partner’s ID, then enter a code or request their approval in a separate window. |
| **Guest receive** | The host needs no account. Its ID stays visible in gray while receiving is off; a verification code is available only while receiving. The 8-character alphanumeric code ignores case and rotates every 10 minutes. |
| **LAN mode** | Direct LAN assistance with a temporary code — no account or internet |
| **High-quality video** | Windows targets up to 4K 240 fps / 200 Mbps, subject to hardware, network and display limits. Internet sessions start with H.264 at up to 1080p; control sessions with compatible hardware can negotiate HEVC or AV1, falling back to H.264 if needed. Browser viewer: up to 1080p60. |
| **Desktop keyboard settings** | Customize fullscreen, next display, title bar and disconnect under Settings → Keyboard. Saved bindings and local key echo preferences apply to new sessions. |
| **File transfer** | Bidirectional file transfer with a dedicated window |
| **Clipboard sync** | New text only, in full-control sessions. Windows: on after authorization; Android: opt in per session. Off for view-only and restricted assistance. [Limits](docs/video-traffic.md#剪贴板和会话流量) |
| **Desktop Control Center** | Select a stream resolution or let Windows adapt it to window size, reduce it under load and restore it when conditions improve. Quality, local scaling and mouse mode have separate controls in the title bar. Click the signal icon for the latency trend, FPS, bitrate and session video data usage. The optional readout avoids the pointer and fits into letterbox bars when possible. |
| **Compact invites** | Optional short invite URLs (46-char fragment) alongside the classic format |
| **Cast preview** | Read-only LAN screen mirror — no keyboard or mouse access |
| **Web-ID connection** | Browser enters a device ID and receives a live invite without installing anything |
| **Desktop protocol** | Windows registry integration: `opengv://open` focuses a running instance |
| **Self-hosted** | Account server, signal server, and web viewer are all independently self-hostable |

**Current source:** QR sign-in, revoking device logins and sharing device summaries require updated clients and [account service](docs/unified-server.md). App windows, remote terminals and [stream resolution](docs/windows-stream-quality.md) require compatible Windows clients on both ends. These changes still need [two-PC internet testing](docs/p2p-roadmap.md) over both direct and TURN connections.

---

<a id="download"></a>

## Download

Download Windows x64 builds from [Releases](../../releases). Compare `Get-FileHash .\OpenGV.exe -Algorithm SHA256` with the corresponding entry in SHA256SUMS.txt. A checksum is not a publisher signature. If Windows warns about an unknown publisher or SmartScreen reputation, verify the source and signature; do not disable protection.

Official Windows builds from **v0.4.6-beta2** support [in-app updates](docs/software-updates.md). Use **主菜单 → 检查更新** to check now or restart when ready. By default, OpenGV checks and downloads when idle and installs on a normal exit. Closing to the system tray keeps the app running. Turn this off under **设置 → 常规 → 自动更新**. Earlier builds need one manual upgrade.

**No window or tray icon on first launch?** Launch once. If startup stalls for 12 seconds after diagnostics begin, look for a startup notice. Check `%LOCALAPPDATA%\OpenGV\startup.log` for the original process ID and last stage; `existing-instance` is a later launch, not the original failure. The trace contains UTC timestamps, process IDs, elapsed times and stage names only. If no new trace appears, report that along with the exact Windows warning and build version. An empty `OpenGV-go-host.log` from older builds does not establish that the UI started.

**Closing and upgrading:** With a registered tray icon, × hides the main window. If Windows cannot confirm registration, the window minimizes to the taskbar instead. Launching again restores the running instance rather than switching versions. Before upgrading, end remote sessions and choose **主菜单 → 退出 OpenGV** (Main menu → Exit OpenGV) or **退出** (Exit) from the tray menu.

Self-host the browser viewer and account server: see [docs/hosted-web-quickstart.md](docs/hosted-web-quickstart.md).

| Component | Platform | Notes |
|-----------|----------|-------|
| `OpenGV.exe` | Windows 10/11 x64 | Desktop host + controller |
| Android controller | Android 10+ ARM64 | Preview build, controller only |
| Browser viewer | WebRTC and H.264 browser | No install; open the invite link |
| `opengv-server` | Linux (amd64 / arm64) | Unified server (recommended) |
| `ogv-accountd` | Linux (amd64) | Account, device ID, password recovery |
| `ogv-invitesignal` | Linux (amd64) | WebSocket signal server |

---

<a id="build"></a>

## Build

**Windows streaming guides (Chinese)** · [Traffic measurements](docs/video-traffic.md) · [Quality and presentation metrics](docs/uhd-quality.md) · [MyGo UI and native video](docs/mygo-migration.md) · [Comparison with uulan](docs/uulan-comparison.md)

The Windows client and the optional read-only LAN viewer use MyGo `v1.0.0-beta.14` for the UI only. Each video window has its own [D3D11 renderer and DXGI swap chain](internal/nativevideo/). DirectComposition places the video beneath a transparent UI layer. The renderer uses GPU `CopyResource` to keep a copy of each shared frame for redraws without CPU readback. With hardware decoding, the NV12 fallback reads pixels back to system memory and uploads them again.

Ordinary builds include DXGI presentation counters. The [UI and render stall tests](docs/uhd-quality.md#ui-与渲染停顿测试) count new frames accepted by DXGI. Measuring how many frames reach the physical display requires a separate test.

**Windows preview with live services:** with PowerShell 7 (pwsh) available, run `go run ./tools/windows-preview` with `OGV_ACCOUNT_URL` (HTTPS origin) and optionally both `OGV_VIEWER_BASE` (HTTPS) and `OGV_HOST_SIGNAL` (WSS, path `/v1/host`). Alternatively, pass `-config` with an external JSON file containing `accountURL`, `viewerBase` and `hostSignal`. The builder validates the public client configuration before replacing `dist/OpenGV-local-windows-amd64.exe`. Endpoints are public in the binary; never supply credentials. This build does not register the desktop protocol.

Windows builds require Windows 10/11 x64, Go 1.27.3+ and MinGW-w64 GCC/G++ with cgo enabled. For PowerShell 7 build commands, see the [Windows guide](docs/mygo-migration.md#构建与测试).

```bash
# Desktop client (with account server URL baked in)
OGV_PUBLIC_STRIP=1 OGV_ACCOUNT_URL=https://your-account-server.example.com \
  bash tools/build_public_preview.sh

# Individual binaries
go build -o bin/OpenGV.exe        ./cmd/opengv
go build -tags mygo_retained -o bin/OpenGV-watch.exe ./cmd/ogv-watch  # Read-only viewer (Windows only)
go build -o bin/ogv-host.exe      ./cmd/ogv-host
go build -o bin/ogv-accountd.exe  ./cmd/ogv-accountd

# Unconfigured static viewer
python tools/build-hosted-invite.py --viewer-out dist/viewer

# Optional EdgeOne package. Inject real values from the environment or CI.
OGV_ACCOUNT_URL=https://account.example.org OGV_WEB_SIGNAL_HOST=signal.example.org python tools/build-web-zip.py

# Standalone Linux signal service
python tools/build-hosted-invite.py --signal linux-amd64
```

Run the default tests and the separately tagged viewer tests on Windows.

```bash
go test ./...
go test -tags mygo_retained ./cmd/ogv-watch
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

Press **Shift + Esc** to release the mouse, then click to resume. Plain Esc still reaches the remote app. For older hosts or games with custom cursors, override the default under **远控选项 → 鼠标**. [Detection, limitations and checks (Chinese)](docs/smart-desktop-input.md)

**Independent app windows (Windows)**

Connect via LAN assistance, your account or a device ID. In the desktop control session, choose **独立窗口**. The host must approve access to all shareable windows for this session. Open up to three remote apps as separate Windows tasks. Hover at the top center to move the local window or return to the desktop. Dragging a border asks a resizable app to reflow on the host; disable this in the floating settings menu for local scaling only.

Click a field in the remote app to use your local input method. Only committed text is sent. Uncheck **使用本机输入法** in the floating settings menu to use physical keys instead. Older hosts stay in physical key mode. Click again after switching apps or restoring a window.

Switch monitors from the title bar tabs. In fullscreen or with the title bar hidden, hover at the top center for about 0.4 s to bring it back. Release a captured game mouse first with Shift+Esc. **The full desktop remains shared**; app windows are not a privacy boundary. [Controls, usage and limitations (Chinese)](docs/independent-window-remote.md)

**Remote terminal (Windows)**

In an internet control session, open **Control Center → Tools → Remote Terminal**. Both clients must support the feature and the host must approve it separately, even for same-account access. Up to four PowerShell sessions run with the host’s OpenGV privileges. Closing a window does not stop its shell; end the session in the manager or disconnect the desktop. Restricted LAN assistance and view-only sessions do not offer a terminal.

**Browser viewer (share by link)**

1. With [web invitations configured](docs/hosted-web-quickstart.md), click **Copy & Share** in the desktop app.
2. Send the copied message privately to the person assisting you. They open the link in a browser.
3. The viewer requests access; you approve or decline from the desktop.

**Connect by device ID**

1. Enable receiving on the host and share its 9-digit ID from **Assist**. A guest host does not need an account.
2. **Windows:** The helper signs in, enters the ID, then uses a code or requests approval.
3. **Browser:** With Web-ID configured, the ID retrieves an active one-time invite. The host must still approve the request; the desktop code is not used.

**Account and devices**

- [QR sign-in](docs/qr-login.md) is off unless the server enables `--enable-qr-login`. Scan with the Android app signed in to the same service, confirm the PC, then type the phone’s six-digit code on the PC. Password sign-in remains available.
- Windows and Android can sign out other devices on the same account. Check the device ID before confirming. This revokes the login and associated desktop grants without deleting files. An offline device must sign in again when it reconnects.
- [Device summary sharing](docs/simple-experience.md) is off by default per device and grants no control. It excludes MAC, UUID and IP. Separately, Windows reports hardware details including a MAC and an OpenGV-generated UUID to the service administrator on sign-in, login restore or enabling guest receive.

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
