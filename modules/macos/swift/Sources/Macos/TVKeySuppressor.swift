import CoreGraphics
import Foundation
import os

private let tvSuppressLogger = Logger(subsystem: "com.xiaomiremote.macos", category: "tv-suppress")

/// Suppresses raw `kVK_ANSI_Grave` (keyCode 50, USB HID Usage 0x07/0x0035) events
/// originating from the Xiaomi Remote TV button when custom button mapping is enabled.
///
/// Why a dedicated CGEventTap instead of UserKeyMapping:
/// - macOS 15+ silently drops an entire `UserKeyMapping` table containing an alphanumeric
///   or punctuation source key (such as `0x07/0x0035`, Grave/Tilde), which would also
///   break `F5 -> Fn` voice key remapping and ordinary key neutralization.
/// - Correlating `.cghidEventTap` (`.headInsertEventTap`, `.defaultTap`) directly with
///   `HIDMonitorSession`'s immediate IOKit input report callback (with a brief 15ms
///   condition wait only on hardware `kVK_ANSI_Grave` initial `keyDown`) eliminates
///   both backtick/`·` leaks and `⌘ + `` ` `` interference with the macOS `⌘Tab` HUD,
///   while leaving the user's real Mac keyboard's `` ` ``/`~` key and synthesized events
///   completely intact.
final class TVKeySuppressor: @unchecked Sendable {
    static let graveKeyCode: Int64 = 50 // kVK_ANSI_Grave
    static let tvHIDUsage: UInt16 = 0x0035 // USB HID Keyboard Grave Accent / Tilde

    /// Maximum wait on initial hardware `kVK_ANSI_Grave` keyDown when `CGEventTap`
    /// races ahead of `HIDMonitorSession`'s IOKit callback. Zero wait for all other keys,
    /// synthesized events, autorepeats, and keyUp events.
    static let hidRaceWaitSeconds: TimeInterval = 0.015
    /// Window for matching an ultra-fast TV tap whose HID release arrived before CGEventTap.
    static let recentPressWindowSeconds: TimeInterval = 0.120
    /// Window for suppressing the matching `keyUp` after a TV release HID report.
    static let recentReleaseWindowSeconds: TimeInterval = 0.250

    struct DeviceMatchKey: Hashable {
        let vendorID: Int
        let productID: Int
    }

    private struct DeviceRef: Hashable {
        let monitorID: UUID
        let deviceID: String
    }

    // Lock ordering: `lifecycleLock` -> `condition`.
    // The CGEventTap and HID report callbacks NEVER acquire `lifecycleLock`.
    private let lifecycleLock = NSLock()
    private let condition = NSCondition()

    // Protected by `condition`:
    private var customEnabledKeys: Set<DeviceMatchKey> = []
    private var activeMonitorKeys: [UUID: DeviceMatchKey] = [:]
    private var tvPressedByDevice: Set<DeviceRef> = []
    private var unmatchedTVPressCount: Int = 0
    private var lastTVDownUptime: TimeInterval = 0
    private var lastTVUpUptime: TimeInterval = 0
    private var suppressedTVKeyDown: Bool = false
    private var shuttingDown: Bool = false

    // Protected by `lifecycleLock`:
    private let enableEventTap: Bool
    private var tapSession: TVEventTapSession?

    init(enableEventTap: Bool = true) {
        self.enableEventTap = enableEventTap
    }

    deinit {
        shutdown()
    }

    /// Parses a Xiaomi RC001/RC003 HID input report (reportID == 1, 6-byte payload or
    /// 7-byte payload prefixed with `0x01`) and returns whether TV (`0x0035`) is pressed.
    /// Returns `nil` for unrelated report IDs or payload lengths so non-button reports
    /// never disturb TV button tracking.
    static func parseTVPressed(reportID: UInt32, data: Data) -> Bool? {
        guard reportID == 1 else { return nil }
        let payload: Data
        if data.count == 7, data[data.startIndex] == 0x01 {
            payload = data.dropFirst()
        } else if data.count == 6 {
            payload = data
        } else {
            return nil
        }

        let base = payload.startIndex
        for offset in stride(from: 0, to: 6, by: 2) {
            let lo = UInt16(payload[base + offset])
            let hi = UInt16(payload[base + offset + 1])
            if (lo | (hi << 8)) == tvHIDUsage {
                return true
            }
        }
        return false
    }

    func registerMonitor(id: UUID, vendorID: Int, productID: Int) {
        lifecycleLock.lock()
        defer { lifecycleLock.unlock() }

        let key = DeviceMatchKey(vendorID: vendorID, productID: productID)
        condition.lock()
        let isShuttingDown = shuttingDown
        if !isShuttingDown {
            activeMonitorKeys[id] = key
        }
        let shouldRun = !isShuttingDown && shouldTapBeActiveLocked()
        condition.unlock()

        reconcileTapLocked(shouldRun: shouldRun)
    }

    func unregisterMonitor(id: UUID) {
        lifecycleLock.lock()
        defer { lifecycleLock.unlock() }

        condition.lock()
        let removedMonitor = activeMonitorKeys.removeValue(forKey: id) != nil
        let hadPressed = tvPressedByDevice.contains { $0.monitorID == id }
        if hadPressed {
            tvPressedByDevice = tvPressedByDevice.filter { $0.monitorID != id }
            lastTVUpUptime = ProcessInfo.processInfo.systemUptime
        }
        let shouldRun = !shuttingDown && shouldTapBeActiveLocked()
        if !shouldRun {
            resetSuppressionTrackingLocked()
        }
        if removedMonitor || hadPressed {
            condition.broadcast()
        }
        condition.unlock()

        reconcileTapLocked(shouldRun: shouldRun)
    }

    func setCustomMappingEnabled(vendorID: Int, productID: Int, enabled: Bool) {
        lifecycleLock.lock()
        defer { lifecycleLock.unlock() }

        let key = DeviceMatchKey(vendorID: vendorID, productID: productID)
        condition.lock()
        if enabled {
            customEnabledKeys.insert(key)
        } else {
            customEnabledKeys.remove(key)
        }
        let shouldRun = !shuttingDown && shouldTapBeActiveLocked()
        if !shouldRun {
            resetSuppressionTrackingLocked()
            condition.broadcast()
        }
        condition.unlock()

        reconcileTapLocked(shouldRun: shouldRun)
    }

    func shutdown() {
        lifecycleLock.lock()
        defer { lifecycleLock.unlock() }

        condition.lock()
        shuttingDown = true
        customEnabledKeys.removeAll()
        activeMonitorKeys.removeAll()
        tvPressedByDevice.removeAll()
        resetSuppressionTrackingLocked()
        condition.broadcast()
        condition.unlock()

        stopTapLocked()
    }

    /// Invoked synchronously on `HIDMonitorSession`'s `.userInteractive` IOKit RunLoop
    /// immediately when a deduplicated HID input report arrives, BEFORE async dispatch to Go.
    func handleHIDReport(monitorID: UUID, deviceID: String, reportID: UInt32, data: Data) {
        guard let tvDown = Self.parseTVPressed(reportID: reportID, data: data) else {
            return
        }

        let now = ProcessInfo.processInfo.systemUptime
        let ref = DeviceRef(monitorID: monitorID, deviceID: deviceID)

        condition.lock()
        defer { condition.unlock() }

        if tvDown {
            let inserted = tvPressedByDevice.insert(ref).inserted
            if inserted {
                lastTVDownUptime = now
                if isMonitorCustomEnabledLocked(monitorID) {
                    unmatchedTVPressCount = min(unmatchedTVPressCount + 1, 8)
                }
                condition.broadcast()
            }
        } else {
            if tvPressedByDevice.remove(ref) != nil {
                lastTVUpUptime = now
                condition.broadcast()
            }
        }
    }

    /// Invoked synchronously on `HIDMonitorSession`'s RunLoop when a matched HID device disconnects.
    func handleDeviceRemoved(monitorID: UUID, deviceID: String) {
        let ref = DeviceRef(monitorID: monitorID, deviceID: deviceID)

        condition.lock()
        defer { condition.unlock() }

        if tvPressedByDevice.remove(ref) != nil {
            lastTVUpUptime = ProcessInfo.processInfo.systemUptime
            condition.broadcast()
        }
    }

    /// Decides whether a `CGEventTap` keyboard event should be suppressed.
    /// Fast-paths all non-Grave keys and software-synthesized events without locking.
    func shouldSuppressEvent(
        type: CGEventType,
        keyCode: Int64,
        isAutorepeat: Bool,
        sourcePID: Int64
    ) -> Bool {
        // Zero-lock fast path for every key except hardware kVK_ANSI_Grave (50).
        guard (type == .keyDown || type == .keyUp),
              keyCode == Self.graveKeyCode,
              sourcePID == 0
        else {
            return false
        }

        condition.lock()
        defer { condition.unlock() }

        guard !shuttingDown, shouldTapBeActiveLocked() else {
            return false
        }

        let now = ProcessInfo.processInfo.systemUptime
        pruneStaleUnmatchedPressLocked(now: now)

        switch type {
        case .keyDown:
            if isAutorepeat {
                if hasActiveCustomTVPressLocked() || suppressedTVKeyDown {
                    suppressedTVKeyDown = true
                    return true
                }
                return false
            }

            if consumeActiveOrRecentTVPressLocked(now: now) {
                suppressedTVKeyDown = true
                return true
            }

            // Race-guard: CGEventTap may occasionally fire a few milliseconds before
            // HIDMonitorSession's IOKit callback runs on the initial TV press.
            // Wait briefly for a TV report; wakes immediately if TV was pressed, and
            // passes real Mac keyboard `` ` `` presses through untouched after 15ms.
            let deadline = Date(timeIntervalSinceNow: Self.hidRaceWaitSeconds)
            while !shuttingDown && shouldTapBeActiveLocked() {
                let current = ProcessInfo.processInfo.systemUptime
                pruneStaleUnmatchedPressLocked(now: current)
                if consumeActiveOrRecentTVPressLocked(now: current) {
                    suppressedTVKeyDown = true
                    return true
                }
                if !condition.wait(until: deadline) {
                    break
                }
            }

            let finalNow = ProcessInfo.processInfo.systemUptime
            pruneStaleUnmatchedPressLocked(now: finalNow)
            if !shuttingDown && shouldTapBeActiveLocked() && consumeActiveOrRecentTVPressLocked(now: finalNow) {
                suppressedTVKeyDown = true
                return true
            }

            // Confirmed real Mac keyboard `` ` `` press.
            suppressedTVKeyDown = false
            return false

        case .keyUp:
            guard suppressedTVKeyDown else {
                return false
            }
            suppressedTVKeyDown = false
            if hasActiveCustomTVPressLocked() || (now - lastTVUpUptime) <= Self.recentReleaseWindowSeconds {
                return true
            }
            return false

        default:
            return false
        }
    }

    // Must be called with `condition` held.
    private func shouldTapBeActiveLocked() -> Bool {
        for key in activeMonitorKeys.values where customEnabledKeys.contains(key) {
            return true
        }
        return false
    }

    // Must be called with `condition` held.
    private func isMonitorCustomEnabledLocked(_ monitorID: UUID) -> Bool {
        guard let key = activeMonitorKeys[monitorID] else { return false }
        return customEnabledKeys.contains(key)
    }

    // Must be called with `condition` held.
    private func hasActiveCustomTVPressLocked() -> Bool {
        tvPressedByDevice.contains { isMonitorCustomEnabledLocked($0.monitorID) }
    }

    // Must be called with `condition` held.
    private func resetSuppressionTrackingLocked() {
        unmatchedTVPressCount = 0
        suppressedTVKeyDown = false
    }

    // Must be called with `condition` held.
    private func pruneStaleUnmatchedPressLocked(now: TimeInterval) {
        if unmatchedTVPressCount > 0 && !hasActiveCustomTVPressLocked() && (now - lastTVDownUptime) > Self.recentPressWindowSeconds {
            unmatchedTVPressCount = 0
        }
    }

    // Must be called with `condition` held.
    private func consumeActiveOrRecentTVPressLocked(now: TimeInterval) -> Bool {
        if hasActiveCustomTVPressLocked() {
            if unmatchedTVPressCount > 0 {
                unmatchedTVPressCount -= 1
            }
            return true
        }
        if unmatchedTVPressCount > 0 && (now - lastTVDownUptime) <= Self.recentPressWindowSeconds {
            unmatchedTVPressCount -= 1
            return true
        }
        return false
    }

    // Must be called with `lifecycleLock` held (and `condition` NOT held).
    private func reconcileTapLocked(shouldRun: Bool) {
        if shouldRun {
            guard enableEventTap else { return }
            if tapSession != nil {
                return
            }
            if let started = TVEventTapSession.start(suppressor: self) {
                tapSession = started
                tvSuppressLogger.info("TV Grave key CGEventTap active")
            } else {
                tvSuppressLogger.warning("TV Grave key CGEventTap unavailable (check Accessibility/Input Monitoring permissions)")
            }
        } else {
            stopTapLocked()
        }
    }

    // Must be called with `lifecycleLock` held (and `condition` NOT held).
    private func stopTapLocked() {
        guard let session = tapSession else { return }
        tapSession = nil
        session.stop()
        tvSuppressLogger.info("TV Grave key CGEventTap stopped")
    }
}

private final class TVTapStartupBox: @unchecked Sendable {
    private let lock = NSLock()
    private var started = false

    func set(_ value: Bool) {
        lock.lock()
        started = value
        lock.unlock()
    }

    func get() -> Bool {
        lock.lock()
        defer { lock.unlock() }
        return started
    }
}

private final class TVTapCallbackContext {
    weak var suppressor: TVKeySuppressor?
    weak var session: TVEventTapSession?
    var tapPort: CFMachPort?

    init(suppressor: TVKeySuppressor, session: TVEventTapSession) {
        self.suppressor = suppressor
        self.session = session
    }
}

/// Owns a dedicated `.userInteractive` CFRunLoop thread hosting a lightweight `.cghidEventTap`
/// listening exclusively to `.keyDown` and `.keyUp` with zero idle wakeups.
private final class TVEventTapSession: @unchecked Sendable {
    private let stateLock = NSLock()
    private var stopped = false
    private var runLoop: CFRunLoop?
    private var wakeSource: CFRunLoopSource?
    private var tapPort: CFMachPort?
    private var workerThread: Thread?
    private let finishedSemaphore = DispatchSemaphore(value: 0)
    private weak var suppressor: TVKeySuppressor?

    private init(suppressor: TVKeySuppressor) {
        self.suppressor = suppressor
    }

    static func start(suppressor: TVKeySuppressor) -> TVEventTapSession? {
        let session = TVEventTapSession(suppressor: suppressor)
        let startupSemaphore = DispatchSemaphore(value: 0)
        let startupBox = TVTapStartupBox()

        let thread = Thread { [weak session] in
            guard let session else {
                startupBox.set(false)
                startupSemaphore.signal()
                return
            }
            session.runLoopMain(startupSemaphore: startupSemaphore, startupBox: startupBox)
        }
        thread.name = "com.xiaomiremote.macos.tvtap.runloop"
        thread.qualityOfService = .userInteractive

        session.stateLock.lock()
        session.workerThread = thread
        session.stateLock.unlock()

        thread.start()
        startupSemaphore.wait()

        return startupBox.get() ? session : nil
    }

    func stop() {
        stateLock.lock()
        if stopped {
            stateLock.unlock()
            return
        }
        stopped = true
        let rl = runLoop
        let src = wakeSource
        let port = tapPort
        let worker = workerThread
        stateLock.unlock()

        if let port {
            CGEvent.tapEnable(tap: port, enable: false)
        }
        if let src {
            CFRunLoopSourceSignal(src)
        }
        if let rl {
            CFRunLoopStop(rl)
            CFRunLoopWakeUp(rl)
        }

        if let worker, Thread.current !== worker {
            _ = finishedSemaphore.wait(timeout: .now() + .seconds(2))
        }
    }

    fileprivate func isStopped() -> Bool {
        stateLock.lock()
        defer { stateLock.unlock() }
        return stopped
    }

    private func runLoopMain(startupSemaphore: DispatchSemaphore, startupBox: TVTapStartupBox) {
        defer {
            finishedSemaphore.signal()
        }

        guard let currentRunLoop = CFRunLoopGetCurrent(),
              let suppressor
        else {
            startupBox.set(false)
            startupSemaphore.signal()
            return
        }

        var sourceCtx = CFRunLoopSourceContext()
        sourceCtx.version = 0
        guard let wakeSrc = CFRunLoopSourceCreate(kCFAllocatorDefault, 0, &sourceCtx) else {
            startupBox.set(false)
            startupSemaphore.signal()
            return
        }

        let callbackCtx = TVTapCallbackContext(suppressor: suppressor, session: self)
        let callbackCtxPtr = Unmanaged.passRetained(callbackCtx).toOpaque()

        let eventMask: CGEventMask =
            (CGEventMask(1) << CGEventType.keyDown.rawValue) |
            (CGEventMask(1) << CGEventType.keyUp.rawValue)

        guard let tap = CGEvent.tapCreate(
            tap: .cghidEventTap,
            place: .headInsertEventTap,
            options: .defaultTap,
            eventsOfInterest: eventMask,
            callback: tvKeyEventTapCallback,
            userInfo: callbackCtxPtr
        ) else {
            Unmanaged<TVTapCallbackContext>.fromOpaque(callbackCtxPtr).release()
            startupBox.set(false)
            startupSemaphore.signal()
            return
        }

        guard let tapSource = CFMachPortCreateRunLoopSource(kCFAllocatorDefault, tap, 0) else {
            CFMachPortInvalidate(tap)
            Unmanaged<TVTapCallbackContext>.fromOpaque(callbackCtxPtr).release()
            startupBox.set(false)
            startupSemaphore.signal()
            return
        }

        callbackCtx.tapPort = tap
        CFRunLoopAddSource(currentRunLoop, wakeSrc, .commonModes)
        CFRunLoopAddSource(currentRunLoop, tapSource, .commonModes)
        CGEvent.tapEnable(tap: tap, enable: true)

        stateLock.lock()
        runLoop = currentRunLoop
        wakeSource = wakeSrc
        tapPort = tap
        stateLock.unlock()

        startupBox.set(true)
        startupSemaphore.signal()

        while !isStopped() {
            autoreleasepool {
                // Sleep indefinitely until a keyboard event arrives or stop() wakes the run loop.
                _ = CFRunLoopRunInMode(.defaultMode, 1.0e10, true)
            }
        }

        CGEvent.tapEnable(tap: tap, enable: false)
        CFRunLoopRemoveSource(currentRunLoop, tapSource, .commonModes)
        CFMachPortInvalidate(tap)
        callbackCtx.tapPort = nil
        Unmanaged<TVTapCallbackContext>.fromOpaque(callbackCtxPtr).release()
        CFRunLoopRemoveSource(currentRunLoop, wakeSrc, .commonModes)

        stateLock.lock()
        runLoop = nil
        wakeSource = nil
        tapPort = nil
        stateLock.unlock()
    }
}

private let tvKeyEventTapCallback: CGEventTapCallBack = { _, type, event, userInfo in
    guard let userInfo else {
        return Unmanaged.passUnretained(event)
    }
    let ctx = Unmanaged<TVTapCallbackContext>.fromOpaque(userInfo).takeUnretainedValue()

    if type == .tapDisabledByTimeout || type == .tapDisabledByUserInput {
        if let session = ctx.session, !session.isStopped(), let port = ctx.tapPort {
            CGEvent.tapEnable(tap: port, enable: true)
            tvSuppressLogger.warning("TV Grave key CGEventTap re-enabled after \(type == .tapDisabledByTimeout ? "timeout" : "user input", privacy: .public)")
        }
        return Unmanaged.passUnretained(event)
    }

    guard let suppressor = ctx.suppressor else {
        return Unmanaged.passUnretained(event)
    }

    let keyCode = event.getIntegerValueField(.keyboardEventKeycode)
    let isAutorepeat = event.getIntegerValueField(.keyboardEventAutorepeat) != 0
    let sourcePID = event.getIntegerValueField(.eventSourceUnixProcessID)

    if suppressor.shouldSuppressEvent(
        type: type,
        keyCode: keyCode,
        isAutorepeat: isAutorepeat,
        sourcePID: sourcePID
    ) {
        return nil
    }

    return Unmanaged.passUnretained(event)
}
