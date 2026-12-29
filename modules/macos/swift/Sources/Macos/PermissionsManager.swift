import AppKit
import ApplicationServices
import CoreBluetooth
import Foundation
import IOKit
import IOKit.hid

enum PermissionsManager {
    static func checkPermissions() -> PermissionStatus {
        let bluetooth: String
        switch CBManager.authorization {
        case .allowedAlways:
            bluetooth = "granted"
        case .denied, .restricted:
            bluetooth = "denied"
        case .notDetermined:
            bluetooth = "not_determined"
        @unknown default:
            bluetooth = "unknown"
        }

        let inputMonitoring: String
        switch IOHIDCheckAccess(kIOHIDRequestTypeListenEvent) {
        case kIOHIDAccessTypeGranted:
            inputMonitoring = "granted"
        case kIOHIDAccessTypeDenied:
            inputMonitoring = "denied"
        case kIOHIDAccessTypeUnknown:
            inputMonitoring = "not_determined"
        default:
            inputMonitoring = "unknown"
        }

        let accessibility = AXIsProcessTrusted() ? "granted" : "denied"

        return PermissionStatus(
            bluetooth: bluetooth,
            inputMonitoring: inputMonitoring,
            accessibility: accessibility
        )
    }

    static func openSystemSettings(pane: String) throws {
        let urlString: String
        switch pane {
        case "bluetooth":
            urlString = "x-apple.systempreferences:com.apple.preference.security?Privacy_Bluetooth"
        case "input_monitoring":
            _ = IOHIDRequestAccess(kIOHIDRequestTypeListenEvent)
            urlString = "x-apple.systempreferences:com.apple.preference.security?Privacy_ListenEvent"
        case "accessibility":
            let options = [
                kAXTrustedCheckOptionPrompt.takeUnretainedValue() as String: true,
            ] as CFDictionary
            _ = AXIsProcessTrustedWithOptions(options)
            urlString = "x-apple.systempreferences:com.apple.preference.security?Privacy_Accessibility"
        case "sound":
            urlString = "x-apple.systempreferences:com.apple.Sound-Settings.extension"
        default:
            throw MacosError.invalidArgument
        }

        guard let url = URL(string: urlString) else {
            throw MacosError.invalidArgument
        }
        NSWorkspace.shared.open(url)
    }
}
