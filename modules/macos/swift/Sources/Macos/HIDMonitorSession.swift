import Foundation
import IOKit
import IOKit.hid
import os

private let hidLogger = Logger(subsystem: "com.xiaomiremote.macos", category: "hid")

final class HIDMonitorSession: HIDMonitor, @unchecked Sendable {
    private let monitorID = UUID()
    private let stateLock = NSLock()
    private var closed = false
    private var runLoop: CFRunLoop?
    private var stopSource: CFRunLoopSource?
    private var workerThread: Thread?
    private let finishedSemaphore = DispatchSemaphore(value: 0)
    private let reportQueue = DispatchQueue(label: "com.xiaomiremote.macos.hid.report")
    private let tvSuppressor: TVKeySuppressor?
    private let onReport: @Sendable (HIDReport) -> Void

    private init(
        tvSuppressor: TVKeySuppressor?,
        onReport: @escaping @Sendable (HIDReport) -> Void
    ) {
        self.tvSuppressor = tvSuppressor
        self.onReport = onReport
    }

    deinit {
        try? close()
    }

    static func start(
        vendorID: Int,
        productID: Int,
        tvSuppressor: TVKeySuppressor? = nil,
        onReport: @escaping @Sendable (HIDReport) -> Void
    ) throws -> HIDMonitorSession {
        guard vendorID >= 0, vendorID <= 0xFFFF, productID >= 0, productID <= 0xFFFF else {
            throw MacosError.invalidArgument
        }
        guard IOHIDCheckAccess(kIOHIDRequestTypeListenEvent) == kIOHIDAccessTypeGranted else {
            throw MacosError.permissionDenied
        }

        let session = HIDMonitorSession(tvSuppressor: tvSuppressor, onReport: onReport)
        let startupSemaphore = DispatchSemaphore(value: 0)
        let resultBox = StartupResultBox()

        let thread = Thread { [weak session] in
            guard let session else {
                resultBox.set(.failure(MacosError.permissionDenied))
                startupSemaphore.signal()
                return
            }
            session.runLoopMain(
                vendorID: vendorID,
                productID: productID,
                startupSemaphore: startupSemaphore,
                resultBox: resultBox
            )
        }
        thread.name = "com.xiaomiremote.macos.hid.runloop"
        thread.qualityOfService = .userInteractive

        session.stateLock.lock()
        session.workerThread = thread
        session.stateLock.unlock()

        thread.start()
        startupSemaphore.wait()

        switch resultBox.get() {
        case .success:
            tvSuppressor?.registerMonitor(id: session.monitorID, vendorID: vendorID, productID: productID)
            return session
        case .failure(let err):
            throw err
        }
    }

    func close() throws {
        stateLock.lock()
        if closed {
            stateLock.unlock()
            return
        }
        closed = true
        let rl = runLoop
        let src = stopSource
        let worker = workerThread
        stateLock.unlock()

        tvSuppressor?.unregisterMonitor(id: monitorID)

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

    fileprivate func isClosed() -> Bool {
        stateLock.lock()
        defer { stateLock.unlock() }
        return closed
    }

    fileprivate func notifyTVSuppressorReport(deviceID: String, reportID: UInt32, data: Data) {
        tvSuppressor?.handleHIDReport(
            monitorID: monitorID,
            deviceID: deviceID,
            reportID: reportID,
            data: data
        )
    }

    fileprivate func notifyTVSuppressorDeviceRemoved(deviceID: String) {
        tvSuppressor?.handleDeviceRemoved(monitorID: monitorID, deviceID: deviceID)
    }

    fileprivate func emitReport(_ report: HIDReport) {
        reportQueue.async { [weak self] in
            guard let self, !self.isClosed() else { return }
            self.onReport(report)
        }
    }

    // Runs exclusively on the dedicated worker thread.
    private func runLoopMain(
        vendorID: Int,
        productID: Int,
        startupSemaphore: DispatchSemaphore,
        resultBox: StartupResultBox
    ) {
        defer {
            finishedSemaphore.signal()
        }

        guard let currentRunLoop = CFRunLoopGetCurrent() else {
            resultBox.set(.failure(NSError(domain: "IOKit", code: -1, userInfo: [
                NSLocalizedDescriptionKey: "failed to obtain CFRunLoop"
            ])))
            startupSemaphore.signal()
            return
        }

        var sourceCtx = CFRunLoopSourceContext()
        sourceCtx.version = 0
        guard let wakeSource = CFRunLoopSourceCreate(kCFAllocatorDefault, 0, &sourceCtx) else {
            resultBox.set(.failure(NSError(domain: "IOKit", code: -2, userInfo: [
                NSLocalizedDescriptionKey: "failed to create CFRunLoopSource"
            ])))
            startupSemaphore.signal()
            return
        }
        CFRunLoopAddSource(currentRunLoop, wakeSource, .commonModes)

        stateLock.lock()
        runLoop = currentRunLoop
        stopSource = wakeSource
        stateLock.unlock()

        let manager = IOHIDManagerCreate(kCFAllocatorDefault, IOOptionBits(kIOHIDOptionsTypeNone))
        let matching: [String: Any] = [
            kIOHIDVendorIDKey as String: vendorID,
            kIOHIDProductIDKey as String: productID,
        ]
        IOHIDManagerSetDeviceMatching(manager, matching as CFDictionary)

        let managerCtx = HIDManagerContext(session: self, runLoop: currentRunLoop)
        let managerCtxPtr = Unmanaged.passRetained(managerCtx).toOpaque()

        IOHIDManagerRegisterDeviceMatchingCallback(manager, hidDeviceMatchingCallback, managerCtxPtr)
        IOHIDManagerRegisterDeviceRemovalCallback(manager, hidDeviceRemovalCallback, managerCtxPtr)
        IOHIDManagerRegisterInputReportWithTimeStampCallback(
            manager,
            hidManagerInputReportWithTimeStampCallback,
            managerCtxPtr
        )
        IOHIDManagerScheduleWithRunLoop(manager, currentRunLoop, CFRunLoopMode.commonModes.rawValue)

        let openResult = IOHIDManagerOpen(manager, IOOptionBits(kIOHIDOptionsTypeNone))
        if openResult != kIOReturnSuccess {
            IOHIDManagerRegisterDeviceMatchingCallback(manager, nil, managerCtxPtr)
            IOHIDManagerRegisterDeviceRemovalCallback(manager, nil, managerCtxPtr)
            IOHIDManagerUnscheduleFromRunLoop(manager, currentRunLoop, CFRunLoopMode.commonModes.rawValue)
            managerCtx.removeAllDevices()
            Unmanaged<HIDManagerContext>.fromOpaque(managerCtxPtr).release()
            CFRunLoopRemoveSource(currentRunLoop, wakeSource, .commonModes)

            stateLock.lock()
            closed = true
            runLoop = nil
            stopSource = nil
            stateLock.unlock()

            if openResult == kIOReturnNotPermitted {
                resultBox.set(.failure(MacosError.permissionDenied))
            } else {
                resultBox.set(.failure(NSError(
                    domain: NSMachErrorDomain,
                    code: Int(openResult),
                    userInfo: [NSLocalizedDescriptionKey: "IOHIDManagerOpen failed (\(openResult))"]
                )))
            }
            startupSemaphore.signal()
            return
        }

        resultBox.set(.success(()))
        startupSemaphore.signal()

        while !isClosed() {
            autoreleasepool {
                // Sleep indefinitely until a real HID report arrives or close() stops/signals the run loop.
                // Using returnAfterSourceHandled: true ensures autoreleasepool drains after each event
                // while producing zero periodic timer wakeups when idle.
                _ = CFRunLoopRunInMode(.defaultMode, 1.0e10, true)
            }
        }

        // Clean up all IOKit callbacks, opened devices, and per-device buffers on the owning runloop thread.
        IOHIDManagerRegisterDeviceMatchingCallback(manager, nil, managerCtxPtr)
        IOHIDManagerRegisterDeviceRemovalCallback(manager, nil, managerCtxPtr)
        IOHIDManagerUnscheduleFromRunLoop(manager, currentRunLoop, CFRunLoopMode.commonModes.rawValue)
        managerCtx.removeAllDevices()
        IOHIDManagerClose(manager, IOOptionBits(kIOHIDOptionsTypeNone))
        Unmanaged<HIDManagerContext>.fromOpaque(managerCtxPtr).release()
        CFRunLoopRemoveSource(currentRunLoop, wakeSource, .commonModes)

        stateLock.lock()
        runLoop = nil
        stopSource = nil
        stateLock.unlock()
    }
}

private final class StartupResultBox: @unchecked Sendable {
    private let lock = NSLock()
    private var value: Result<Void, Error> = .failure(MacosError.permissionDenied)

    func set(_ newValue: Result<Void, Error>) {
        lock.lock()
        value = newValue
        lock.unlock()
    }

    func get() -> Result<Void, Error> {
        lock.lock()
        defer { lock.unlock() }
        return value
    }
}

private struct HIDReportDeduplicationKey: Equatable {
    let deviceID: String
    let reportID: UInt32
    let data: Data
}

/// Deduplicates identical HID reports arriving from both manager-level and device-level
/// callbacks within a 50ms monotonic window (required on macOS 27 dual-path delivery).
private struct HIDReportDeduplicationCache {
    private struct Entry {
        let key: HIDReportDeduplicationKey
        let timestamp: TimeInterval
    }

    static let duplicateWindowSeconds: TimeInterval = 0.050
    private static let retentionSeconds: TimeInterval = 0.250
    private static let maximumEntries = 16

    private var entries: [Entry] = []

    mutating func shouldDrop(key: HIDReportDeduplicationKey, now: TimeInterval) -> Bool {
        entries.removeAll { abs(now - $0.timestamp) > Self.retentionSeconds }
        if entries.contains(where: {
            $0.key == key && abs(now - $0.timestamp) <= Self.duplicateWindowSeconds
        }) {
            return true
        }
        entries.append(Entry(key: key, timestamp: now))
        if entries.count > Self.maximumEntries {
            entries.removeFirst(entries.count - Self.maximumEntries)
        }
        return false
    }
}

/// Per-device callback context. Must remain distinct from HIDManagerContext's pointer
/// because IOKit keys device report registrations by context pointer.
private final class HIDDeviceContext {
    weak var managerContext: HIDManagerContext?
    let deviceID: String
    let productName: String

    init(managerContext: HIDManagerContext, deviceID: String, productName: String) {
        self.managerContext = managerContext
        self.deviceID = deviceID
        self.productName = productName
    }

    func handleReport(reportID: UInt32, data: Data) {
        managerContext?.handleReport(
            deviceID: deviceID,
            productName: productName,
            reportID: reportID,
            data: data
        )
    }
}

private struct DeviceCallbackRegistration {
    let buffer: UnsafeMutablePointer<UInt8>
    let bufferSize: Int
    let contextPtr: UnsafeMutableRawPointer
}

private struct TrackedHIDDevice {
    let device: IOHIDDevice
    let deviceID: String
    let productName: String
    let opened: Bool
    let registration: DeviceCallbackRegistration?
}

// Accessed exclusively on the HID worker thread's CFRunLoop.
private final class HIDManagerContext {
    weak var session: HIDMonitorSession?
    private let runLoop: CFRunLoop
    private var devices: [UnsafeRawPointer: TrackedHIDDevice] = [:]
    private var deduplicationCache = HIDReportDeduplicationCache()

    init(session: HIDMonitorSession, runLoop: CFRunLoop) {
        self.session = session
        self.runLoop = runLoop
    }

    func handleDeviceMatched(_ device: IOHIDDevice) {
        let key = UnsafeRawPointer(Unmanaged.passUnretained(device).toOpaque())
        if devices[key] != nil {
            return
        }

        let deviceID = Self.deviceIdentifier(device: device, fallbackKey: key)
        let productName = Self.stringProperty(device: device, key: kIOHIDProductKey as CFString) ?? ""

        // Try exclusive seize first; fall back to non-exclusive monitoring if another client holds seize
        // or the system denies seize.
        let seizeResult = IOHIDDeviceOpen(device, IOOptionBits(kIOHIDOptionsTypeSeizeDevice))
        let openResult: IOReturn
        if seizeResult == kIOReturnSuccess {
            openResult = seizeResult
        } else {
            openResult = IOHIDDeviceOpen(device, IOOptionBits(kIOHIDOptionsTypeNone))
        }

        guard openResult == kIOReturnSuccess else {
            hidLogger.warning(
                "IOHIDDeviceOpen failed for device \(deviceID, privacy: .public) (seize=\(seizeResult), monitor=\(openResult)); continuing with manager callback only"
            )
            devices[key] = TrackedHIDDevice(
                device: device,
                deviceID: deviceID,
                productName: productName,
                opened: false,
                registration: nil
            )
            return
        }

        let maxReportSize = Self.intProperty(device: device, key: kIOHIDMaxInputReportSizeKey as CFString) ?? 256
        let bufferSize = max(256, min(max(0, maxReportSize), 65_536))
        let buffer = UnsafeMutablePointer<UInt8>.allocate(capacity: bufferSize)
        buffer.initialize(repeating: 0, count: bufferSize)

        let deviceCtx = HIDDeviceContext(
            managerContext: self,
            deviceID: deviceID,
            productName: productName
        )
        let ctxPtr = Unmanaged.passRetained(deviceCtx).toOpaque()

        let registration = DeviceCallbackRegistration(
            buffer: buffer,
            bufferSize: bufferSize,
            contextPtr: ctxPtr
        )

        devices[key] = TrackedHIDDevice(
            device: device,
            deviceID: deviceID,
            productName: productName,
            opened: true,
            registration: registration
        )

        IOHIDDeviceRegisterInputReportWithTimeStampCallback(
            device,
            buffer,
            bufferSize,
            hidDeviceInputReportWithTimeStampCallback,
            ctxPtr
        )
        IOHIDDeviceScheduleWithRunLoop(device, runLoop, CFRunLoopMode.commonModes.rawValue)
    }

    func handleDeviceRemoved(_ device: IOHIDDevice) {
        let key = UnsafeRawPointer(Unmanaged.passUnretained(device).toOpaque())
        guard let tracked = devices.removeValue(forKey: key) else { return }
        session?.notifyTVSuppressorDeviceRemoved(deviceID: tracked.deviceID)
        teardown(tracked)
    }

    func removeAllDevices() {
        let all = Array(devices.values)
        devices.removeAll()
        for tracked in all {
            session?.notifyTVSuppressorDeviceRemoved(deviceID: tracked.deviceID)
            teardown(tracked)
        }
    }

    func handleManagerReport(device: IOHIDDevice, reportID: UInt32, data: Data) {
        let key = UnsafeRawPointer(Unmanaged.passUnretained(device).toOpaque())
        let deviceID: String
        let productName: String
        if let tracked = devices[key] {
            deviceID = tracked.deviceID
            productName = tracked.productName
        } else {
            deviceID = Self.deviceIdentifier(device: device, fallbackKey: key)
            productName = Self.stringProperty(device: device, key: kIOHIDProductKey as CFString) ?? ""
        }
        handleReport(
            deviceID: deviceID,
            productName: productName,
            reportID: reportID,
            data: data
        )
    }

    func handleReport(deviceID: String, productName: String, reportID: UInt32, data: Data) {
        let now = ProcessInfo.processInfo.systemUptime
        let dedupKey = HIDReportDeduplicationKey(deviceID: deviceID, reportID: reportID, data: data)
        if deduplicationCache.shouldDrop(key: dedupKey, now: now) {
            return
        }
        session?.notifyTVSuppressorReport(deviceID: deviceID, reportID: reportID, data: data)
        let hidReport = HIDReport(
            deviceID: deviceID,
            productName: productName,
            reportID: Int(reportID),
            data: data
        )
        session?.emitReport(hidReport)
    }

    private func teardown(_ tracked: TrackedHIDDevice) {
        if let registration = tracked.registration {
            IOHIDDeviceUnscheduleFromRunLoop(
                tracked.device,
                runLoop,
                CFRunLoopMode.commonModes.rawValue
            )
            IOHIDDeviceRegisterInputReportWithTimeStampCallback(
                tracked.device,
                registration.buffer,
                registration.bufferSize,
                nil,
                registration.contextPtr
            )
        }
        if tracked.opened {
            IOHIDDeviceClose(tracked.device, IOOptionBits(kIOHIDOptionsTypeNone))
        }
        if let registration = tracked.registration {
            registration.buffer.deallocate()
            Unmanaged<HIDDeviceContext>.fromOpaque(registration.contextPtr).release()
        }
    }

    private static func stringProperty(device: IOHIDDevice, key: CFString) -> String? {
        guard let value = IOHIDDeviceGetProperty(device, key) else { return nil }
        return value as? String
    }

    private static func intProperty(device: IOHIDDevice, key: CFString) -> Int? {
        guard let value = IOHIDDeviceGetProperty(device, key) else { return nil }
        return (value as? NSNumber)?.intValue
    }

    private static func deviceIdentifier(device: IOHIDDevice, fallbackKey: UnsafeRawPointer) -> String {
        if let uniqueID = stringProperty(device: device, key: kIOHIDPhysicalDeviceUniqueIDKey as CFString),
           !uniqueID.isEmpty {
            return uniqueID
        }
        if let serial = stringProperty(device: device, key: kIOHIDSerialNumberKey as CFString),
           !serial.isEmpty {
            return serial
        }
        if let locationID = intProperty(device: device, key: kIOHIDLocationIDKey as CFString) {
            return String(format: "0x%08x", locationID)
        }
        return String(format: "hid-%p", Int(bitPattern: fallbackKey))
    }
}

private let hidDeviceMatchingCallback: IOHIDDeviceCallback = { context, result, _, device in
    guard result == kIOReturnSuccess, let context else { return }
    let managerCtx = Unmanaged<HIDManagerContext>.fromOpaque(context).takeUnretainedValue()
    managerCtx.handleDeviceMatched(device)
}

private let hidDeviceRemovalCallback: IOHIDDeviceCallback = { context, result, _, device in
    guard result == kIOReturnSuccess, let context else { return }
    let managerCtx = Unmanaged<HIDManagerContext>.fromOpaque(context).takeUnretainedValue()
    managerCtx.handleDeviceRemoved(device)
}

private let hidManagerInputReportWithTimeStampCallback: IOHIDReportWithTimeStampCallback = {
    context, result, sender, _, reportID, report, reportLength, _ in
    guard result == kIOReturnSuccess, let context, let sender, reportLength > 0 else { return }
    let managerCtx = Unmanaged<HIDManagerContext>.fromOpaque(context).takeUnretainedValue()
    let device = Unmanaged<IOHIDDevice>.fromOpaque(sender).takeUnretainedValue()
    let data = Data(bytes: report, count: reportLength)
    managerCtx.handleManagerReport(device: device, reportID: reportID, data: data)
}

private let hidDeviceInputReportWithTimeStampCallback: IOHIDReportWithTimeStampCallback = {
    context, result, _, _, reportID, report, reportLength, _ in
    guard result == kIOReturnSuccess, let context, reportLength > 0 else { return }
    let devCtx = Unmanaged<HIDDeviceContext>.fromOpaque(context).takeUnretainedValue()
    let data = Data(bytes: report, count: reportLength)
    devCtx.handleReport(reportID: reportID, data: data)
}
