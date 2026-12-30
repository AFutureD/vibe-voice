import Foundation
import IOKit
import IOKit.hid
import IOKit.hidsystem

struct HIDUsageMapping: Equatable {
    static let sourceKey = "HIDKeyboardModifierMappingSrc"
    static let destinationKey = "HIDKeyboardModifierMappingDst"

    let source: UInt64
    let destination: UInt64

    init(source: UInt64, destination: UInt64) {
        self.source = source
        self.destination = destination
    }

    init?(property: [String: NSNumber]) {
        guard let source = property[Self.sourceKey],
              let destination = property[Self.destinationKey]
        else {
            return nil
        }
        self.source = source.uint64Value
        self.destination = destination.uint64Value
    }

    var property: [String: NSNumber] {
        [
            Self.sourceKey: NSNumber(value: source),
            Self.destinationKey: NSNumber(value: destination),
        ]
    }
}

enum VoiceKeyMapper {
    private static let lock = NSLock()
    private static let userKeyMappingProperty = "UserKeyMapping" as CFString

    // Xiaomi RC001/RC003 voice button: Keyboard Usage Page 0x07, Usage 0x3E (F5).
    static let voiceSourceUsage: UInt64 = 0x0000_0007_0000_003E
    // Apple top-case Fn/Globe key: Vendor Usage Page 0xFF, Usage 0x03.
    static let fnGlobeDestinationUsage: UInt64 = 0x0000_00FF_0000_0003
    // Neutralized destination (0x0 drops native HID key delivery so software CGEvent synthesis has exclusive control).
    static let neutralDestinationUsage: UInt64 = 0x0

    // Xiaomi RC001/RC003 power button: Keyboard Usage Page 0x07, Usage 0x66 (Power).
    // Remap to F20 (0x6F) when custom mapping is enabled to prevent macOS sleep.
    static let powerSourceUsage: UInt64 = 0x0000_0007_0000_0066
    static let f20DestinationUsage: UInt64 = 0x0000_0007_0000_006F

    // Ordinary remote usages neutralized when custom button mapping is enabled.
    // Intentionally excludes TV (0x0000_0007_0000_0035, Grave/Tilde punctuation key):
    // macOS 15+ silently drops an entire UserKeyMapping table containing a letter or
    // punctuation source key (breaking F5 -> Fn too), even though property readback
    // appears unchanged. TV's raw kVK_ANSI_Grave delivery is instead suppressed cleanly
    // at the CGEventTap layer by TVKeySuppressor while custom mapping is active.
    static let ordinaryNeutralizedSourceUsages: [UInt64] = [
        0x0000_0007_0000_0028, // Return / OK
        0x0000_0007_0000_004A, // Home
        0x0000_0007_0000_004F, // Right Arrow
        0x0000_0007_0000_0050, // Left Arrow
        0x0000_0007_0000_0051, // Down Arrow
        0x0000_0007_0000_0052, // Up Arrow
        0x0000_0007_0000_0065, // Application / Menu
        0x0000_0007_0000_0080, // Volume Up
        0x0000_0007_0000_0081, // Volume Down
    ]

    private static let managedSourceUsages: Set<UInt64> = {
        var sources: Set<UInt64> = [voiceSourceUsage, powerSourceUsage]
        sources.formUnion(ordinaryNeutralizedSourceUsages)
        return sources
    }()

    private static let validVoiceKeyModes: Set<String> = [
        "fn",
        "left_command",
        "right_command",
        "left_option",
        "right_option",
    ]

    static func buildMappings(
        voiceKeyMode: String,
        simulateFnTap: Bool,
        customMappingEnabled: Bool
    ) throws -> (voiceMapping: HIDUsageMapping, allMappings: [HIDUsageMapping]) {
        guard validVoiceKeyModes.contains(voiceKeyMode) else {
            throw MacosError.invalidArgument
        }

        let voiceDestination: UInt64 = (voiceKeyMode == "fn" && !simulateFnTap)
            ? fnGlobeDestinationUsage
            : neutralDestinationUsage
        let voiceMapping = HIDUsageMapping(source: voiceSourceUsage, destination: voiceDestination)

        var mappings: [HIDUsageMapping] = [voiceMapping]
        if customMappingEnabled {
            mappings.append(HIDUsageMapping(source: powerSourceUsage, destination: f20DestinationUsage))
            for source in ordinaryNeutralizedSourceUsages {
                mappings.append(HIDUsageMapping(source: source, destination: neutralDestinationUsage))
            }
        }
        return (voiceMapping, mappings)
    }

    static func applyVoiceKeyMapping(
        vendorID: Int,
        productID: Int,
        voiceKeyMode: String,
        simulateFnTap: Bool,
        customMappingEnabled: Bool
    ) throws -> Int {
        guard vendorID >= 0, vendorID <= 0xFFFF, productID >= 0, productID <= 0xFFFF else {
            throw MacosError.invalidArgument
        }

        let (voiceMapping, managedMappings) = try buildMappings(
            voiceKeyMode: voiceKeyMode,
            simulateFnTap: simulateFnTap,
            customMappingEnabled: customMappingEnabled
        )

        lock.lock()
        defer { lock.unlock() }

        let client = IOHIDEventSystemClientCreateSimpleClient(kCFAllocatorDefault)
        let services = matchingServices(client: client, vendorID: vendorID, productID: productID)
        guard !services.isEmpty else {
            return 0
        }

        var updatedCount = 0
        for service in services {
            let current = readMappings(service)
            let preservedExternal = current.filter { !managedSourceUsages.contains($0.source) }
            let desired = preservedExternal + managedMappings

            // Write the standalone voice entry before the merged table when there are multiple
            // entries, matching the macOS 15+ delivery-layer safety pattern so the voice key
            // mapping is preserved even if a multi-entry write were ever rejected.
            let voiceOnlyWriteAccepted = desired.count > 1
                ? setMappings(service, mappings: [voiceMapping])
                : false

            if setMappings(service, mappings: desired) {
                updatedCount += 1
            } else if voiceOnlyWriteAccepted {
                _ = setMappings(service, mappings: current)
            }
        }

        if updatedCount == 0 {
            throw NSError(
                domain: "IOKit",
                code: Int(kIOReturnNotPermitted),
                userInfo: [
                    NSLocalizedDescriptionKey: "IOHIDServiceClientSetProperty(UserKeyMapping) failed on all matched services",
                ]
            )
        }

        return updatedCount
    }

    static func clearVoiceKeyMapping(vendorID: Int, productID: Int) throws {
        guard vendorID >= 0, vendorID <= 0xFFFF, productID >= 0, productID <= 0xFFFF else {
            throw MacosError.invalidArgument
        }

        lock.lock()
        defer { lock.unlock() }

        let client = IOHIDEventSystemClientCreateSimpleClient(kCFAllocatorDefault)
        let services = matchingServices(client: client, vendorID: vendorID, productID: productID)
        guard !services.isEmpty else {
            return
        }

        var clearedCount = 0
        for service in services {
            if IOHIDServiceClientSetProperty(service, userKeyMappingProperty, [] as CFArray) {
                clearedCount += 1
            }
        }

        if clearedCount == 0 {
            throw NSError(
                domain: "IOKit",
                code: Int(kIOReturnNotPermitted),
                userInfo: [
                    NSLocalizedDescriptionKey: "IOHIDServiceClientSetProperty(UserKeyMapping) clear failed on all matched services",
                ]
            )
        }
    }

    private static func matchingServices(
        client: IOHIDEventSystemClient,
        vendorID: Int,
        productID: Int
    ) -> [IOHIDServiceClient] {
        guard let rawServices = IOHIDEventSystemClientCopyServices(client) as? [IOHIDServiceClient] else {
            return []
        }
        return rawServices.filter { isTarget($0, vendorID: vendorID, productID: productID) }
    }

    private static func isTarget(_ service: IOHIDServiceClient, vendorID: Int, productID: Int) -> Bool {
        guard let vendor = IOHIDServiceClientCopyProperty(
            service,
            kIOHIDVendorIDKey as CFString
        ) as? NSNumber,
            let product = IOHIDServiceClientCopyProperty(
                service,
                kIOHIDProductIDKey as CFString
            ) as? NSNumber
        else {
            return false
        }
        return vendor.intValue == vendorID && product.intValue == productID
    }

    private static func readMappings(_ service: IOHIDServiceClient) -> [HIDUsageMapping] {
        let properties = IOHIDServiceClientCopyProperty(
            service,
            userKeyMappingProperty
        ) as? [[String: NSNumber]] ?? []
        return properties.compactMap(HIDUsageMapping.init(property:))
    }

    @discardableResult
    private static func setMappings(_ service: IOHIDServiceClient, mappings: [HIDUsageMapping]) -> Bool {
        IOHIDServiceClientSetProperty(
            service,
            userKeyMappingProperty,
            mappings.map(\.property) as CFArray
        )
    }
}
