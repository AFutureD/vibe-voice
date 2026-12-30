import Foundation

func makeHost() throws -> any Host {
    MacosHost()
}

final class MacosHost: Host {
    private let audio = AudioOutputManager()
    private let appSwitcher = AppSwitcherInjector()
    private let heldInputInjector = HeldInputInjector()
    private let tvSuppressor = TVKeySuppressor()

    deinit {
        heldInputInjector.releaseAll()
        tvSuppressor.shutdown()
    }

    func listOutputDevices() -> [AudioDevice] {
        AudioOutputManager.listOutputDevices()
    }

    func configureAudioOutput(deviceUID: String, sampleRate: Int) throws {
        try audio.configureAudioOutput(deviceUID: deviceUID, sampleRate: sampleRate)
    }

    func setOutputVolumePercent(percent: Int) {
        audio.setOutputVolumePercent(percent: percent)
    }

    func writePCM16(pcmLE: Data) throws {
        try audio.writePCM16(pcmLE: pcmLE)
    }

    func drainAudio(maxWaitMs: Int) async throws {
        try await audio.drainAudio(maxWaitMs: maxWaitMs)
    }

    func stopAudio() {
        audio.stopAudio()
    }

    func audioStats() -> AudioStats {
        audio.audioStats()
    }

    func startHIDMonitor(
        vendorID: Int,
        productID: Int,
        onReport: @escaping @Sendable (HIDReport) -> Void
    ) throws -> any HIDMonitor {
        try HIDMonitorSession.start(
            vendorID: vendorID,
            productID: productID,
            tvSuppressor: tvSuppressor,
            onReport: onReport
        )
    }

    func applyVoiceKeyMapping(
        vendorID: Int,
        productID: Int,
        voiceKeyMode: String,
        simulateFnTap: Bool,
        customMappingEnabled: Bool
    ) throws -> Int {
        let updated = try VoiceKeyMapper.applyVoiceKeyMapping(
            vendorID: vendorID,
            productID: productID,
            voiceKeyMode: voiceKeyMode,
            simulateFnTap: simulateFnTap,
            customMappingEnabled: customMappingEnabled
        )
        tvSuppressor.setCustomMappingEnabled(
            vendorID: vendorID,
            productID: productID,
            enabled: customMappingEnabled
        )
        return updated
    }

    func clearVoiceKeyMapping(vendorID: Int, productID: Int) throws {
        defer {
            if vendorID >= 0, vendorID <= 0xFFFF, productID >= 0, productID <= 0xFFFF {
                tvSuppressor.setCustomMappingEnabled(
                    vendorID: vendorID,
                    productID: productID,
                    enabled: false
                )
            }
        }
        try VoiceKeyMapper.clearVoiceKeyMapping(vendorID: vendorID, productID: productID)
    }

    func sendKeyStroke(stroke: KeyStroke) throws {
        try InputInjector.sendKeyStroke(stroke: stroke)
    }

    func sendKeyEvent(stroke: KeyStroke, down: Bool) throws {
        try heldInputInjector.sendKeyEvent(stroke: stroke, down: down)
    }

    func appSwitcherAction(action: String) throws {
        try appSwitcher.perform(action: action)
    }

    func sendVoiceKey(mode: String, down: Bool) throws {
        try InputInjector.sendVoiceKey(mode: mode, down: down)
    }

    func sendMediaKey(kind: String) throws {
        try InputInjector.sendMediaKey(kind: kind)
    }

    func moveMouse(dx: Int, dy: Int) throws {
        try InputInjector.moveMouse(dx: dx, dy: dy, dragging: heldInputInjector.isMouseButtonHeld)
    }

    func clickMouse() throws {
        try InputInjector.clickMouse()
    }

    func setMouseButtonHeld(down: Bool) throws {
        try heldInputInjector.setMouseButtonHeld(down: down)
    }

    func releaseAllHeldInputs() {
        heldInputInjector.releaseAll()
    }

    func scrollWheel(dy: Int) throws {
        try InputInjector.scrollWheel(dy: dy)
    }

    func checkPermissions() -> PermissionStatus {
        PermissionsManager.checkPermissions()
    }

    func openSystemSettings(pane: String) throws {
        try PermissionsManager.openSystemSettings(pane: pane)
    }
}
