# Changelog

All notable changes to **Xiaomi Remote** are documented in this file.

## 0.1.0

Initial macOS release of Xiaomi Remote.

### Added
- **BLE ATVV Voice Bridge**: Direct Swift `CoreBluetooth` connection to Xiaomi Bluetooth Voice Remotes (**RC001 / RC003**) over the Android TV Voice (ATVV) GATT service with real-time 16 kHz / 8 kHz IMA-ADPCM decoding, automatic session recovery, and live battery/RSSI telemetry.
- **CoreAudio Virtual Microphone Routing**: Real-time PCM audio routing to virtual audio loopback devices (`MiRemoteV 2ch` or `BlackHole 2ch`) for macOS dictation, voice assistants, and meeting apps.
- **HID Voice Key Remapping & 12-Button Custom Mapping**: Kernel-level `F5 → Fn/Globe` HID `UserKeyMapping` (automatically restored on exit) plus customizable short/long-press actions across all 12 remote buttons (keystrokes, media keys, mouse actions, scrolling) with an interactive 3D RC003 remote preview.
- **Menu Bar Background Mode**: Minimize the window cleanly to the macOS menu bar while keeping BLE voice streaming, CoreAudio routing, and button remapping active.
- **Local WAV Recordings & Usage Statistics**: Automatic 16 kHz mono WAV voice recordings with in-app playback, local usage analytics, and built-in English / Simplified Chinese (`EN` / `中文`) interface switching.
- **Signed Auto-Updates**: Built-in Ed25519-verified auto-updates powered by GitHub Releases with delta patch support.
