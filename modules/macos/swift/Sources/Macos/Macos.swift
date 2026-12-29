import Foundation

func makeHost() throws -> any Host {
    MacosHost()
}

final class MacosHost: Host {
    private let audio = AudioOutputManager()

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
        try HIDMonitorSession.start(vendorID: vendorID, productID: productID, onReport: onReport)
    }

    func applyVoiceKeyMapping(
        vendorID: Int,
        productID: Int,
        voiceKeyMode: String,
        simulateFnTap: Bool,
        customMappingEnabled: Bool
    ) throws -> Int {
        try VoiceKeyMapper.applyVoiceKeyMapping(
            vendorID: vendorID,
            productID: productID,
            voiceKeyMode: voiceKeyMode,
            simulateFnTap: simulateFnTap,
            customMappingEnabled: customMappingEnabled
        )
    }

    func clearVoiceKeyMapping(vendorID: Int, productID: Int) throws {
        try VoiceKeyMapper.clearVoiceKeyMapping(vendorID: vendorID, productID: productID)
    }

    func sendKeyStroke(stroke: KeyStroke) throws {
        try InputInjector.sendKeyStroke(stroke: stroke)
    }

    func sendVoiceKey(mode: String, down: Bool) throws {
        try InputInjector.sendVoiceKey(mode: mode, down: down)
    }

    func sendMediaKey(kind: String) throws {
        try InputInjector.sendMediaKey(kind: kind)
    }

    func moveMouse(dx: Int, dy: Int) throws {
        try InputInjector.moveMouse(dx: dx, dy: dy)
    }

    func clickMouse() throws {
        try InputInjector.clickMouse()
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
