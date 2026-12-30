<div align="center">

[English](README.md) | 简体中文

# Xiaomi Remote

**将你的小米蓝牙语音遥控器变成 macOS 无线语音麦克风与全按键自定义效率控制器。**

[![License: MIT](https://img.shields.io/badge/License-MIT-blue.svg)](LICENSE)
[![Platform: macOS arm64](https://img.shields.io/badge/macOS-13.0%2B%20arm64-black.svg)](#下载与安装)
[![Go 1.27+](https://img.shields.io/badge/Go-1.27%2B-00ADD8.svg)](go.mod)
[![MyGo 1.0](https://img.shields.io/badge/UI-MyGo%201.0-FF6900.svg)](https://mygo.run)
[![Release v0.2.0](https://img.shields.io/github/v/release/AFutureD/vibe-voice?label=Release&color=2EA44F)](https://github.com/AFutureD/vibe-voice/releases/tag/v0.2.0)

<br />

<img src="assets/blender/renders/perspective_bottom_34.png" alt="小米蓝牙遥控器 2 Pro (RC003) 3D 棚拍渲染图" width="760" />

</div>

---

**Xiaomi Remote** 是一款专为 macOS 打造的原生桌面应用，基于 **[MyGo 1.0](https://mygo.run)** 保留树原生 UI、**Go 1.27** 协议与桥接核心以及 **Swift** 原生系统模块（`CoreBluetooth`、`CoreAudio` / `AVAudioEngine`、`IOKit HID`、`CGEvent`、`SceneKit` / `Metal`）构建，在 macOS 上通过 `purego` 零 cgo 直接桥接原生能力。

---

## 下载与安装

官方预编译的 **Apple Silicon（`darwin/arm64`）** 版本均经过 Apple Developer ID 签名、Apple 公证（Notarization）与票据装订（Staple），可直接通过 Gatekeeper 验证：

- **直接下载（已签名公证 DMG）：** [前往最新 GitHub Release](https://github.com/AFutureD/vibe-voice/releases/latest)
- **一行命令安装：**

```bash
curl -fsSL https://github.com/AFutureD/vibe-voice/releases/latest/download/install.sh | sh
```

> [!NOTE]
> 已安装版本内置 Sparkle 风格的应用内自动更新，支持 Ed25519 `signature2` 强签名校验、bsdiff 增量补丁更新与新版本首次启动崩溃自动回滚。

---

## 核心功能

- **交互式 3D RC003 首页舞台（`modules/stage3d`）** — 基于 **Metal 4×MSAA** SceneKit 与零拷贝 `IOSurface` / `native.Texture` 实时渲染小米遥控器 2 Pro 3D 数字孪生：360° 喷砂阳极氧化铝机身、±45° 俯仰限位、双击回正、真实物理按键按压反馈、未配对时 Home + Menu 呼吸发光引导，以及静止态 **0.0% CPU** 占用。
- **Apple 语音备忘录风格 60fps 实时波形** — `internal/atvv` 感知 dBFS 电平计量配合零分配 `WaveformTelemetry`（160 柱 × 30 ms 滚动窗口），在首页与语音输入页呈现丝滑的 60fps 滚动波形与时间刻度。
- **Swift CoreBluetooth ATVV 16 kHz 语音桥接** — 原生直连 **小米蓝牙遥控器 2（`RC001`）**、**小米蓝牙遥控器 2 Pro（`RC003`）** 及 **`ARN9`**（低半字节优先 ADPCM 变体），基于 Android TV Voice（`AB5E0001-…`）GATT 服务实时解码 16 kHz IMA-ADPCM 语音流并应用 `[1, 2, 1] >> 2` 平滑滤波；内置严格 4 步设备准入、有界退避自动重连以及电量/供电状态遥测（`180F` / `2A19` / `2BED`）。
- **CoreAudio 虚拟麦克风精准路由** — 在 **语音输入** 页面直接配置目标虚拟音频设备（**`MiRemoteV 2ch`** 或 **`BlackHole 2ch`**），支持 `0%–1000%` 软件增益调节与虚拟麦克风静音自动修复，**全程不修改 macOS 系统默认输出/输入设备**；`AVAudioEngine` 按需懒启动并在静音 `2.5s` 后自动停机释放 HAL 通道。
- **内核级 `UserKeyMapping` 与 12 键自定义映射** — 通过 `IOHIDEventSystemClient` 写入内核级 `UserKeyMapping`（`F5 → Fn/Globe` 或中和为 `0`、`Power → F20` 防止误触休眠，应用退出时自动恢复），配合原生级联菜单为 12 个普通按键自由配置 **单击 / 双击 / 长按 / 按住模式（Single / Double / Long / Hold）**，并联动像素级还原的 Blender 3D **RC003** 遥控器实时预览。
- **两种清晰的听写触发模式**：
  - **按住说话（Hold to Dictate）** — 内核级 `Fn/Globe` 直通（或修饰键按住），无缝适配 macOS 系统听写、Vokie、豆包等按住即说的语音工具。
  - **单击切换（Tap to Toggle）** — 内置 **`150 ms` 预录缓冲**（等待听写工具激活期间缓存开头语音，绝不丢首字）与停止前最长 **`750 ms` 尾部音频排空（Tail Drain）**，完美适配 Typeless 等开关式听写工具。
- **无缝 macOS 隐藏标题栏窗口与纯图标菜单栏常驻** — 采用 `TitleBarHiddenInset` 通高侧边栏窗口与可拖拽顶部区域，点击侧边栏连接状态卡片即可进入独立遥控器连接页；关闭主窗口后自动收起为纯图标 macOS 菜单栏常驻（同时隐藏 Dock 图标），空闲内存占用约 **56 MB**，空闲态 **0 定时器/HAL 唤醒**。
- **本地可选 16 kHz WAV 录音、使用统计与双语热切换** — 按需开启本地 16 kHz 单声道 WAV 录音（含 SHA-256 清单与应用内回放）、使用统计与 **12 周活跃热力图**、Sparkle 风格 MyGo 自动更新，以及 **English / 简体中文** 实时无缝切换。

---

## macOS 权限与环境配置

| 配置项 | 用途 | 设置方式 |
| --- | --- | --- |
| **蓝牙（Bluetooth）** | BLE 扫描、ATVV 16 kHz 语音传输、电量与型号读取 | 首次弹窗允许，或在 **系统设置 → 隐私与安全性 → 蓝牙** 中开启。 |
| **输入监控（Input Monitoring）** | 通过 `IOKit` 捕获小米遥控器（`VID 0x2717 / PID 0x32B8`）原始 HID 报告 | 在 **系统设置 → 隐私与安全性 → 输入监控** 中勾选 Xiaomi Remote。 |
| **辅助功能（Accessibility）** | 通过 `CGEvent` 合成快捷键、媒体键、鼠标动作及软件听写触发键 | 在 **系统设置 → 隐私与安全性 → 辅助功能** 中勾选 Xiaomi Remote。 |
| **虚拟麦克风（Virtual Mic）** | 将遥控器解码音频输入给系统听写、Typeless、Vokie、Zoom 等应用 | 安装 **`MiRemoteV 2ch`** 或 **[BlackHole 2ch](https://existential.audio/blackhole/)**，在 Xiaomi Remote 中设为输出设备，并在听写/会议软件中将其选为麦克风输入。 |

> [!TIP]
> **如果你同时安装了 Karabiner-Elements：** 请在 **Karabiner-Elements → Devices** 中取消勾选 / 忽略小米遥控器（**`VID 0x2717 / PID 0x32B8`**），避免 Karabiner 独占接管 HID 设备导致 `UserKeyMapping` 或按键捕获冲突。

---

## 项目结构与文档导航

```text
.
├── main.go                          # 应用生命周期、GC 调优、窗口/Dock 切换、自动更新接入
├── tray.go                          # macOS 原生菜单栏图标与签名节流 NSMenu 管理
├── mygo.json                        # MyGo 1.0 打包配置、macOS Info.plist 与更新公钥配置
├── modules/
│   ├── ble/                         # Swift CoreBluetooth 原生模块（//mygo:native + purego）
│   ├── macos/                       # Swift macOS 宿主模块（CoreAudio、IOKit HID、VoiceKeyMapper、CGEvent）
│   └── stage3d/                     # Swift SceneKit/Metal 4×MSAA 3D RC003 零拷贝 IOSurface 舞台模块
├── internal/
│   ├── atvv/                        # ATVV GATT 协议编解码、IMA-ADPCM 解码、dBFS 计量、4 步准入与 HID 手势
│   ├── bridge/                      # Controller、不可变 Snapshot 与 WaveformTelemetry、RecoveryBudget 与预录/排空
│   ├── store/                       # 原子写入 JSON 配置/统计、动作预设、16 kHz WAV 录音存储
│   └── uiapp/                       # MyGo 1.0 响应式原生 UI（3D 首页、60fps 波形、通高侧边栏）、Kubai Icons
├── assets/
│   └── blender/                     # Blender RC003 参数化模型、像素测量、Cycles Metal 渲染与 UI 锚点
├── Docs/
│   ├── architecture.md              # 四层技术架构详解（含精确代码标识符）
│   └── release.md                   # 正式发版、签名公证与自动更新完整操作手册
└── .github/workflows/release.yml    # 仅 v* 标签触发的 macOS arm64 自动构建、签名、公证与发布流水线
```

### 文档索引

- **[Docs/architecture.md](Docs/architecture.md)** — 四层技术架构文档，涵盖 Swift 原生模块、Go ATVV/桥接核心、MyGo 1.0 原生 UI 与菜单栏生命周期，以及 Blender 3D RC003 资产管线。
- **[Docs/release.md](Docs/release.md)** — 正式发版与自动更新指南，涵盖 GitHub Secrets 配置、Developer ID 签名、Apple 公证、Ed25519 增量更新与排障手册。
- **[CHANGELOG.md](CHANGELOG.md)** — 版本变更日志（同步用于应用内更新弹窗展示）。

---

## 开发、测试与构建

### 环境要求

- **macOS 13.0+**（推荐 Apple Silicon `arm64`）
- **Go 1.27+**（`go tool mygo` 已通过 [`go.mod`](go.mod) 锁定版本）
- **Xcode Command Line Tools / Swift 6 工具链**（用于编译 `modules/ble`、`modules/macos` 与 `modules/stage3d`）

### 常用命令

```bash
# 开发模式运行（自动构建 Go 与 Swift 原生模块）
go tool mygo dev

# 校验 Swift 原生模块契约、编译与 Go 绑定
go tool mygo native check ./modules/ble
go tool mygo native check ./modules/macos
go tool mygo native check ./modules/stage3d

# MyGo 静态检查
go tool mygo vet .

# 运行完整 Go 单元测试与竞态检测（无需 cgo）
CGO_ENABLED=0 go test -race ./...

# 查看本机可用的代码签名身份（若存在同名重复证书，请改用 40 位 SHA-1 指纹）
security find-identity -v -p codesigning

# 本地构建 macOS Apple Silicon .app（输出至 build/darwin-arm64/）
# 本地快速开发构建：跳过 DMG 与公证，并始终显式传入真实签名身份 -sign
go tool mygo build -platform darwin/arm64 -skip-dmg -skip-notarize -sign "<SIGNING_IDENTITY>"
```

> [!IMPORTANT]
> **本地开发严禁使用 ad-hoc 签名**（既不要使用 `-sign "-"`，也不要省略 `-sign`）。ad-hoc 签名会在每次重新编译时改变 CDHash，导致 macOS TCC 权限（蓝牙、输入监控、辅助功能、麦克风）失效。如果本机已安装并授权过 `Developer ID Application` 签名的版本，本地构建请继续使用同一个 `Developer ID Application` 证书身份（不要切换为 `Apple Development`），以保持 Designated Requirement 一致。完整签名与校验步骤详见 [Docs/release.md](Docs/release.md#61-本地签名构建避免-tcc-权限失效)。

---

## 致谢与开源协议

- **[Kubai Icons](https://icons.kubai.design)** — 为应用提供精致的矢量线框与多层彩色品牌图标。
- **[MyGo](https://mygo.run)** — 驱动本应用的跨平台原生 UI 框架、`purego` Swift/Go 原生模块桥接以及内置签名自动更新能力。
- **[HD838A/remote-mic-app](https://github.com/HD838A/remote-mic-app)** — 最初的小米蓝牙语音遥控器 ATVV 协议探索与产品灵感来源。

本项目基于 **[MIT License](LICENSE)** 开源。
