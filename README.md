# Xiaomi Remote

[![License: MIT](https://img.shields.io/badge/License-MIT-blue.svg)](LICENSE)
[![Platform: macOS 13+](https://img.shields.io/badge/macOS-13.0%2B-black.svg)](#requirements)
[![Built with MyGo](https://img.shields.io/badge/UI-MyGo-00ADD8.svg)](https://mygo.run)

A native macOS application that turns your Xiaomi Bluetooth Voice Remote (**RC001 / RC003**) into a wireless microphone and customizable macro controller.

> 小米蓝牙语音遥控器（RC001 / RC003）macOS 原生桌面客户端 — 使用 [MyGo](https://mygo.run) 原生 UI 与 Swift CoreBluetooth / macOS 系统模块构建，提供无线语音麦克风桥接与全按键自定义映射。

Rewritten with [MyGo](https://mygo.run) Native UI, Go core protocol/state packages, and Swift native modules (`CoreBluetooth`, `CoreAudio`, `IOKit HID`, `CGEvent`), inspired by [HD838A/remote-mic-app](https://github.com/HD838A/remote-mic-app).

---

## Features

- **BLE ATVV Voice Bridge** — Direct Swift `CoreBluetooth` connection to Xiaomi remotes over the Android TV Voice (ATVV) GATT service (`AB5E0001-…`), decoding 16 kHz / 8 kHz IMA-ADPCM streams in real time with automatic session recovery and battery/RSSI telemetry.
- **CoreAudio Virtual Microphone Routing** — Routes decoded remote PCM audio directly into virtual audio loopback devices (`MiRemoteV 2ch` or `BlackHole 2ch`) so any macOS app (Dictation, Siri, Zoom, Wispr Flow, etc.) can use the remote as a microphone.
- **Kernel `F5 → Fn/Globe` HID Remapping & 12-Button Custom Mapping** — Applies kernel-level HID `UserKeyMapping` to turn the remote's voice button into `Fn/Globe` (automatically restored on exit), paired with customizable short/long-press actions across all 12 buttons (keystrokes, media keys, mouse movement/clicks, scrolling) visualized on a pixel-accurate Blender 3D **RC003** remote model.
- **macOS Menu Bar Background Mode** — Closing the main window hides the app cleanly into the macOS menu bar while keeping BLE voice streaming, CoreAudio routing, and HID button remapping active.
- **Local WAV Recordings** — Automatically saves voice sessions as local 16 kHz mono WAV files with in-app playback and file management.
- **Usage Statistics & Bilingual UI** — Tracks voice sessions, audio duration, and button presses locally, with built-in English / Chinese (`EN` / `中文`) interface switching.

---

## Project Structure

```text
.
├── main.go                 # App lifecycle, window management, and cleanup hooks
├── tray.go                 # macOS Menu Bar status item & quick actions
├── mygo.json               # MyGo bundle configuration & macOS Info.plist permissions
├── modules/
│   ├── ble/                # Swift CoreBluetooth native module (ATVV GATT scan/connect/notify)
│   └── macos/              # Swift macOS host module (CoreAudio, IOKit HID, VoiceKeyMapper, CGEvent, permissions)
├── internal/
│   ├── atvv/               # ATVV protocol codecs, 16 kHz IMA-ADPCM decoder, PCM DSP, HID parser & telemetry
│   ├── bridge/             # Connection/session controller, audio & HID pipeline, recovery state machine
│   ├── store/              # Local JSON settings, button action presets, usage stats, 16 kHz WAV storage
│   └── uiapp/              # MyGo native UI pages (Connection, Voice, Mapping, Recordings, Stats, Settings) & Kubai Icons
└── assets/
    └── blender/            # Blender 3D RC003 model, textures, renders, and UI button anchor coordinates
```

---

## Requirements

- **macOS 13.0+** (Apple Silicon or Intel)
- **Go 1.27+** (with `go tool mygo` managed via `go.mod`)
- **Xcode Command Line Tools / Swift toolchain** (for compiling `modules/ble` and `modules/macos`)
- **Virtual Audio Driver (recommended for voice routing):** [BlackHole 2ch](https://existential.audio/blackhole/) or `MiRemoteV 2ch`
- **macOS Permissions:** Bluetooth (BLE communication), Input Monitoring / Accessibility (HID capture & key injection), and optional Microphone access.

---

## Quick Start

### Run in Development Mode

```bash
go tool mygo dev
```

### Build macOS `.app` Bundle

```bash
go tool mygo build -skip-dmg
```

The built application bundle is written to `build/`.

### Vet & Test

```bash
go tool mygo vet .
CGO_ENABLED=0 go test -race ./...
```

---

## Release & Auto-Updates

Tagged releases (`v*`) are built, signed, notarized, and auto-published for **Apple Silicon macOS (`darwin/arm64`)** via [`.github/workflows/release.yml`](.github/workflows/release.yml). Each release uploads a notarized `.dmg`, an Ed25519-signed update archive (`.tar.gz`), delta patches (`.delta`), `SHA256SUMS`, `install.sh`, and `update-darwin-arm64.json` so installed apps update automatically.

For the complete release runbook (one-time GitHub Secrets setup, Standard/Prerelease workflow, CI pipeline breakdown, artifact verification, local signed builds, and troubleshooting), see **[Docs/release.md](Docs/release.md)**.

### Required GitHub Secrets

Configure the following secrets in **Settings → Secrets and variables → Actions** (or via `gh secret set`):

| Secret | Description |
| --- | --- |
| `MYGO_UPDATER_PRIVATE_KEY` | Ed25519 private key (`mygo-update.key` from `go tool mygo keygen`) matching `updates.publicKey` in `mygo.json`. |
| `MACOS_CERTIFICATE` | Base64-encoded `.p12` export of your `Developer ID Application` certificate and private key (`base64 -i certificate.p12 \| gh secret set MACOS_CERTIFICATE`). |
| `MACOS_CERTIFICATE_PASSWORD` | Password used when exporting the `.p12` certificate. |
| `APPLE_API_KEY_P8` | App Store Connect API private key (`.p8` PEM text or base64-encoded `.p8`) used by `xcrun notarytool`. |
| `APPLE_API_KEY_ID` | App Store Connect API Key ID. |
| `APPLE_API_ISSUER_ID` | App Store Connect API Issuer ID (UUID). |
| `MACOS_SIGNING_IDENTITY` *(optional)* | Explicit `Developer ID Application: ...` identity name; auto-detected from the `.p12` if omitted. |

### Tag Release Flow

1. Bump `"version"` in `mygo.json` (for example, `"0.1.0"` → `"0.2.0"`).
2. Add a matching `## 0.2.0` section to `CHANGELOG.md` (embedded into `update-darwin-arm64.json` for in-app release notes).
3. Commit the changes, create the matching tag, and push:

```bash
git tag v0.2.0
git push origin v0.2.0
```

The `Release` workflow validates the tag against `mygo.json` and `CHANGELOG.md`, runs native module checks, `mygo vet`, and `go test -race`, builds/signs/notarizes the `darwin/arm64` `.app` and `.dmg`, verifies `codesign`, `spctl`, and `stapler`, and publishes the GitHub Release automatically (tags containing `-`, such as `v0.2.0-beta.1`, are published as prereleases).

---

## Credits

- **[Kubai Icons](https://icons.kubai.design)** ([MIT License](https://github.com/kubai087/kubai-icons)) — Crisp vector line and layered color icons used throughout the UI.
- **[MyGo](https://mygo.run)** — Native cross-platform UI framework and Swift/Go native module bridge powering this application.
- **[HD838A/remote-mic-app](https://github.com/HD838A/remote-mic-app)** — Original protocol research and product inspiration for bringing Xiaomi Bluetooth voice remotes to macOS.

---

## License

This project is licensed under the **MIT License** — see the [LICENSE](LICENSE) file for details.
