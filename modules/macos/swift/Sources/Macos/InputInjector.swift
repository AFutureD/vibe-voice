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

/// Manages a stateful macOS ⌘Tab App Switcher HUD session while keeping Left Command
/// held across open/next/prev steps and guaranteeing Command release on confirm/cancel/deinit.
final class AppSwitcherInjector: @unchecked Sendable {
    private static let keyLeftCommand: CGKeyCode = 55
    private static let keyLeftShift: CGKeyCode = 56
    private static let keyTab: CGKeyCode = 48
    private static let keyEscape: CGKeyCode = 53

    // Left Command + NX_DEVICELCMDKEYMASK (0x000008), and Left Shift + NX_DEVICELSHIFTKEYMASK (0x000002).
    private static let cmdLeftFlags = CGEventFlags(rawValue: CGEventFlags.maskCommand.rawValue | 0x000008)
    private static let cmdShiftLeftFlags = CGEventFlags(
        rawValue: CGEventFlags.maskCommand.rawValue | 0x000008 | CGEventFlags.maskShift.rawValue | 0x000002
    )

    private let lock = NSLock()
    private var eventSource: CGEventSource?
    private var isCommandHeld = false

    deinit {
        releaseCommandIfHeld()
    }

    func perform(action: String) throws {
        switch action {
        case "open", "next", "prev", "confirm", "cancel":
            break
        default:
            throw MacosError.invalidArgument
        }

        lock.lock()
        defer { lock.unlock() }

        switch action {
        case "open", "next":
            guard AXIsProcessTrusted() else {
                throw MacosError.permissionDenied
            }
            let src = ensureEventSourceLocked()
            let newlyHeld = !isCommandHeld
            if newlyHeld {
                try postFlagsLocked(source: src, keyCode: Self.keyLeftCommand, flags: Self.cmdLeftFlags, down: true)
                isCommandHeld = true
            }
            do {
                try postKeyTapLocked(source: src, keyCode: Self.keyTab, flags: Self.cmdLeftFlags)
            } catch {
                if newlyHeld {
                    isCommandHeld = false
                    try? postFlagsLocked(source: src, keyCode: Self.keyLeftCommand, flags: [], down: false)
                }
                throw error
            }

        case "prev":
            guard AXIsProcessTrusted() else {
                throw MacosError.permissionDenied
            }
            let src = ensureEventSourceLocked()
            let newlyHeld = !isCommandHeld
            if newlyHeld {
                try postFlagsLocked(source: src, keyCode: Self.keyLeftCommand, flags: Self.cmdLeftFlags, down: true)
                isCommandHeld = true
            }
            do {
                try postFlagsLocked(source: src, keyCode: Self.keyLeftShift, flags: Self.cmdShiftLeftFlags, down: true)
                defer {
                    try? postFlagsLocked(source: src, keyCode: Self.keyLeftShift, flags: Self.cmdLeftFlags, down: false)
                }
                try postKeyTapLocked(source: src, keyCode: Self.keyTab, flags: Self.cmdShiftLeftFlags)
            } catch {
                if newlyHeld {
                    isCommandHeld = false
                    try? postFlagsLocked(source: src, keyCode: Self.keyLeftCommand, flags: [], down: false)
                }
                throw error
            }

        case "confirm":
            guard isCommandHeld else {
                return
            }
            isCommandHeld = false
            guard AXIsProcessTrusted() else {
                throw MacosError.permissionDenied
            }
            let src = ensureEventSourceLocked()
            try postFlagsLocked(source: src, keyCode: Self.keyLeftCommand, flags: [], down: false)

        case "cancel":
            guard isCommandHeld else {
                return
            }
            isCommandHeld = false
            guard AXIsProcessTrusted() else {
                throw MacosError.permissionDenied
            }
            let src = ensureEventSourceLocked()
            defer {
                try? postFlagsLocked(source: src, keyCode: Self.keyLeftCommand, flags: [], down: false)
            }
            try postKeyTapLocked(source: src, keyCode: Self.keyEscape, flags: Self.cmdLeftFlags)

        default:
            throw MacosError.invalidArgument
        }
    }

    private func releaseCommandIfHeld() {
        lock.lock()
        defer { lock.unlock() }
        guard isCommandHeld else { return }
        isCommandHeld = false
        guard AXIsProcessTrusted() else { return }
        let src = ensureEventSourceLocked()
        try? postFlagsLocked(source: src, keyCode: Self.keyLeftCommand, flags: [], down: false)
    }

    private func ensureEventSourceLocked() -> CGEventSource? {
        if let src = eventSource {
            return src
        }
        let created = CGEventSource(stateID: .hidSystemState)
        eventSource = created
        return created
    }

    private func postFlagsLocked(
        source: CGEventSource?,
        keyCode: CGKeyCode,
        flags: CGEventFlags,
        down: Bool
    ) throws {
        guard let event = CGEvent(keyboardEventSource: source, virtualKey: keyCode, keyDown: down) else {
            throw MacosError.permissionDenied
        }
        event.type = .flagsChanged
        event.flags = flags
        event.post(tap: .cghidEventTap)
    }

    private func postKeyTapLocked(
        source: CGEventSource?,
        keyCode: CGKeyCode,
        flags: CGEventFlags
    ) throws {
        guard let down = CGEvent(keyboardEventSource: source, virtualKey: keyCode, keyDown: true),
              let up = CGEvent(keyboardEventSource: source, virtualKey: keyCode, keyDown: false) else {
            throw MacosError.permissionDenied
        }
        down.flags = flags
        up.flags = flags
        down.post(tap: .cghidEventTap)
        up.post(tap: .cghidEventTap)
    }
}
