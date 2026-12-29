# Xiaomi Remote 技术架构指南（Architecture）

> 相关文档：[README (English)](../README.md) · [简体中文 README](../README.zh-CN.md) · [发版与自动更新指南](release.md) · [CHANGELOG](../CHANGELOG.md)

**Xiaomi Remote** 采用清晰的分层架构，将 macOS 底层系统框架封装在 Swift 原生模块中，将蓝牙 ATVV 协议、音频解码、设备准入、手势状态机与持久化收拢到纯 Go 核心层，并由 **MyGo 1.0** 驱动保留树原生 UI 与菜单栏常驻体验，配合像素级校准的 Blender 3D **RC003** 资产管线实现软硬一致的交互表现。

```text
┌───────────────────────────────────────────────────────────────────────────┐
│ Layer 3 · MyGo 1.0 原生 UI 与菜单栏 (internal/uiapp, main.go, tray.go)     │
│   TitleBarHiddenInset · 3D Home 舞台 · 60fps 波形 · Kubai Icons · Updater  │
└───────────────────────────────────▲───────────────────────────────────────┘
                                    │ 不可变 Snapshot + 零分配 WaveformTelemetry (60 fps)
┌───────────────────────────────────┴───────────────────────────────────────┐
│ Layer 2 · Go 协议与桥接核心 (internal/atvv, internal/store, internal/bridge)│
│   ATVV 状态机 · IMA-ADPCM + dBFS · 4 步准入 · Fn-tap 预录/排空 · 原子存储  │
└──────────────▲────────────────────▲────────────────────▲──────────────────┘
               │ purego             │ purego             │ purego + IOSurface
┌──────────────┴─────────┐ ┌────────┴───────────────┐ ┌──┴──────────────────┐
│ Layer 1a · modules/ble │ │ Layer 1b · modules/macos│ │ Layer 1c · stage3d │
│  CoreBluetooth ATVV 流 │ │ CoreAudio/HID/KeyMapper│ │ Metal 4×MSAA 3D 舞台│
└────────────────────────┘ └────────────────────────┘ └─────────────────────┘
                                    ▲
┌───────────────────────────────────┴───────────────────────────────────────┐
│ Layer 4 · Blender 3D RC003 资产管线 (assets/blender → stage3d & uiapp)    │
│   像素测量 (<0.8 px) · 参数化建模 · Studio USDZ 导出 · Cycles Metal 渲染   │
└───────────────────────────────────────────────────────────────────────────┘
```

---

## 1. Swift 原生模块层（`modules/ble`、`modules/macos`、`modules/stage3d`）

原生能力遵循 [MyGo Native Modules](https://mygo.run/docs/native-modules) 规范：在 Go 接口上标注 `//mygo:native`（[`modules/ble/ble.go`](../modules/ble/ble.go)、[`modules/macos/macos.go`](../modules/macos/macos.go)、[`modules/stage3d/stage3d.go`](../modules/stage3d/stage3d.go)），由 `mygo generate` 生成 Go/Swift 双向桥接代码（`*_native.go` / `*.mygo.swift`）。

### 1.1 `purego` 零 cgo 与跨边界内存语义

- **零 cgo 运行时**：macOS 上通过 `github.com/ebitengine/purego` 动态加载 Swift `.dylib` 模块（`Package.swift` 中以 `.library(..., type: .dynamic)` 构建），Go 测试与发布构建全程支持 `CGO_ENABLED=0`。
- **流式桥接**：Swift 侧 `CBDeviceImpl.notifications() -> AsyncThrowingStream<Packet, Error>` 自动映射为 Go 1.23+ 标准迭代器 `Device.Notifications(ctx context.Context) iter.Seq2[Packet, error]`，支持随 `context.Context` 取消立即回收订阅。
- **借入切片值拷贝语义**：MyGo 传递到 Swift 的 `[]byte` 仅在同步调用期间有效。所有跨队列或异步持有的字节流在 Swift 入口立即执行拷贝：
  - `Ble.swift`：`let payload = Data(data)`（写入特征）、`let value = characteristic.value.map { Data($0) } ?? Data()`（通知回传）；
  - `AudioOutputManager.swift`：`let bytes = Data(pcmLE)`（PCM 缓冲复制后再转 Float32）；
  - `HIDMonitorSession.swift`：`let data = Data(bytes: report, count: reportLength)`（HID 回调栈缓冲拷贝）。

### 1.2 CoreBluetooth 模块（`modules/ble`）

- 核心实现位于 [`modules/ble/swift/Sources/Ble/Ble.swift`](../modules/ble/swift/Sources/Ble/Ble.swift)（`CBManagerImpl`、`CBDeviceImpl`、`CBScanHandle`）。
- 封装专用串行队列 `com.xiaomiremote.ble`，提供状态订阅 `OnStateChange`、已缓存外设查询 `RetrievePeripherals`、系统已连接外设查询 `RetrieveConnected`、主动扫描 `StartScan` 与连接 `Connect`。
- 通过 `OnceContinuation<T>` 包装 Swift `CheckedContinuation`，确保连接、读写、通知开关在超时、取消或意外断连下严格至多恢复一次（at-most-once）。
- `parseCBUUID` / `normalizeUUID128` 规避 `CBUUID(string:)` 在非法输入上抛出 ObjC `NSInternalInconsistencyException` 的风险，并统一 16/32/128-bit UUID 比较。

### 1.3 macOS 宿主模块（`modules/macos`）

核心实现拆分于 [`modules/macos/swift/Sources/Macos/`](../modules/macos/swift/Sources/Macos/)：

- **定向 CoreAudio 音频引擎（[`AudioOutputManager.swift`](../modules/macos/swift/Sources/Macos/AudioOutputManager.swift)）**：
  - 通过 `AudioUnitSetProperty(outputUnit, kAudioOutputUnitProperty_CurrentDevice, ...)` 直接将 `AVAudioEngine` 绑定到目标 `AudioDeviceID`（如 `MiRemoteV2ch_UID` / `BlackHole2ch_UID`），**不改动 macOS 系统默认输出/输入设备**；
  - `repairVirtualMicAudibility` 在绑定或懒启动虚拟麦克风时自动取消 Output/Input 通道静音并将硬件标量音量恢复为 `1.0`；
  - 支持 `0%–1000%` 软件增益与 Int16→Float32 限幅统计（`WrittenSamples` / `ClippedSamples` / `PendingBuffers`）；
  - **按需懒启动 + 2.5 秒自动停机**：`configureAudioOutput` 仅 `prepare()` 而不启动 HAL IO；首次 `writePCM16` 时才拉起引擎，所有排程缓冲播放完毕且静默满 `idleStopGraceSeconds = 2.5` 后在 `idleStopQueue` 自动 `stop()`，确保空闲时 CoreAudio HAL 唤醒次数为 `0`；
  - **防死锁锁序**：严格遵守先 `engineLock` 后 `stateLock`，播放完成回调仅获取 `stateLock`，杜绝 `player.stop()` 与回调互锁。
- **macOS 27 双路径 IOKit HID 监听（[`HIDMonitorSession.swift`](../modules/macos/swift/Sources/Macos/HIDMonitorSession.swift)）**：
  - 在独立 `userInteractive` 线程运行 `CFRunLoopRunInMode(.defaultMode, 1.0e10, true)`，无 HID 事件时彻底休眠、零周期轮询；
  - 同时注册 `IOHIDManager` 与单设备 `IOHIDDevice` 回调（优先 `kIOHIDOptionsTypeSeizeDevice` 独占接管，失败时降级为 `kIOHIDOptionsTypeNone` 监听），并以 `HIDReportDeduplicationCache`（`50 ms` 单调时钟窗口）对 macOS 27 双路径重复投递去重。
- **内核级键位映射（[`VoiceKeyMapper.swift`](../modules/macos/swift/Sources/Macos/VoiceKeyMapper.swift)）**：
  - 通过 `IOHIDEventSystemClientCreateSimpleClient` 与 `IOHIDServiceClientSetProperty(..., "UserKeyMapping", ...)` 仅针对匹配 `VID 0x2717 / PID 0x32B8` 的 HID 服务写入映射表，并保留非本应用管理的外部规则：
    - 语音键 `F5 (0x07/0x3E)` → `Fn/Globe (0xFF/0x03)`（按住直通模式）或 `0x0`（中和，交由软件 `CGEvent` 触发）；
    - 电源键 `Power (0x07/0x66)` → `F20 (0x07/0x6F)`（启用自定义映射时防止误触触发 macOS 休眠）；
    - 其余 9 个普通功能键（OK / Home / 方向键 / Menu / 音量键）中和为 `0x0`；**刻意排除 `TV (0x07/0x35)`**（标点源键在 macOS 15+ 会触发整张 `UserKeyMapping` 表被系统静默丢弃）；
    - 写入多条规则前先单独提交语音键条目以兼容 macOS 15+ 投递层安全行为；退出时 `clearVoiceKeyMapping` 清空恢复。
- **输入合成与权限管理（[`InputInjector.swift`](../modules/macos/swift/Sources/Macos/InputInjector.swift)、[`PermissionsManager.swift`](../modules/macos/swift/Sources/Macos/PermissionsManager.swift)）**：
  - `InputInjector` 基于 `CGEvent`（`.cghidEventTap`）与 `NSEvent.otherEvent(with: .systemDefined, subtype: 8)` 合成组合键、修饰键（`Fn`/`Cmd`/`Option`）、NX 媒体键、鼠标移动/点击及滚轮；
  - `PermissionsManager` 检查 `CBManager.authorization`、`IOHIDCheckAccess(kIOHIDRequestTypeListenEvent)` 与 `AXIsProcessTrusted()`，并提供系统设置深链跳转。

### 1.4 3D 产品舞台模块（`modules/stage3d`）

- 核心实现位于 [`modules/stage3d/swift/Sources/Stage3d/Stage3d.swift`](../modules/stage3d/swift/Sources/Stage3d/Stage3d.swift)，内嵌由 [`assets/blender/export_studio_usdz.py`](../assets/blender/export_studio_usdz.py) 导出的 PBR `rc003.usdz` 资产。
- 基于 `SCNRenderer` + **Metal 4×MSAA** 离屏渲染管线，编码单帧后在 `MTLCommandBuffer.addCompletedHandler` 中通过零拷贝 **`IOSurface` → `native.Texture`** 异步呈递至 MyGo 视图（非阻塞、约 `0.04 ms` CPU 编码）。
- 支持 360° 喷砂阳极氧化铝材质与工作室 IBL 光照、±45° 俯仰角限位、双击平滑回正、13 颗实体按键实时物理按压与发光（含未配对 Home + Menu 呼吸引导），且由 `stage3d_controller.go` 按需脏标记驱动，静止态实现 **0.0% CPU** 占用。

---

## 2. Go 协议与桥接核心层（`internal/atvv`、`internal/store`、`internal/bridge`）

### 2.1 ATVV 协议、音频 DSP 与 HID 手势（`internal/atvv`）

- **GATT 服务与协议状态机（[`protocol.go`](../internal/atvv/protocol.go)）**：
  - ATVV 主服务 `AB5E0001-5A21-4F05-BC7D-AF01F617B664`：命令写入特征 `AB5E0002`（`CharTransmit`）、音频通知特征 `AB5E0003`（`CharAudio`）、控制通知特征 `AB5E0004`（`CharControl`）；
  - 遥测服务：电池服务 `180F`（电量 `2A19`、供电/充电状态位域 `2BED`）与设备信息服务 `180A`（型号 `2A24`，用于区分 `RC001` / `RC003` 与 `ARN9` 低半字节固件）；
  - 完整实现 Host→Remote 指令（`GET_CAPS 0x0A`、`MIC_OPEN 0x0C`、`MIC_CLOSE 0x0D`、`MIC_EXTEND 0x0E`）及 Remote→Host 通知解析（`CAPS_RESP 0x0B`、`MIC_OPEN_REQ 0x08`、`AUDIO_START 0x04`、`AUDIO_STOP 0x00`、`AUDIO_SYNC 0x0A`）。
- **ADPCM 解码与后处理（[`audio.go`](../internal/atvv/audio.go)）**：
  - `FrameAccumulator` 将 MTU 切片重组为定长帧（默认 `DefaultFrameSize = 120` 字节）；
  - `IMAADPCMDecoder` 使用标准 89 阶 `stepTable` 与 `indexTable` 解码 4-bit IMA-ADPCM（支持 `AUDIO_SYNC` 同步重置 `predictor`/`stepIndex` 与 `ARN9` 的 `LowNibbleFirst` 模式）；
  - `PostprocessPCM` 应用 3 点平滑低通滤波器 `(x[i-1] + 2*x[i] + x[i+1]) >> 2` 与限幅增益（`[-24, +24] dB`），并结合感知 dBFS 电平计量输出实时波形能量。
- **严格 4 步设备准入策略（[`admission.go`](../internal/atvv/admission.go)）**：
  1. `IsForeignATVVProduct` 优先拦截非小米 ATVV 设备（如 Chromecast / Remote G10），**优先级高于已保存 UUID**；
  2. 匹配用户锁定的 `TargetID` 或历史 `KnownIDs`；
  3. 匹配小米遥控器白名单名称（`Mi RC`、`Xiaomi Bluetooth Remote 2` / `2 Pro`、`小米蓝牙语音遥控器`、`ARN9` 等）；
  4. 即使广播了 `AB5E0001`，也默认拒绝未命名或未识别外设，防止误连周边电视盒子遥控器。
- **HID 解析与手势识别（[`hid.go`](../internal/atvv/hid.go)）**：
  - `ParseHIDReport` 解析 `reportID == 1` 的 6 字节（或带 `0x01` 前缀的 7 字节）3×`uint16` LE 按键码；
  - `GestureRecognizer` 将物理按下/抬起转换为 `single_click`、`double_click`、`long_press`、`hold_start`、`hold_end`，支持 5 种 `HoldMode`（`once`、`repeat_single`、`repeat_long`、`single_hold`、`long_hold`），并通过抽象 `Scheduler` 支持确定性单元测试。

### 2.2 原子持久化与录音存储（`internal/store`）

- 根目录默认位于 `~/Library/Application Support/XiaomiRemoteMyGo/`（[`store.go`](../internal/store/store.go)）。
- 所有磁盘写入统一通过 `writeFileAtomic`（同目录 `os.CreateTemp` → 写入 → `Chmod(0600)` → `os.Rename`）保障掉电/崩溃不损坏 JSON 或 WAV 文件。
- 涵盖：
  - `settings.go`：`Settings` 字段校验与范围收敛（`Sanitize`）、版本化备份导出/导入（`ExportSettingsJSON` / `ImportSettingsJSON`）；
  - `presets.go`：4 大分类（基础按键、导航滚动、系统与媒体、鼠标操作）内置动作目录与默认 12 键映射；
  - `stats.go`：总按键次数、语音总时长、近 7 天按键、Top 10 最长语音会话与按日活跃热力图数据；
  - `recordings.go`：按 `recordings/YYYY-MM-DD/<id>/recording.wav` + `manifest.json` 持久化 16 kHz mono 16-bit PCM WAV 及 SHA-256 校验摘要（默认关闭 `SaveRecordings: false`，按需开启）。

### 2.3 桥接编排、Fn-tap 预录/排空与零唤醒设计（`internal/bridge`）

- **状态中心与深拷贝快照（[`types.go`](../internal/bridge/types.go)、[`controller.go`](../internal/bridge/controller.go)）**：
  - `Controller` 统一编排 BLE 生命周期（`PhaseStopped` → `PhaseScanning` → `PhaseConnecting` → `PhaseDiscovering` → `PhaseAwaitingCaps` → `PhaseReady` → `PhaseWaitingReconnect`），通过 `Snapshot.Clone()` 向 UI 与托盘广播无共享可变引用的只读快照。
- **有界自动重连预算（[`recovery.go`](../internal/bridge/recovery.go)）**：
  - `RecoveryBudget` 限制每个 `60s` 周期最多 3 次、每 `10m` 滚动窗口最多 6 次重连，指数退避 `3s → 10s → 20s → 40s → 60s`，缓存目标连接失败后启用 `60s` 旁路冷却避免陷入死循环。
- **Fn-tap 预录与尾部排空（`controller.go`）**：
  - 处于 **Tap to Toggle**（`SimulateFnTap = true`）模式时，收到语音流后先在 `fnTap.preRoll`（上限 `maxFnTapPreRollSamples = 80,000`，即 5 秒）缓存音频，延迟 `FnTapStartDelay = 150 ms` 合成一次 `FnTapDuration = 120 ms` 的点按以唤醒听写工具，随后回放预录音频并切入实时直写；
  - 语音结束时调用 `host.DrainAudio(ctx, 750)` 等待尾部缓冲播放完成（最长 `FnTapDrainMaxWaitMs = 750 ms`）后再合成结束点按，避免句尾被截断。
- **零分配 60 fps 波形遥测与零唤醒空闲设计**：
  - 语音流期间 PCM 音频写入 CoreAudio 零节流，同时按 `WaveformBinSamples = 480`（`30 ms/柱`）无锁更新固定大小的 `WaveformTelemetry`（`160` 柱滚动历史，零堆分配），驱动 UI 以 `60 fps` 渲染 Apple 语音备忘录风格滚动波形；`Snapshot` 常规状态广播则按节流频率同步；
  - 权限巡检协程 `runPermissionWatcher` 在输入监控与辅助功能均已就绪（或关闭自定义映射）时，直接阻塞挂起在 `<-c.permWatchWake`，**不创建任何周期性 `time.Timer`**；配合 `AudioOutputManager` 2.5s 自动停机与 `HIDMonitorSession` 无限期休眠，达成空闲态 0 周期唤醒。

---

## 3. MyGo 1.0 原生 UI 与菜单栏层（`internal/uiapp`、`main.go`、`tray.go`）

- **保留树（Retained-Tree）与 `ui.Signal` 响应式架构（[`internal/uiapp/app.go`](../internal/uiapp/app.go)）**：
  - `uiapp.App` 持有强类型 `ui.Signal[bridge.Snapshot]`、`ui.Signal[Page]`、`ui.Signal[atvv.RemoteButton]` 等信号，仅在 UI 主线程通过 `c.Post` 派发更新，避免整树重建；
  - 7 个核心视图：`page_home.go`（交互式 3D RC003 首页舞台与实时波形）、`page_connection.go`（点击侧边栏连接状态卡片进入的独立遥控器连接页）、`page_voice.go`（触发模式、虚拟麦克风路由与 60fps 实时测音波形）、`page_mapping.go`（3D 遥控器 + 12 键映射）、`page_recordings.go`（本地 WAV 录音管理与试听）、`page_stats.go`（4 项指标卡、高频排行与 12 周×7 天热力图）、`page_settings.go`（权限检测、语言切换、JSON 导入导出与软件更新）。
- **无缝 macOS 窗口与原生交互（[`main.go`](../main.go)、[`styles.go`](../internal/uiapp/styles.go)、[`voice_waveform.go`](../internal/uiapp/voice_waveform.go)、[`page_mapping.go`](../internal/uiapp/page_mapping.go)）**：
  - 窗口采用 macOS `TitleBarHiddenInset` 通高侧边栏布局与顶部可拖拽区域，遵循 Apple macOS Settings **单层视觉深度（1-layer elevation）** 与包级 `s.LightDark` 语义色零分配样式；
  - `voice_waveform.go` 渲染 Apple 语音备忘录风格 60fps 滚动 dBFS 波形（含动态时间刻度与左缘淡出）；
  - 内置 **Kubai Icons**（[icons.kubai.design](https://icons.kubai.design)）矢量线框与多层彩色 SVG 图标；
  - `page_mapping.go` 采用原生级联菜单（`Menu` / `m.Submenu`）选择动作分类与 5 种按住模式，左侧 3D 遥控器热区与右侧按键列表双向高亮联动。
- **纯图标菜单栏常驻、内存优化与自动更新（[`main.go`](../main.go)、[`tray.go`](../tray.go)）**：
  - 启动时设置 `debug.SetGCPercent(50)` 压缩 Go 堆体积；用户关闭主窗口时拦截 `OnClose` 执行 `mainWin.Hide()` + `mygo.App.Dock.Hide()` 并触发 `runtime.GC()` + `debug.FreeOSMemory()`，将常驻空闲内存控制在 **~56 MB**；
  - `tray.go` 采用纯图标 macOS 菜单栏状态项并通过 `traySignature` 提取低频状态指纹（显式排除高频 RMS/波形字段），避免 `NSMenu` 以高帧率重建；
  - 集成 `github.com/egoist/mygo/plugins/updater`（`OfferRelaunch: true`），应用就绪后执行 `mygo.Updater.ConfirmStart()` 并通过 `RolledBack()` 记录回滚状态；通过 `mygo.App.SetLanguages("en", "zh-Hans")` 与 `OnLocaleChanged` 实现中英文实时切换。

---

## 4. Blender 3D RC003 资产管线（`assets/blender/`）

为让按键映射界面呈现真实的 **Xiaomi Bluetooth Remote 2 Pro（RC003）** 硬件轮廓与精确按键点击热区，项目内置了完整可复现的 Blender 3D 资产管线：

1. **参考图亚像素测量（[`measure_reference.py`](../assets/blender/measure_reference.py) → [`measurements.json`](../assets/blender/measurements.json)）**：
   - 从正视参考图提取机身外框（`145 × 572 px`）与全部按键圆心/半径像素坐标，按真实物理宽度 `38.0 mm` 换算比例尺（机身 `38.0 × 149.9 × 9.8 mm`）。
2. **参数化建模与 Cycles Metal 渲染（[`generate_textures.py`](../assets/blender/generate_textures.py)、[`build_xiaomi_remote.py`](../assets/blender/build_xiaomi_remote.py)）**：
   - 以 `bmesh` 参数化构建机身弧面侧边、凹槽、方向盘与 13 颗实体按键，生成 `xiaomi_remote_rc003.blend` 与 `xiaomi_remote_rc003.glb`；
   - 使用 Blender **Cycles Metal** GPU 渲染输出：
     - 棚拍透视宣传图（`renders/perspective_bottom_34.png`、`perspective_top_34.png`）；
     - 正交比对图（`renders/front_ortho.png`）；
     - UI 专用透明底图（`renders/rc003_ui_transparent.png`，`628 × 2336 px`，四周精确留白 `24 px`）以及 13 颗按键的归一化 `[0, 1]` 坐标清单 [`ui_anchors.json`](../assets/blender/ui_anchors.json)。
3. **自动对齐校验（[`verify_alignment.py`](../assets/blender/verify_alignment.py) → [`alignment_report.json`](../assets/blender/alignment_report.json)）**：
   - 实测机身轮廓交并比 `body_iou = 0.9519`；
   - 全按键最大圆心误差 **`0.791 px`（`< 0.8 px`）**，最大半径误差 **`0.5 px`**。
4. **Go 二进制内嵌与 2× Retina 缩放解码（[`internal/uiapp/remote_asset.go`](../internal/uiapp/remote_asset.go)）**：
   - 通过 `//go:embed` 将 `rc003_ui_transparent.png` 与 `ui_anchors.json` 直接打入二进制，免除运行时外部文件依赖；
   - `loadRemoteAssets()` 按最大显示高度 `535 pt × 2x Retina` 调用 `ui.DecodeBitmapScaled(rc003RenderPNG, 1070)` 解码为 **`288 × 1070`** 纹理，相比原始 `628 × 2336` 降低约 **4.8×** CPU 与 Metal GPU 显存占用（约 `1.2 MB` vs `5.9 MB`），同时所有归一化 `[0, 1]` 锚点坐标完全免改复用。
