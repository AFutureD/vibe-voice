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

    static func moveMouse(dx: Int, dy: Int, dragging: Bool = false) throws {
        guard AXIsProcessTrusted() else {
            throw MacosError.permissionDenied
        }
        let current = CGEvent(source: nil)?.location ?? .zero
        let target = CGPoint(x: current.x + CGFloat(dx), y: current.y + CGFloat(dy))

        guard let event = CGEvent(
            mouseEventSource: nil,
            mouseType: dragging ? .leftMouseDragged : .mouseMoved,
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

/// Manages stateful key-hold and mouse-button-hold synthesis using a persistent
/// HID event source and guarantees releasing all held keys, modifiers, and the
/// left mouse button on explicit releaseAll() or deinit.
final class HeldInputInjector: @unchecked Sendable {
    private static let modifierSpecs: [(keyCode: CGKeyCode, flag: CGEventFlags)] = [
        (55, .maskCommand),     // Left Command
        (56, .maskShift),       // Left Shift
        (58, .maskAlternate),   // Left Option / Alt
        (59, .maskControl),     // Left Control
        (63, .maskSecondaryFn), // Fn
    ]

    private let lock = NSLock()
    private var eventSource: CGEventSource?
    private var heldKeys: [KeyStroke] = []
    private var mouseButtonHeld = false

    deinit {
        releaseAll()
    }

    var isMouseButtonHeld: Bool {
        lock.lock()
        defer { lock.unlock() }
        return mouseButtonHeld
    }

    func sendKeyEvent(stroke: KeyStroke, down: Bool) throws {
        guard stroke.keyCode >= 0, stroke.keyCode <= Int(UInt16.max) else {
            throw MacosError.invalidArgument
        }
        guard AXIsProcessTrusted() else {
            throw MacosError.permissionDenied
        }

        lock.lock()
        defer { lock.unlock() }

        let strokeFlags = Self.flags(for: stroke)
        let keyCode = CGKeyCode(stroke.keyCode)
        let src = ensureEventSourceLocked()

        if down {
            if heldKeys.contains(stroke) {
                return
            }

            let existingFlags = Self.unionFlags(for: heldKeys)
            var activeFlags = existingFlags
            var newlyPressedModifiers: [(keyCode: CGKeyCode, flag: CGEventFlags)] = []

            if !strokeFlags.isEmpty {
                do {
                    for spec in Self.modifierSpecs where strokeFlags.contains(spec.flag) {
                        if !activeFlags.contains(spec.flag) {
                            activeFlags.insert(spec.flag)
                            try postFlags(
                                source: src,
                                keyCode: spec.keyCode,
                                flags: activeFlags,
                                down: true
                            )
                            newlyPressedModifiers.append(spec)
                        }
                    }
                } catch {
                    for spec in newlyPressedModifiers.reversed() {
                        activeFlags.remove(spec.flag)
                        try? postFlags(
                            source: src,
                            keyCode: spec.keyCode,
                            flags: activeFlags,
                            down: false
                        )
                    }
                    throw error
                }
            }

            do {
                try postKey(source: src, keyCode: keyCode, flags: strokeFlags, down: true)
            } catch {
                for spec in newlyPressedModifiers.reversed() {
                    activeFlags.remove(spec.flag)
                    try? postFlags(
                        source: src,
                        keyCode: spec.keyCode,
                        flags: activeFlags,
                        down: false
                    )
                }
                throw error
            }

            heldKeys.append(stroke)
            return
        }

        // down == false
        heldKeys.removeAll { $0 == stroke }
        let remainingFlags = Self.unionFlags(for: heldKeys)
        let modifiersToRelease = strokeFlags.subtracting(remainingFlags)

        defer {
            if !modifiersToRelease.isEmpty {
                var currentFlags = remainingFlags.union(modifiersToRelease)
                for spec in Self.modifierSpecs.reversed() where modifiersToRelease.contains(spec.flag) {
                    currentFlags.remove(spec.flag)
                    try? postFlags(
                        source: src,
                        keyCode: spec.keyCode,
                        flags: currentFlags,
                        down: false
                    )
                }
            }
        }

        try postKey(source: src, keyCode: keyCode, flags: strokeFlags, down: false)
    }

    func setMouseButtonHeld(down: Bool) throws {
        guard AXIsProcessTrusted() else {
            throw MacosError.permissionDenied
        }

        lock.lock()
        defer { lock.unlock() }

        let current = CGEvent(source: nil)?.location ?? .zero
        let src = ensureEventSourceLocked()

        if down {
            guard !mouseButtonHeld else {
                return
            }
            try postMouse(source: src, type: .leftMouseDown, location: current)
            mouseButtonHeld = true
        } else {
            guard mouseButtonHeld else {
                return
            }
            mouseButtonHeld = false
            try postMouse(source: src, type: .leftMouseUp, location: current)
        }
    }

    func releaseAll() {
        lock.lock()
        let keysToRelease = heldKeys
        let releaseMouse = mouseButtonHeld
        heldKeys.removeAll()
        mouseButtonHeld = false
        let src = (keysToRelease.isEmpty && !releaseMouse) ? nil : ensureEventSourceLocked()
        lock.unlock()

        guard !keysToRelease.isEmpty || releaseMouse else {
            return
        }
        guard AXIsProcessTrusted() else {
            return
        }

        for stroke in keysToRelease.reversed() {
            let strokeFlags = Self.flags(for: stroke)
            try? postKey(
                source: src,
                keyCode: CGKeyCode(stroke.keyCode),
                flags: strokeFlags,
                down: false
            )
        }

        var remainingModifiers = Self.unionFlags(for: keysToRelease)
        if !remainingModifiers.isEmpty {
            for spec in Self.modifierSpecs.reversed() where remainingModifiers.contains(spec.flag) {
                remainingModifiers.remove(spec.flag)
                try? postFlags(
                    source: src,
                    keyCode: spec.keyCode,
                    flags: remainingModifiers,
                    down: false
                )
            }
        }

        if releaseMouse {
            let current = CGEvent(source: nil)?.location ?? .zero
            try? postMouse(source: src, type: .leftMouseUp, location: current)
        }
    }

    private static func flags(for stroke: KeyStroke) -> CGEventFlags {
        var flags: CGEventFlags = []
        if stroke.cmd { flags.insert(.maskCommand) }
        if stroke.shift { flags.insert(.maskShift) }
        if stroke.alt { flags.insert(.maskAlternate) }
        if stroke.ctrl { flags.insert(.maskControl) }
        if stroke.fn { flags.insert(.maskSecondaryFn) }
        return flags
    }

    private static func unionFlags(for strokes: [KeyStroke]) -> CGEventFlags {
        var flags: CGEventFlags = []
        for stroke in strokes {
            flags.formUnion(Self.flags(for: stroke))
        }
        return flags
    }

    private func ensureEventSourceLocked() -> CGEventSource? {
        if let src = eventSource {
            return src
        }
        let created = CGEventSource(stateID: .hidSystemState)
        eventSource = created
        return created
    }

    private func postFlags(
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

    private func postKey(
        source: CGEventSource?,
        keyCode: CGKeyCode,
        flags: CGEventFlags,
        down: Bool
    ) throws {
        guard let event = CGEvent(keyboardEventSource: source, virtualKey: keyCode, keyDown: down) else {
            throw MacosError.permissionDenied
        }
        event.flags = flags
        event.post(tap: .cghidEventTap)
    }

    private func postMouse(
        source: CGEventSource?,
        type: CGEventType,
        location: CGPoint
    ) throws {
        guard let event = CGEvent(
            mouseEventSource: source,
            mouseType: type,
            mouseCursorPosition: location,
            mouseButton: .left
        ) else {
            throw MacosError.permissionDenied
        }
        event.post(tap: .cghidEventTap)
    }
}
