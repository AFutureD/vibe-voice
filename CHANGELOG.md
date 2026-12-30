# Changelog

All notable changes to **Xiaomi Remote** are documented in this file.

## 0.3.0

Interactive `⌘Tab` app switching, unified 3-mode button mapping with true native key hold, directional 3D button highlighting, and a streamlined macOS interface.

### Added
- **Interactive `⌘Tab` App Switcher**: Short-press the TV button to switch directly to your previous app; hold the TV button to open and keep macOS's native `⌘Tab` App Switcher open after release, browse with D-pad arrows (with smooth hold repeat), confirm with OK, or cancel with Back/Power. Includes dedicated `CGEventTap` suppression so Xiaomi TV key's hardware Grave (`0x35`) never leaks backticks or interferes with `⌘Tab`.
- **Unified 3-Mode Button Mapping (`SingleClick` / `DoubleClick` / `Hold`) with True Native Key Hold**: Clean-slate redesign of button mapping into 3 clear triggers and 3 explicit Hold behaviors — **Repeat Tap**, **Long Press** (once or repeat), and **Hold Key** (true native `keyDown`/`keyUp` & left mouse button hold-to-drag with fail-safe release on disconnect/disable).
- **Directional & Rocker 3D Button Highlighting**: Custom Metal/SceneKit object-space surface shaders light only the pressed `+`/`-` half of the volume rocker and only the pressed 90° quadrant of the D-pad ring with calibrated Xiaomi Orange glow.

### Improved
- **Streamlined Interface & Layout**: Tightened sidebar spacing below macOS traffic lights; removed bottom voice waveform dock from Home (keeping full-height centered 3D remote + voice button glow); frameless 3D remote on Button Mapping; relocated Custom Mapping toggle, Double-Click/Long-Press timing (`300/550ms`), and Restore Defaults into a single-layer **Button Mapping** card in **Settings & Logs**; removed redundant commentary pills/labels on Button Mapping and Voice Input; cleaned **Hardware & Audio Diagnostics** to keep only real protocol/audio diagnostics.
- **Cleaner Toast Notifications**: Removed redundant navigation/refresh toasts and repositioned remaining confirmation/error toasts cleanly to bottom-center of the content pane.

## 0.2.0

Interactive 3D RC003 Home showcase, Apple Voice Memos–style live waveform, and seamless native macOS window chrome.

### Added
- **Interactive 3D Xiaomi RC003 Home Showcase (`modules/stage3d`)**: Real-time Metal 4×MSAA SceneKit rendering directly into a zero-copy `IOSurface` / `native.Texture` with a 360° bead-blasted frosted anodized aluminum unibody, smooth orbit inertia with ±45° pitch clamping, double-click upright reset, real-time physical button actuation, unpaired Home + Menu pairing glow guidance, and **0.0% idle CPU** usage.
- **Apple Voice Memos–Style 60fps Live Waveform**: Perceptual dBFS metering in `internal/atvv` paired with zero-allocation `WaveformTelemetry` (160 bars × 30 ms rolling history) for silky 60fps scrolling voice waveforms with time ticks and live duration display.
- **Seamless `TitleBarHiddenInset` Window Chrome**: Full-height macOS sidebar window with `TitleBarHiddenInset` styling and naturally draggable top regions across both sidebar and content areas.

### Improved
- **Streamlined Navigation & Audio Routing**: Clicking the interactive sidebar connection card now opens a dedicated **Remote Connection** view; **Virtual Microphone** selection lives directly inside **Voice Input** for faster audio setup.
- **Pure Icon-Only Menu Bar Item**: Simplified the macOS Menu Bar status item to a clean icon-only indicator while preserving full dropdown status and quick controls.

## 0.1.0

Initial macOS release of Xiaomi Remote.

### Added
- **BLE ATVV Voice Bridge**: Direct Swift `CoreBluetooth` connection to Xiaomi Bluetooth Voice Remotes (**RC001 / RC003**) over the Android TV Voice (ATVV) GATT service with real-time 16 kHz / 8 kHz IMA-ADPCM decoding, automatic session recovery, and live battery/RSSI telemetry.
- **CoreAudio Virtual Microphone Routing**: Real-time PCM audio routing to virtual audio loopback devices (`MiRemoteV 2ch` or `BlackHole 2ch`) for macOS dictation, voice assistants, and meeting apps.
- **HID Voice Key Remapping & 12-Button Custom Mapping**: Kernel-level `F5 → Fn/Globe` HID `UserKeyMapping` (automatically restored on exit) plus customizable short/long-press actions across all 12 remote buttons (keystrokes, media keys, mouse actions, scrolling) with an interactive 3D RC003 remote preview.
- **Menu Bar Background Mode**: Minimize the window cleanly to the macOS menu bar while keeping BLE voice streaming, CoreAudio routing, and button remapping active.
- **Local WAV Recordings & Usage Statistics**: Automatic 16 kHz mono WAV voice recordings with in-app playback, local usage analytics, and built-in English / Simplified Chinese (`EN` / `中文`) interface switching.
- **Signed Auto-Updates**: Built-in Ed25519-verified auto-updates powered by GitHub Releases with delta patch support.
