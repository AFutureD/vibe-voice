import AppKit
import ApplicationServices
import CoreGraphics
import Foundation

enum InputInjector {
    static func sendKeyStroke(stroke: KeyStroke) throws {
        guard stroke.keyCode >= 0, stroke.keyCode <= Int(UInt16.max) else {
            throw MacosError.invalidArgument
        }
        guard AXIsProcessTrusted() else {
            throw MacosError.permissionDenied
        }

        var flags: CGEventFlags = []
        if stroke.cmd { flags.insert(.maskCommand) }
        if stroke.shift { flags.insert(.maskShift) }
        if stroke.alt { flags.insert(.maskAlternate) }
        if stroke.ctrl { flags.insert(.maskControl) }
        if stroke.fn { flags.insert(.maskSecondaryFn) }

        let keyCode = CGKeyCode(stroke.keyCode)
        guard let keyDown = CGEvent(keyboardEventSource: nil, virtualKey: keyCode, keyDown: true),
              let keyUp = CGEvent(keyboardEventSource: nil, virtualKey: keyCode, keyDown: false) else {
            throw MacosError.permissionDenied
        }

        keyDown.flags = flags
        keyUp.flags = flags
        keyDown.post(tap: .cghidEventTap)
        keyUp.post(tap: .cghidEventTap)
    }

    static func sendVoiceKey(mode: String, down: Bool) throws {
        let keyCode: CGKeyCode
        let flag: CGEventFlags

        switch mode {
        case "fn":
            keyCode = 63
            flag = .maskSecondaryFn
        case "left_command":
            keyCode = 55
            flag = .maskCommand
        case "right_command":
            keyCode = 54
            flag = .maskCommand
        case "left_option":
            keyCode = 58
            flag = .maskAlternate
        case "right_option":
            keyCode = 61
            flag = .maskAlternate
        default:
            throw MacosError.invalidArgument
        }
        guard AXIsProcessTrusted() else {
            throw MacosError.permissionDenied
        }

        guard let event = CGEvent(keyboardEventSource: nil, virtualKey: keyCode, keyDown: down) else {
            throw MacosError.permissionDenied
        }
        event.type = .flagsChanged
        event.flags = down ? flag : []
        event.post(tap: .cghidEventTap)
    }

    static func sendMediaKey(kind: String) throws {
        let nxKey: Int
        switch kind {
        case "volume_up":
            nxKey = 0
        case "volume_down":
            nxKey = 1
        case "mute":
            nxKey = 7
        case "play_pause":
            nxKey = 16
        case "next":
            nxKey = 17
        case "previous":
            nxKey = 18
        default:
            throw MacosError.invalidArgument
        }
        guard AXIsProcessTrusted() else {
            throw MacosError.permissionDenied
        }

        // Synthesize NX_KEYDOWN (0x0A) followed by NX_KEYUP (0x0B).
        let phases: [(state: Int, modifierRaw: UInt)] = [
            (0x0A, 0x0A00),
            (0x0B, 0x0B00),
        ]

        for phase in phases {
            let data1 = (nxKey << 16) | (phase.state << 8)
            guard let nsEvent = NSEvent.otherEvent(
                with: .systemDefined,
                location: .zero,
                modifierFlags: NSEvent.ModifierFlags(rawValue: phase.modifierRaw),
                timestamp: 0,
                windowNumber: 0,
                context: nil,
                subtype: 8,
                data1: data1,
                data2: -1
            ), let cgEvent = nsEvent.cgEvent else {
                throw MacosError.permissionDenied
            }
            cgEvent.post(tap: .cghidEventTap)
        }
    }

    static func moveMouse(dx: Int, dy: Int) throws {
        guard AXIsProcessTrusted() else {
            throw MacosError.permissionDenied
        }
        let current = CGEvent(source: nil)?.location ?? .zero
        let target = CGPoint(x: current.x + CGFloat(dx), y: current.y + CGFloat(dy))

        guard let event = CGEvent(
            mouseEventSource: nil,
            mouseType: .mouseMoved,
            mouseCursorPosition: target,
            mouseButton: .left
        ) else {
            throw MacosError.permissionDenied
        }
        event.post(tap: .cghidEventTap)
    }

    static func clickMouse() throws {
        guard AXIsProcessTrusted() else {
            throw MacosError.permissionDenied
        }
        let current = CGEvent(source: nil)?.location ?? .zero
        guard let down = CGEvent(
            mouseEventSource: nil,
            mouseType: .leftMouseDown,
            mouseCursorPosition: current,
            mouseButton: .left
        ), let up = CGEvent(
            mouseEventSource: nil,
            mouseType: .leftMouseUp,
            mouseCursorPosition: current,
            mouseButton: .left
        ) else {
            throw MacosError.permissionDenied
        }
        down.post(tap: .cghidEventTap)
        up.post(tap: .cghidEventTap)
    }

    static func scrollWheel(dy: Int) throws {
        guard AXIsProcessTrusted() else {
            throw MacosError.permissionDenied
        }
        let delta = Int32(clamping: dy)
        guard let event = CGEvent(
            scrollWheelEvent2Source: nil,
            units: .line,
            wheelCount: 1,
            wheel1: delta,
            wheel2: 0,
            wheel3: 0
        ) else {
            throw MacosError.permissionDenied
        }
        event.post(tap: .cghidEventTap)
    }
}
