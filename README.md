<div align="center">

English | [简体中文](README.zh-CN.md)

# Xiaomi Remote

**Turn your Xiaomi Bluetooth Voice Remote into a wireless macOS microphone and customizable macro controller.**

[![License: MIT](https://img.shields.io/badge/License-MIT-blue.svg)](LICENSE)
[![Platform: macOS arm64](https://img.shields.io/badge/macOS-13.0%2B%20arm64-black.svg)](#download--install)
[![Go 1.27+](https://img.shields.io/badge/Go-1.27%2B-00ADD8.svg)](go.mod)
[![MyGo 1.0](https://img.shields.io/badge/UI-MyGo%201.0-FF6900.svg)](https://mygo.run)
[![Release v0.2.0](https://img.shields.io/github/v/release/AFutureD/vibe-voice?label=Release&color=2EA44F)](https://github.com/AFutureD/vibe-voice/releases/tag/v0.2.0)

<br />

<img src="assets/blender/renders/perspective_bottom_34.png" alt="Xiaomi Bluetooth Remote 2 Pro (RC003) 3D Studio Render" width="760" />

</div>

---

**Xiaomi Remote** is a native macOS application built with **[MyGo 1.0](https://mygo.run)** (retained-tree native UI), **Go 1.27** core protocol/bridge packages, and **Swift** native modules (`CoreBluetooth`, `CoreAudio` / `AVAudioEngine`, `IOKit HID`, `CGEvent`, `SceneKit` / `Metal`) loaded directly on macOS via `purego` without cgo.

---

## Download & Install

Prebuilt **Apple Silicon (`darwin/arm64`)** releases are signed with an Apple Developer ID certificate, notarized by Apple, and stapled for Gatekeeper:

- **Direct Download (Signed & Notarized DMG):** [Latest GitHub Release](https://github.com/AFutureD/vibe-voice/releases/latest)
- **One-Line Install Script:**

```bash
curl -fsSL https://github.com/AFutureD/vibe-voice/releases/latest/download/install.sh | sh
```

> [!NOTE]
> Installed copies receive signed Sparkle-style in-app updates automatically (Ed25519 `signature2` verification, bsdiff delta patches, and startup crash rollback).

---

## Features

- **Interactive 3D RC003 Home Showcase (`modules/stage3d`)** — Real-time **Metal 4×MSAA** SceneKit digital twin rendered directly into a zero-copy `IOSurface` / `native.Texture`, featuring a 360° bead-blasted frosted anodized aluminum unibody, ±45° pitch clamp, double-click upright reset, real-time physical button actuation, unpaired Home + Menu pairing glow guidance, and **0.0% idle CPU** usage.
- **Apple Voice Memos–Style 60fps Live Waveform** — Perceptual dBFS metering (`internal/atvv`) and zero-allocation `WaveformTelemetry` (160 bars × 30 ms rolling window) drive a smooth 60fps scrolling waveform on both the Home stage and Voice Input view.
- **BLE ATVV 16 kHz Voice Bridge** — Direct Swift `CoreBluetooth` transport for **Xiaomi Bluetooth Remote 2 (`RC001`)**, **Remote 2 Pro (`RC003`)**, and **`ARN9`** (low-nibble-first ADPCM) over the Android TV Voice GATT service (`AB5E0001-…`), with real-time 16 kHz IMA-ADPCM decoding, `[1, 2, 1] >> 2` smoothing, strict 4-step device admission, bounded auto-reconnect, and live Battery / Power-State telemetry (`180F` / `2A19` / `2BED`).
- **CoreAudio Virtual Microphone Routing** — Routes decoded PCM audio directly to a targeted CoreAudio output device (`MiRemoteV 2ch` or `BlackHole 2ch`) configured right inside **Voice Input**, with `0%–1000%` software gain, automatic virtual-mic unmute/audibility repair, and **zero changes to macOS system default devices**. The `AVAudioEngine` starts lazily on speech and auto-stops after `2.5s` of silence.
- **Kernel `UserKeyMapping` & 12-Button Custom Mapping** — Applies kernel-level `IOHIDEventSystemClient` `UserKeyMapping` (`F5 → Fn/Globe` or `F5 → 0`, `Power → F20` to prevent accidental sleep, automatically cleared on exit) paired with customizable **Single / Double / Long / Hold** actions across all 12 ordinary buttons via native cascading menus and a pixel-accurate Blender 3D **RC003** remote preview.
- **Two Dictation Trigger Modes**:
  - **Hold to Dictate** — Hardware-level kernel `Fn/Globe` passthrough (or modifier hold) for press-and-hold apps such as macOS Dictation and Vokie.
  - **Tap to Toggle** — Software trigger synthesis with a **`150 ms` pre-roll buffer** (so leading syllables are never clipped while dictation activates) and **`750 ms` max tail drain** before releasing the session—ideal for toggle-based tools like Typeless.
- **Seamless macOS Window Chrome & Icon-Only Menu Bar Mode** — Full-height `TitleBarHiddenInset` sidebar window with draggable top regions and an interactive sidebar connection card leading to the dedicated Remote Connection view. Closing the main window hides cleanly into a pure icon-only macOS Menu Bar status item (and hides the Dock icon) while keeping BLE voice streaming, CoreAudio routing, and HID remapping alive at an optimized idle footprint (**~56 MB** memory, **0** idle timer/HAL wakeups).
- **Opt-In Local WAV Recordings, Usage Analytics & Live Bilingual UI** — Optional local 16 kHz mono WAV recordings with SHA-256 manifests and in-app playback, local usage statistics with a **12-week activity heatmap**, built-in **English / 简体中文** live switching, and Sparkle-style MyGo auto-updates.

---

## macOS Permissions & Setup

| Component | Required For | Setup |
| --- | --- | --- |
| **Bluetooth** | BLE scanning, ATVV 16 kHz voice streaming, battery & model telemetry | Grant when prompted, or enable in **System Settings → Privacy & Security → Bluetooth**. |
| **Input Monitoring** | `IOKit` HID capture of the Xiaomi remote (`VID 0x2717 / PID 0x32B8`) | Enable in **System Settings → Privacy & Security → Input Monitoring**. |
| **Accessibility** | `CGEvent` shortcut/media/mouse synthesis and software dictation triggers | Enable in **System Settings → Privacy & Security → Accessibility**. |
| **Virtual Microphone** | Feeding remote audio into macOS Dictation, Siri, Typeless, Vokie, Zoom, etc. | Install **`MiRemoteV 2ch`** or **[BlackHole 2ch](https://existential.audio/blackhole/)**, select it as Output in Xiaomi Remote, and select it as Input in your dictation/meeting app. |

> [!TIP]
> **Using Karabiner-Elements?** Open **Karabiner-Elements → Devices** and disable / ignore the Xiaomi remote (**Vendor ID `0x2717` / Product ID `0x32B8`**). Otherwise Karabiner may exclusively seize the HID device and conflict with `IOHIDEventSystemClient` `UserKeyMapping` or button capture.

---

## Project Structure & Docs

```text
.
├── main.go                          # App lifecycle, GC tuning, window/Dock state, updater hooks
├── tray.go                          # Native macOS Menu Bar status item & signature-throttled NSMenu
├── mygo.json                        # MyGo 1.0 bundle config, macOS Info.plist & auto-update manifest
├── modules/
│   ├── ble/                         # Swift CoreBluetooth native module (//mygo:native, purego)
│   ├── macos/                       # Swift macOS host module (CoreAudio, IOKit HID, VoiceKeyMapper, CGEvent)
│   └── stage3d/                     # Swift SceneKit/Metal 4×MSAA 3D RC003 zero-copy IOSurface stage module
├── internal/
│   ├── atvv/                        # ATVV GATT codecs, IMA-ADPCM decoder, dBFS metering, admission & HID gestures
│   ├── bridge/                      # Controller, Snapshot & WaveformTelemetry, RecoveryBudget, Fn-tap pre-roll/drain
│   ├── store/                       # Atomic JSON settings/stats, action presets, 16 kHz WAV recording store
│   └── uiapp/                       # MyGo 1.0 reactive UI (3D Home, 60fps waveform, TitleBarHiddenInset), Kubai Icons
├── assets/
│   └── blender/                     # Parametric Blender RC003 model, measurements, Cycles Metal renders & anchors
├── Docs/
│   ├── architecture.md              # 4-layer technical architecture guide (Chinese, with code identifiers)
│   └── release.md                   # Release, signing, Apple notarization & auto-update runbook
└── .github/workflows/release.yml    # Tag-triggered (v*) macOS arm64 CI build, sign, notarize & release
```

### Documentation Index

- **[Docs/architecture.md](Docs/architecture.md)** — Detailed 4-layer architecture guide covering Swift native modules, Go ATVV/bridge core, MyGo 1.0 UI & Menu Bar lifecycle, and the Blender 3D RC003 asset pipeline.
- **[Docs/release.md](Docs/release.md)** — Complete release runbook: GitHub Secrets, Developer ID signing, Apple notarization, Ed25519 delta updates, verification, and troubleshooting.
- **[CHANGELOG.md](CHANGELOG.md)** — Release history and in-app update notes.

---

## Development, Testing & Building

### Prerequisites

- **macOS 13.0+** (Apple Silicon `arm64` recommended)
- **Go 1.27+** (`go tool mygo` is pinned via [`go.mod`](go.mod))
- **Xcode Command Line Tools / Swift 6 toolchain** (to build `modules/ble`, `modules/macos`, and `modules/stage3d`)

### Commands

```bash
# Run in development mode (hot builds Go + Swift native modules)
go tool mygo dev

# Validate Swift native module contracts, builds & Go bindings
go tool mygo native check ./modules/ble
go tool mygo native check ./modules/macos
go tool mygo native check ./modules/stage3d

# Run MyGo static analysis
go tool mygo vet .

# Run full Go test suite with race detector (no cgo required)
CGO_ENABLED=0 go test -race ./...

# List available local code signing identities (use the 40-char SHA-1 if duplicate CNs exist)
security find-identity -v -p codesigning

# Build macOS Apple Silicon .app bundle locally (output in build/darwin-arm64/)
# Fast local dev build: skip DMG & notarization, and always pass a real -sign identity
go tool mygo build -platform darwin/arm64 -skip-dmg -skip-notarize -sign "<SIGNING_IDENTITY>"
```

> [!IMPORTANT]
> **Do NOT use ad-hoc signing** (neither `-sign "-"` nor omitting `-sign`) during local development. Ad-hoc signing changes the app's CDHash on every rebuild and invalidates macOS TCC permissions (Bluetooth, Input Monitoring, Accessibility, Microphone). If a `Developer ID Application` build is already installed and authorized on your Mac, keep using that same `Developer ID Application` certificate identity (rather than switching to `Apple Development`) so the Designated Requirement matches. See [Docs/release.md](Docs/release.md#61-本地签名构建避免-tcc-权限失效) for full signing & verification steps.

---

## Credits & License

- **[Kubai Icons](https://icons.kubai.design)** — Crisp vector line and layered color icons used throughout the interface.
- **[MyGo](https://mygo.run)** — Native cross-platform UI framework, `purego` Swift/Go native module bridge, and built-in signed updater powering this application.
- **[HD838A/remote-mic-app](https://github.com/HD838A/remote-mic-app)** — Original ATVV protocol research and product inspiration for bringing Xiaomi Bluetooth voice remotes to macOS.

Licensed under the **[MIT License](LICENSE)**.
