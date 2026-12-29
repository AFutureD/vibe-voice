import CoreBluetooth
import Foundation

func makeManager() throws -> any Manager {
    CBManagerImpl()
}

// MARK: - UUID Helpers

private func isASCIIHexByte(_ byte: UInt8) -> Bool {
    (byte >= 0x30 && byte <= 0x39) // 0-9
        || (byte >= 0x41 && byte <= 0x46) // A-F
        || (byte >= 0x61 && byte <= 0x66) // a-f
}

/// Safely parses a 16-bit, 32-bit, or 128-bit UUID string into a CBUUID without
/// risking an ObjC NSInternalInconsistencyException from `CBUUID(string:)`.
private func parseCBUUID(_ raw: String) -> CBUUID? {
    let trimmed = raw.trimmingCharacters(in: .whitespacesAndNewlines)
    guard !trimmed.isEmpty else { return nil }
    if let uuid = UUID(uuidString: trimmed) {
        return CBUUID(nsuuid: uuid)
    }
    let hex: Substring
    if trimmed.hasPrefix("0x") || trimmed.hasPrefix("0X") {
        hex = trimmed.dropFirst(2)
    } else {
        hex = trimmed[...]
    }
    let utf8 = hex.utf8
    if (utf8.count == 4 || utf8.count == 8), utf8.allSatisfy(isASCIIHexByte) {
        return CBUUID(string: String(hex).uppercased())
    }
    return nil
}

/// Normalizes 16-bit, 32-bit, and 128-bit BLE UUID strings into canonical uppercase
/// 128-bit Bluetooth Base UUID form so short and full UUID forms compare equal.
private func normalizeUUID128(_ raw: String) -> String {
    let trimmed = raw.trimmingCharacters(in: .whitespacesAndNewlines)
    if let uuid = UUID(uuidString: trimmed) {
        return uuid.uuidString.uppercased()
    }
    let hex: Substring
    if trimmed.hasPrefix("0x") || trimmed.hasPrefix("0X") {
        hex = trimmed.dropFirst(2)
    } else {
        hex = trimmed[...]
    }
    let utf8 = hex.utf8
    if utf8.count == 4, utf8.allSatisfy(isASCIIHexByte) {
        return "0000\(String(hex).uppercased())-0000-1000-8000-00805F9B34FB"
    }
    if utf8.count == 8, utf8.allSatisfy(isASCIIHexByte) {
        return "\(String(hex).uppercased())-0000-1000-8000-00805F9B34FB"
    }
    return trimmed.uppercased()
}

private func normalizeDeviceKey(_ id: String) -> String {
    id.trimmingCharacters(in: .whitespacesAndNewlines).uppercased()
}

private func mapAdapterState(_ state: CBManagerState) -> AdapterState {
    switch state {
    case .unknown:
        return .adapterUnknown
    case .resetting:
        return .adapterResetting
    case .unsupported:
        return .adapterUnsupported
    case .unauthorized:
        return .adapterUnauthorized
    case .poweredOff:
        return .adapterPoweredOff
    case .poweredOn:
        return .adapterPoweredOn
    @unknown default:
        return .adapterUnknown
    }
}

private func characteristicProperties(_ props: CBCharacteristicProperties) -> [String] {
    var result: [String] = []
    if props.contains(.read) { result.append("read") }
    if props.contains(.write) { result.append("write") }
    if props.contains(.writeWithoutResponse) { result.append("write_without_response") }
    if props.contains(.notify) { result.append("notify") }
    if props.contains(.indicate) { result.append("indicate") }
    return result
}

private func buildServiceInfos(from services: [CBService]) -> [ServiceInfo] {
    services.map { service in
        let chars = (service.characteristics ?? []).map { char in
            CharacteristicInfo(
                uuid: char.uuid.uuidString,
                properties: characteristicProperties(char.properties)
            )
        }
        return ServiceInfo(uuid: service.uuid.uuidString, characteristics: chars)
    }
}

// MARK: - Single-Resume Continuation Box

/// Thread-safe CheckedContinuation wrapper that guarantees at-most-once resumption
/// and handles early cancellation before `install` is invoked.
private final class OnceContinuation<T: Sendable>: @unchecked Sendable {
    private let lock = NSLock()
    private var continuation: CheckedContinuation<T, Error>?
    private var earlyResult: Result<T, Error>?
    private var completed = false

    /// Installs the continuation. Returns `true` if still pending, or `false` if an
    /// early result already completed and resumed the continuation immediately.
    @discardableResult
    func install(_ cont: CheckedContinuation<T, Error>) -> Bool {
        lock.lock()
        if let result = earlyResult {
            earlyResult = nil
            lock.unlock()
            cont.resume(with: result)
            return false
        }
        if completed {
            lock.unlock()
            return false
        }
        continuation = cont
        lock.unlock()
        return true
    }

    @discardableResult
    func resume(with result: Result<T, Error>) -> Bool {
        lock.lock()
        if completed {
            lock.unlock()
            return false
        }
        completed = true
        if let cont = continuation {
            continuation = nil
            lock.unlock()
            cont.resume(with: result)
            return true
        } else {
            earlyResult = result
            lock.unlock()
            return true
        }
    }

    @discardableResult
    func resume(returning value: T) -> Bool {
        resume(with: .success(value))
    }

    @discardableResult
    func resume(throwing error: Error) -> Bool {
        resume(with: .failure(error))
    }
}

// MARK: - ScanHandle

final class CBScanHandle: ScanHandle, @unchecked Sendable {
    private let lock = NSLock()
    private var onClose: (() -> Void)?

    init(_ onClose: @escaping () -> Void) {
        self.onClose = onClose
    }

    func close() throws {
        let action: (() -> Void)? = lock.withLock {
            let fn = onClose
            onClose = nil
            return fn
        }
        action?()
    }
}

// MARK: - CBCentralManager Delegate Bridge

private final class CentralDelegateBridge: NSObject, CBCentralManagerDelegate {
    weak var owner: CBManagerImpl?

    func centralManagerDidUpdateState(_ central: CBCentralManager) {
        owner?.handleDidUpdateState(central)
    }

    func centralManager(
        _ central: CBCentralManager,
        didDiscover peripheral: CBPeripheral,
        advertisementData: [String: Any],
        rssi RSSI: NSNumber
    ) {
        owner?.handleDidDiscover(peripheral: peripheral, advertisementData: advertisementData, rssi: RSSI)
    }

    func centralManager(_ central: CBCentralManager, didConnect peripheral: CBPeripheral) {
        owner?.handleDidConnect(peripheral)
    }

    func centralManager(_ central: CBCentralManager, didFailToConnect peripheral: CBPeripheral, error: Error?) {
        owner?.handleDidFailToConnect(peripheral, error: error)
    }

    func centralManager(_ central: CBCentralManager, didDisconnectPeripheral peripheral: CBPeripheral, error: Error?) {
        owner?.handleDidDisconnect(peripheral, error: error)
    }
}

private final class WeakDeviceRef {
    weak var value: CBDeviceImpl?
    init(_ value: CBDeviceImpl) { self.value = value }
}

// MARK: - CBManagerImpl

final class CBManagerImpl: Manager, @unchecked Sendable {
    private let queue = DispatchQueue(label: "com.xiaomiremote.ble")
    private let delegateBridge = CentralDelegateBridge()
    private let central: CBCentralManager

    private let lock = NSLock()
    private var nextID: UInt64 = 1
    private var isScanning = false
    private var peripheralsByID: [String: CBPeripheral] = [:]
    private var stateSubscribers: [UInt64: @Sendable (AdapterState) -> Void] = [:]
    private var scanSubscribers: [UInt64: @Sendable (Advertisement) -> Void] = [:]
    private var pendingConnects: [String: [(id: UInt64, waiter: OnceContinuation<Void>)]] = [:]
    private var activeDevices: [String: WeakDeviceRef] = [:]

    init() {
        self.central = CBCentralManager(
            delegate: nil,
            queue: queue,
            options: [CBCentralManagerOptionShowPowerAlertKey: false]
        )
        delegateBridge.owner = self
        central.delegate = delegateBridge
    }

    deinit {
        delegateBridge.owner = nil
        let (waiters, devices) = lock.withLock { () -> ([OnceContinuation<Void>], [CBDeviceImpl]) in
            let w = pendingConnects.values.flatMap { $0.map(\.waiter) }
            pendingConnects.removeAll()
            let d = activeDevices.values.compactMap(\.value)
            activeDevices.removeAll()
            scanSubscribers.removeAll()
            stateSubscribers.removeAll()
            return (w, d)
        }
        for w in waiters {
            w.resume(throwing: BleError.disconnected)
        }
        for d in devices {
            d.handleDisconnect()
        }
        if central.state == .poweredOn {
            central.stopScan()
        }
    }

    private func allocateID() -> UInt64 {
        lock.withLock {
            let id = nextID
            nextID += 1
            return id
        }
    }

    // MARK: Manager Protocol

    func state() -> AdapterState {
        mapAdapterState(central.state)
    }

    func onStateChange(fn: @escaping @Sendable (AdapterState) -> Void) -> any Closer {
        let subID: UInt64 = lock.withLock {
            let id = nextID
            nextID += 1
            stateSubscribers[id] = fn
            return id
        }
        return NativeCloser { [weak self] in
            self?.lock.withLock {
                _ = self?.stateSubscribers.removeValue(forKey: subID)
            }
        }
    }

    func retrievePeripherals(ids: [String]) -> [DeviceInfo] {
        let uuids = ids.compactMap { UUID(uuidString: $0.trimmingCharacters(in: .whitespacesAndNewlines)) }
        guard !uuids.isEmpty else { return [] }
        let peripherals = central.retrievePeripherals(withIdentifiers: uuids)
        lock.withLock {
            for p in peripherals {
                peripheralsByID[normalizeDeviceKey(p.identifier.uuidString)] = p
            }
        }
        return peripherals.map { DeviceInfo(id: $0.identifier.uuidString, name: $0.name ?? "") }
    }

    func retrieveConnected(serviceUUIDs: [String]) -> [DeviceInfo] {
        let cbuuids = serviceUUIDs.compactMap { parseCBUUID($0) }
        guard !cbuuids.isEmpty else { return [] }
        let peripherals = central.retrieveConnectedPeripherals(withServices: cbuuids)
        lock.withLock {
            for p in peripherals {
                peripheralsByID[normalizeDeviceKey(p.identifier.uuidString)] = p
            }
        }
        return peripherals.map { DeviceInfo(id: $0.identifier.uuidString, name: $0.name ?? "") }
    }

    func startScan(onDiscover: @escaping @Sendable (Advertisement) -> Void) throws -> any ScanHandle {
        switch central.state {
        case .poweredOff:
            throw BleError.bluetoothOff
        case .unauthorized:
            throw BleError.unauthorized
        case .unsupported:
            throw BleError.unsupported
        case .unknown, .resetting, .poweredOn:
            break
        @unknown default:
            break
        }

        let subID: UInt64 = lock.withLock {
            let id = nextID
            nextID += 1
            scanSubscribers[id] = onDiscover
            return id
        }

        queue.async { [weak self] in
            self?.syncScanStateOnQueue()
        }

        return CBScanHandle { [weak self] in
            self?.removeScanSubscriber(subID)
        }
    }

    func connect(deviceID: String) async throws -> any Device {
        let trimmed = deviceID.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !trimmed.isEmpty else {
            throw BleError.deviceNotFound
        }
        let key = normalizeDeviceKey(trimmed)

        let peripheral: CBPeripheral
        if let cached = lock.withLock({ peripheralsByID[key] }) {
            peripheral = cached
        } else if let uuid = UUID(uuidString: trimmed),
                  let retrieved = central.retrievePeripherals(withIdentifiers: [uuid]).first {
            lock.withLock {
                peripheralsByID[key] = retrieved
            }
            peripheral = retrieved
        } else {
            throw BleError.deviceNotFound
        }

        switch central.state {
        case .poweredOff:
            throw BleError.bluetoothOff
        case .unauthorized:
            throw BleError.unauthorized
        case .unsupported:
            throw BleError.unsupported
        case .unknown, .resetting, .poweredOn:
            break
        @unknown default:
            break
        }

        if Task.isCancelled {
            throw CancellationError()
        }

        let waiter = OnceContinuation<Void>()
        let waiterID = allocateID()

        try await withTaskCancellationHandler {
            try await withCheckedThrowingContinuation { (cont: CheckedContinuation<Void, Error>) in
                guard waiter.install(cont) else { return }
                lock.withLock {
                    pendingConnects[key, default: []].append((waiterID, waiter))
                }
                queue.async { [weak self] in
                    guard let self else { return }
                    let stillPending = self.lock.withLock {
                        self.pendingConnects[key]?.contains(where: { $0.id == waiterID }) ?? false
                    }
                    guard stillPending, self.central.state == .poweredOn else { return }
                    self.central.connect(peripheral, options: nil)
                }
            }
        } onCancel: { [weak self] in
            guard let self else { return }
            let removed = self.removePendingConnect(key: key, id: waiterID)
            if removed {
                self.queue.async { [weak self] in
                    self?.central.cancelPeripheralConnection(peripheral)
                }
            }
            waiter.resume(throwing: CancellationError())
        }

        if Task.isCancelled {
            queue.async { [weak self] in
                self?.central.cancelPeripheralConnection(peripheral)
            }
            throw CancellationError()
        }

        let device = CBDeviceImpl(peripheral: peripheral, manager: self, queue: queue)
        let previousDevice: CBDeviceImpl? = lock.withLock {
            let prev = activeDevices[key]?.value
            activeDevices[key] = WeakDeviceRef(device)
            return prev
        }
        if let previousDevice, previousDevice !== device {
            previousDevice.detachWithoutCancel()
        }

        do {
            try await device.discoverAllServices()
        } catch {
            try? device.close()
            throw error
        }

        if Task.isCancelled {
            try? device.close()
            throw CancellationError()
        }

        return device
    }

    // MARK: Internal Helpers

    private func removeScanSubscriber(_ id: UInt64) {
        lock.withLock {
            _ = scanSubscribers.removeValue(forKey: id)
        }
        queue.async { [weak self] in
            self?.syncScanStateOnQueue()
        }
    }

    private func syncScanStateOnQueue() {
        let state = central.state
        let action: (start: Bool, stop: Bool) = lock.withLock {
            let wantsScan = !scanSubscribers.isEmpty
            if wantsScan && state == .poweredOn && !isScanning {
                isScanning = true
                return (true, false)
            }
            if (!wantsScan || state != .poweredOn) && isScanning {
                isScanning = false
                return (false, state == .poweredOn)
            }
            return (false, false)
        }
        if action.start {
            central.scanForPeripherals(
                withServices: nil,
                options: [CBCentralManagerScanOptionAllowDuplicatesKey: false]
            )
        } else if action.stop {
            central.stopScan()
        }
    }

    @discardableResult
    private func removePendingConnect(key: String, id: UInt64) -> Bool {
        lock.withLock {
            guard var list = pendingConnects[key] else { return false }
            let before = list.count
            list.removeAll { $0.id == id }
            if list.isEmpty {
                pendingConnects.removeValue(forKey: key)
            } else {
                pendingConnects[key] = list
            }
            return list.count < before
        }
    }

    func disconnectDevice(_ device: CBDeviceImpl, peripheral: CBPeripheral) {
        let key = normalizeDeviceKey(peripheral.identifier.uuidString)
        lock.withLock {
            if activeDevices[key]?.value === device || activeDevices[key]?.value == nil {
                activeDevices.removeValue(forKey: key)
            }
        }
        queue.async { [weak self] in
            self?.central.cancelPeripheralConnection(peripheral)
        }
    }

    // MARK: Delegate Handlers (on `queue`)

    fileprivate func handleDidUpdateState(_ central: CBCentralManager) {
        let cbState = central.state
        let mapped = mapAdapterState(cbState)

        syncScanStateOnQueue()

        let subscribers: [@Sendable (AdapterState) -> Void] = lock.withLock {
            Array(stateSubscribers.values)
        }
        for fn in subscribers {
            fn(mapped)
        }

        if cbState == .poweredOn {
            let pendingPeripherals: [CBPeripheral] = lock.withLock {
                pendingConnects.keys.compactMap { peripheralsByID[$0] }
            }
            for peripheral in pendingPeripherals where peripheral.state == .disconnected {
                central.connect(peripheral, options: nil)
            }
        } else if cbState == .poweredOff || cbState == .resetting || cbState == .unauthorized || cbState == .unsupported {
            let connectError: BleError
            switch cbState {
            case .poweredOff:
                connectError = .bluetoothOff
            case .unauthorized:
                connectError = .unauthorized
            case .unsupported:
                connectError = .unsupported
            default:
                connectError = .disconnected
            }

            let (waiters, devices) = lock.withLock { () -> ([OnceContinuation<Void>], [CBDeviceImpl]) in
                let w = pendingConnects.values.flatMap { $0.map(\.waiter) }
                pendingConnects.removeAll()
                let d = activeDevices.values.compactMap(\.value)
                activeDevices.removeAll()
                return (w, d)
            }
            for w in waiters {
                w.resume(throwing: connectError)
            }
            for d in devices {
                d.handleDisconnect()
            }
        }
    }

    fileprivate func handleDidDiscover(
        peripheral: CBPeripheral,
        advertisementData: [String: Any],
        rssi: NSNumber
    ) {
        let idString = peripheral.identifier.uuidString
        let key = normalizeDeviceKey(idString)
        let subscribers: [@Sendable (Advertisement) -> Void] = lock.withLock {
            peripheralsByID[key] = peripheral
            return Array(scanSubscribers.values)
        }
        guard !subscribers.isEmpty else { return }

        let localName = (advertisementData[CBAdvertisementDataLocalNameKey] as? String) ?? ""
        var serviceUUIDs: [String] = []
        var seenUUIDs: Set<String> = []
        if let primary = advertisementData[CBAdvertisementDataServiceUUIDsKey] as? [CBUUID] {
            for uuid in primary {
                let s = uuid.uuidString
                if seenUUIDs.insert(s).inserted {
                    serviceUUIDs.append(s)
                }
            }
        }
        if let overflow = advertisementData[CBAdvertisementDataOverflowServiceUUIDsKey] as? [CBUUID] {
            for uuid in overflow {
                let s = uuid.uuidString
                if seenUUIDs.insert(s).inserted {
                    serviceUUIDs.append(s)
                }
            }
        }
        let connectable = (advertisementData[CBAdvertisementDataIsConnectable] as? NSNumber)?.boolValue ?? false

        let adv = Advertisement(
            id: idString,
            name: peripheral.name ?? "",
            localName: localName,
            rssi: rssi.intValue,
            serviceUUIDs: serviceUUIDs,
            connectable: connectable
        )

        for fn in subscribers {
            fn(adv)
        }
    }

    fileprivate func handleDidConnect(_ peripheral: CBPeripheral) {
        let key = normalizeDeviceKey(peripheral.identifier.uuidString)
        let waiters: [OnceContinuation<Void>] = lock.withLock {
            peripheralsByID[key] = peripheral
            let entries = pendingConnects.removeValue(forKey: key) ?? []
            return entries.map(\.waiter)
        }
        for w in waiters {
            w.resume(returning: ())
        }
    }

    fileprivate func handleDidFailToConnect(_ peripheral: CBPeripheral, error: Error?) {
        let key = normalizeDeviceKey(peripheral.identifier.uuidString)
        let waiters: [OnceContinuation<Void>] = lock.withLock {
            let entries = pendingConnects.removeValue(forKey: key) ?? []
            return entries.map(\.waiter)
        }
        let err: Error = error ?? BleError.disconnected
        for w in waiters {
            w.resume(throwing: err)
        }
    }

    fileprivate func handleDidDisconnect(_ peripheral: CBPeripheral, error: Error?) {
        let key = normalizeDeviceKey(peripheral.identifier.uuidString)
        let (waiters, device) = lock.withLock { () -> ([OnceContinuation<Void>], CBDeviceImpl?) in
            let entries = pendingConnects.removeValue(forKey: key) ?? []
            let dev = activeDevices.removeValue(forKey: key)?.value
            return (entries.map(\.waiter), dev)
        }
        for w in waiters {
            w.resume(throwing: error ?? BleError.disconnected)
        }
        device?.handleDisconnect()
    }
}

// MARK: - CBPeripheral Delegate Bridge

private final class PeripheralDelegateBridge: NSObject, CBPeripheralDelegate {
    weak var owner: CBDeviceImpl?

    func peripheral(_ peripheral: CBPeripheral, didDiscoverServices error: Error?) {
        owner?.handleDidDiscoverServices(peripheral, error: error)
    }

    func peripheral(_ peripheral: CBPeripheral, didDiscoverCharacteristicsFor service: CBService, error: Error?) {
        owner?.handleDidDiscoverCharacteristics(peripheral, service: service, error: error)
    }

    func peripheral(_ peripheral: CBPeripheral, didWriteValueFor characteristic: CBCharacteristic, error: Error?) {
        owner?.handleDidWriteValue(characteristic: characteristic, error: error)
    }

    func peripheral(_ peripheral: CBPeripheral, didUpdateValueFor characteristic: CBCharacteristic, error: Error?) {
        owner?.handleDidUpdateValue(characteristic: characteristic, error: error)
    }

    func peripheral(_ peripheral: CBPeripheral, didUpdateNotificationStateFor characteristic: CBCharacteristic, error: Error?) {
        owner?.handleDidUpdateNotificationState(characteristic: characteristic, error: error)
    }
}

// MARK: - CBDeviceImpl

final class CBDeviceImpl: Device, @unchecked Sendable {
    private let peripheral: CBPeripheral
    private weak var manager: CBManagerImpl?
    private let queue: DispatchQueue
    private let delegateBridge = PeripheralDelegateBridge()
    private let deviceID: String
    private let initialName: String

    private let lock = NSLock()
    private var nextID: UInt64 = 1
    private var connected = true
    private var closed = false
    private var hasEmittedDisconnect = false
    private var cachedServices: [ServiceInfo] = []

    private var discoveryWaiter: OnceContinuation<Void>?
    private var pendingServiceIDs: Set<ObjectIdentifier> = []

    private var pendingWrites: [String: [(id: UInt64, waiter: OnceContinuation<Void>)]] = [:]
    private var pendingReads: [String: [(id: UInt64, waiter: OnceContinuation<Data>)]] = [:]
    private var pendingNotifies: [String: [(id: UInt64, waiter: OnceContinuation<Void>)]] = [:]

    private var notificationSubscribers: [UInt64: AsyncThrowingStream<Packet, Error>.Continuation] = [:]
    private var connectionSubscribers: [UInt64: @Sendable (ConnectionState) -> Void] = [:]

    init(peripheral: CBPeripheral, manager: CBManagerImpl, queue: DispatchQueue) {
        self.peripheral = peripheral
        self.manager = manager
        self.queue = queue
        self.deviceID = peripheral.identifier.uuidString
        self.initialName = peripheral.name ?? ""
        delegateBridge.owner = self
        peripheral.delegate = delegateBridge
    }

    deinit {
        delegateBridge.owner = nil
        let shouldCancel: Bool = lock.withLock {
            if closed { return false }
            closed = true
            return true
        }
        if shouldCancel {
            teardown(cancelPeripheral: true)
        } else if peripheral.delegate === delegateBridge {
            peripheral.delegate = nil
        }
    }

    private func allocateID() -> UInt64 {
        lock.withLock {
            let id = nextID
            nextID += 1
            return id
        }
    }

    private func characteristicKey(serviceUUID: CBUUID, charUUID: CBUUID) -> String {
        "\(normalizeUUID128(serviceUUID.uuidString))|\(normalizeUUID128(charUUID.uuidString))"
    }

    private func characteristicKey(for characteristic: CBCharacteristic) -> String {
        let svc = characteristic.service.map { normalizeUUID128($0.uuid.uuidString) } ?? ""
        let chr = normalizeUUID128(characteristic.uuid.uuidString)
        return "\(svc)|\(chr)"
    }

    private func findCharacteristic(serviceUUID: String, charUUID: String) throws -> CBCharacteristic {
        let isActive = lock.withLock { !closed && connected }
        guard isActive else {
            throw BleError.disconnected
        }

        let targetServiceNorm = normalizeUUID128(serviceUUID)
        let targetServiceCB = parseCBUUID(serviceUUID)
        let targetCharNorm = normalizeUUID128(charUUID)
        let targetCharCB = parseCBUUID(charUUID)

        let services = peripheral.services ?? []
        guard let service = services.first(where: { svc in
            if let targetServiceCB, svc.uuid == targetServiceCB { return true }
            return normalizeUUID128(svc.uuid.uuidString) == targetServiceNorm
        }) else {
            throw BleError.serviceNotFound
        }

        let characteristics = service.characteristics ?? []
        guard let characteristic = characteristics.first(where: { chr in
            if let targetCharCB, chr.uuid == targetCharCB { return true }
            return normalizeUUID128(chr.uuid.uuidString) == targetCharNorm
        }) else {
            throw BleError.characteristicNotFound
        }

        return characteristic
    }

    // MARK: Service Discovery

    func discoverAllServices() async throws {
        if Task.isCancelled {
            throw CancellationError()
        }

        let waiter = OnceContinuation<Void>()

        try await withTaskCancellationHandler {
            try await withCheckedThrowingContinuation { (cont: CheckedContinuation<Void, Error>) in
                guard waiter.install(cont) else { return }
                let canStart: Bool = lock.withLock {
                    if closed || !connected {
                        return false
                    }
                    discoveryWaiter = waiter
                    pendingServiceIDs.removeAll()
                    return true
                }
                if !canStart {
                    waiter.resume(throwing: BleError.disconnected)
                    return
                }
                queue.async { [weak self] in
                    guard let self else { return }
                    let stillWaiting = self.lock.withLock {
                        !self.closed && self.connected && self.discoveryWaiter === waiter
                    }
                    guard stillWaiting else { return }
                    self.peripheral.discoverServices(nil)
                }
            }
        } onCancel: { [weak self] in
            self?.lock.withLock {
                if self?.discoveryWaiter === waiter {
                    self?.discoveryWaiter = nil
                    self?.pendingServiceIDs.removeAll()
                }
            }
            waiter.resume(throwing: CancellationError())
        }
    }

    // MARK: Device Protocol

    func id() -> String {
        deviceID
    }

    func name() -> String {
        peripheral.name ?? initialName
    }

    func services() -> [ServiceInfo] {
        lock.withLock { cachedServices }
    }

    func writeCharacteristic(serviceUUID: String, charUUID: String, data: Data, withResponse: Bool) async throws {
        // Immediately copy lent Go []byte before any suspension or async CoreBluetooth handoff.
        let payload = Data(data)
        let characteristic = try findCharacteristic(serviceUUID: serviceUUID, charUUID: charUUID)

        if !withResponse {
            guard peripheral.canSendWriteWithoutResponse else {
                throw BleError.transmitQueueFull
            }
            peripheral.writeValue(payload, for: characteristic, type: .withoutResponse)
            return
        }

        if Task.isCancelled {
            throw CancellationError()
        }

        let key = characteristicKey(for: characteristic)
        let waiter = OnceContinuation<Void>()
        let waiterID = allocateID()

        try await withTaskCancellationHandler {
            try await withCheckedThrowingContinuation { (cont: CheckedContinuation<Void, Error>) in
                guard waiter.install(cont) else { return }
                let enqueued: Bool = lock.withLock {
                    if closed || !connected { return false }
                    pendingWrites[key, default: []].append((waiterID, waiter))
                    return true
                }
                if !enqueued {
                    waiter.resume(throwing: BleError.disconnected)
                    return
                }
                queue.async { [weak self] in
                    guard let self else { return }
                    let stillActive = self.lock.withLock { !self.closed && self.connected }
                    guard stillActive else { return }
                    self.peripheral.writeValue(payload, for: characteristic, type: .withResponse)
                }
            }
        } onCancel: { [weak self] in
            self?.removePendingWrite(key: key, id: waiterID)
            waiter.resume(throwing: CancellationError())
        }
    }

    func readCharacteristic(serviceUUID: String, charUUID: String) async throws -> Data {
        let characteristic = try findCharacteristic(serviceUUID: serviceUUID, charUUID: charUUID)

        if Task.isCancelled {
            throw CancellationError()
        }

        let key = characteristicKey(for: characteristic)
        let waiter = OnceContinuation<Data>()
        let waiterID = allocateID()

        return try await withTaskCancellationHandler {
            try await withCheckedThrowingContinuation { (cont: CheckedContinuation<Data, Error>) in
                guard waiter.install(cont) else { return }
                let enqueued: Bool = lock.withLock {
                    if closed || !connected { return false }
                    pendingReads[key, default: []].append((waiterID, waiter))
                    return true
                }
                if !enqueued {
                    waiter.resume(throwing: BleError.disconnected)
                    return
                }
                queue.async { [weak self] in
                    guard let self else { return }
                    let stillActive = self.lock.withLock { !self.closed && self.connected }
                    guard stillActive else { return }
                    self.peripheral.readValue(for: characteristic)
                }
            }
        } onCancel: { [weak self] in
            self?.removePendingRead(key: key, id: waiterID)
            waiter.resume(throwing: CancellationError())
        }
    }

    func setNotify(serviceUUID: String, charUUID: String, enabled: Bool) async throws {
        let characteristic = try findCharacteristic(serviceUUID: serviceUUID, charUUID: charUUID)

        if Task.isCancelled {
            throw CancellationError()
        }

        // CoreBluetooth may skip didUpdateNotificationStateFor when already in the requested state.
        if characteristic.isNotifying == enabled {
            return
        }

        let key = characteristicKey(for: characteristic)
        let waiter = OnceContinuation<Void>()
        let waiterID = allocateID()

        try await withTaskCancellationHandler {
            try await withCheckedThrowingContinuation { (cont: CheckedContinuation<Void, Error>) in
                guard waiter.install(cont) else { return }
                let enqueued: Bool = lock.withLock {
                    if closed || !connected { return false }
                    pendingNotifies[key, default: []].append((waiterID, waiter))
                    return true
                }
                if !enqueued {
                    waiter.resume(throwing: BleError.disconnected)
                    return
                }
                queue.async { [weak self] in
                    guard let self else { return }
                    let stillActive = self.lock.withLock { !self.closed && self.connected }
                    guard stillActive else { return }
                    self.peripheral.setNotifyValue(enabled, for: characteristic)
                }
            }
        } onCancel: { [weak self] in
            self?.removePendingNotify(key: key, id: waiterID)
            waiter.resume(throwing: CancellationError())
        }
    }

    func notifications() -> AsyncThrowingStream<Packet, Error> {
        AsyncThrowingStream(bufferingPolicy: .unbounded) { continuation in
            let subID: UInt64? = lock.withLock {
                if closed || !connected {
                    return nil
                }
                let id = nextID
                nextID += 1
                notificationSubscribers[id] = continuation
                return id
            }
            guard let subID else {
                continuation.finish()
                return
            }
            continuation.onTermination = { [weak self] _ in
                self?.lock.withLock {
                    _ = self?.notificationSubscribers.removeValue(forKey: subID)
                }
            }
        }
    }

    func onConnectionState(fn: @escaping @Sendable (ConnectionState) -> Void) -> any Closer {
        let subID: UInt64 = lock.withLock {
            let id = nextID
            nextID += 1
            connectionSubscribers[id] = fn
            return id
        }
        return NativeCloser { [weak self] in
            self?.lock.withLock {
                _ = self?.connectionSubscribers.removeValue(forKey: subID)
            }
        }
    }

    func close() throws {
        let shouldCancel: Bool = lock.withLock {
            if closed { return false }
            closed = true
            return true
        }
        guard shouldCancel else { return }

        teardown(cancelPeripheral: true)
    }

    func handleDisconnect() {
        teardown(cancelPeripheral: false)
    }

    func detachWithoutCancel() {
        lock.withLock {
            closed = true
        }
        teardown(cancelPeripheral: false)
    }

    private func teardown(cancelPeripheral: Bool) {
        let drained = lock.withLock {
            () -> (
                discovery: OnceContinuation<Void>?,
                writes: [OnceContinuation<Void>],
                reads: [OnceContinuation<Data>],
                notifies: [OnceContinuation<Void>],
                streams: [AsyncThrowingStream<Packet, Error>.Continuation],
                connCallbacks: [@Sendable (ConnectionState) -> Void]
            ) in
            connected = false
            let disc = discoveryWaiter
            discoveryWaiter = nil
            pendingServiceIDs.removeAll()

            let writes = pendingWrites.values.flatMap { $0.map(\.waiter) }
            pendingWrites.removeAll()

            let reads = pendingReads.values.flatMap { $0.map(\.waiter) }
            pendingReads.removeAll()

            let notifies = pendingNotifies.values.flatMap { $0.map(\.waiter) }
            pendingNotifies.removeAll()

            let streams = Array(notificationSubscribers.values)
            notificationSubscribers.removeAll()

            let callbacks: [@Sendable (ConnectionState) -> Void]
            if !hasEmittedDisconnect {
                hasEmittedDisconnect = true
                callbacks = Array(connectionSubscribers.values)
            } else {
                callbacks = []
            }
            return (disc, writes, reads, notifies, streams, callbacks)
        }

        if peripheral.delegate === delegateBridge {
            peripheral.delegate = nil
        }

        drained.discovery?.resume(throwing: BleError.disconnected)
        for w in drained.writes { w.resume(throwing: BleError.disconnected) }
        for r in drained.reads { r.resume(throwing: BleError.disconnected) }
        for n in drained.notifies { n.resume(throwing: BleError.disconnected) }
        for s in drained.streams { s.finish() }
        for fn in drained.connCallbacks { fn(.connectionDisconnected) }

        if cancelPeripheral {
            manager?.disconnectDevice(self, peripheral: peripheral)
        }
    }

    // MARK: Waiter Removal

    private func removePendingWrite(key: String, id: UInt64) {
        lock.withLock {
            guard var list = pendingWrites[key] else { return }
            list.removeAll { $0.id == id }
            if list.isEmpty { pendingWrites.removeValue(forKey: key) } else { pendingWrites[key] = list }
        }
    }

    private func removePendingRead(key: String, id: UInt64) {
        lock.withLock {
            guard var list = pendingReads[key] else { return }
            list.removeAll { $0.id == id }
            if list.isEmpty { pendingReads.removeValue(forKey: key) } else { pendingReads[key] = list }
        }
    }

    private func removePendingNotify(key: String, id: UInt64) {
        lock.withLock {
            guard var list = pendingNotifies[key] else { return }
            list.removeAll { $0.id == id }
            if list.isEmpty { pendingNotifies.removeValue(forKey: key) } else { pendingNotifies[key] = list }
        }
    }

    // MARK: CBPeripheralDelegate Handlers (on `queue`)

    fileprivate func handleDidDiscoverServices(_ peripheral: CBPeripheral, error: Error?) {
        if let error {
            let waiter: OnceContinuation<Void>? = lock.withLock {
                let w = discoveryWaiter
                discoveryWaiter = nil
                pendingServiceIDs.removeAll()
                return w
            }
            waiter?.resume(throwing: error)
            return
        }

        let discovered = peripheral.services ?? []
        if discovered.isEmpty {
            let waiter: OnceContinuation<Void>? = lock.withLock {
                cachedServices = []
                let w = discoveryWaiter
                discoveryWaiter = nil
                pendingServiceIDs.removeAll()
                return w
            }
            waiter?.resume(returning: ())
            return
        }

        let shouldDiscover: Bool = lock.withLock {
            guard discoveryWaiter != nil, !closed, connected else { return false }
            pendingServiceIDs = Set(discovered.map { ObjectIdentifier($0) })
            return true
        }
        guard shouldDiscover else { return }

        for service in discovered {
            peripheral.discoverCharacteristics(nil, for: service)
        }
    }

    fileprivate func handleDidDiscoverCharacteristics(
        _ peripheral: CBPeripheral,
        service: CBService,
        error: Error?
    ) {
        _ = error // Keep discovering remaining services even if a restricted service fails.
        let waiter: OnceContinuation<Void>? = lock.withLock {
            pendingServiceIDs.remove(ObjectIdentifier(service))
            guard pendingServiceIDs.isEmpty else { return nil }
            cachedServices = buildServiceInfos(from: peripheral.services ?? [])
            let w = discoveryWaiter
            discoveryWaiter = nil
            return w
        }
        waiter?.resume(returning: ())
    }

    fileprivate func handleDidWriteValue(characteristic: CBCharacteristic, error: Error?) {
        let key = characteristicKey(for: characteristic)
        let waiter: OnceContinuation<Void>? = lock.withLock {
            guard var list = pendingWrites[key], !list.isEmpty else { return nil }
            let entry = list.removeFirst()
            if list.isEmpty { pendingWrites.removeValue(forKey: key) } else { pendingWrites[key] = list }
            return entry.waiter
        }
        if let error {
            waiter?.resume(throwing: error)
        } else {
            waiter?.resume(returning: ())
        }
    }

    fileprivate func handleDidUpdateValue(characteristic: CBCharacteristic, error: Error?) {
        let key = characteristicKey(for: characteristic)
        let value = characteristic.value.map { Data($0) } ?? Data()

        let (readWaiter, streams) = lock.withLock {
            () -> (OnceContinuation<Data>?, [AsyncThrowingStream<Packet, Error>.Continuation]) in
            var popped: OnceContinuation<Data>?
            if var list = pendingReads[key], !list.isEmpty {
                popped = list.removeFirst().waiter
                if list.isEmpty { pendingReads.removeValue(forKey: key) } else { pendingReads[key] = list }
            }
            let subs = (error == nil && characteristic.isNotifying)
                ? Array(notificationSubscribers.values)
                : []
            return (popped, subs)
        }

        if let readWaiter {
            if let error {
                readWaiter.resume(throwing: error)
            } else {
                readWaiter.resume(returning: value)
            }
        }

        if !streams.isEmpty {
            let packet = Packet(
                serviceUUID: characteristic.service?.uuid.uuidString ?? "",
                charUUID: characteristic.uuid.uuidString,
                data: value
            )
            for stream in streams {
                stream.yield(packet)
            }
        }
    }

    fileprivate func handleDidUpdateNotificationState(characteristic: CBCharacteristic, error: Error?) {
        let key = characteristicKey(for: characteristic)
        let waiter: OnceContinuation<Void>? = lock.withLock {
            guard var list = pendingNotifies[key], !list.isEmpty else { return nil }
            let entry = list.removeFirst()
            if list.isEmpty { pendingNotifies.removeValue(forKey: key) } else { pendingNotifies[key] = list }
            return entry.waiter
        }
        if let error {
            waiter?.resume(throwing: error)
        } else {
            waiter?.resume(returning: ())
        }
    }
}
