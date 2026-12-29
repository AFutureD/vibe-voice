import CoreBluetooth
import Foundation

func makeManager() throws -> any Manager {
    StubManager()
}

final class StubScanHandle: ScanHandle {
    func close() throws {}
}

final class StubDevice: Device {
    func close() throws {}
    func id() -> String { "" }
    func name() -> String { "" }
    func services() -> [ServiceInfo] { [] }
    func writeCharacteristic(serviceUUID: String, charUUID: String, data: Data, withResponse: Bool) async throws {
        throw NativeError.unsupported
    }
    func readCharacteristic(serviceUUID: String, charUUID: String) async throws -> Data {
        throw NativeError.unsupported
    }
    func setNotify(serviceUUID: String, charUUID: String, enabled: Bool) async throws {
        throw NativeError.unsupported
    }
    func notifications() -> AsyncThrowingStream<Packet, Error> {
        AsyncThrowingStream { continuation in
            continuation.finish(throwing: NativeError.unsupported)
        }
    }
    func onConnectionState(fn: @escaping @Sendable (ConnectionState) -> Void) -> any Closer {
        NativeCloser {}
    }
}

final class StubManager: Manager {
    func state() -> AdapterState {
        .adapterUnknown
    }
    func onStateChange(fn: @escaping @Sendable (AdapterState) -> Void) -> any Closer {
        NativeCloser {}
    }
    func retrievePeripherals(ids: [String]) -> [DeviceInfo] {
        []
    }
    func retrieveConnected(serviceUUIDs: [String]) -> [DeviceInfo] {
        []
    }
    func startScan(onDiscover: @escaping @Sendable (Advertisement) -> Void) throws -> any ScanHandle {
        throw NativeError.unsupported
    }
    func connect(deviceID: String) async throws -> any Device {
        throw NativeError.unsupported
    }
}
