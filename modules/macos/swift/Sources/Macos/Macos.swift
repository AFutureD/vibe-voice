import AppKit
import ApplicationServices
import AudioToolbox
import AVFoundation
import CoreAudio
import CoreBluetooth
import CoreGraphics
import Foundation
import IOKit

func makeHost() throws -> any Host {
    StubHost()
}

final class StubHIDMonitor: HIDMonitor {
    func close() throws {}
}

final class StubHost: Host {
    func listOutputDevices() -> [AudioDevice] {
        []
    }
    func configureAudioOutput(deviceUID: String, sampleRate: Int) throws {
        throw NativeError.unsupported
    }
    func setOutputVolumePercent(percent: Int) {}
    func writePCM16(pcmLE: Data) throws {
        throw NativeError.unsupported
    }
    func drainAudio(maxWaitMs: Int) async throws {
        throw NativeError.unsupported
    }
    func stopAudio() {}
    func audioStats() -> AudioStats {
        AudioStats(writtenSamples: 0, clippedSamples: 0, pendingBuffers: 0, running: false, activeDeviceUID: "")
    }
    func startHIDMonitor(vendorID: Int, productID: Int, onReport: @escaping @Sendable (HIDReport) -> Void) throws -> any HIDMonitor {
        throw NativeError.unsupported
    }
    func sendKeyStroke(stroke: KeyStroke) throws {
        throw NativeError.unsupported
    }
    func sendVoiceKey(mode: String, down: Bool) throws {
        throw NativeError.unsupported
    }
    func sendMediaKey(kind: String) throws {
        throw NativeError.unsupported
    }
    func moveMouse(dx: Int, dy: Int) throws {
        throw NativeError.unsupported
    }
    func clickMouse() throws {
        throw NativeError.unsupported
    }
    func scrollWheel(dy: Int) throws {
        throw NativeError.unsupported
    }
    func checkPermissions() -> PermissionStatus {
        PermissionStatus(bluetooth: "unknown", inputMonitoring: "unknown", accessibility: "unknown")
    }
    func openSystemSettings(pane: String) throws {
        throw NativeError.unsupported
    }
}
